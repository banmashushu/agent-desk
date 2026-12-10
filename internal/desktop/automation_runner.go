package desktop

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	"agent-desk/internal/router"
	"agent-desk/internal/workflow"
)

type ciRunSource interface {
	ListCIRuns(ctx context.Context, dir, branch string, limit int) ([]gitx.CIRun, error)
	FailedCILogs(ctx context.Context, dir string, runID int64) (string, error)
}

const ciPollInterval = 2 * time.Minute

type mcpAutomationTriggerKey struct{}

// withMCPAutomationTrigger marks ctx as originating from an MCP run_automation
// tool call so workflow automations never bypass human approval gates.
func withMCPAutomationTrigger(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, mcpAutomationTriggerKey{}, true)
}

func isMCPAutomationTrigger(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(mcpAutomationTriggerKey{}).(bool)
	return v
}

type automationCore interface {
	NewSession(req app.NewSessionRequest) (string, error)
	Rename(sessionID, title string) error
	Send(sessionID, text string) error
}

type companionReporter interface {
	Sessions() []agent.Snapshot
	Subscribe(fn func()) (cancel func())
	Record(sessionID string, notes []agent.Item) error
}

type automationSessionLookup interface {
	Sessions() []agent.Snapshot
}

type automationPermissionSetter interface {
	SetPermission(sessionID string, p agent.Permission) error
}

// automationScheduler periodically evaluates saved cron automations and runs
// due jobs in isolated worktree sessions without blocking the UI thread.
type automationScheduler struct {
	store    *config.Automations
	core     automationCore
	logger   *slog.Logger
	now      func() time.Time
	settings *config.Store        // the user's per-agent default permissions
	envs     *config.Environments // saved projects, which may set their own
	wfStore  *config.Workflows
	wfEngine *workflow.Engine
	ciSource ciRunSource
	route    func(preferred agent.Provider, background bool) (router.Decision, error)
	notify   func(notice)

	mu         sync.Mutex
	lastFired  map[string]time.Time // automation ID -> minute truncated timestamp
	lastCIPoll map[string]time.Time
	watchCtx   context.Context // app/scheduler lifecycle context for Dot watchers
	watchWG    sync.WaitGroup
}

func (s *automationScheduler) waitWatchers() {
	if s == nil {
		return
	}
	s.watchWG.Wait()
}

func newAutomationScheduler(store *config.Automations, core automationCore, logger *slog.Logger, settings *config.Store, envs *config.Environments) *automationScheduler {
	if logger == nil {
		logger = slog.Default()
	}
	var defaultNotify func(notice)
	if !testing.Testing() {
		defaultNotify = showNotice
	}
	return &automationScheduler{
		store:      store,
		core:       core,
		logger:     logger,
		now:        time.Now,
		settings:   settings,
		envs:       envs,
		notify:     defaultNotify,
		lastFired:  map[string]time.Time{},
		lastCIPoll: map[string]time.Time{},
	}
}

func (s *automationScheduler) withWorkflows(wfStore *config.Workflows, wfEngine *workflow.Engine, ci ciRunSource) *automationScheduler {
	s.wfStore = wfStore
	s.wfEngine = wfEngine
	s.ciSource = ci
	return s
}

func (s *automationScheduler) withRouter(fn func(preferred agent.Provider, background bool) (router.Decision, error)) *automationScheduler {
	s.route = fn
	return s
}

func (s *automationScheduler) withNotifier(fn func(notice)) *automationScheduler {
	s.notify = fn
	return s
}

func (s *automationScheduler) recordRun(job config.Automation, at time.Time, sessionID string, runErr error) {
	if s.store == nil {
		return
	}
	autoPaused, err := s.store.RecordRunResult(job.ID, at, sessionID, runErr)
	if err != nil {
		s.logger.Warn("automation: recording run failed", "id", job.ID, "error", err)
		return
	}
	if autoPaused {
		s.notifyAutoPaused(job, runErr)
	}
}

func (s *automationScheduler) recordCIRun(job config.Automation, ciRunID int64, at time.Time, refID string, runErr error) {
	if s.store == nil {
		return
	}
	autoPaused, err := s.store.RecordCIRunResult(job.ID, ciRunID, at, refID, runErr)
	if err != nil {
		s.logger.Warn("automation: recording CI run failed", "id", job.ID, "error", err)
		return
	}
	if autoPaused {
		s.notifyAutoPaused(job, runErr)
	}
}

func (s *automationScheduler) notifyAutoPaused(job config.Automation, runErr error) {
	name := strings.TrimSpace(job.Name)
	if name == "" {
		name = job.ID
	}
	errMsg := ""
	if runErr != nil {
		errMsg = runErr.Error()
	}
	body := fmt.Sprintf("Auto-paused after %d consecutive failures", config.MaxConsecutiveFailures)
	if errMsg != "" {
		body += ": " + errMsg
	}
	s.logger.Warn("automation auto-paused after consecutive failures",
		"id", job.ID,
		"name", name,
		"failures", config.MaxConsecutiveFailures,
		"error", errMsg,
	)
	if s.notify != nil {
		s.notify(notice{
			ID:    "automation/" + job.ID + "/auto-paused",
			Title: fmt.Sprintf("Automation paused: %s", name),
			Body:  body,
		})
	}
}

// permission returns the permission level for job's unattended run:
// job.EffectivePermission() (PermissionAuto by default so background tasks do
// not block on interactive approval prompts), falling back to the user's
// new-session permission only if the provider does not support that mode.
func (s *automationScheduler) permission(job config.Automation, provider agent.Provider) agent.Permission {
	if provider == "" {
		provider = job.Provider
	}
	want := job.EffectivePermission()
	if slices.Contains(agent.Permissions(provider), want) {
		return want
	}
	settings := config.Defaults()
	if s.settings != nil {
		settings = s.settings.Get()
	}
	return config.NewSessionPermission(settings, s.envs, provider, job.Cwd)
}

func (s *automationScheduler) run(ctx context.Context) {
	if s == nil || s.store == nil || s.core == nil {
		return
	}
	s.mu.Lock()
	s.watchCtx = ctx
	s.mu.Unlock()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tick(ctx, s.now())
		}
	}
}

func (s *automationScheduler) tick(ctx context.Context, t time.Time) {
	minute := t.Truncate(time.Minute)
	for _, item := range s.store.List() {
		if !item.Enabled {
			continue
		}
		if item.EffectiveTrigger() == config.TriggerGitHubCIFailure {
			if !s.claimCIPoll(item.ID, t) {
				continue
			}
			go s.pollGitHubCI(ctx, item)
			continue
		}
		cs, err := config.ParseCron(item.Schedule)
		if err != nil || !cs.Matches(minute) {
			continue
		}
		if !s.claimMinute(item.ID, minute) {
			continue
		}
		go func(job config.Automation) {
			if _, err := s.runJobWithTrigger(ctx, job, config.TriggerCron); err != nil {
				s.logger.Warn("scheduled automation failed", "id", job.ID, "name", job.Name, "error", err)
			}
		}(item)
	}
}

func (s *automationScheduler) claimCIPoll(id string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.lastCIPoll[id]; ok && now.Sub(prev) < ciPollInterval {
		return false
	}
	s.lastCIPoll[id] = now
	return true
}

func (s *automationScheduler) pollGitHubCI(ctx context.Context, job config.Automation) {
	if s.ciSource == nil || s.wfEngine == nil {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	runs, err := s.ciSource.ListCIRuns(pctx, job.Cwd, job.Branch, 10)
	if err != nil || len(runs) == 0 {
		return
	}
	latest := runs[0]
	if !latest.Failed() || latest.DatabaseID <= 0 || latest.DatabaseID == job.LastCIRunID {
		return
	}
	if _, err := s.runCIFixJob(ctx, job, latest); err != nil {
		s.logger.Warn("GitHub CI auto-fix failed", "id", job.ID, "runId", latest.DatabaseID, "error", err)
	}
}

func (s *automationScheduler) runCIFixJob(ctx context.Context, job config.Automation, target gitx.CIRun) (string, error) {
	now := s.now()
	logs, err := s.ciSource.FailedCILogs(ctx, job.Cwd, target.DatabaseID)
	if err != nil {
		s.recordCIRun(job, target.DatabaseID, now, "", err)
		return "", err
	}
	verifyCmd := strings.TrimSpace(job.VerifyCommand)
	if verifyCmd == "" {
		verifyCmd = DetectVerifyCommand(job.Cwd)
	}
	provider := job.Provider
	if s.route != nil {
		dec, err := s.route(job.Provider, true)
		if err != nil {
			s.recordCIRun(job, target.DatabaseID, now, "", err)
			return "", err
		}
		provider = dec.Provider
		if dec.FallbackFrom != "" && dec.FallbackFrom != provider {
			s.logger.Info("CI auto-fix quota-routed", "id", job.ID, "from", dec.FallbackFrom, "to", provider, "reason", dec.Reason)
		}
	}
	graph := BuildCIAutoFixGraph(provider, verifyCmd, config.DefaultLoopMaxIterations)
	task := FormatCIFixTask(target, logs)
	if extra := strings.TrimSpace(job.Prompt); extra != "" {
		task += "\n\n### Additional Instructions\n" + extra
	}
	rec, err := s.wfEngine.Start(ctx, workflow.RunRequest{
		Graph:            graph,
		Task:             task,
		Cwd:              job.Cwd,
		Worktree:         true,
		Trigger:          config.TriggerGitHubCIFailure,
		CustomGraph:      true,
		AutoApproveGates: !isMCPAutomationTrigger(ctx),
	})
	if err != nil {
		s.recordCIRun(job, target.DatabaseID, now, "", err)
		return "", err
	}
	histID := s.recordRunStarted(job, config.AutomationRun{
		StartedAt:  now,
		Trigger:    config.TriggerGitHubCIFailure,
		Status:     "running",
		WorkflowID: graph.ID,
		RunID:      rec.ID,
		CIRunID:    target.DatabaseID,
	})
	if !s.watchWorkflowRun(job, rec.ID, histID) {
		if histID != "" && s.store != nil {
			_, _ = s.store.CompleteRunHistory(job.ID, histID, "done", "", "", now)
		} else {
			s.recordCIRun(job, target.DatabaseID, now, rec.ID, nil)
		}
	}
	return rec.ID, nil
}

func (s *automationScheduler) claimMinute(id string, minute time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.lastFired[id]; ok && prev.Equal(minute) {
		return false
	}
	s.lastFired[id] = minute
	return true
}

// RunNow runs an automation by ID immediately, even when it is disabled or
// auto-paused by the circuit breaker.
func (s *automationScheduler) RunNow(ctx context.Context, id string) (string, error) {
	if s == nil || s.store == nil {
		return "", fmt.Errorf("automation runner unavailable")
	}
	for _, job := range s.store.List() {
		if job.ID == id {
			return s.RunJob(ctx, job)
		}
	}
	return "", fmt.Errorf("automation %q not found", id)
}

// RunJob launches a single automation immediately (used by the UI "Run now"
// button and manual triggers) and records the result back to automations.json.
// Manual runs still execute even when job.Enabled is false (e.g. auto-paused).
func (s *automationScheduler) RunJob(ctx context.Context, job config.Automation) (string, error) {
	return s.runJobWithTrigger(ctx, job, config.TriggerManual)
}

func (s *automationScheduler) latestStoredJob(job config.Automation) config.Automation {
	if s.store == nil || job.ID == "" {
		return job
	}
	for _, item := range s.store.List() {
		if item.ID == job.ID {
			// Keep caller's fields, but pick up fresh LastSessionID if empty on caller.
			if job.LastSessionID == "" {
				job.LastSessionID = item.LastSessionID
			}
			return job
		}
	}
	return job
}

func (s *automationScheduler) recordRunStarted(job config.Automation, run config.AutomationRun) string {
	if s.store == nil || job.ID == "" {
		return ""
	}
	histID, err := s.store.RecordRunStarted(job.ID, run)
	if err != nil {
		s.logger.Warn("automation: recording run history start failed", "id", job.ID, "error", err)
		return ""
	}
	return histID
}

func (s *automationScheduler) findReusableSession(job config.Automation, provider agent.Provider) (agent.Snapshot, bool) {
	if job.LastSessionID == "" {
		return agent.Snapshot{}, false
	}
	lookup, ok := s.core.(automationSessionLookup)
	if !ok {
		return agent.Snapshot{}, false
	}
	for _, sn := range lookup.Sessions() {
		if sn.ID == job.LastSessionID && sn.WorkflowRunID == "" {
			if provider != "" && sn.Provider != "" && sn.Provider != provider {
				return agent.Snapshot{}, false
			}
			if job.Cwd != "" && sn.Cwd != "" && sn.Cwd != job.Cwd {
				return agent.Snapshot{}, false
			}
			return sn, true
		}
	}
	return agent.Snapshot{}, false
}

func (s *automationScheduler) runJobWithTrigger(ctx context.Context, job config.Automation, trigger string) (string, error) {
	if s == nil || s.core == nil {
		return "", fmt.Errorf("automation runner unavailable")
	}
	job = s.latestStoredJob(job)
	now := s.now()
	if job.EffectiveTrigger() == config.TriggerGitHubCIFailure {
		if s.ciSource == nil || s.wfEngine == nil {
			err := fmt.Errorf("GitHub CI auto-fix runner unavailable")
			s.recordRun(job, now, "", err)
			return "", err
		}
		runs, err := s.ciSource.ListCIRuns(ctx, job.Cwd, job.Branch, 10)
		if err != nil {
			s.recordRun(job, now, "", err)
			return "", err
		}
		for _, r := range runs {
			if r.Failed() {
				return s.runCIFixJob(ctx, job, r)
			}
		}
		err = fmt.Errorf("no failed GitHub Actions CI run found")
		s.recordRun(job, now, "", err)
		return "", err
	}
	if job.WorkflowID != "" {
		if s.wfEngine == nil {
			err := fmt.Errorf("workflow engine unavailable for workflow %q", job.WorkflowID)
			s.recordRun(job, now, "", err)
			return "", err
		}
		graph, ok := s.resolveWorkflowGraph(job.WorkflowID, job.Cwd)
		if !ok {
			err := fmt.Errorf("workflow %q not found", job.WorkflowID)
			s.recordRun(job, now, "", err)
			return "", err
		}
		wfTrigger := trigger
		if isMCPAutomationTrigger(ctx) {
			wfTrigger = "mcp"
		}
		rec, err := s.wfEngine.Start(ctx, workflow.RunRequest{
			Graph:            graph,
			Task:             job.Prompt,
			Cwd:              job.Cwd,
			Worktree:         job.Worktree || graph.Worktree,
			Trigger:          wfTrigger,
			AutoApproveGates: !isMCPAutomationTrigger(ctx),
		})
		if err != nil {
			s.recordRun(job, now, "", err)
			return "", err
		}
		histID := s.recordRunStarted(job, config.AutomationRun{
			StartedAt:  now,
			Trigger:    wfTrigger,
			Status:     "running",
			WorkflowID: graph.ID,
			RunID:      rec.ID,
		})
		if !s.watchWorkflowRun(job, rec.ID, histID) {
			if histID != "" && s.store != nil {
				_, _ = s.store.CompleteRunHistory(job.ID, histID, "done", "", "", now)
			} else {
				s.recordRun(job, now, rec.ID, nil)
			}
		}
		return rec.ID, nil
	}
	provider := job.Provider
	if s.route != nil {
		dec, err := s.route(job.Provider, true)
		if err != nil {
			s.recordRun(job, now, "", err)
			return "", err
		}
		provider = dec.Provider
		if dec.FallbackFrom != "" && dec.FallbackFrom != provider {
			s.logger.Info("automation quota-routed", "id", job.ID, "from", dec.FallbackFrom, "to", provider, "reason", dec.Reason)
		}
	}

	perm := s.permission(job, provider)
	var (
		sessionID string
		prevItems int
		reused    bool
	)
	if job.ReuseSession {
		if existing, ok := s.findReusableSession(job, provider); ok {
			sessionID = existing.ID
			prevItems = len(existing.Items)
			reused = true
			if existing.Permission != perm {
				if setter, ok := s.core.(automationPermissionSetter); ok {
					if err := setter.SetPermission(sessionID, perm); err != nil {
						s.logger.Debug("automation: updating reused session permission failed", "session", sessionID, "permission", perm, "error", err)
					}
				}
			}
		}
	}
	if !reused {
		var err error
		sessionID, err = s.core.NewSession(app.NewSessionRequest{
			Provider:   provider,
			Cwd:        job.Cwd,
			Worktree:   job.Worktree,
			Permission: perm,
		})
		if err != nil {
			s.recordRun(job, now, "", err)
			return "", err
		}
		if job.Name != "" {
			_ = s.core.Rename(sessionID, "[Auto] "+job.Name)
		}
	}
	if err := s.core.Send(sessionID, job.Prompt); err != nil {
		s.recordRun(job, now, sessionID, err)
		return sessionID, err
	}
	histID := s.recordRunStarted(job, config.AutomationRun{
		StartedAt: now,
		Trigger:   trigger,
		Status:    "running",
		SessionID: sessionID,
	})
	if !s.watchSessionRun(job, sessionID, histID, prevItems, reused) {
		if histID != "" && s.store != nil {
			_, _ = s.store.CompleteRunHistory(job.ID, histID, "done", "", "", now)
		} else {
			s.recordRun(job, now, sessionID, nil)
		}
	}
	return sessionID, nil
}

func (s *automationScheduler) watcherContext() context.Context {
	s.mu.Lock()
	ctx := s.watchCtx
	s.mu.Unlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

// watchSessionRun tracks an automation session until both it and any delegated
// children finish, updating persistent run history and optionally posting a
// summary into the Companion ("Dot") timeline. It returns true when a watcher
// goroutine was attached.
func (s *automationScheduler) watchSessionRun(job config.Automation, runSessionID, historyID string, prevItems int, reused bool) bool {
	deliverCompanion := false
	companionSessionID := ""
	if s.settings != nil {
		comp := s.settings.Get().Companion
		if comp.DeliverAutomations && comp.SessionID != "" && comp.SessionID != runSessionID {
			deliverCompanion = true
			companionSessionID = comp.SessionID
		}
	}
	if !deliverCompanion && historyID == "" {
		return false
	}
	rep, ok := s.core.(companionReporter)
	if !ok {
		return false
	}
	ctx := s.watcherContext()
	s.watchWG.Add(1)
	go func() {
		defer s.watchWG.Done()
		doneCh := make(chan struct{}, 1)
		unsub := rep.Subscribe(func() {
			select {
			case doneCh <- struct{}{}:
			default:
			}
		})
		defer unsub()

		sawWork := false

		check := func() (agent.Snapshot, bool) {
			all := rep.Sessions()
			for _, sn := range all {
				if sn.ID == runSessionID {
					if sn.AtWork() || treeBusyOrReporting(all, runSessionID) {
						sawWork = true
						return sn, false
					}
					if reused && !sawWork && !hasNewAgentItem(sn.Items, prevItems) {
						return sn, false
					}
					if sawWork || sn.Status == agent.StatusDone || sn.Status == agent.StatusFailed || sn.Status == agent.StatusInterrupted {
						return sn, true
					}
					return sn, false
				}
			}
			return agent.Snapshot{}, true
		}

		for {
			if sn, finished := check(); finished {
				if sn.ID == "" {
					if historyID != "" && s.store != nil {
						if _, err := s.store.CompleteRunHistory(job.ID, historyID, "interrupted", "", "session ended unexpectedly", s.now()); err != nil {
							s.logger.Warn("automation: completing interrupted run history failed", "id", job.ID, "error", err)
						}
					}
					return
				}
				summary := lastAgentSummary(sn)
				if reused {
					summary = lastAgentSummaryFrom(sn, prevItems)
				}
				status := "done"
				errMsg := ""
				switch sn.Status {
				case agent.StatusFailed:
					status = "failed"
					errMsg = summary
					if errMsg == "" {
						errMsg = "session failed"
					}
				case agent.StatusInterrupted:
					status = "interrupted"
				}
				if historyID != "" && s.store != nil {
					if autoPaused, err := s.store.CompleteRunHistory(job.ID, historyID, status, summary, errMsg, s.now()); err != nil {
						s.logger.Warn("automation: completing run history failed", "id", job.ID, "error", err)
					} else if autoPaused {
						s.notifyAutoPaused(job, fmt.Errorf("%s", errMsg))
					}
				}
				if deliverCompanion {
					brief := summary
					if brief == "" {
						switch sn.Status {
						case agent.StatusFailed:
							brief = "failed"
						case agent.StatusInterrupted:
							brief = "interrupted"
						default:
							brief = "completed"
						}
					}
					title := job.Name
					if title == "" {
						title = "Automation"
					}
					note := agent.Item{
						Kind:  agent.ItemNote,
						Code:  agent.NoteChildResult,
						Title: "[Auto] " + title,
						Text:  brief,
						Ref:   runSessionID,
					}
					if err := rep.Record(companionSessionID, []agent.Item{note}); err != nil {
						s.logger.Debug("companion automation briefing failed", "error", err)
					}
				}
				return
			}
			select {
			case <-doneCh:
			case <-ctx.Done():
				if historyID != "" && s.store != nil {
					if _, err := s.store.CompleteRunHistory(job.ID, historyID, "interrupted", "", "scheduler stopped", s.now()); err != nil {
						s.logger.Warn("automation: completing cancelled run history failed", "id", job.ID, "error", err)
					}
				}
				return
			}
		}
	}()
	return true
}

func hasNewAgentItem(items []agent.Item, startIdx int) bool {
	if startIdx < 0 {
		startIdx = 0
	}
	for i := startIdx; i < len(items); i++ {
		if items[i].Kind == agent.ItemAgent {
			return true
		}
	}
	return false
}

// treeBusyOrReporting reports whether any descendant of rootID is still
// actively working or still owes its parent a report.
func treeBusyOrReporting(sessions []agent.Snapshot, rootID string) bool {
	children := make(map[string][]agent.Snapshot)
	for _, sn := range sessions {
		if sn.ParentID != "" {
			children[sn.ParentID] = append(children[sn.ParentID], sn)
		}
	}
	queue := []string{rootID}
	seen := map[string]bool{rootID: true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, kid := range children[cur] {
			if seen[kid.ID] {
				continue
			}
			seen[kid.ID] = true
			if kid.AtWork() || kid.Reporting {
				return true
			}
			queue = append(queue, kid.ID)
		}
	}
	return false
}

func lastAgentSummary(s agent.Snapshot) string {
	return lastAgentSummaryFrom(s, 0)
}

func lastAgentSummaryFrom(s agent.Snapshot, startIdx int) string {
	if startIdx < 0 {
		startIdx = 0
	}
	for i := len(s.Items) - 1; i >= startIdx; i-- {
		if s.Items[i].Kind == agent.ItemAgent {
			if t := strings.TrimSpace(s.Items[i].Text); t != "" {
				if r := []rune(t); len(r) > 600 {
					return string(r[:600]) + "…"
				}
				return t
			}
		}
	}
	return ""
}

func (s *automationScheduler) resolveWorkflowGraph(id, cwd string) (config.WorkflowGraph, bool) {
	var providers []agent.Provider
	if rep, ok := s.core.(interface{ Providers() []agent.Provider }); ok {
		providers = rep.Providers()
	}
	return s.wfStore.Catalog(cwd, providers).Find(id)
}

func (s *automationScheduler) watchWorkflowRun(job config.Automation, runID, historyID string) bool {
	if s.wfEngine == nil {
		return false
	}
	deliverCompanion := false
	companionSessionID := ""
	if s.settings != nil {
		comp := s.settings.Get().Companion
		if comp.DeliverAutomations && comp.SessionID != "" {
			deliverCompanion = true
			companionSessionID = comp.SessionID
		}
	}
	if !deliverCompanion && historyID == "" {
		return false
	}
	ctx := s.watcherContext()
	s.watchWG.Add(1)
	go func() {
		defer s.watchWG.Done()
		rec, err := s.wfEngine.Wait(ctx, runID)
		if err != nil {
			if historyID != "" && s.store != nil {
				if _, cerr := s.store.CompleteRunHistory(job.ID, historyID, "interrupted", "", err.Error(), s.now()); cerr != nil {
					s.logger.Warn("automation: completing interrupted workflow run history failed", "id", job.ID, "error", cerr)
				}
			}
			return
		}
		status := "done"
		switch rec.Status {
		case workflow.RunFailed:
			status = "failed"
		case workflow.RunStopped:
			status = "interrupted"
		}
		summary := fmt.Sprintf("Workflow %s finished with status: %s", rec.WorkflowName, rec.Status)
		if rec.WorktreeDir != "" {
			summary += "\nWorktree: " + rec.WorktreeDir
		}
		if rec.Error != "" {
			summary += "\nError: " + rec.Error
		}
		if historyID != "" && s.store != nil {
			if autoPaused, cerr := s.store.CompleteRunHistory(job.ID, historyID, status, summary, rec.Error, s.now()); cerr != nil {
				s.logger.Warn("automation: completing workflow run history failed", "id", job.ID, "error", cerr)
			} else if autoPaused {
				s.notifyAutoPaused(job, fmt.Errorf("%s", rec.Error))
			}
		}
		if deliverCompanion {
			rep, ok := s.core.(companionReporter)
			if !ok {
				return
			}
			title := job.Name
			if title == "" {
				title = rec.WorkflowName
			}
			note := agent.Item{
				Kind:  agent.ItemNote,
				Code:  agent.NoteChildResult,
				Title: "[WF] " + title,
				Text:  summary,
				Ref:   runID,
			}
			if err := rep.Record(companionSessionID, []agent.Item{note}); err != nil {
				s.logger.Debug("companion workflow briefing failed", "error", err)
			}
		}
	}()
	return true
}

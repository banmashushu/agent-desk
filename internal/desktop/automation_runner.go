package desktop

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
)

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

// automationScheduler periodically evaluates saved cron automations and runs
// due jobs in isolated worktree sessions without blocking the UI thread.
type automationScheduler struct {
	store    *config.Automations
	core     automationCore
	logger   *slog.Logger
	now      func() time.Time
	settings *config.Store        // the user's per-agent default permissions
	envs     *config.Environments // saved projects, which may set their own

	mu        sync.Mutex
	lastFired map[string]time.Time // automation ID -> minute truncated timestamp
}

func newAutomationScheduler(store *config.Automations, core automationCore, logger *slog.Logger, settings *config.Store, envs *config.Environments) *automationScheduler {
	if logger == nil {
		logger = slog.Default()
	}
	return &automationScheduler{
		store:     store,
		core:      core,
		logger:    logger,
		now:       time.Now,
		settings:  settings,
		envs:      envs,
		lastFired: map[string]time.Time{},
	}
}

// permission is how freely job's session works: exactly what a session the
// user made by hand for that agent and folder would get, so a scheduled
// run never has more freedom than the user granted new sessions.
func (s *automationScheduler) permission(job config.Automation) agent.Permission {
	settings := config.Defaults()
	if s.settings != nil {
		settings = s.settings.Get()
	}
	return config.NewSessionPermission(settings, s.envs, job.Provider, job.Cwd)
}

func (s *automationScheduler) run(ctx context.Context) {
	if s == nil || s.store == nil || s.core == nil {
		return
	}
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
		cs, err := config.ParseCron(item.Schedule)
		if err != nil || !cs.Matches(minute) {
			continue
		}
		if !s.claimMinute(item.ID, minute) {
			continue
		}
		go func(job config.Automation) {
			if _, err := s.RunJob(ctx, job); err != nil {
				s.logger.Warn("scheduled automation failed", "id", job.ID, "name", job.Name, "error", err)
			}
		}(item)
	}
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

// RunJob launches a single automation immediately (used both by the cron ticker
// and the UI "Run now" button) and records the result back to automations.json.
func (s *automationScheduler) RunJob(_ context.Context, job config.Automation) (string, error) {
	if s == nil || s.core == nil {
		return "", fmt.Errorf("automation runner unavailable")
	}
	now := s.now()
	sessionID, err := s.core.NewSession(app.NewSessionRequest{
		Provider:   job.Provider,
		Cwd:        job.Cwd,
		Worktree:   job.Worktree,
		Permission: s.permission(job),
	})
	if err != nil {
		if s.store != nil {
			_ = s.store.RecordRun(job.ID, now, "", err)
		}
		return "", err
	}
	if job.Name != "" {
		_ = s.core.Rename(sessionID, "[Auto] "+job.Name)
	}
	if err := s.core.Send(sessionID, job.Prompt); err != nil {
		if s.store != nil {
			_ = s.store.RecordRun(job.ID, now, sessionID, err)
		}
		return sessionID, err
	}
	if s.store != nil {
		_ = s.store.RecordRun(job.ID, now, sessionID, nil)
	}
	s.watchForCompanion(job, sessionID)
	return sessionID, nil
}

// watchForCompanion watches a scheduled automation run and posts its final
// summary into the user's Companion ("Dot") timeline once it finishes.
func (s *automationScheduler) watchForCompanion(job config.Automation, runSessionID string) {
	if s.settings == nil {
		return
	}
	comp := s.settings.Get().Companion
	if !comp.DeliverAutomations || comp.SessionID == "" || comp.SessionID == runSessionID {
		return
	}
	rep, ok := s.core.(companionReporter)
	if !ok {
		return
	}
	go func() {
		doneCh := make(chan struct{}, 1)
		unsub := rep.Subscribe(func() {
			select {
			case doneCh <- struct{}{}:
			default:
			}
		})
		defer unsub()

		deadline := time.NewTimer(15 * time.Minute)
		defer deadline.Stop()
		sawWork := false

		check := func() (agent.Snapshot, bool) {
			for _, sn := range rep.Sessions() {
				if sn.ID == runSessionID {
					if sn.AtWork() {
						sawWork = true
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
					return
				}
				summary := lastAgentSummary(sn)
				if summary == "" {
					switch sn.Status {
					case agent.StatusFailed:
						summary = "failed"
					case agent.StatusInterrupted:
						summary = "interrupted"
					default:
						summary = "completed"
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
					Text:  summary,
					Ref:   runSessionID,
				}
				if err := rep.Record(comp.SessionID, []agent.Item{note}); err != nil {
					s.logger.Debug("companion automation briefing failed", "error", err)
				}
				return
			}
			select {
			case <-doneCh:
			case <-deadline.C:
				return
			}
		}
	}()
}

func lastAgentSummary(s agent.Snapshot) string {
	for i := len(s.Items) - 1; i >= 0; i-- {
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

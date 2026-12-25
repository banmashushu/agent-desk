package view

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

const maxWorkflowCanvasRuns = 100

const (
	wfHubTabRuns   = 0
	wfHubTabBlocks = 1
)

type wfRunsFilter int

const (
	wfFilterAll wfRunsFilter = iota
	wfFilterActive
	wfFilterFinished
)

const wfTemplateProbeTTL = 2 * time.Second

type wfTemplateProbeCache struct {
	valid     bool
	gen       uint64
	runID     string
	wfID      string
	cwd       string
	custom    bool
	checkedAt time.Time
	latest    config.WorkflowGraph
	found     bool
	updated   bool
}

// wfCanvasState holds live state for the headless Multi-Engine Runs Monitor,
// run diff modal, rerun modal, and quick launch modal (the legacy 2D node-dragging
// canvas editor has been replaced by Context-First Smart Plans).
type wfCanvasState struct {
	open   bool
	hubTab int
	cwd    string

	// Declarative Blocks & Playbooks Hub form state.
	blockFormOpen    bool
	blockDraftName   string
	blockDraftCat    string
	blockDraftExec   string
	blockDraftProv   agent.Provider
	blockDraftCmd    string
	blockDraftSkills string
	blockDraftDesc   string

	// Live DAG flow viewport state inside the Runs detail view.
	runPanX      map[string]float32
	runPanY      map[string]float32
	runPanManual map[string]bool
	runGraphTall bool

	// Multi-run state: concurrent workflow & smart-plan runs with live progress.
	runs                 []wfengine.RunRecord
	selectedRunID        string
	runsFilter           wfRunsFilter
	runsQuery            string
	runsTemplateFilter   string
	runsTemplateMenuOpen bool
	renamingRunID        string
	renameRunText        string
	runsUnsub            func()
	gateNotes            map[string]*string // keyed by runID + "\x00" + nodeID
	replanNotes          map[string]*string // keyed by runID
	expandedOutputs      map[string]bool           // keyed by runID + "\x00" + nodeID
	inspectedNode        map[string]string         // runID -> selected nodeID for live execution log panel
	expandedStepLogs     map[string]bool           // runID + "\x00" + nodeID -> explicit user expand/collapse override (unset defaults to expanded while NodeRunning)
	stepLogScroll        map[string]*ui.ScrollState // runID + "\x00" + nodeID -> scroll state for live-following session logs
	confirmClearHistory  bool

	// Run Diff modal & merge-to-main state.
	diffOpen        bool
	diffRunID       string
	diffLoading     bool
	diffErr         string
	diffChanges     gitx.Changes
	diffFile        string
	mergingRunID    string
	creatingPRRunID string

	// Lightweight Launch Run modal state.
	launchOpen             bool
	launchTemplateID       string
	launchTemplateMenuOpen bool
	launchCwd              string
	launchCwdMenuOpen      bool
	launchTitle            string
	launchTask             string
	launchWorktree         bool

	// Rerun-from-stage confirmation modal & header dropdown state.
	rerunMenuOpen     bool
	rerunMenuRunID    string
	rerunOpen         bool
	rerunRunID        string
	rerunNodeID       string
	rerunNodeMenuOpen bool
	rerunNote         string
	rerunUseLatest    bool
	rerunningRunID    string

	// Cached latest-template probe for Runs detail & Rerun modal so animated
	// 60-120fps frames avoid repeating disk I/O, JSON decoding, and hashing.
	tplProbeCache wfTemplateProbeCache
	tplProbeGen   uint64
	tplProbeNow   func() time.Time
}

// workflowCanvasPage renders the full-workspace Runs Monitor & Approval Center.
func (m *Model) workflowCanvasPage(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Padding(0, 8, 8, 0).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinHeight(0).Radius(tk.BorderRadiusLG).
			Background(tk.BgContainer).Border(1, tk.BorderSecondary).Clip().Children(func() {
			m.wfHubHeader(c, tk)
			ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
			if m.wfCanvas.hubTab == wfHubTabBlocks {
				m.blocksHubView(c, tk)
				return
			}
			m.wfRunsView(c, tk)
		})
	})
}

func (m *Model) hasHeadlessWorkflowEngine() bool {
	return m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.Start != nil
}

// initWorkflowRuns loads persisted runs from the headless engine and attaches
// a single model-wide subscription so every concurrent run updates live.
func (m *Model) initWorkflowRuns() {
	if m.wfCanvas.runsUnsub != nil {
		m.wfCanvas.runsUnsub()
		m.wfCanvas.runsUnsub = nil
	}
	if m.settings.hooks == nil {
		return
	}
	if m.settings.hooks.WorkflowsRun.List != nil {
		m.wfCanvas.runs = m.settings.hooks.WorkflowsRun.List(100)
	}
	if subFn := m.settings.hooks.WorkflowsRun.Subscribe; subFn != nil {
		post := m.post
		m.wfCanvas.runsUnsub = subFn(func(rec wfengine.RunRecord) {
			m.toMain(post, func() {
				m.upsertWorkflowRun(rec)
				m.Refresh()
			})
		})
	}
}

func (m *Model) syncWorkflowRuns() {
	if m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.List != nil {
		m.wfCanvas.runs = m.settings.hooks.WorkflowsRun.List(100)
	}
	m.invalidateWorkflowTemplateCache()
	if m.wfCanvas.runsUnsub == nil && m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.Subscribe != nil {
		m.initWorkflowRuns()
	}
}

func (m *Model) pruneWorkflowRunState(runID string) {
	if runID == "" {
		return
	}
	delete(m.wfCanvas.inspectedNode, runID)
	delete(m.wfCanvas.runPanX, runID)
	delete(m.wfCanvas.runPanY, runID)
	delete(m.wfCanvas.runPanManual, runID)
	delete(m.wfCanvas.replanNotes, runID)
	prefix := runID + "\x00"
	for k := range m.wfCanvas.gateNotes {
		if strings.HasPrefix(k, prefix) {
			delete(m.wfCanvas.gateNotes, k)
		}
	}
	for k := range m.wfCanvas.expandedOutputs {
		if strings.HasPrefix(k, prefix) {
			delete(m.wfCanvas.expandedOutputs, k)
		}
	}
	for k := range m.wfCanvas.expandedStepLogs {
		if strings.HasPrefix(k, prefix) {
			delete(m.wfCanvas.expandedStepLogs, k)
		}
	}
	for k := range m.wfCanvas.stepLogScroll {
		if strings.HasPrefix(k, prefix) {
			delete(m.wfCanvas.stepLogScroll, k)
		}
	}
}

func (m *Model) upsertWorkflowRun(rec wfengine.RunRecord) {
	if rec.ID == "" {
		return
	}
	snap := rec.Clone()
	idx := slices.IndexFunc(m.wfCanvas.runs, func(r wfengine.RunRecord) bool { return r.ID == snap.ID })
	if idx >= 0 {
		m.wfCanvas.runs[idx] = snap
	} else {
		m.wfCanvas.runs = append([]wfengine.RunRecord{snap}, m.wfCanvas.runs...)
		if len(m.wfCanvas.runs) > maxWorkflowCanvasRuns {
			for _, dropped := range m.wfCanvas.runs[maxWorkflowCanvasRuns:] {
				m.pruneWorkflowRunState(dropped.ID)
				if m.wfCanvas.rerunRunID == dropped.ID {
					m.wfCanvas.rerunOpen = false
					m.wfCanvas.rerunRunID = ""
				}
				if m.wfCanvas.selectedRunID == dropped.ID {
					m.wfCanvas.selectedRunID = ""
				}
			}
			clear(m.wfCanvas.runs[maxWorkflowCanvasRuns:])
			m.wfCanvas.runs = m.wfCanvas.runs[:maxWorkflowCanvasRuns]
		}
	}
	m.invalidateWorkflowTemplateCache()
}

func (m *Model) workflowRunByID(id string) (wfengine.RunRecord, bool) {
	for _, r := range m.wfCanvas.runs {
		if r.ID == id {
			return r, true
		}
	}
	return wfengine.RunRecord{}, false
}

func (m *Model) invalidateWorkflowTemplateCache() {
	m.wfCanvas.tplProbeGen++
	m.wfCanvas.tplProbeCache.valid = false
}

func isDynamicWorkflowRun(r wfengine.RunRecord) bool {
	return r.CustomGraph || r.Trigger == config.TriggerGitHubCIFailure || r.Trigger == "cli:ci-fix"
}

func (m *Model) latestWorkflowTemplateForRun(r wfengine.RunRecord) (latest config.WorkflowGraph, found bool, updated bool) {
	return m.probeWorkflowTemplateForRun(r, false)
}

func (m *Model) latestWorkflowTemplateForRunFresh(r wfengine.RunRecord) (latest config.WorkflowGraph, found bool, updated bool) {
	return m.probeWorkflowTemplateForRun(r, true)
}

func (m *Model) probeWorkflowTemplateForRun(r wfengine.RunRecord, force bool) (latest config.WorkflowGraph, found bool, updated bool) {
	custom := isDynamicWorkflowRun(r)
	id := strings.TrimSpace(r.WorkflowID)
	if id == "" {
		id = strings.TrimSpace(r.Graph.ID)
	}
	if custom || id == "" {
		return config.WorkflowGraph{}, false, false
	}
	cwd := strings.TrimSpace(r.Cwd)
	if cwd == "" {
		cwd = m.wfCanvas.cwd
	}
	nowFn := m.wfCanvas.tplProbeNow
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	cache := &m.wfCanvas.tplProbeCache
	if !force && cache.valid &&
		cache.gen == m.wfCanvas.tplProbeGen &&
		cache.runID == r.ID &&
		cache.wfID == id &&
		cache.cwd == cwd &&
		!cache.custom &&
		now.Sub(cache.checkedAt) < wfTemplateProbeTTL {
		return cache.latest, cache.found, cache.updated
	}

	var matched config.WorkflowGraph
	var ok, changed bool
	for _, g := range m.allWorkflowGraphs(cwd) {
		if g.ID == id {
			matched = g.Clone()
			ok = true
			changed = config.WorkflowGraphSemanticFingerprint(g) != config.WorkflowGraphSemanticFingerprint(r.Graph)
			break
		}
	}
	*cache = wfTemplateProbeCache{
		valid:     true,
		gen:       m.wfCanvas.tplProbeGen,
		runID:     r.ID,
		wfID:      id,
		cwd:       cwd,
		custom:    false,
		checkedAt: now,
		latest:    matched,
		found:     ok,
		updated:   changed,
	}
	return matched, ok, changed
}

// activeWorkflowRunCount returns how many runs are currently active (running,
// waiting at a human gate, or waiting on an underlying tool approval).
func (m *Model) activeWorkflowRunCount() int {
	n := 0
	for _, r := range m.wfCanvas.runs {
		if !r.Status.Terminal() || len(m.workflowRunApprovals(r)) > 0 {
			n++
		}
	}
	return n
}

// OpenWorkflowRun opens the Runs Monitor with runID selected.
func (m *Model) OpenWorkflowRun(runID string) {
	m.OpenWorkflowCanvas()
	m.wfCanvas.hubTab = wfHubTabRuns
	if runID != "" {
		m.wfCanvas.selectedRunID = runID
	}
}

// OpenWorkflowCanvas opens the Multi-Engine Runs Monitor & Approval Center.
func (m *Model) OpenWorkflowCanvas() {
	m.settingsOpen = false
	m.overviewOpen = false
	m.todos.open = false
	m.wfCanvas.open = true
	m.syncWorkflowRuns()
	if m.wfCanvas.cwd == "" {
		if s, ok := m.Selected(); ok && projectOf(s) != "" {
			m.wfCanvas.cwd = projectOf(s)
		} else if m.lastCwd != "" {
			m.wfCanvas.cwd = m.lastCwd
		} else {
			m.wfCanvas.cwd = m.home
		}
	}
	if m.wfCanvas.selectedRunID == "" {
		for _, r := range m.wfCanvas.runs {
			if !r.Status.Terminal() {
				m.wfCanvas.selectedRunID = r.ID
				break
			}
		}
	}
}

// OpenWorkflowByID handles agentdesk://workflow/<id> deep links by opening the
// Runs Monitor with the lightweight Launch Run modal pre-filled.
func (m *Model) OpenWorkflowByID(id, pathArg, task string) {
	m.OpenWorkflowCanvas()
	cwd := m.wfCanvas.cwd
	if strings.TrimSpace(pathArg) != "" {
		cwd = m.resolveExistingDir(pathArg)
		if cwd == "" {
			m.toast(feedback.ToastProps{Title: locales.NewSessionFolder(), Description: locales.SettingsToolNotFound(), Type: feedback.ToastWarning})
			return
		}
	}
	tplID := ""
	if strings.TrimSpace(id) != "" {
		g, ok := m.workflowGraphByKey(id, cwd)
		if !ok {
			m.toast(feedback.ToastProps{Title: locales.WfCanvasTitle(), Description: locales.CodeSearchNoMatch(), Type: feedback.ToastWarning})
			return
		}
		tplID = g.ID
	}
	m.wfCanvas.cwd = cwd
	m.openWorkflowLaunchModal(tplID, cwd)
	if strings.TrimSpace(task) != "" {
		m.wfCanvas.launchTask = task
	}
}

func (m *Model) builtInWorkflowGraphs() []config.WorkflowGraph {
	ps := m.core.Providers()
	names := make([]string, 0, len(ps))
	for _, p := range ps {
		names = append(names, string(p))
	}
	return config.BuiltInWorkflowGraphs(names)
}

// startWorkflowRun starts an independent concurrent run through the headless
// workflow engine without stopping or locking any other runs.
func (m *Model) startWorkflowRun(g config.WorkflowGraph, cwd, task string, worktree bool, trigger string) (wfengine.RunRecord, error) {
	return m.startWorkflowRunWithOptions(g, cwd, "", task, worktree, trigger, false)
}

func (m *Model) startWorkflowRunWithTitle(g config.WorkflowGraph, cwd, title, task string, worktree bool, trigger string) (wfengine.RunRecord, error) {
	return m.startWorkflowRunWithOptions(g, cwd, title, task, worktree, trigger, false)
}

func (m *Model) startWorkflowRunWithOptions(g config.WorkflowGraph, cwd, title, task string, worktree bool, trigger string, customGraph bool) (wfengine.RunRecord, error) {
	return m.startWorkflowRunWithDossier(g, cwd, title, task, worktree, trigger, "", customGraph)
}

func (m *Model) startWorkflowRunWithDossier(g config.WorkflowGraph, cwd, title, task string, worktree bool, trigger, dossierID string, customGraph bool) (wfengine.RunRecord, error) {
	if !m.hasHeadlessWorkflowEngine() {
		return wfengine.RunRecord{}, errWorkflowEngineUnavailable
	}
	task = strings.TrimSpace(task)
	if task == "" {
		m.toast(feedback.ToastProps{Title: locales.WfCanvasNeedTask(), Type: feedback.ToastWarning})
		return wfengine.RunRecord{}, agent.ErrEmptyMessage
	}
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		cwd = m.home
	}
	if m.wfCanvas.runsUnsub == nil {
		m.initWorkflowRuns()
	}
	var envVars []string
	if env, ok := m.environmentFor(filepath.Clean(cwd)); ok {
		envVars = env.EnvList()
	}
	req := wfengine.RunRequest{
		Graph:       g.Clone(),
		Title:       strings.TrimSpace(title),
		Task:        task,
		Cwd:         cwd,
		Worktree:    worktree,
		Env:         envVars,
		Trigger:     trigger,
		DossierID:   strings.TrimSpace(dossierID),
		CustomGraph: customGraph,
	}
	rec, err := m.settings.hooks.WorkflowsRun.Start(context.Background(), req)
	if err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return wfengine.RunRecord{}, err
	}
	m.upsertWorkflowRun(rec)
	m.wfCanvas.selectedRunID = rec.ID
	return rec, nil
}

func latestSessionOutput(s agent.Snapshot) string {
	var out string
	for _, it := range s.Items {
		if it.Kind == agent.ItemAgent && strings.TrimSpace(it.Text) != "" {
			out = it.Text
		}
	}
	if s.Live != nil && s.Live.Kind == agent.ItemAgent && strings.TrimSpace(s.Live.Text) != "" {
		out = s.Live.Text
	}
	return out
}

func hasAgentReply(s agent.Snapshot) bool {
	for _, it := range s.Items {
		if it.Kind == agent.ItemAgent && strings.TrimSpace(it.Text) != "" {
			return true
		}
	}
	return false
}

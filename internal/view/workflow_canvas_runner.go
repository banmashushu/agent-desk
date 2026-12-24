package view

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

type wfNodeStatus int

const (
	wfNodeIdle wfNodeStatus = iota
	wfNodeRunning
	wfNodeWaitingGate
	wfNodeDone
	wfNodeFailed
	wfNodeSkipped
)

type wfNodeRuntime struct {
	status    wfNodeStatus
	sessionID string
	output    string
	exitCode  int
	hasExit   bool
	gateNote  string
	errText   string
	cancel    context.CancelFunc
}

const (
	maxWorkflowUndo       = 50
	maxWorkflowCanvasRuns = 100
)

type wfSnapshot struct {
	graph        config.WorkflowGraph
	selectedNode string
	selectedEdge string
}

type wfPageTab int

const (
	wfTabTemplates wfPageTab = iota
	wfTabRuns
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

type wfCanvasState struct {
	open           bool
	initialized    bool
	tab            wfPageTab
	graph          config.WorkflowGraph
	cwd            string
	task           string
	selectedNode   string
	selectedEdge   string // "from\x00to"
	connectingFrom string
	panX           float32
	panY           float32
	menuOpen       bool

	undoStack         []wfSnapshot
	redoStack         []wfSnapshot
	draggingNode      string
	dragStartSnap     *wfSnapshot
	loadedFingerprint string
	diskConflict      bool

	// Live DAG flow viewport state inside the Runs detail view.
	runPanX      map[string]float32
	runPanY      map[string]float32
	runPanManual map[string]bool
	runGraphTall bool

	// Multi-run state: decoupled from template editing so one template can
	// spawn many concurrent workflow runs with independent live progress.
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
	expandedOutputs      map[string]bool    // keyed by runID + "\x00" + nodeID
	inspectedNode        map[string]string  // runID -> selected nodeID for live execution log panel
	expandedStepLogs     map[string]bool    // runID + "\x00" + nodeID -> inline log expanded inside step card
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

	// Lightweight Launch Workflow modal state.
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

	// Legacy single-run fallback state (used only when headless engine hook is absent).
	running   bool
	advancing bool
	run       wfRun // what the current run started with
	// loads counts the graphs loaded: templates share node IDs, so the
	// inspector's fields are keyed by both to keep each graph's history.
	loads       int
	nextSeq     int
	runtime     map[string]*wfNodeRuntime
	engineRunID string
	engineUnsub func()
	worktreeDir string
}

func wfEdgeKey(from, to string) string { return from + "\x00" + to }

func splitWfEdgeKey(key string) (from, to string, ok bool) {
	from, to, ok = strings.Cut(key, "\x00")
	return from, to, ok && from != "" && to != ""
}

func (m *Model) wfCurrentSnapshot() wfSnapshot {
	return wfSnapshot{
		graph:        m.wfCanvas.graph.Clone(),
		selectedNode: m.wfCanvas.selectedNode,
		selectedEdge: m.wfCanvas.selectedEdge,
	}
}

func (m *Model) pushWorkflowUndoSnap(snap wfSnapshot) {
	m.wfCanvas.undoStack = append(m.wfCanvas.undoStack, snap)
	if len(m.wfCanvas.undoStack) > maxWorkflowUndo {
		m.wfCanvas.undoStack = m.wfCanvas.undoStack[len(m.wfCanvas.undoStack)-maxWorkflowUndo:]
	}
	m.wfCanvas.redoStack = nil
}

func (m *Model) pushWorkflowUndo() {
	m.pushWorkflowUndoSnap(m.wfCurrentSnapshot())
}

func (m *Model) canWorkflowUndo() bool { return len(m.wfCanvas.undoStack) > 0 }
func (m *Model) canWorkflowRedo() bool { return len(m.wfCanvas.redoStack) > 0 }

func (m *Model) undoWorkflow() bool {
	if len(m.wfCanvas.undoStack) == 0 {
		return false
	}
	m.wfCanvas.redoStack = append(m.wfCanvas.redoStack, m.wfCurrentSnapshot())
	last := m.wfCanvas.undoStack[len(m.wfCanvas.undoStack)-1]
	m.wfCanvas.undoStack = m.wfCanvas.undoStack[:len(m.wfCanvas.undoStack)-1]
	m.wfCanvas.graph = last.graph.Clone()
	m.wfCanvas.selectedNode = last.selectedNode
	m.wfCanvas.selectedEdge = last.selectedEdge
	m.wfCanvas.connectingFrom = ""
	return true
}

func (m *Model) redoWorkflow() bool {
	if len(m.wfCanvas.redoStack) == 0 {
		return false
	}
	m.wfCanvas.undoStack = append(m.wfCanvas.undoStack, m.wfCurrentSnapshot())
	last := m.wfCanvas.redoStack[len(m.wfCanvas.redoStack)-1]
	m.wfCanvas.redoStack = m.wfCanvas.redoStack[:len(m.wfCanvas.redoStack)-1]
	m.wfCanvas.graph = last.graph.Clone()
	m.wfCanvas.selectedNode = last.selectedNode
	m.wfCanvas.selectedEdge = last.selectedEdge
	m.wfCanvas.connectingFrom = ""
	return true
}

func (m *Model) autoLayoutWorkflowCanvas() {
	m.pushWorkflowUndo()
	config.AutoLayoutWorkflow(&m.wfCanvas.graph)
	m.wfCanvas.panX, m.wfCanvas.panY = 0, 0
}

func (m *Model) canDeleteSelectedWorkflowItem() bool {
	if _, _, ok := splitWfEdgeKey(m.wfCanvas.selectedEdge); ok {
		return true
	}
	if n, _ := m.wfNodeByID(m.wfCanvas.selectedNode); n != nil && n.Kind != config.NodeInput {
		return true
	}
	return false
}

func (m *Model) deleteSelectedWorkflowItem() bool {
	if from, to, ok := splitWfEdgeKey(m.wfCanvas.selectedEdge); ok {
		m.disconnectWorkflowEdge(from, to)
		m.wfCanvas.selectedEdge = ""
		return true
	}
	if n, _ := m.wfNodeByID(m.wfCanvas.selectedNode); n != nil && n.Kind != config.NodeInput {
		m.deleteWorkflowNode(n.ID)
		return true
	}
	return false
}

func (m *Model) hasHeadlessWorkflowEngine() bool {
	return m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.Start != nil
}

// initWorkflowRuns loads persisted workflow runs from the headless engine and
// attaches a single model-wide subscription so every concurrent run updates live.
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
				if m.wfCanvas.engineRunID != "" && rec.ID == m.wfCanvas.engineRunID {
					m.applyEngineWorkflowRun(rec)
				}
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

// latestWorkflowTemplateForRun resolves the current catalog template matching
// r's workflow ID (including repository workflows under r.Cwd) and reports
// whether its executable definition differs from the snapshot captured on
// r.Graph. Results are cached with a short TTL and invalidated on template /
// run mutations so animated Live Flow frames avoid per-frame disk I/O.
func (m *Model) latestWorkflowTemplateForRun(r wfengine.RunRecord) (latest config.WorkflowGraph, found bool, updated bool) {
	return m.probeWorkflowTemplateForRun(r, false)
}

// latestWorkflowTemplateForRunFresh bypasses the TTL cache so explicit user
// actions (Run Again, Edit Template, Retry, Rerun Modal open) always observe
// the latest template on disk immediately.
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

// activeWorkflowRunCount returns how many workflow runs are currently active
// (running, waiting at a human gate, or waiting on an underlying tool approval).
func (m *Model) activeWorkflowRunCount() int {
	n := 0
	for _, r := range m.wfCanvas.runs {
		if !r.Status.Terminal() || len(m.workflowRunApprovals(r)) > 0 {
			n++
		}
	}
	return n
}

// OpenWorkflowRun opens the Workflow hub directly on the Runs progress view
// with runID selected.
func (m *Model) OpenWorkflowRun(runID string) {
	m.OpenWorkflowCanvas()
	m.syncWorkflowRuns()
	m.wfCanvas.tab = wfTabRuns
	if runID != "" {
		m.wfCanvas.selectedRunID = runID
	}
}

// OpenWorkflowCanvas opens the Workflow hub (Templates & Concurrent Runs).
func (m *Model) OpenWorkflowCanvas() {
	m.settingsOpen = false
	m.overviewOpen = false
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
	if !m.wfCanvas.initialized {
		builtIns := m.builtInWorkflowGraphs()
		if len(builtIns) > 0 {
			m.loadWorkflowGraph(builtIns[0])
		}
		m.wfCanvas.initialized = true
	}
	if m.activeWorkflowRunCount() > 0 && m.hasHeadlessWorkflowEngine() {
		m.wfCanvas.tab = wfTabRuns
		if m.wfCanvas.selectedRunID == "" {
			for _, r := range m.wfCanvas.runs {
				if !r.Status.Terminal() {
					m.wfCanvas.selectedRunID = r.ID
					break
				}
			}
		}
	}
}

// OpenWorkflowByID opens the Workflow Template Editor pre-loaded with the workflow
// matching id (by exact ID, stripped builtin: prefix, or name), optionally
// setting cwd and task (used by agentdesk://workflow/<id> deep links).
func (m *Model) OpenWorkflowByID(id, pathArg, task string) {
	m.OpenWorkflowCanvas()
	if !m.hasHeadlessWorkflowEngine() && m.wfCanvas.running {
		m.toast(feedback.ToastProps{Title: sendFailureMessage(errWorkflowRunning), Type: feedback.ToastWarning})
		return
	}
	cwd := m.wfCanvas.cwd
	if strings.TrimSpace(pathArg) != "" {
		cwd = m.resolveExistingDir(pathArg)
		if cwd == "" {
			m.toast(feedback.ToastProps{Title: locales.NewSessionFolder(), Description: locales.SettingsToolNotFound(), Type: feedback.ToastWarning})
			return
		}
	}
	if strings.TrimSpace(id) != "" {
		g, ok := m.workflowGraphByKey(id, cwd)
		if !ok {
			m.toast(feedback.ToastProps{Title: locales.WfCanvasTitle(), Description: locales.CodeSearchNoMatch(), Type: feedback.ToastWarning})
			return
		}
		m.loadWorkflowGraph(g)
	}
	m.wfCanvas.tab = wfTabTemplates
	m.wfCanvas.cwd = cwd
	if strings.TrimSpace(task) != "" {
		m.wfCanvas.task = task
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

func (m *Model) loadWorkflowGraph(g config.WorkflowGraph) {
	if !m.hasHeadlessWorkflowEngine() {
		m.stopWorkflowCanvas()
	}
	m.wfCanvas.graph = g.Clone()
	m.wfCanvas.loadedFingerprint = config.WorkflowGraphFingerprint(m.wfCanvas.graph)
	m.wfCanvas.diskConflict = false
	m.wfCanvas.loads++
	m.wfCanvas.connectingFrom = ""
	m.wfCanvas.selectedEdge = ""
	m.wfCanvas.undoStack = nil
	m.wfCanvas.redoStack = nil
	m.wfCanvas.draggingNode = ""
	m.wfCanvas.dragStartSnap = nil
	m.wfCanvas.panX, m.wfCanvas.panY = 0, 0
	m.wfCanvas.runtime = nil
	if len(g.Nodes) > 0 {
		m.wfCanvas.selectedNode = g.Nodes[0].ID
	} else {
		m.wfCanvas.selectedNode = ""
	}
}

func (m *Model) wfNodeByID(id string) (*config.WorkflowNode, int) {
	for i := range m.wfCanvas.graph.Nodes {
		if m.wfCanvas.graph.Nodes[i].ID == id {
			return &m.wfCanvas.graph.Nodes[i], i
		}
	}
	return nil, -1
}

func (m *Model) wfRuntimeOf(id string) *wfNodeRuntime {
	if m.wfCanvas.runtime == nil {
		return nil
	}
	return m.wfCanvas.runtime[id]
}

func (m *Model) addWorkflowNode(kind string) {
	m.wfCanvas.nextSeq++
	id := fmt.Sprintf("n-%d-%d", len(m.wfCanvas.graph.Nodes)+1, m.wfCanvas.nextSeq)
	for _, existing := range m.wfCanvas.graph.Nodes {
		if existing.ID == id {
			m.wfCanvas.nextSeq++
			id = fmt.Sprintf("n-%d-%d", len(m.wfCanvas.graph.Nodes)+1, m.wfCanvas.nextSeq)
		}
	}
	// Place to the right of the selected node, or at a staggered default position.
	x, y := float32(120)-m.wfCanvas.panX, float32(120)-m.wfCanvas.panY
	if sel, _ := m.wfNodeByID(m.wfCanvas.selectedNode); sel != nil {
		x = sel.X + 270
		y = sel.Y + 24
	}
	var node config.WorkflowNode
	switch kind {
	case config.NodeShell:
		node = config.WorkflowNode{
			ID:      id,
			Kind:    config.NodeShell,
			Title:   locales.WfCanvasNodeShell(),
			Command: "go test ./...",
			X:       x,
			Y:       y,
		}
	case config.NodeGate:
		node = config.WorkflowNode{
			ID:    id,
			Kind:  config.NodeGate,
			Title: locales.WfCanvasNodeGate(),
			X:     x,
			Y:     y,
		}
	default:
		p := agent.Claude
		if ps := m.core.Providers(); len(ps) > 0 {
			if best, ok := m.bestQuotaProvider(ps); ok {
				p = best
			} else {
				p = ps[0]
			}
		}
		node = config.WorkflowNode{
			ID:         id,
			Kind:       config.NodeAgent,
			Title:      providerName(p) + " " + locales.WfCanvasNodeAgent(),
			Provider:   string(p),
			Permission: string(agent.PermissionPlan),
			Prompt:     "{{task}}\n\n{{upstream}}",
			X:          x,
			Y:          y,
		}
	}
	m.pushWorkflowUndo()
	m.wfCanvas.graph.Nodes = append(m.wfCanvas.graph.Nodes, node)
	// Auto-connect from currently selected node if convenient.
	if m.wfCanvas.selectedNode != "" {
		_ = m.connectWorkflowNodesRaw(m.wfCanvas.selectedNode, node.ID, false)
	}
	m.wfCanvas.selectedNode = node.ID
	m.wfCanvas.selectedEdge = ""
}

func (m *Model) deleteWorkflowNode(id string) {
	n, idx := m.wfNodeByID(id)
	if n == nil || n.Kind == config.NodeInput {
		return
	}
	m.pushWorkflowUndo()
	m.wfCanvas.graph.Nodes = append(m.wfCanvas.graph.Nodes[:idx], m.wfCanvas.graph.Nodes[idx+1:]...)
	edges := m.wfCanvas.graph.Edges[:0]
	for _, e := range m.wfCanvas.graph.Edges {
		if e.From != id && e.To != id {
			edges = append(edges, e)
		}
	}
	m.wfCanvas.graph.Edges = edges
	if m.wfCanvas.selectedNode == id {
		if len(m.wfCanvas.graph.Nodes) > 0 {
			m.wfCanvas.selectedNode = m.wfCanvas.graph.Nodes[0].ID
		} else {
			m.wfCanvas.selectedNode = ""
		}
	}
	if from, to, ok := splitWfEdgeKey(m.wfCanvas.selectedEdge); ok && (from == id || to == id) {
		m.wfCanvas.selectedEdge = ""
	}
	if m.wfCanvas.connectingFrom == id {
		m.wfCanvas.connectingFrom = ""
	}
}

func (m *Model) connectWorkflowNodes(from, to string) bool {
	return m.connectWorkflowNodesRaw(from, to, true)
}

func (m *Model) connectWorkflowNodesRaw(from, to string, recordUndo bool) bool {
	if from == "" || to == "" || from == to {
		return false
	}
	if target, _ := m.wfNodeByID(to); target == nil || target.Kind == config.NodeInput {
		return false
	}
	for _, e := range m.wfCanvas.graph.Edges {
		if e.From == from && e.To == to {
			return true
		}
	}
	candidate := m.wfCanvas.graph.Clone()
	candidate.Edges = append(candidate.Edges, config.WorkflowEdge{
		ID:   fmt.Sprintf("e-%s-%s", from, to),
		From: from,
		To:   to,
	})
	if config.WorkflowHasCycle(candidate) {
		m.toast(feedback.ToastProps{Title: locales.WfCanvasCycleError(), Type: feedback.ToastError})
		return false
	}
	if recordUndo {
		m.pushWorkflowUndo()
	}
	m.wfCanvas.graph = candidate
	return true
}

func (m *Model) disconnectWorkflowEdge(from, to string) {
	exists := false
	for _, e := range m.wfCanvas.graph.Edges {
		if e.From == from && e.To == to {
			exists = true
			break
		}
	}
	if !exists {
		return
	}
	m.pushWorkflowUndo()
	edges := m.wfCanvas.graph.Edges[:0]
	for _, e := range m.wfCanvas.graph.Edges {
		if e.From == from && e.To == to {
			continue
		}
		edges = append(edges, e)
	}
	m.wfCanvas.graph.Edges = edges
	if m.wfCanvas.selectedEdge == wfEdgeKey(from, to) {
		m.wfCanvas.selectedEdge = ""
	}
}

func (m *Model) syncCanvasGraphFromDisk(graphs config.WorkflowCatalog) {
	if m.wfCanvas.graph.BuiltIn || m.wfCanvas.graph.ID == "" || m.wfCanvas.loadedFingerprint == "" {
		return
	}
	diskGraph, ok := graphs.Find(m.wfCanvas.graph.ID)
	if !ok {
		return
	}
	diskFP := config.WorkflowGraphFingerprint(diskGraph)
	if diskFP == m.wfCanvas.loadedFingerprint {
		m.wfCanvas.diskConflict = false
		return
	}
	curFP := config.WorkflowGraphFingerprint(m.wfCanvas.graph)
	if curFP == m.wfCanvas.loadedFingerprint && m.wfCanvas.draggingNode == "" {
		m.wfCanvas.graph = diskGraph.Clone()
		m.wfCanvas.loadedFingerprint = diskFP
		m.wfCanvas.diskConflict = false
		m.wfCanvas.loads++
		m.invalidateWorkflowTemplateCache()
		if m.wfCanvas.selectedNode != "" {
			if _, idx := m.wfNodeByID(m.wfCanvas.selectedNode); idx < 0 && len(m.wfCanvas.graph.Nodes) > 0 {
				m.wfCanvas.selectedNode = m.wfCanvas.graph.Nodes[0].ID
			}
		}
		return
	}
	m.wfCanvas.diskConflict = true
}

func (m *Model) reloadCurrentWorkflowFromDisk() {
	if m.settings.hooks != nil && m.settings.hooks.Workflows != nil {
		_ = m.settings.hooks.Workflows.Reload()
	}
	m.invalidateWorkflowTemplateCache()
	graphs := m.allWorkflowGraphs(m.wfCanvas.cwd)
	if g, ok := graphs.Find(m.wfCanvas.graph.ID); ok {
		m.loadWorkflowGraph(g)
		m.toast(feedback.ToastProps{Title: locales.WfCanvasReloadedToast(g.Name), Type: feedback.ToastInfo})
	}
}

func (m *Model) saveCurrentWorkflowAsCopy() {
	if m.settings.hooks == nil || m.settings.hooks.Workflows == nil {
		return
	}
	cp := m.wfCanvas.graph.Clone()
	cp.ID = ""
	cp.BuiltIn = false
	cp.FromProject = false
	if strings.TrimSpace(cp.Name) != "" {
		cp.Name = strings.TrimSpace(cp.Name) + " (Copy)"
	}
	saved, err := m.settings.hooks.Workflows.Save(cp)
	if err != nil {
		slog.Warn("saving visual workflow copy failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.WorkflowSaveFailed(), Type: feedback.ToastError})
		return
	}
	m.wfCanvas.graph = saved
	m.wfCanvas.loadedFingerprint = config.WorkflowGraphFingerprint(saved)
	m.wfCanvas.diskConflict = false
	m.invalidateWorkflowTemplateCache()
	m.toast(feedback.ToastProps{Title: locales.WfCanvasSavedToast(saved.Name), Type: feedback.ToastSuccess})
}

func (m *Model) saveCurrentWorkflow() {
	if m.settings.hooks == nil || m.settings.hooks.Workflows == nil {
		return
	}
	saved, err := m.settings.hooks.Workflows.SaveChecked(m.wfCanvas.graph, m.wfCanvas.loadedFingerprint)
	if err != nil {
		if errors.Is(err, config.ErrWorkflowConflict) {
			m.wfCanvas.diskConflict = true
			m.toast(feedback.ToastProps{Title: locales.WfCanvasDiskConflictToast(), Type: feedback.ToastWarning})
			return
		}
		slog.Warn("saving visual workflow failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.WorkflowSaveFailed(), Type: feedback.ToastError})
		return
	}
	m.wfCanvas.graph = saved
	m.wfCanvas.loadedFingerprint = config.WorkflowGraphFingerprint(saved)
	m.wfCanvas.diskConflict = false
	m.invalidateWorkflowTemplateCache()
	m.toast(feedback.ToastProps{Title: locales.WfCanvasSavedToast(saved.Name), Type: feedback.ToastSuccess})
}

func (m *Model) deleteCurrentWorkflow() {
	if m.settings.hooks == nil || m.settings.hooks.Workflows == nil || m.wfCanvas.graph.BuiltIn || m.wfCanvas.graph.FromProject {
		return
	}
	id := m.wfCanvas.graph.ID
	if err := m.settings.hooks.Workflows.Delete(id); err != nil {
		slog.Warn("deleting visual workflow failed", "error", err)
		return
	}
	m.invalidateWorkflowTemplateCache()
	if builtIns := m.builtInWorkflowGraphs(); len(builtIns) > 0 {
		m.loadWorkflowGraph(builtIns[0])
	}
}

// startWorkflowRun creates a new independent concurrent run from template g on
// the headless workflow engine without stopping or locking any other runs.
func (m *Model) startWorkflowRun(g config.WorkflowGraph, cwd, task string, worktree bool, trigger string) (wfengine.RunRecord, error) {
	return m.startWorkflowRunWithOptions(g, cwd, "", task, worktree, trigger, false)
}

func (m *Model) startWorkflowRunWithTitle(g config.WorkflowGraph, cwd, title, task string, worktree bool, trigger string) (wfengine.RunRecord, error) {
	return m.startWorkflowRunWithOptions(g, cwd, title, task, worktree, trigger, false)
}

func (m *Model) startWorkflowRunWithOptions(g config.WorkflowGraph, cwd, title, task string, worktree bool, trigger string, customGraph bool) (wfengine.RunRecord, error) {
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
		CustomGraph: customGraph,
	}
	rec, err := m.settings.hooks.WorkflowsRun.Start(context.Background(), req)
	if err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return wfengine.RunRecord{}, err
	}
	m.upsertWorkflowRun(rec)
	m.wfCanvas.selectedRunID = rec.ID
	m.wfCanvas.tab = wfTabRuns
	m.wfCanvas.engineRunID = rec.ID
	m.wfCanvas.run = wfRun{graph: g.Clone(), cwd: cwd, task: task}
	m.wfCanvas.runtime = make(map[string]*wfNodeRuntime, len(g.Nodes))
	for _, n := range g.Nodes {
		rt := &wfNodeRuntime{status: wfNodeIdle}
		if n.Kind == config.NodeInput {
			rt.status = wfNodeDone
			rt.output = task
		}
		m.wfCanvas.runtime[n.ID] = rt
	}
	m.applyEngineWorkflowRun(rec)
	return rec, nil
}

// startWorkflowCanvas launches a new run from the current template canvas.
// When the headless workflow engine is wired, this spawns an independent
// concurrent run and switches to the Runs progress view without stopping any
// existing runs.
func (m *Model) startWorkflowCanvas() error {
	task := strings.TrimSpace(m.wfCanvas.task)
	if task == "" {
		m.toast(feedback.ToastProps{Title: locales.WfCanvasNeedTask(), Type: feedback.ToastWarning})
		// Focus/select the Input node so the user sees where to type.
		for _, n := range m.wfCanvas.graph.Nodes {
			if n.Kind == config.NodeInput {
				m.wfCanvas.selectedNode = n.ID
				break
			}
		}
		return agent.ErrEmptyMessage
	}

	if m.hasHeadlessWorkflowEngine() {
		cwd := strings.TrimSpace(m.wfCanvas.cwd)
		if cwd == "" {
			cwd = m.home
		}
		customGraph := true
		if id := strings.TrimSpace(m.wfCanvas.graph.ID); id != "" {
			for _, cat := range m.allWorkflowGraphs(cwd) {
				if cat.ID == id {
					customGraph = config.WorkflowGraphSemanticFingerprint(m.wfCanvas.graph) != config.WorkflowGraphSemanticFingerprint(cat)
					break
				}
			}
		}
		_, err := m.startWorkflowRunWithOptions(m.wfCanvas.graph, cwd, "", task, m.wfCanvas.graph.Worktree, "canvas", customGraph)
		return err
	}

	m.stopWorkflowCanvas()
	m.wfCanvas.running = true
	m.wfCanvas.run = m.newWorkflowRun(task)
	m.wfCanvas.worktreeDir = ""
	m.wfCanvas.runtime = make(map[string]*wfNodeRuntime, len(m.wfCanvas.run.graph.Nodes))
	for _, n := range m.wfCanvas.run.graph.Nodes {
		rt := &wfNodeRuntime{status: wfNodeIdle}
		if n.Kind == config.NodeInput {
			rt.status = wfNodeDone
			rt.output = task
		}
		m.wfCanvas.runtime[n.ID] = rt
	}
	m.stepWorkflowCanvas()
	return nil
}

func (m *Model) applyEngineWorkflowRun(rec wfengine.RunRecord) {
	if rec.WorktreeDir != "" {
		m.wfCanvas.worktreeDir = rec.WorktreeDir
	}
	if m.wfCanvas.runtime == nil {
		m.wfCanvas.runtime = map[string]*wfNodeRuntime{}
	}
	for id, st := range rec.Nodes {
		if st == nil {
			continue
		}
		rt := m.wfCanvas.runtime[id]
		if rt == nil {
			rt = &wfNodeRuntime{}
			m.wfCanvas.runtime[id] = rt
		}
		rt.status = mapEngineNodeStatus(st.Status)
		rt.sessionID = st.SessionID
		rt.output = st.Output
		rt.exitCode = st.ExitCode
		rt.hasExit = st.HasExit
		rt.errText = st.ErrText
		if st.GateNote != "" {
			rt.gateNote = st.GateNote
		}
	}
	if rec.Status.Terminal() {
		m.wfCanvas.running = false
	} else {
		m.wfCanvas.running = true
	}
}

func mapEngineNodeStatus(st wfengine.NodeStatus) wfNodeStatus {
	switch st {
	case wfengine.NodeRunning:
		return wfNodeRunning
	case wfengine.NodeWaitingGate:
		return wfNodeWaitingGate
	case wfengine.NodeDone:
		return wfNodeDone
	case wfengine.NodeFailed:
		return wfNodeFailed
	case wfengine.NodeSkipped:
		return wfNodeSkipped
	default:
		return wfNodeIdle
	}
}

func (m *Model) stopWorkflowCanvas() {
	if m.wfCanvas.engineUnsub != nil {
		m.wfCanvas.engineUnsub()
		m.wfCanvas.engineUnsub = nil
	}
	runID := m.wfCanvas.engineRunID
	if runID != "" {
		m.wfCanvas.engineRunID = ""
		if m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.Stop != nil {
			m.settings.hooks.WorkflowsRun.Stop(runID)
		}
	}
	for _, rt := range m.wfCanvas.runtime {
		if rt.cancel != nil {
			rt.cancel()
			rt.cancel = nil
		}
		if runID == "" && rt.status == wfNodeRunning && rt.sessionID != "" {
			_ = m.core.Interrupt(rt.sessionID)
		}
		if rt.status == wfNodeRunning || rt.status == wfNodeWaitingGate {
			rt.status = wfNodeSkipped
		}
	}
	m.wfCanvas.running = false
}

func (m *Model) resetWorkflowRun() {
	m.stopWorkflowCanvas()
	m.wfCanvas.runtime = nil
}

// approveWorkflowGate lets the user unpause a Human Gate node (optionally
// appending human guidance) and immediately dispatches downstream nodes.
func (m *Model) approveWorkflowGate(nodeID string) {
	rt := m.wfRuntimeOf(nodeID)
	if rt == nil || rt.status != wfNodeWaitingGate {
		return
	}
	if m.wfCanvas.engineRunID != "" && m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.ApproveGate != nil {
		if err := m.settings.hooks.WorkflowsRun.ApproveGate(m.wfCanvas.engineRunID, nodeID, strings.TrimSpace(rt.gateNote)); err != nil {
			m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		}
		return
	}
	up := m.upstreamSummary(nodeID)
	note := strings.TrimSpace(rt.gateNote)
	switch {
	case up != "" && note != "":
		rt.output = up + "\n\n### 人工确认补充意见\n" + note
	case note != "":
		rt.output = note
	default:
		rt.output = up
	}
	rt.status = wfNodeDone
	m.stepWorkflowCanvas()
}

// advanceWorkflowCanvas syncs running Agent nodes against live session
// snapshots inside Model.Refresh() and triggers newly ready downstream nodes.
func (m *Model) advanceWorkflowCanvas() {
	if m.wfCanvas.engineRunID != "" || !m.wfCanvas.running || m.wfCanvas.advancing || len(m.wfCanvas.runtime) == 0 {
		return
	}
	m.wfCanvas.advancing = true
	defer func() { m.wfCanvas.advancing = false }()

	progressed := false
	for _, n := range m.wfCanvas.run.graph.Nodes {
		rt := m.wfCanvas.runtime[n.ID]
		if rt == nil || rt.status != wfNodeRunning || n.Kind != config.NodeAgent || rt.sessionID == "" {
			continue
		}
		s, ok := m.session(rt.sessionID)
		if !ok {
			continue
		}
		if txt := latestSessionOutput(s); txt != "" {
			rt.output = txt
		}
		if s.AtWork() {
			// Its turn may be over while tasks it left in the background
			// run, or it has yet to report on them: what it said so far
			// is not its result.
			continue
		}
		switch s.Status {
		case agent.StatusDone:
			rt.status = wfNodeDone
			progressed = true
		case agent.StatusIdle:
			if hasAgentReply(s) {
				rt.status = wfNodeDone
				progressed = true
			}
		case agent.StatusFailed, agent.StatusInterrupted:
			rt.status = wfNodeFailed
			progressed = true
		}
	}
	if progressed {
		m.stepWorkflowCanvas()
	}
	m.updateWorkflowRunningFlag()
}

func (m *Model) stepWorkflowCanvas() {
	if !m.wfCanvas.running || len(m.wfCanvas.runtime) == 0 {
		return
	}
	// Mark nodes blocked by failed upstream agents as skipped, and launch ready nodes.
	for _, n := range m.wfCanvas.run.graph.Nodes {
		rt := m.wfCanvas.runtime[n.ID]
		if rt == nil || rt.status != wfNodeIdle {
			continue
		}
		preds := m.upstreamNodeIDs(n.ID)
		allReady := true
		anyFailed := false
		for _, pid := range preds {
			prt := m.wfCanvas.runtime[pid]
			if prt == nil {
				continue
			}
			switch prt.status {
			case wfNodeDone:
			case wfNodeFailed, wfNodeSkipped:
				anyFailed = true
			default:
				allReady = false
			}
		}
		if anyFailed {
			rt.status = wfNodeSkipped
			continue
		}
		if !allReady {
			continue
		}
		m.executeWorkflowNode(n, rt)
	}
	m.updateWorkflowRunningFlag()
}

func (m *Model) updateWorkflowRunningFlag() {
	if !m.wfCanvas.running {
		return
	}
	for _, rt := range m.wfCanvas.runtime {
		if rt.status == wfNodeRunning || rt.status == wfNodeWaitingGate {
			return
		}
	}
	m.wfCanvas.running = false
}

func (m *Model) executeWorkflowNode(n config.WorkflowNode, rt *wfNodeRuntime) {
	switch n.Kind {
	case config.NodeInput:
		rt.output = m.wfCanvas.run.task
		rt.status = wfNodeDone
	case config.NodeGate:
		rt.output = m.upstreamSummary(n.ID)
		rt.status = wfNodeWaitingGate
		m.wfCanvas.selectedNode = n.ID
	case config.NodeShell:
		m.runWorkflowShellNode(n, rt)
	case config.NodeAgent:
		m.launchWorkflowAgentNode(n, rt)
	}
}

func (m *Model) launchWorkflowAgentNode(n config.WorkflowNode, rt *wfNodeRuntime) {
	p := agent.Provider(n.Provider)
	if !p.Valid() {
		if ps := m.core.Providers(); len(ps) > 0 {
			p = ps[0]
		} else {
			p = agent.Claude
		}
	}
	perm := n.AgentPermission(p, m.defaultPermission)
	cwd := m.wfCanvas.run.cwd
	var envVars []string
	if env, ok := m.environmentFor(filepath.Clean(cwd)); ok {
		envVars = env.EnvList()
	}
	runTag := strings.TrimSpace(m.wfCanvas.engineRunID)
	if runTag == "" {
		gid := strings.TrimSpace(m.wfCanvas.run.graph.ID)
		if gid == "" {
			gid = "local"
		}
		runTag = "canvas-" + gid
	}
	req := app.NewSessionRequest{
		Provider:       p,
		Cwd:            cwd,
		Model:          strings.TrimSpace(n.Model),
		Effort:         strings.TrimSpace(n.Effort),
		Worktree:       n.Worktree,
		Permission:     perm,
		Env:            envVars,
		WorkflowRunID:  runTag,
		WorkflowNodeID: n.ID,
	}
	m.startWorkflowAgent(n.ID, n.Title, rt, req, m.renderWorkflowPrompt(n))
}

func (m *Model) runWorkflowShellNode(n config.WorkflowNode, rt *wfNodeRuntime) {
	cmd := strings.TrimSpace(n.Command)
	if cmd == "" {
		rt.status = wfNodeDone
		m.stepWorkflowCanvas()
		return
	}
	cwd := m.wfCanvas.run.cwd
	var extraEnv []string
	if env, ok := m.environmentFor(filepath.Clean(cwd)); ok {
		extraEnv = env.EnvList()
	}
	runner := m.runShell
	if runner == nil {
		runner = execShellCommand
	}
	ctx, cancel := context.WithCancel(context.Background())
	rt.cancel = cancel
	rt.status = wfNodeRunning
	rt.output = ""

	run := func() (string, int) {
		var buf strings.Builder
		code := runner(ctx, cwd, cmd, extraEnv, func(line string) {
			if buf.Len() > 0 {
				buf.WriteByte('\n')
			}
			buf.WriteString(line)
		})
		return buf.String(), code
	}

	done := func(out string, code int) {
		rt.cancel = nil
		if ctx.Err() != nil {
			return // Stopped: the node stays skipped and nothing after it starts.
		}
		rt.exitCode = code
		rt.hasExit = true
		if code != 0 {
			rt.output = fmt.Sprintf("$ %s\n[exit code %d]\n%s", cmd, code, out)
		} else {
			rt.output = fmt.Sprintf("$ %s\n%s", cmd, out)
		}
		// Mark Shell done even on non-zero exit so downstream Fix Agent nodes receive the error log!
		rt.status = wfNodeDone
		m.stepWorkflowCanvas()
	}

	if m.post == nil {
		out, code := run()
		done(out, code)
		return
	}
	post := m.post
	m.background(func() {
		out, code := run()
		post(func() { done(out, code) })
	})
}

func (m *Model) upstreamNodeIDs(nodeID string) []string {
	var ids []string
	for _, e := range m.wfCanvas.run.graph.Edges {
		if e.To == nodeID && !slices.Contains(ids, e.From) {
			ids = append(ids, e.From)
		}
	}
	return ids
}

func (m *Model) upstreamSummary(nodeID string) string {
	preds := m.upstreamNodeIDs(nodeID)
	var parts []string
	for _, pid := range preds {
		rt := m.wfRuntimeOf(pid)
		if rt == nil || strings.TrimSpace(rt.output) == "" {
			continue
		}
		node := m.wfCanvas.run.node(pid)
		if node != nil && node.Kind == config.NodeInput {
			continue
		}
		header := pid
		if node != nil {
			header = node.Title
			if node.Provider != "" {
				header += " (" + providerName(agent.Provider(node.Provider)) + ")"
			}
		}
		parts = append(parts, fmt.Sprintf("### %s\n%s", header, strings.TrimSpace(rt.output)))
	}
	return strings.Join(parts, "\n\n---\n\n")
}

func (m *Model) renderWorkflowPrompt(n config.WorkflowNode) string {
	tmpl := strings.TrimSpace(n.Prompt)
	task := m.wfCanvas.run.task
	up := m.upstreamSummary(n.ID)
	if tmpl == "" {
		if up != "" {
			return task + "\n\n" + up
		}
		return task
	}
	out := strings.ReplaceAll(tmpl, "{{task}}", task)
	if strings.Contains(out, "{{upstream}}") {
		out = strings.ReplaceAll(out, "{{upstream}}", up)
	} else if up != "" {
		out += "\n\n" + up
	}
	return strings.TrimSpace(out)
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

func (m *Model) wfProgressCounts() (done, total int) {
	total = len(m.wfCanvas.run.graph.Nodes)
	for _, n := range m.wfCanvas.run.graph.Nodes {
		if rt := m.wfRuntimeOf(n.ID); rt != nil && rt.status == wfNodeDone {
			done++
		}
	}
	return done, total
}

func wfStatusTag(st wfNodeStatus, hasExit bool, exitCode int) (string, string) {
	switch st {
	case wfNodeRunning:
		return locales.WfCanvasStatusRunning(), "processing"
	case wfNodeWaitingGate:
		return locales.WfCanvasStatusWaiting(), "warning"
	case wfNodeDone:
		if hasExit && exitCode != 0 {
			return "exit " + strconv.Itoa(exitCode), "warning"
		}
		return locales.WfCanvasStatusDone(), "success"
	case wfNodeFailed:
		return locales.WfCanvasStatusFailed(), "error"
	case wfNodeSkipped:
		return locales.WfCanvasStatusSkipped(), "default"
	default:
		return locales.WfCanvasStatusIdle(), "default"
	}
}

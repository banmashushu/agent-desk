package view

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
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

const maxWorkflowUndo = 50

type wfSnapshot struct {
	graph        config.WorkflowGraph
	selectedNode string
	selectedEdge string
}

type wfCanvasState struct {
	open           bool
	initialized    bool
	graph          config.WorkflowGraph
	cwd            string
	task           string
	selectedNode   string
	selectedEdge   string // "from\x00to"
	connectingFrom string
	panX           float32
	panY           float32
	menuOpen       bool

	undoStack     []wfSnapshot
	redoStack     []wfSnapshot
	draggingNode  string
	dragStartSnap *wfSnapshot

	running   bool
	advancing bool
	nextSeq   int
	runtime   map[string]*wfNodeRuntime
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

// OpenWorkflowCanvas opens the 2D multi-agent workflow canvas page, loading the
// default Multi-Agent Roundtable template on first open.
func (m *Model) OpenWorkflowCanvas() {
	m.settingsOpen = false
	m.overviewOpen = false
	m.wfCanvas.open = true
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
}

func (m *Model) builtInWorkflowGraphs() []config.WorkflowGraph {
	ps := m.core.Providers()
	names := make([]string, 0, len(ps))
	for _, p := range ps {
		names = append(names, string(p))
	}
	return config.BuiltInWorkflowGraphs(names)
}

func (m *Model) savedWorkflowGraphs() []config.WorkflowGraph {
	if m.settings.hooks == nil || m.settings.hooks.Workflows == nil {
		return nil
	}
	return m.settings.hooks.Workflows.List()
}

func (m *Model) loadWorkflowGraph(g config.WorkflowGraph) {
	m.stopWorkflowCanvas()
	m.wfCanvas.graph = g.Clone()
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

func (m *Model) saveCurrentWorkflow() {
	if m.settings.hooks == nil || m.settings.hooks.Workflows == nil {
		return
	}
	saved, err := m.settings.hooks.Workflows.Save(m.wfCanvas.graph)
	if err != nil {
		slog.Warn("saving visual workflow failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.WorkflowSaveFailed(), Type: feedback.ToastError})
		return
	}
	m.wfCanvas.graph = saved
	m.toast(feedback.ToastProps{Title: locales.WfCanvasSavedToast(saved.Name), Type: feedback.ToastSuccess})
}

func (m *Model) deleteCurrentWorkflow() {
	if m.settings.hooks == nil || m.settings.hooks.Workflows == nil || m.wfCanvas.graph.BuiltIn {
		return
	}
	id := m.wfCanvas.graph.ID
	if err := m.settings.hooks.Workflows.Delete(id); err != nil {
		slog.Warn("deleting visual workflow failed", "error", err)
		return
	}
	if builtIns := m.builtInWorkflowGraphs(); len(builtIns) > 0 {
		m.loadWorkflowGraph(builtIns[0])
	}
}

// startWorkflowCanvas initializes node runtime states and kicks off all entry
// nodes in topological order.
func (m *Model) startWorkflowCanvas() {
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
		return
	}
	m.stopWorkflowCanvas()
	m.wfCanvas.running = true
	m.wfCanvas.runtime = make(map[string]*wfNodeRuntime, len(m.wfCanvas.graph.Nodes))
	for _, n := range m.wfCanvas.graph.Nodes {
		rt := &wfNodeRuntime{status: wfNodeIdle}
		if n.Kind == config.NodeInput {
			rt.status = wfNodeDone
			rt.output = task
		}
		m.wfCanvas.runtime[n.ID] = rt
	}
	m.stepWorkflowCanvas()
}

func (m *Model) stopWorkflowCanvas() {
	for _, rt := range m.wfCanvas.runtime {
		if rt.cancel != nil {
			rt.cancel()
			rt.cancel = nil
		}
		if rt.status == wfNodeRunning && rt.sessionID != "" {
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
	if !m.wfCanvas.running || m.wfCanvas.advancing || len(m.wfCanvas.runtime) == 0 {
		return
	}
	m.wfCanvas.advancing = true
	defer func() { m.wfCanvas.advancing = false }()

	progressed := false
	for _, n := range m.wfCanvas.graph.Nodes {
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
	for _, n := range m.wfCanvas.graph.Nodes {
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
		rt.output = strings.TrimSpace(m.wfCanvas.task)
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
	perm := agent.FitPermission(p, agent.Permission(n.Permission))
	if !perm.Valid() {
		perm = m.newSessionPermission(p)
	}
	cwd := strings.TrimSpace(m.wfCanvas.cwd)
	if cwd == "" {
		cwd = m.home
	}
	var envVars []string
	if env, ok := m.environmentFor(filepath.Clean(cwd)); ok {
		envVars = env.EnvList()
	}
	prompt := m.renderWorkflowPrompt(n)
	rt.status = wfNodeRunning

	launch := func() (string, error) {
		id, err := m.core.NewSession(app.NewSessionRequest{
			Provider:   p,
			Cwd:        cwd,
			Permission: perm,
			Env:        envVars,
		})
		if err != nil {
			return "", err
		}
		_ = m.core.Rename(id, fmt.Sprintf("WF · %s", n.Title))
		if err := m.core.Send(id, prompt); err != nil {
			return id, err
		}
		return id, nil
	}

	finish := func(id string, err error) {
		if err != nil {
			slog.Warn("workflow agent node failed to launch", "node", n.ID, "error", err)
			rt.errText = err.Error()
			rt.output = err.Error()
			rt.status = wfNodeFailed
			m.stepWorkflowCanvas()
			return
		}
		rt.sessionID = id
		m.Refresh()
	}

	if m.post == nil {
		id, err := launch()
		finish(id, err)
		return
	}
	post := m.post
	m.background(func() {
		id, err := launch()
		post(func() { finish(id, err) })
	})
}

func (m *Model) runWorkflowShellNode(n config.WorkflowNode, rt *wfNodeRuntime) {
	cmd := strings.TrimSpace(n.Command)
	if cmd == "" {
		rt.status = wfNodeDone
		m.stepWorkflowCanvas()
		return
	}
	cwd := strings.TrimSpace(m.wfCanvas.cwd)
	if cwd == "" {
		cwd = m.home
	}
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
	for _, e := range m.wfCanvas.graph.Edges {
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
		node, _ := m.wfNodeByID(pid)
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
	task := strings.TrimSpace(m.wfCanvas.task)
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
	total = len(m.wfCanvas.graph.Nodes)
	for _, n := range m.wfCanvas.graph.Nodes {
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

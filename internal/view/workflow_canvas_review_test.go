package view

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

// gateRunGraph is Input -> Human Gate -> Agent, so a run pauses at the gate
// right after it starts.
func gateRunGraph() config.WorkflowGraph {
	return config.WorkflowGraph{
		ID:   "test:gate",
		Name: "Gate run",
		Nodes: []config.WorkflowNode{
			{ID: "start", Kind: config.NodeInput, Title: "Start"},
			{ID: "gate", Kind: config.NodeGate, Title: "Check", X: 280},
			{ID: "exec", Kind: config.NodeAgent, Title: "Build", Provider: string(agent.Claude),
				Permission: string(agent.PermissionPlan), Prompt: "{{task}}\n\n{{upstream}}", X: 560},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "start", To: "gate"},
			{ID: "e2", From: "gate", To: "exec"},
		},
	}
}

// queuedLaunchModel opens the canvas with background work held back, as a
// slow agent start is in the app.
func queuedLaunchModel(t *testing.T) (*Model, *fakeCore, *ui.Tester, *[]func()) {
	t.Helper()
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity}
	m := NewModel(core)
	var pending []func()
	m.background = func(f func()) { pending = append(pending, f) }
	m.post = func(f func()) { f() }
	m.OpenWorkflowCanvas()
	tt := newTester(t, m)
	m.wfCanvas.task = "Design a cache"
	m.startWorkflowCanvas()
	tt.Frame()
	if len(pending) != 3 {
		t.Fatalf("expected 3 queued agent launches, got %d", len(pending))
	}
	return m, core, tt, &pending
}

func TestWorkflowCanvasStopKeepsQueuedAgentsFromStarting(t *testing.T) {
	m, core, tt, pending := queuedLaunchModel(t)

	if err := tt.Click(locales.WfCanvasStop()); err != nil {
		t.Fatalf("click Stop: %v", err)
	}
	tt.Frame()
	for _, f := range *pending {
		f()
	}
	tt.Frame()

	if n := len(core.requests); n != 0 {
		t.Errorf("a stopped workflow still created %d sessions", n)
	}
	if sent := core.sentMessages(); len(sent) != 0 {
		t.Errorf("a stopped workflow still sent %d tasks: %+v", len(sent), sent)
	}
	for _, id := range []string{"propose-1", "propose-2", "propose-3"} {
		if rt := m.wfRuntimeOf(id); rt == nil || rt.status != wfNodeSkipped {
			t.Errorf("node %s = %+v, want skipped after Stop", id, rt)
		}
	}
}

func TestWorkflowCanvasStopInterruptsAgentsStartedMeanwhile(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	m := NewModel(core)
	var posted []func()
	m.background = func(f func()) { f() }
	m.post = func(f func()) { posted = append(posted, f) }
	m.OpenWorkflowCanvas()
	m.wfCanvas.task = "Design a cache"
	m.startWorkflowCanvas()
	if len(posted) != 2 {
		t.Fatalf("expected 2 launches waiting to report back, got %d", len(posted))
	}

	// Stop lands after the sessions started but before the UI heard of them.
	m.stopWorkflowCanvas()
	for _, f := range posted {
		f()
	}

	got := core.control().interrupts
	for _, req := range core.Sessions() {
		if strings.HasPrefix(req.ID, "new-") && !slices.Contains(got, req.ID) {
			t.Errorf("session %s started by a stopped workflow keeps running (interrupts %v)", req.ID, got)
		}
	}
	if m.wfCanvas.running {
		t.Error("workflow still running after Stop")
	}
}

func TestWorkflowCanvasStopLeavesARunningShellSkipped(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	var pending []func()
	m.background = func(f func()) { pending = append(pending, f) }
	m.post = func(f func()) { f() }
	m.runShell = func(ctx context.Context, _, _ string, _ []string, _ func(string)) int {
		if ctx.Err() != nil {
			return -1 // killed by Stop
		}
		return 0
	}
	m.OpenWorkflowCanvas()
	g := gateRunGraph()
	g.Nodes[1] = config.WorkflowNode{ID: "gate", Kind: config.NodeShell, Title: "Test", Command: "go test ./..."}
	m.loadWorkflowGraph(g)
	m.wfCanvas.task = "Task"
	m.startWorkflowCanvas()
	if len(pending) != 1 {
		t.Fatalf("expected the shell node queued, got %d", len(pending))
	}

	m.stopWorkflowCanvas()
	pending[0]()

	if rt := m.wfRuntimeOf("gate"); rt == nil || rt.status != wfNodeSkipped {
		t.Errorf("stopped shell node = %+v, want skipped", rt)
	}
	if len(core.requests) != 0 {
		t.Errorf("a stopped workflow started %d sessions after its shell node", len(core.requests))
	}
}

func TestWorkflowCanvasRunKeepsTheInputsItStartedWith(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	m.OpenWorkflowCanvas()
	m.loadWorkflowGraph(gateRunGraph())
	m.wfCanvas.cwd = "/src/demo"
	m.wfCanvas.task = "Task one"
	tt := newTester(t, m)
	m.startWorkflowCanvas()
	tt.Frame()
	if rt := m.wfRuntimeOf("gate"); rt == nil || rt.status != wfNodeWaitingGate {
		t.Fatalf("expected the run to wait at the gate, got %+v", rt)
	}

	// While it waits, the user edits the folder, the task and the next node.
	m.wfCanvas.selectedNode = "start"
	tt.Frame()
	m.wfCanvas.cwd = "/src/other"
	m.wfCanvas.task = "Task two"
	exec, _ := m.wfNodeByID("exec")
	exec.Provider = string(agent.Codex)
	exec.Prompt = "Ship {{task}} now"
	tt.Frame()

	m.approveWorkflowGate("gate")
	tt.Frame()

	if len(core.requests) != 1 {
		t.Fatalf("expected 1 session for the exec node, got %+v", core.requests)
	}
	req := core.requests[0]
	if req.Cwd != "/src/demo" || req.Provider != agent.Claude {
		t.Errorf("exec ran in %q with %s, want /src/demo with Claude", req.Cwd, req.Provider)
	}
	sent := core.sentMessages()
	if len(sent) != 1 {
		t.Fatalf("expected 1 task sent, got %+v", sent)
	}
	if !strings.Contains(sent[0].text, "Task one") || strings.Contains(sent[0].text, "Task two") ||
		strings.Contains(sent[0].text, "Ship") {
		t.Errorf("exec got a task edited after the run started:\n%s", sent[0].text)
	}
}

// twoShellGraph has two Shell nodes the inspector shows in turn.
func twoShellGraph() config.WorkflowGraph {
	return config.WorkflowGraph{
		ID:   "test:shells",
		Name: "Two shells",
		Nodes: []config.WorkflowNode{
			{ID: "start", Kind: config.NodeInput, Title: "Start"},
			{ID: "a", Kind: config.NodeShell, Title: "Shell A", Command: "make a", X: 280},
			{ID: "b", Kind: config.NodeShell, Title: "Shell B", Command: "make b", X: 280, Y: 200},
		},
	}
}

// clickCommandField focuses the inspector's command input, which sits under
// its form label of the same text.
func clickCommandField(t *testing.T, tt *ui.Tester) {
	t.Helper()
	label, ok := tt.Find(locales.WfCanvasNodeCommand())
	if !ok {
		t.Fatalf("command field not shown: %q", tt.Texts())
	}
	tt.ClickAt(label.X+40, label.Y+label.H+18)
	tt.Key(0, ui.KeyEnd)
	tt.Frame()
}

func TestWorkflowCanvasUndoNeverRewritesAnotherNode(t *testing.T) {
	m := NewModel(newFakeCore())
	m.OpenWorkflowCanvas()
	m.loadWorkflowGraph(twoShellGraph())
	tt := newTester(t, m)
	m.wfCanvas.selectedNode = "a"
	tt.Frame()

	clickCommandField(t, tt)
	tt.Type(" lint")
	tt.Frame()
	if a, _ := m.wfNodeByID("a"); a.Command != "make a lint" {
		t.Fatalf("typing did not reach Shell A: %q", a.Command)
	}

	if err := tt.Click("Shell B"); err != nil {
		t.Fatalf("select Shell B: %v", err)
	}
	tt.Frame()
	if m.wfCanvas.selectedNode != "b" {
		t.Fatalf("selected %q, want b", m.wfCanvas.selectedNode)
	}
	clickCommandField(t, tt)
	tt.Key(ui.Super, ui.KeyZ)
	tt.Frame()

	if b, _ := m.wfNodeByID("b"); b.Command != "make b" {
		t.Errorf("undo rewrote Shell B's command to %q", b.Command)
	}
	if a, _ := m.wfNodeByID("a"); a.Command != "make a lint" {
		t.Errorf("Shell A's command changed to %q", a.Command)
	}
}

// TestWorkflowCanvasStopFitsTheNarrowestWindow keeps Stop on screen and
// clickable at the app's minimum width with the sidebar open, while a run
// waits for a human.
func TestWorkflowCanvasStopFitsTheNarrowestWindow(t *testing.T) {
	const width = 960
	m := NewModel(newFakeCore())
	m.OpenWorkflowCanvas()
	m.loadWorkflowGraph(gateRunGraph())
	m.wfCanvas.task = "Review"
	m.startWorkflowCanvas()
	tt := ui.NewTester(m.Root, width, 820)
	tt.Frame()
	if !m.sidebarOpen {
		t.Fatal("expected the sidebar open")
	}
	if rt := m.wfRuntimeOf("gate"); rt == nil || rt.status != wfNodeWaitingGate {
		t.Fatalf("expected the run to wait at the gate, got %+v", rt)
	}

	stop, ok := tt.Find(locales.WfCanvasStop())
	if !ok {
		t.Fatal("Stop button not shown")
	}
	if stop.X < 0 || stop.X+stop.W > width {
		t.Errorf("Stop spans %v..%v, outside the %v px window", stop.X, stop.X+stop.W, width)
	}
	if err := tt.Click(locales.WfCanvasStop()); err != nil {
		t.Fatalf("click Stop: %v", err)
	}
	tt.Frame()
	if m.wfCanvas.running {
		t.Error("Stop did not stop the run")
	}
}

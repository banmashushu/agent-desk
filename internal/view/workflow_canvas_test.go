package view

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestWorkflowCanvasRoundtableEndToEndWithGateAndShell(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity}
	sessions := core.Sessions()
	sessions[0].Cwd = "/src/demo"
	core.replace(sessions)

	tmpDir := t.TempDir()
	prefStore, err := config.Open(filepath.Join(tmpDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	wfStore, err := config.OpenWorkflows(filepath.Join(tmpDir, "workflows.json"))
	if err != nil {
		t.Fatal(err)
	}

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	m.UseSettings(Settings{Store: prefStore, Workflows: wfStore})
	m.runShell = func(_ context.Context, _ string, cmd string, _ []string, onLine func(string)) int {
		onLine("PASS: all checks green (" + cmd + ")")
		return 0
	}
	tt := newTester(t, m)

	// 1. Open Workflow Canvas from the title bar.
	if err := tt.Click(locales.WfCanvasOpen()); err != nil {
		t.Fatalf("open workflow canvas: %v", err)
	}
	tt.Frame()
	if !m.wfCanvas.open || len(m.wfCanvas.graph.Nodes) < 6 {
		t.Fatalf("expected default Roundtable graph loaded, got %+v", m.wfCanvas.graph)
	}

	// 2. Test cycle guard: connecting exec -> start (or synth -> propose-1) must be rejected.
	if m.connectWorkflowNodes("synth", "propose-1") {
		t.Fatal("expected cycle connection synth -> propose-1 to be rejected")
	}

	// 3. Add a Shell verification node at the end and connect exec -> shell.
	m.wfCanvas.selectedNode = "exec"
	m.addWorkflowNode(config.NodeShell)
	shellID := m.wfCanvas.selectedNode
	if shellID == "" {
		t.Fatal("expected newly added shell node selected")
	}

	// 4. Save as custom workflow.
	m.wfCanvas.graph.Name = "My Roundtable + Test"
	m.saveCurrentWorkflow()
	if len(wfStore.List()) != 1 {
		t.Fatalf("expected 1 saved workflow, got %+v", wfStore.List())
	}

	// 5. Run the workflow: Input -> 3 parallel Proposal Agents (Claude, Codex, Antigravity).
	m.wfCanvas.task = "Design a lock-free cache invalidation pipeline"
	m.startWorkflowCanvas()
	tt.Frame()

	if len(core.requests) != 3 {
		t.Fatalf("expected 3 parallel proposal sessions launched, got %d (%+v)", len(core.requests), core.requests)
	}
	for _, nid := range []string{"propose-1", "propose-2", "propose-3"} {
		rt := m.wfRuntimeOf(nid)
		if rt == nil || rt.status != wfNodeRunning || rt.sessionID == "" {
			t.Fatalf("node %s runtime = %+v, want running with sessionID", nid, rt)
		}
	}

	// 6. Simulate all 3 proposal agents finishing their turns.
	allSessions := core.Sessions()
	for i, nid := range []string{"propose-1", "propose-2", "propose-3"} {
		sid := m.wfRuntimeOf(nid).sessionID
		for j := range allSessions {
			if allSessions[j].ID == sid {
				allSessions[j].Status = agent.StatusDone
				allSessions[j].Items = append(allSessions[j].Items, agent.Item{
					ID:   "rep-" + nid,
					Kind: agent.ItemAgent,
					Text: "Proposal " + string(rune('A'+i)) + " details",
				})
			}
		}
	}
	core.replace(allSessions)
	m.Refresh()
	tt.Frame()

	// Synthesize node should now be running and have received all 3 proposals via {{upstream}}!
	synthRT := m.wfRuntimeOf("synth")
	if synthRT == nil || synthRT.status != wfNodeRunning || synthRT.sessionID == "" {
		t.Fatalf("expected synth node running after 3 proposals done, got %+v", synthRT)
	}
	sent := core.sentMessages()
	lastSent := sent[len(sent)-1]
	for _, want := range []string{"Proposal A details", "Proposal B details", "Proposal C details"} {
		if !strings.Contains(lastSent.text, want) {
			t.Fatalf("synth prompt missing %q:\n%s", want, lastSent.text)
		}
	}

	// 7. Complete synth node -> workflow should pause at the Human Gate node!
	allSessions = core.Sessions()
	for j := range allSessions {
		if allSessions[j].ID == synthRT.sessionID {
			allSessions[j].Status = agent.StatusDone
			allSessions[j].Items = append(allSessions[j].Items, agent.Item{
				ID:   "rep-synth",
				Kind: agent.ItemAgent,
				Text: "Final Consensus: atomic.Pointer snapshot swap",
			})
		}
	}
	core.replace(allSessions)
	m.Refresh()
	tt.Frame()

	gateRT := m.wfRuntimeOf("gate")
	if gateRT == nil || gateRT.status != wfNodeWaitingGate {
		t.Fatalf("expected gate node paused in wfNodeWaitingGate, got %+v", gateRT)
	}
	if m.wfRuntimeOf("exec").status != wfNodeIdle {
		t.Fatalf("exec node must wait for human gate approval")
	}

	// 8. User adds guidance and approves the Human Gate -> launches exec Agent node!
	gateRT.gateNote = "Add benchmark tests too"
	m.approveWorkflowGate("gate")
	tt.Frame()

	execRT := m.wfRuntimeOf("exec")
	if execRT == nil || execRT.status != wfNodeRunning || execRT.sessionID == "" {
		t.Fatalf("expected exec node running after gate approval, got %+v", execRT)
	}
	sent = core.sentMessages()
	execPrompt := sent[len(sent)-1].text
	if !strings.Contains(execPrompt, "Final Consensus: atomic.Pointer snapshot swap") || !strings.Contains(execPrompt, "Add benchmark tests too") {
		t.Fatalf("exec prompt missing consensus or human note:\n%s", execPrompt)
	}

	// 9. Complete exec node -> triggers downstream Shell verification node automatically!
	allSessions = core.Sessions()
	for j := range allSessions {
		if allSessions[j].ID == execRT.sessionID {
			allSessions[j].Status = agent.StatusDone
			allSessions[j].Items = append(allSessions[j].Items, agent.Item{
				ID:   "rep-exec",
				Kind: agent.ItemAgent,
				Text: "Implemented atomic.Pointer cache with benchmarks.",
			})
		}
	}
	core.replace(allSessions)
	m.Refresh()
	tt.Frame()

	shellRT := m.wfRuntimeOf(shellID)
	if shellRT == nil || shellRT.status != wfNodeDone || !strings.Contains(shellRT.output, "PASS: all checks green") {
		t.Fatalf("expected shell node done with test output, got %+v", shellRT)
	}
	if m.wfCanvas.running {
		t.Fatal("expected workflow running flag to turn false once all nodes complete")
	}
}

func TestWorkflowCanvasDeleteShortcutAndUndoRedo(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	m := NewModel(core)
	m.OpenWorkflowCanvas()
	tt := newTester(t, m)

	origNodes := len(m.wfCanvas.graph.Nodes)
	origEdges := len(m.wfCanvas.graph.Edges)

	// 1. Add a Shell node -> 1 undo step removes both node & auto-edge.
	m.wfCanvas.selectedNode = "exec"
	m.addWorkflowNode(config.NodeShell)
	addedID := m.wfCanvas.selectedNode
	if len(m.wfCanvas.graph.Nodes) != origNodes+1 {
		t.Fatalf("expected %d nodes after add, got %d", origNodes+1, len(m.wfCanvas.graph.Nodes))
	}

	// 2. Press Backspace to delete the newly selected node.
	tt.Frame()
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if len(m.wfCanvas.graph.Nodes) != origNodes {
		t.Fatalf("expected Backspace to delete node %s, got %d nodes", addedID, len(m.wfCanvas.graph.Nodes))
	}

	// 3. Press Cmd+Z to undo deletion -> node comes back.
	tt.Key(ui.Super, ui.KeyZ)
	tt.Frame()
	if len(m.wfCanvas.graph.Nodes) != origNodes+1 {
		t.Fatalf("expected Cmd+Z to restore deleted node, got %d nodes", len(m.wfCanvas.graph.Nodes))
	}

	// 4. Press Shift+Cmd+Z to redo deletion -> node removed again.
	tt.Key(ui.Super|ui.Shift, ui.KeyZ)
	tt.Frame()
	if len(m.wfCanvas.graph.Nodes) != origNodes {
		t.Fatalf("expected Shift+Cmd+Z to redo delete, got %d nodes", len(m.wfCanvas.graph.Nodes))
	}

	// 5. Select an edge and press Delete -> edge removed; click toolbar Undo -> edge restored.
	e := m.wfCanvas.graph.Edges[0]
	m.wfCanvas.selectedEdge = wfEdgeKey(e.From, e.To)
	tt.Frame()
	tt.Key(0, ui.KeyDelete)
	tt.Frame()
	if len(m.wfCanvas.graph.Edges) != origEdges-1 {
		t.Fatalf("expected Delete key to disconnect selected edge, got %d edges (want %d)", len(m.wfCanvas.graph.Edges), origEdges-1)
	}
	if err := tt.Click(locales.WfCanvasUndo()); err != nil {
		t.Fatalf("clicking toolbar Undo button failed: %v", err)
	}
	tt.Frame()
	if len(m.wfCanvas.graph.Edges) != origEdges {
		t.Fatalf("expected toolbar Undo to restore edge, got %d edges (want %d)", len(m.wfCanvas.graph.Edges), origEdges)
	}
}

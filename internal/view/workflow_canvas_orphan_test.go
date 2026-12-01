package view

import (
	"testing"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

func twoGateGraph() config.WorkflowGraph {
	return config.WorkflowGraph{
		ID:   "test:two-gates",
		Name: "Two gates",
		Nodes: []config.WorkflowNode{
			{ID: "start", Kind: config.NodeInput, Title: "Start"},
			{ID: "g1", Kind: config.NodeGate, Title: "Check", X: 280},
			{ID: "g2", Kind: config.NodeGate, Title: "Sign off", X: 560},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "start", To: "g1"},
			{ID: "e2", From: "g1", To: "g2"},
		},
	}
}

// TestWorkflowCanvasGateRemovedMidRunCanStillBeApproved keeps a run from
// waiting on an approval the user cannot give: the run follows the graph
// it started with, so a gate deleted from the canvas while it ran still
// holds it, and the user must still see it and be able to approve it.
func TestWorkflowCanvasGateRemovedMidRunCanStillBeApproved(t *testing.T) {
	m := NewModel(newFakeCore())
	m.OpenWorkflowCanvas()
	m.loadWorkflowGraph(twoGateGraph())
	m.wfCanvas.task = "Ship it"
	m.startWorkflowCanvas()
	tt := newTester(t, m)
	tt.Frame()
	if rt := m.wfRuntimeOf("g1"); rt == nil || rt.status != wfNodeWaitingGate {
		t.Fatalf("the run should wait at the first gate: %+v", rt)
	}

	m.deleteWorkflowNode("g2")
	tt.Frame()
	m.approveWorkflowGate("g1")
	tt.Frame()
	if rt := m.wfRuntimeOf("g2"); rt == nil || rt.status != wfNodeWaitingGate {
		t.Fatalf("the run should wait at the removed gate: %+v", rt)
	}
	if !tt.HasText("Sign off") {
		t.Fatalf("the removed gate the run waits at is not shown: %q", tt.Texts())
	}
	if err := tt.Click(locales.WfCanvasGateApprove()); err != nil {
		t.Fatalf("no way to approve the removed gate: %v", err)
	}
	tt.Frame()
	if rt := m.wfRuntimeOf("g2"); rt == nil || rt.status != wfNodeDone {
		t.Fatalf("approving did not reach the removed gate: %+v", rt)
	}
	if m.wfCanvas.running {
		t.Fatal("the run should be over")
	}
}

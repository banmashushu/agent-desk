package view

import (
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

// TestWorkflowCanvasWaitsForBackgroundJobs starts a downstream node only
// once its upstream session's background work ended and its agent
// reported on it, and hands it that final report, not the interim reply.
func TestWorkflowCanvasWaitsForBackgroundJobs(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude}
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	m.loadWorkflowGraph(config.WorkflowGraph{
		ID: "probe", Name: "Analyze then summarize",
		Nodes: []config.WorkflowNode{
			{ID: "task", Kind: config.NodeInput, Title: "Task"},
			{ID: "first", Kind: config.NodeAgent, Title: "Analyze", Provider: "claude", Prompt: "{{task}}"},
			{ID: "then", Kind: config.NodeAgent, Title: "Summarize", Provider: "claude", Prompt: "{{upstream}}"},
		},
		Edges: []config.WorkflowEdge{{ID: "e1", From: "task", To: "first"}, {ID: "e2", From: "first", To: "then"}},
	})
	m.wfCanvas.task = "analyze then summarize"
	m.startWorkflowCanvas()
	first := m.wfRuntimeOf("first").sessionID
	if first == "" || len(core.requests) != 1 {
		t.Fatal("failed to start upstream")
	}
	update := func(f func(*agent.Snapshot)) {
		all := core.Sessions()
		for i := range all {
			if all[i].ID == first {
				f(&all[i])
			}
		}
		core.replace(all)
		m.Refresh()
	}

	update(func(s *agent.Snapshot) {
		s.Status = agent.StatusDone
		s.Items = append(s.Items, agent.Item{ID: "ack", Kind: agent.ItemAgent, Text: "Launched background job"})
		s.Background = []agent.BackgroundTask{{ID: "job", Status: "running"}}
	})
	if len(core.requests) > 1 {
		t.Fatal("downstream started while the upstream background job ran")
	}
	update(func(s *agent.Snapshot) {
		s.Background = []agent.BackgroundTask{{ID: "job", Status: "completed"}}
		s.ReportDue = true
	})
	if len(core.requests) > 1 {
		t.Fatal("downstream started before upstream reported on its background job")
	}
	update(func(s *agent.Snapshot) {
		s.ReportDue = false
		s.Items = append(s.Items, agent.Item{ID: "final", Kind: agent.ItemAgent, Text: "Final report"})
	})
	if len(core.requests) != 2 {
		t.Fatalf("downstream did not start after the final report; requests = %d", len(core.requests))
	}
	sent := core.sentMessages()
	if last := sent[len(sent)-1].text; !strings.Contains(last, "Final report") || strings.Contains(last, "Launched background job") {
		t.Fatalf("downstream got %q, want the final report", last)
	}
}

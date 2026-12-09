package desktop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/workflow"
)

func TestHeadlessLaunchersResolveTheProjectWorkflowInTheirOwnDirectory(t *testing.T) {
	project := t.TempDir()
	dir := filepath.Join(project, ".agent-desk", "workflows")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "check.json")
	raw := `{"name":"Repository check","nodes":[{"id":"in","kind":"input"}]}`
	if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	ctx := context.Background()
	runner := workflow.NewEngine(workflow.EngineOptions{})
	t.Cleanup(runner.Close)
	s := newAutomationScheduler(nil, &fakeAutoCore{}, nil, nil, nil).withWorkflows(nil, runner, nil)
	runID, err := s.RunJob(ctx, config.Automation{WorkflowID: "proj:check", Cwd: project, Prompt: "scheduled task"})
	if err != nil {
		t.Fatal(err)
	}
	if rec, ok := runner.Get(runID); !ok || rec.WorkflowID != "proj:check" || rec.Cwd != project || rec.Nodes["in"] == nil || rec.Nodes["in"].Output != "scheduled task" {
		t.Fatalf("scheduled record = %+v, %v", rec, ok)
	}
	w := newWorkspaceControlPlane(&engine{workflows: runner})
	w.sessions = func() []agent.Snapshot { return []agent.Snapshot{{ID: "caller", Cwd: project}} }
	info, err := w.RunWorkflow(ctx, "caller", "Repository check", "MCP task", false)
	if err != nil || info.WorkflowID != "proj:check" {
		t.Fatalf("MCP record = %+v, %v", info, err)
	}
	g, err := loadWorkflowByRef("proj:check", data, project, nil)
	if err != nil || g.ID != "proj:check" || g.Name != "Repository check" {
		t.Fatalf("CLI graph = %+v, %v", g, err)
	}
	if _, err := loadWorkflowByRef("proj:check", data, t.TempDir(), nil); err == nil {
		t.Fatal("CLI resolved a workflow from another project")
	}
	if g, err := loadWorkflowByRef(file, data, t.TempDir(), nil); err != nil || g.Name != "Repository check" {
		t.Fatalf("CLI file reference = %+v, %v", g, err)
	}
}

func TestMCPWorkflowHotReloadGatePauseAndCancelOwnership(t *testing.T) {
	project := t.TempDir()
	wfPath := filepath.Join(t.TempDir(), "workflows.json")
	wfStore, err := config.OpenWorkflows(wfPath)
	if err != nil {
		t.Fatalf("OpenWorkflows: %v", err)
	}
	initial, err := wfStore.Save(config.WorkflowGraph{
		Name: "Deploy Flow",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Input"},
			{ID: "plan", Kind: config.NodeShell, Title: "Plan", Command: "echo plan"},
		},
		Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "plan"}},
	})
	if err != nil {
		t.Fatalf("Save initial: %v", err)
	}

	// Wire engine + MCP workspace control plane while v1 is in memory.
	ctx := context.Background()
	runner := workflow.NewEngine(workflow.EngineOptions{})
	t.Cleanup(runner.Close)
	w := newWorkspaceControlPlane(&engine{workflows: runner})
	w.attachStores(nil, wfStore)
	w.sessions = func() []agent.Snapshot {
		return []agent.Snapshot{
			{ID: "caller", Cwd: project},
			{ID: "caller-child", ParentID: "caller", Cwd: project},
			{ID: "intruder", Cwd: project},
		}
	}

	// Externally rewrite workflows.json on disk to add a human Gate node + deploy node
	// WITHOUT restarting or recreating wfStore / workspaceControlPlane.
	updated := initial.Clone()
	updated.Nodes = append(updated.Nodes,
		config.WorkflowNode{ID: "gate", Kind: config.NodeGate, Title: "Confirm Deploy 02"},
		config.WorkflowNode{ID: "deploy", Kind: config.NodeShell, Title: "Deploy", Command: "echo deployed"},
	)
	updated.Edges = append(updated.Edges,
		config.WorkflowEdge{ID: "e2", From: "plan", To: "gate"},
		config.WorkflowEdge{ID: "e3", From: "gate", To: "deploy"},
	)
	payload, err := json.MarshalIndent(map[string]any{
		"version":   2,
		"workflows": []config.WorkflowGraph{updated},
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wfPath, append(payload, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. MCP run_workflow must pick up the new 4-node definition from disk AND pause at the Gate node.
	info, err := w.RunWorkflow(ctx, "caller", "Deploy Flow", "ship release", false)
	if err != nil {
		t.Fatalf("RunWorkflow: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, err := w.WorkflowStatus(info.RunID)
		if err != nil {
			t.Fatalf("WorkflowStatus: %v", err)
		}
		if st.Status == string(workflow.RunWaitingGate) {
			info = st
			break
		}
		if st.Status == string(workflow.RunDone) || st.Status == string(workflow.RunFailed) {
			t.Fatalf("MCP run_workflow bypassed human gate! status=%+v", st)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if info.Status != string(workflow.RunWaitingGate) || info.NodeStatuses["gate"] != string(workflow.NodeWaitingGate) {
		t.Fatalf("expected run paused at waiting_gate on new disk graph, got %+v", info)
	}
	if info.NodeStatuses["deploy"] != string(workflow.NodeIdle) {
		t.Fatalf("deploy node must stay idle before gate approval, got %+v", info.NodeStatuses)
	}

	// 2. Unrelated session cannot cancel caller's workflow run.
	if _, err := w.CancelWorkflow("intruder", info.RunID); err == nil {
		t.Fatal("expected intruder CancelWorkflow to be refused")
	}

	// 3. Session in the same parent/child tree CAN cancel the workflow run cleanly.
	cancelled, err := w.CancelWorkflow("caller-child", info.RunID)
	if err != nil {
		t.Fatalf("CancelWorkflow by caller tree failed: %v", err)
	}
	if cancelled.Status != string(workflow.RunStopped) {
		t.Fatalf("cancelled status = %q, want %q", cancelled.Status, workflow.RunStopped)
	}

	// 4. RerunWorkflow enforces ownership, keeps the same RunID, preserves completed upstream
	//    stages, and still pauses at human gate nodes (AutoApproveGates=false).
	if _, err := w.RerunWorkflow(ctx, "intruder", info.RunID, "plan", ""); err == nil {
		t.Fatal("expected intruder RerunWorkflow to be refused")
	}
	restarted, err := w.RerunWorkflow(ctx, "caller-child", info.RunID, "plan", "double check plan")
	if err != nil {
		t.Fatalf("RerunWorkflow by caller tree failed: %v", err)
	}
	if restarted.RunID != info.RunID {
		t.Fatalf("RerunWorkflow changed run ID: got %q want %q", restarted.RunID, info.RunID)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, err := w.WorkflowStatus(info.RunID)
		if err != nil {
			t.Fatalf("WorkflowStatus after rerun: %v", err)
		}
		if st.Status == string(workflow.RunWaitingGate) {
			restarted = st
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if restarted.Status != string(workflow.RunWaitingGate) || restarted.NodeStatuses["gate"] != string(workflow.NodeWaitingGate) {
		t.Fatalf("expected rerun to pause at human gate again, got %+v", restarted)
	}
}

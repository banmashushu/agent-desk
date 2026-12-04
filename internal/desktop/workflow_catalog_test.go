package desktop

import (
	"context"
	"os"
	"path/filepath"
	"testing"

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

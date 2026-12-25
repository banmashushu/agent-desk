package view

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agent-desk/internal/config"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

func TestComposerAndDeepLinkLoadOnlyTheirProjectWorkflow(t *testing.T) {
	m := NewModel(newFakeCore())
	project := func(name string) string {
		t.Helper()
		repo := t.TempDir()
		dir := filepath.Join(repo, ".agent-desk", "workflows")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "check.json"), []byte(`{"name":"`+name+`","nodes":[{"id":"in","kind":"input"}]}`), 0600); err != nil {
			t.Fatal(err)
		}
		return repo
	}
	first, second := project("First repository"), project("Second repository")
	m.OpenWorkflowByID("proj:check", first, "")
	if m.wfCanvas.launchTemplateID != "proj:check" || m.wfCanvas.launchCwd != first {
		t.Fatalf("deep link opened id=%q cwd=%q", m.wfCanvas.launchTemplateID, m.wfCanvas.launchCwd)
	}
	if g, ok := m.workflowGraphByKey("proj:check", second); !ok || g.Name != "Second repository" {
		t.Fatalf("composer in the second repository resolved %+v, %v", g, ok)
	}
	if g, ok := m.workflowGraphByKey("proj:check", ""); ok {
		t.Fatalf("composer without a project inherited %+v", g)
	}
	m.OpenWorkflowByID("proj:check", second, "")
	if m.wfCanvas.launchTemplateID != "proj:check" || m.wfCanvas.launchCwd != second {
		t.Fatalf("deep link opened id=%q in %q", m.wfCanvas.launchTemplateID, m.wfCanvas.launchCwd)
	}
}

func TestWorkflowLaunchFailureKeepsComposerTaskPastesAndTarget(t *testing.T) {
	m := workflowsRig(t).m
	id := "s-claude"
	m.setWorkflowTarget(id, "builtin:dev-loop")
	*m.draft(id) = "inspect this"
	m.addPastedBlock(id, "sample output")
	fail := errors.New("could not create worktree")
	m.settings.hooks.WorkflowsRun.Start = func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
		if req.Task != "inspect this\n\nsample output" {
			t.Fatalf("engine task %q", req.Task)
		}
		return wfengine.RunRecord{}, fail
	}
	if err := m.sendComposed(id); !errors.Is(err, fail) {
		t.Fatalf("send error = %v, want worktree failure", err)
	}
	if *m.draft(id) != "inspect this" || len(m.pastedBlocks[id]) != 1 || m.composerTargets[id].workflow != "builtin:dev-loop" {
		t.Fatalf("after failure draft=%q pastes=%v target=%+v", *m.draft(id), m.pastedBlocks[id], m.composerTargets[id])
	}
}

func workflowsRig(t *testing.T) *settingsRig {
	t.Helper()
	r := newSettingsRig(t)
	wf, err := config.OpenWorkflows(filepath.Join(t.TempDir(), "workflows.json"))
	if err != nil {
		t.Fatal(err)
	}
	r.m.settings.hooks.Workflows = wf
	return r
}

func TestAWorkflowLaunchesRunsWithTheDraftTask(t *testing.T) {
	r := workflowsRig(t)
	var started wfengine.RunRequest
	r.m.settings.hooks.WorkflowsRun.Start = func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
		started = req
		return wfengine.RunRecord{ID: "run-draft-1", WorkflowID: req.Graph.ID, WorkflowName: req.Graph.Name, Task: req.Task, Status: wfengine.RunRunning, Graph: req.Graph}, nil
	}
	tt := newTester(t, r.m)
	typeInComposer(t, tt, "add a cache")
	if err := tt.Click(locales.ComposerMoreTools()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	builtIns := r.m.builtInWorkflowGraphs()
	if len(builtIns) == 0 {
		t.Fatal("expected built-in workflow graphs")
	}
	target := builtIns[0]
	if err := tt.Click(target.Name); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !r.m.wfCanvas.open || started.Graph.ID != target.ID || started.Task != "add a cache" {
		t.Fatalf("started = (open=%v id=%q task=%q), want (true, %q, %q)", r.m.wfCanvas.open, started.Graph.ID, started.Task, target.ID, "add a cache")
	}
	if *r.m.draft("s-claude") != "" {
		t.Fatal("the draft stays after the workflow launched")
	}
}

func TestSettingsNoLongerShowsDuplicateLegacyWorkflowTemplatesSection(t *testing.T) {
	r := workflowsRig(t)
	tt := openSettingsPage(t, r)
	if tt.HasText(locales.WorkflowsTitle()) {
		t.Fatalf("settings should not render legacy duplicate workflow templates section: %q", tt.Texts())
	}
}

func TestAWorkflowNeedsATask(t *testing.T) {
	r := workflowsRig(t)
	tt := newTester(t, r.m)
	if err := tt.Click(locales.ComposerMoreTools()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	target := r.m.builtInWorkflowGraphs()[0]
	_ = tt.Click(target.Name)
	tt.Frame()
	if r.m.wfCanvas.open {
		t.Fatal("the workflow launched without a task")
	}
	if len(NewModel(newFakeCore()).allWorkflowGraphs("")) == 0 {
		t.Fatal("without settings the built-in DAG workflows should still be offered")
	}
}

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
	if m.wfCanvas.graph.Name != "First repository" {
		t.Fatalf("deep link opened %q", m.wfCanvas.graph.Name)
	}
	if g, ok := m.workflowGraphByKey("proj:check", second); !ok || g.Name != "Second repository" {
		t.Fatalf("composer in the second repository resolved %+v, %v", g, ok)
	}
	if g, ok := m.workflowGraphByKey("proj:check", ""); ok {
		t.Fatalf("composer without a project inherited %+v", g)
	}
	m.OpenWorkflowByID("proj:check", second, "")
	if m.wfCanvas.graph.Name != "Second repository" || m.wfCanvas.cwd != second {
		t.Fatalf("deep link opened %q in %q", m.wfCanvas.graph.Name, m.wfCanvas.cwd)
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

func TestQuickLaunchLeavesAnActiveGateRunning(t *testing.T) {
	m := workflowsRig(t).m
	m.OpenWorkflowCanvas()
	m.loadWorkflowGraph(gateRunGraph())
	m.wfCanvas.task = "first task"
	m.startWorkflowCanvas()
	if rt := m.wfRuntimeOf("gate"); rt == nil || rt.status != wfNodeWaitingGate {
		t.Fatalf("first workflow did not reach its gate: %+v", rt)
	}
	*m.draft("s-claude") = "second task"
	if err := m.launchWorkflowFromComposer("s-claude", m.builtInWorkflowGraphs()[0]); err == nil {
		t.Fatal("quick launch replaced the active run")
	}
	if rt := m.wfRuntimeOf("gate"); rt == nil || rt.status != wfNodeWaitingGate || m.wfCanvas.run.task != "first task" || *m.draft("s-claude") != "second task" {
		t.Fatalf("gate=%+v run task=%q draft=%q", rt, m.wfCanvas.run.task, *m.draft("s-claude"))
	}
	cwd := m.wfCanvas.cwd
	for _, link := range []struct{ id, dir string }{{"test:gate", cwd}, {"builtin:dev-loop", t.TempDir()}, {"", t.TempDir()}} {
		m.wfCanvas.open = false
		m.OpenWorkflowByID(link.id, link.dir, "replacement")
		if !m.wfCanvas.open || !m.wfCanvas.running || m.wfCanvas.graph.ID != "test:gate" || m.wfCanvas.cwd != cwd || m.wfCanvas.task != "first task" {
			t.Fatalf("deep link %+v changed active gate: graph=%q cwd=%q task=%q", link, m.wfCanvas.graph.ID, m.wfCanvas.cwd, m.wfCanvas.task)
		}
	}
}

func TestRefreshDoesNotDispatchNodesOwnedByTheHeadlessEngine(t *testing.T) {
	m := workflowsRig(t).m
	m.OpenWorkflowCanvas()
	m.loadWorkflowGraph(gateRunGraph())
	m.wfCanvas.task = "engine task"
	m.settings.hooks.WorkflowsRun.Start = func(context.Context, wfengine.RunRequest) (wfengine.RunRecord, error) {
		return wfengine.RunRecord{ID: "run", Status: wfengine.RunRunning}, nil
	}
	m.startWorkflowCanvas()
	m.Refresh()
	if !m.wfCanvas.running || m.wfRuntimeOf("gate").status != wfNodeIdle {
		t.Fatal("local refresh advanced or finished the headless run")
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

func TestAWorkflowLaunchesCanvasWithTheDraftTask(t *testing.T) {
	r := workflowsRig(t)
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
	if !r.m.wfCanvas.open || r.m.wfCanvas.graph.ID != target.ID || r.m.wfCanvas.task != "add a cache" {
		t.Fatalf("wfCanvas = (open=%v id=%q task=%q), want (true, %q, %q)", r.m.wfCanvas.open, r.m.wfCanvas.graph.ID, r.m.wfCanvas.task, target.ID, "add a cache")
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

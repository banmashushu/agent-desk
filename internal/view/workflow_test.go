package view

import (
	"path/filepath"
	"testing"
	"time"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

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

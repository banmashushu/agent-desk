package view

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

func TestWorkflowCanvasDeepLinkEdgeInspectorAndEngineHook(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	repoDir := t.TempDir()
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }

	var startedReq wfengine.RunRequest
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		WorkflowsRun: WorkflowsHook{
			Start: func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
				startedReq = req
				return wfengine.RunRecord{
					ID:           "run-test-1",
					WorkflowID:   req.Graph.ID,
					WorkflowName: req.Graph.Name,
					Status:       wfengine.RunDone,
					WorktreeDir:  filepath.Join(repoDir, ".wt"),
					Nodes: map[string]*wfengine.NodeState{
						"start": {NodeID: "start", Status: wfengine.NodeDone, Output: req.Task},
					},
					Graph: req.Graph,
				}, nil
			},
			Subscribe: func(func(wfengine.RunRecord)) func() { return func() {} },
		},
	})

	m.OpenWorkflowByID("ci-autofix", repoDir, "Fix failing Go tests")
	if !m.wfCanvas.open || m.wfCanvas.graph.ID != "builtin:ci-autofix" {
		t.Fatalf("expected builtin:ci-autofix loaded, got open=%v id=%q", m.wfCanvas.open, m.wfCanvas.graph.ID)
	}
	if m.wfCanvas.cwd != repoDir || m.wfCanvas.task != "Fix failing Go tests" {
		t.Fatalf("cwd=%q task=%q", m.wfCanvas.cwd, m.wfCanvas.task)
	}

	// Select the loop edge verify -> fix and verify Edge Inspector renders.
	m.wfCanvas.selectedEdge = wfEdgeKey("verify", "fix")
	tt := ui.NewTester(m.Root, 1400, 900)
	tt.Frame()
	if _, ok := tt.Find(locales.WfCanvasEdgeTitle()); !ok {
		t.Fatal("expected Connection Rules card when loop edge is selected")
	}

	// Starting the workflow delegates to headless workflow.Engine hook with Worktree=true.
	m.startWorkflowCanvas()
	if startedReq.Graph.ID != "builtin:ci-autofix" || !startedReq.Worktree {
		t.Fatalf("unexpected headless start req: %+v", startedReq)
	}
}

func TestGitHubModalCITabAutoFixAndPRAutoFill(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	core.sessions = []agent.Snapshot{
		{ID: "s1", Provider: agent.Claude, Cwd: "/repo", Title: "Main"},
	}
	core.ghCIRuns = []gitx.CIRun{
		{
			DatabaseID:   4242,
			Name:         "CI",
			WorkflowName: "Build & Test",
			HeadBranch:   "main",
			HeadSHA:      "deadbeef1234",
			Event:        "push",
			Status:       "completed",
			Conclusion:   "failure",
		},
	}
	core.prDraftTitle = "fix: stabilize CI tests"
	core.prDraftBody = "## Summary\n- fix: stabilize CI tests"

	var fixedRunID int64
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		WorkflowsRun: WorkflowsHook{
			TriggerCIFix: func(_ context.Context, _ string, _ string, runID int64, _ agent.Provider) (wfengine.RunRecord, error) {
				fixedRunID = runID
				return wfengine.RunRecord{ID: "run-ci-4242", Status: wfengine.RunRunning}, nil
			},
		},
	})
	m.Select("s1")
	m.OpenGitHub()
	m.github.tab = 2 // CI Runs tab

	tt := ui.NewTester(m.Root, 1280, 900)
	tt.Frame()

	if _, ok := tt.Find("Build & Test"); !ok {
		t.Fatal("expected failed CI run Build & Test in CI Runs tab")
	}
	if err := tt.Click(locales.GhCIAutoFix() + " #4242"); err != nil {
		t.Fatalf("click Auto-Fix CI: %v", err)
	}
	tt.Frame()
	if fixedRunID != 4242 {
		t.Fatalf("fixedRunID = %d, want 4242", fixedRunID)
	}

	// Verify PR modal Auto-fill from Diff populates title and body.
	m.openPRDialog(core.sessions[0])
	tt.Frame()
	if err := tt.Click(locales.PrAutoFill()); err != nil {
		t.Fatalf("click PR Auto-Fill: %v", err)
	}
	tt.Frame()
	if m.prDlg.title != "fix: stabilize CI tests" || m.prDlg.body == "" {
		t.Fatalf("prDlg after auto-fill = (%q, %q)", m.prDlg.title, m.prDlg.body)
	}
}

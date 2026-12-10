package desktop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	"agent-desk/internal/workflow"
)

type fakeCISource struct {
	runs []gitx.CIRun
	logs string
}

func (f fakeCISource) ListCIRuns(context.Context, string, string, int) ([]gitx.CIRun, error) {
	return f.runs, nil
}

func (f fakeCISource) FailedCILogs(context.Context, string, int64) (string, error) {
	return f.logs, nil
}

func TestDetectVerifyCommandAndCIAutoFixScheduler(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DetectVerifyCommand(dir); got != "go test ./..." {
		t.Fatalf("DetectVerifyCommand = %q, want go test ./...", got)
	}

	demo := app.NewDemo(time.Now)
	desk := app.NewDesk(demo, nil)

	var shellCalls atomic.Int32
	wfEng := workflow.NewEngine(workflow.EngineOptions{
		Agents: desk,
		Shell: func(_ context.Context, _, _ string, _ []string, onLine func(string)) int {
			if shellCalls.Add(1) == 1 {
				onLine("FAIL: TestCI")
				return 1
			}
			onLine("ok")
			return 0
		},
	})
	defer wfEng.Close()

	autoStore, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	job, err := autoStore.Upsert(config.Automation{
		Name:          "Auto-Fix Main CI",
		Trigger:       config.TriggerGitHubCIFailure,
		Branch:        "main",
		Provider:      agent.Claude,
		Cwd:           dir,
		VerifyCommand: "go test ./...",
		Worktree:      true,
		Enabled:       true,
	})
	if err != nil {
		t.Fatalf("Upsert CI automation: %v", err)
	}

	ciSrc := fakeCISource{
		runs: []gitx.CIRun{
			{
				DatabaseID:   9001,
				Name:         "CI",
				WorkflowName: "Go Test",
				HeadBranch:   "main",
				HeadSHA:      "1234567890",
				Status:       "completed",
				Conclusion:   "failure",
				URL:          "https://github.com/o/r/actions/runs/9001",
			},
		},
		logs: "--- FAIL: TestCI (0.01s)\n    expected 2, got 1",
	}
	sched := newAutomationScheduler(autoStore, desk, nil, nil, nil).withWorkflows(nil, wfEng, ciSrc)
	defer sched.waitWatchers()

	runID, err := sched.RunJob(context.Background(), job)
	if err != nil {
		t.Fatalf("RunJob(CI): %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	final, err := wfEng.Wait(ctx, runID)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if final.Status != workflow.RunDone {
		t.Fatalf("final status = %s (err=%q), want done", final.Status, final.Error)
	}
	if final.Nodes["verify"].Attempts != 2 || final.Nodes["fix"].Attempts != 2 {
		t.Fatalf("expected 2 loop iterations, got verify=%d fix=%d",
			final.Nodes["verify"].Attempts, final.Nodes["fix"].Attempts)
	}
	if !strings.Contains(final.Task, "TestCI") {
		t.Fatalf("expected CI logs in workflow task, got %q", final.Task)
	}
	// Verify LastCIRunID deduplication persisted.
	saved := autoStore.List()
	if len(saved) != 1 || saved[0].LastCIRunID != 9001 {
		t.Fatalf("expected LastCIRunID=9001 recorded, got %+v", saved)
	}
}

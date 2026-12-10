package view

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	"agent-desk/internal/tasks"
	wfengine "agent-desk/internal/workflow"
)

func TestTaskBoardWorkflowLaunchAndGitHubIssueImport(t *testing.T) {
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "s1", Title: "Main", Cwd: "/src/shop", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: time.Now()},
	})

	wfStore, err := config.OpenWorkflows(filepath.Join(t.TempDir(), "workflows.json"))
	if err != nil {
		t.Fatalf("OpenWorkflows: %v", err)
	}
	graph := config.WorkflowGraph{
		ID:   "wf-review",
		Name: "Code Review Pipeline",
		Nodes: []config.WorkflowNode{
			{ID: "n1", Kind: config.NodeAgent, Title: "Review", Provider: string(agent.Codex)},
		},
	}
	if _, err := wfStore.Save(graph); err != nil {
		t.Fatalf("wfStore.Save: %v", err)
	}

	taskStore, err := tasks.Open(filepath.Join(t.TempDir(), "tasks.json"))
	if err != nil {
		t.Fatalf("tasks.Open: %v", err)
	}

	cfgStore, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatalf("config.Open: %v", err)
	}

	var startedReq wfengine.RunRequest
	m := NewModel(core)
	m.post = func(fn func()) { fn() }
	m.background = func(fn func()) { fn() }
	m.SetTasksStore(taskStore)
	m.UseSettings(Settings{
		Store:     cfgStore,
		Locale:    func() string { return "en" },
		Workflows: wfStore,
		WorkflowsRun: WorkflowsHook{
			Start: func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
				startedReq = req
				return wfengine.RunRecord{
					ID:           "run-tb-1",
					WorkflowID:   req.Graph.ID,
					WorkflowName: req.Graph.Name,
					Title:        req.Title,
					Cwd:          req.Cwd,
					Status:       wfengine.RunRunning,
					StartedAt:    time.Now(),
				}, nil
			},
		},
	})

	// Bind a task to a workflow template and start it.
	saved, err := taskStore.Save(tasks.Task{
		Title:      "Audit checkout flow",
		ProjectDir: "/src/shop",
		WorkflowID: "wf-review",
		Worktree:   true,
		Status:     tasks.StatusTodo,
	})
	if err != nil {
		t.Fatalf("taskStore.Save: %v", err)
	}
	m.startBoardTask(saved)

	if startedReq.Graph.ID != "wf-review" || startedReq.Trigger != "task_board" || !startedReq.Worktree {
		t.Fatalf("unexpected workflow start req: %+v", startedReq)
	}
	got, ok := taskStore.ByID(saved.ID)
	if !ok {
		t.Fatal("task disappeared after start")
	}
	if got.WorkflowRunID != "run-tb-1" || got.Status != tasks.StatusInProgress {
		t.Fatalf("task after workflow launch = %+v, want WorkflowRunID=run-tb-1 Status=in_progress", got)
	}

	// Importing a GitHub Issue adds it once and rejects duplicate imports.
	issue := gitx.GitHubIssue{
		Number: 42,
		Title:  "Fix race in payment worker",
		Body:   "Steps to reproduce...",
		URL:    "https://github.com/acme/shop/issues/42",
	}
	snap := mustSnap(t, m, "s1")
	m.importIssueToTaskBoard(snap, issue)
	m.importIssueToTaskBoard(snap, issue) // duplicate should be ignored

	all := taskStore.List()
	var issueTasks []tasks.Task
	for _, tk := range all {
		if tk.IssueNumber == 42 {
			issueTasks = append(issueTasks, tk)
		}
	}
	if len(issueTasks) != 1 {
		t.Fatalf("expected exactly 1 imported task for issue #42, got %d (%+v)", len(issueTasks), issueTasks)
	}
	if !strings.Contains(issueTasks[0].Title, "#42") || !strings.Contains(issueTasks[0].Description, issue.URL) {
		t.Fatalf("unexpected imported task: %+v", issueTasks[0])
	}
}

func TestWorkflowRunHandoffToChatPrefillsDraftAndWorktree(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.post = func(fn func()) { fn() }
	m.background = func(fn func()) { fn() }

	run := wfengine.RunRecord{
		ID:           "run-99",
		Title:        "Refactor billing",
		WorkflowName: "Ship Feature",
		Task:         "Refactor billing module",
		Cwd:          "/src/shop",
		WorktreeDir:  "/wt/billing-99",
		Status:       wfengine.RunDone,
		Graph: config.WorkflowGraph{
			Nodes: []config.WorkflowNode{
				{ID: "n1", Kind: config.NodeAgent, Title: "Implement"},
			},
		},
		Nodes: map[string]*wfengine.NodeState{
			"n1": {NodeID: "n1", Status: wfengine.NodeDone, Output: "Implemented new invoice service"},
		},
	}

	m.handoffWorkflowRunToChat(run)

	s, ok := m.Selected()
	if !ok {
		t.Fatal("expected newly created chat session to be selected")
	}
	if s.Cwd != "/wt/billing-99" {
		t.Fatalf("handoff session cwd = %q, want /wt/billing-99", s.Cwd)
	}
	draft := *m.draft(s.ID)
	if !strings.Contains(draft, "Refactor billing") || !strings.Contains(draft, "Implemented new invoice service") {
		t.Fatalf("handoff draft missing run summary: %q", draft)
	}
}

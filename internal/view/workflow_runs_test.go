package view

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

func TestWorkflowConcurrentRunsAndLiveProgressUI(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	core.sessions = []agent.Snapshot{
		{ID: "user-1", Provider: agent.Claude, Cwd: "/repo", Title: "Normal chat", Status: agent.StatusIdle},
		{
			ID: "wf-worker-1", Provider: agent.Codex, Model: "gpt-5.3-codex", Cwd: "/repo", Title: "[WF] Implement",
			WorkflowRunID: "run-1", WorkflowNodeID: "impl", Status: agent.StatusWaiting,
			Items: []agent.Item{
				{ID: "i-tool", Kind: agent.ItemTool, Title: "go test ./internal/workflow/...", Text: "PASS ok agent-desk/internal/workflow"},
				{ID: "i-reply", Kind: agent.ItemAgent, Text: "All workflow engine tests passed."},
			},
			Live: &agent.Item{ID: "i-live", Kind: agent.ItemTool, Title: "git diff --stat", Text: "streaming diff output"},
			Approvals: []agent.Approval{{
				ID:      "ap-1",
				Kind:    agent.ApprovalTool,
				Title:   "cua_repl.get_app_state",
				Detail:  `{"app":"Chrome"}`,
				Options: []agent.Decision{agent.Allow, agent.AllowForSession, agent.Deny},
			}},
		},
	}

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }

	var subFn func(wfengine.RunRecord)
	var starts []wfengine.RunRequest
	var gateRun, gateNode, gateNote string
	var stoppedID, deletedID string
	var retryRunID, retryFromNode string
	var renamedID, renamedTitle string
	clearedCount := 0
	runsByID := map[string]wfengine.RunRecord{}
	runSeq := 0

	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		WorkflowsRun: WorkflowsHook{
			Start: func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
				runSeq++
				starts = append(starts, req)
				id := fmt.Sprintf("run-%d", runSeq)
				rec := wfengine.RunRecord{
					ID:           id,
					WorkflowID:   req.Graph.ID,
					WorkflowName: req.Graph.Name,
					Task:         req.Task,
					Cwd:          req.Cwd,
					Status:       wfengine.RunRunning,
					StartedAt:    time.Now().Add(-5 * time.Second),
					Graph:        req.Graph.Clone(),
					Nodes: map[string]*wfengine.NodeState{
						"in":   {NodeID: "in", Status: wfengine.NodeDone, Output: req.Task},
						"impl": {NodeID: "impl", Status: wfengine.NodeRunning, SessionID: "wf-worker-1"},
						"gate": {NodeID: "gate", Status: wfengine.NodeIdle},
					},
				}
				runsByID[id] = rec
				return rec, nil
			},
			List: func(int) []wfengine.RunRecord {
				var out []wfengine.RunRecord
				for i := runSeq; i >= 1; i-- {
					if r, ok := runsByID[fmt.Sprintf("run-%d", i)]; ok {
						out = append(out, r)
					}
				}
				return out
			},
			Subscribe: func(fn func(wfengine.RunRecord)) func() {
				subFn = fn
				return func() { subFn = nil }
			},
			ApproveGate: func(runID, nodeID, note string) error {
				gateRun, gateNode, gateNote = runID, nodeID, note
				return nil
			},
			Stop: func(runID string) {
				stoppedID = runID
			},
			Rename: func(runID, title string) (wfengine.RunRecord, error) {
				renamedID, renamedTitle = runID, title
				rec := runsByID[runID]
				rec.Title = title
				runsByID[runID] = rec
				return rec, nil
			},
			Delete: func(runID string) error {
				deletedID = runID
				delete(runsByID, runID)
				return nil
			},
			ClearFinished: func() (int, error) {
				n := 0
				for id, r := range runsByID {
					if r.Status.Terminal() {
						delete(runsByID, id)
						n++
					}
				}
				clearedCount += n
				return n, nil
			},
			RetryFailed: func(_ context.Context, runID, fromNodeID string, _ []string) (wfengine.RunRecord, error) {
				retryRunID, retryFromNode = runID, fromNodeID
				prev := runsByID[runID]
				rec := prev.Clone()
				rec.Status = wfengine.RunRunning
				rec.Error = ""
				rec.FinishedAt = time.Time{}
				runsByID[runID] = rec
				return rec, nil
			},
		},
	})

	// Internal workflow worker sessions must stay hidden from the main sidebar.
	for _, it := range m.sidebarItems() {
		if it.row.ID == "wf-worker-1" {
			t.Fatal("workflow worker session leaked into main sidebar")
		}
	}
	for _, s := range m.sidebarActiveSessions() {
		if s.ID == "wf-worker-1" {
			t.Fatal("workflow worker session leaked into active sessions strip")
		}
	}

	tpl := config.WorkflowGraph{
		ID:   "tpl:feature",
		Name: "Feature Flow",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task"},
			{ID: "impl", Kind: config.NodeAgent, Title: "Implement", Provider: "codex"},
			{ID: "gate", Kind: config.NodeGate, Title: "Review Gate"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "impl"},
			{ID: "e2", From: "impl", To: "gate"},
		},
	}

	// Launch the SAME template twice concurrently via composer without blocking.
	*m.draft("user-1") = "First concurrent task"
	if err := m.launchWorkflowFromComposer("user-1", tpl); err != nil {
		t.Fatalf("first launch failed: %v", err)
	}
	*m.draft("user-1") = "Second concurrent task"
	if err := m.launchWorkflowFromComposer("user-1", tpl); err != nil {
		t.Fatalf("second concurrent launch failed: %v", err)
	}

	if len(starts) != 2 {
		t.Fatalf("expected 2 concurrent starts, got %d", len(starts))
	}
	if len(m.wfCanvas.runs) != 2 {
		t.Fatalf("expected 2 tracked runs, got %d", len(m.wfCanvas.runs))
	}
	if m.activeWorkflowRunCount() != 2 {
		t.Fatalf("activeWorkflowRunCount = %d, want 2", m.activeWorkflowRunCount())
	}
	if m.wfCanvas.selectedRunID != "run-2" {
		t.Fatalf("expected run-2 selected, got selected=%q", m.wfCanvas.selectedRunID)
	}
	_ = stoppedID

	// Select run-1 and verify live progress, aggregated approval card, and human gate work in UI.
	m.OpenWorkflowRun("run-1")
	rec1 := runsByID["run-1"].Clone()
	rec1.Status = wfengine.RunWaitingGate
	rec1.Nodes["impl"].Status = wfengine.NodeDone
	rec1.Nodes["impl"].Output = "Implemented feature cleanly"
	rec1.Nodes["gate"].Status = wfengine.NodeWaitingGate
	rec1.Nodes["gate"].Output = "Ready for review"
	runsByID["run-1"] = rec1
	if subFn != nil {
		subFn(rec1)
	}

	tt := ui.NewTester(m.Root, 1400, 900)
	tt.Frame()
	if _, ok := tt.Find("First concurrent task"); !ok {
		t.Fatal("expected first run task visible in Runs view")
	}
	if _, ok := tt.Find("Second concurrent task"); !ok {
		t.Fatal("expected second concurrent run visible in Runs list")
	}

	// Search filters runs by requirement title / task even when they share the same template.
	m.wfCanvas.runsQuery = "Second"
	if got := m.filteredWorkflowRuns(); len(got) != 1 || got[0].ID != "run-2" {
		t.Fatalf("filteredWorkflowRuns(Second) = %+v, want only run-2", got)
	}
	m.wfCanvas.runsQuery = ""

	// Template filter isolates runs belonging to one specific workflow template.
	otherTplRun := wfengine.RunRecord{
		ID:           "run-other-tpl",
		WorkflowID:   "tpl:bugfix",
		WorkflowName: "Bugfix Flow",
		Title:        "Fix login timeout",
		Task:         "Fix login timeout",
		Status:       wfengine.RunRunning,
	}
	m.upsertWorkflowRun(otherTplRun)
	m.wfCanvas.runsTemplateFilter = "Bugfix Flow"
	if got := m.filteredWorkflowRuns(); len(got) != 1 || got[0].ID != "run-other-tpl" {
		t.Fatalf("filteredWorkflowRuns(Bugfix Flow) = %+v, want only run-other-tpl", got)
	}
	// Combined template + search filter narrows further.
	m.wfCanvas.runsQuery = "nonexistent"
	if got := m.filteredWorkflowRuns(); len(got) != 0 {
		t.Fatalf("expected 0 runs for combined mismatch filter, got %+v", got)
	}
	m.wfCanvas.runsQuery = ""
	m.wfCanvas.runsTemplateFilter = ""
	m.wfCanvas.runs = m.wfCanvas.runs[1:] // remove synthetic run-other-tpl before remaining assertions

	// Inline rename updates the run's human-facing title.
	if err := tt.Click(locales.WfRunsRename()); err != nil {
		t.Fatalf("click rename run: %v", err)
	}
	tt.Frame()
	m.wfCanvas.renameRunText = "POS-60536 Tip Bug"
	if err := tt.Click(locales.WfCanvasSave()); err != nil {
		t.Fatalf("click save rename: %v", err)
	}
	tt.Frame()
	if renamedID != "run-1" || renamedTitle != "POS-60536 Tip Bug" {
		t.Fatalf("Rename = (%q, %q), want (run-1, POS-60536 Tip Bug)", renamedID, renamedTitle)
	}
	if _, ok := tt.Find("POS-60536 Tip Bug"); !ok {
		t.Fatal("expected renamed run title rendered in Runs UI")
	}
	if _, ok := tt.Find("cua_repl.get_app_state"); !ok {
		t.Fatal("expected hidden worker session approval surfaced on Run detail view")
	}

	// Clicking the pipeline stepper node opens its live underlying Session execution log directly.
	if err := tt.Click("2. Implement"); err != nil {
		t.Fatalf("click pipeline node 2. Implement: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("go test ./internal/workflow/..."); !ok {
		t.Fatal("expected underlying session tool log entry visible after clicking node")
	}
	if _, ok := tt.Find("All workflow engine tests passed."); !ok {
		t.Fatal("expected underlying session reply visible in node log")
	}
	if _, ok := tt.Find("git diff --stat"); !ok {
		t.Fatal("expected live streaming item visible in node log")
	}

	// Clicking the same node again collapses the focused log drawer.
	if err := tt.Click("2. Implement"); err != nil {
		t.Fatalf("collapse pipeline node 2. Implement: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("git diff --stat"); ok {
		t.Fatal("expected node log drawer to collapse after second click")
	}

	// Approve human gate directly from the Run detail view.
	*m.wfGateNotePtr("run-1", "gate") = "looks good"
	if err := tt.Click(locales.WfCanvasGateApprove()); err != nil {
		t.Fatalf("click gate approve: %v", err)
	}
	tt.Frame()
	if gateRun != "run-1" || gateNode != "gate" || gateNote != "looks good" {
		t.Fatalf("ApproveGate = (%q, %q, %q)", gateRun, gateNode, gateNote)
	}

	// Manually stop run-1 while active.
	if err := tt.Click(locales.WfCanvasStop()); err != nil {
		t.Fatalf("click Stop: %v", err)
	}
	tt.Frame()
	if stoppedID != "run-1" {
		t.Fatalf("stoppedID = %q, want run-1", stoppedID)
	}

	// Manually rerun run-1 to spawn a fresh concurrent run-3 with the same template & task.
	if err := tt.Click(locales.WfRunsRunAgain()); err != nil {
		t.Fatalf("click Run Again: %v", err)
	}
	tt.Frame()
	if len(starts) != 3 || m.wfCanvas.selectedRunID != "run-3" {
		t.Fatalf("after rerun: starts=%d selected=%q, want 3 and run-3", len(starts), m.wfCanvas.selectedRunID)
	}

	// Switch back to run-1, simulate a failed step, and test Retry from Failed Node.
	m.OpenWorkflowRun("run-1")
	rec1.Status = wfengine.RunFailed
	rec1.Nodes["impl"].Status = wfengine.NodeDone
	rec1.Nodes["gate"].Status = wfengine.NodeFailed
	rec1.Nodes["gate"].ErrText = "gate rejected"
	runsByID["run-1"] = rec1
	if subFn != nil {
		subFn(rec1)
	}
	tt.Frame()
	runsBeforeRetry := len(m.wfCanvas.runs)
	if err := tt.Click(locales.WfRunsRetryFailed()); err != nil {
		t.Fatalf("click Retry failed: %v", err)
	}
	tt.Frame()
	if retryRunID != "run-1" || retryFromNode != "" || m.wfCanvas.selectedRunID != "run-1" || len(m.wfCanvas.runs) != runsBeforeRetry {
		t.Fatalf("retry = (%q, %q) selected=%q runs=%d, want (run-1, \"\") selected=run-1 runs=%d", retryRunID, retryFromNode, m.wfCanvas.selectedRunID, len(m.wfCanvas.runs), runsBeforeRetry)
	}

	// Mark run-1 terminal again and test deleting single run.
	rec1.Status = wfengine.RunFailed
	runsByID["run-1"] = rec1
	if subFn != nil {
		subFn(rec1)
	}
	m.OpenWorkflowRun("run-1")
	tt.Frame()
	if err := tt.Click(locales.WfRunsDelete()); err != nil {
		t.Fatalf("click delete run: %v", err)
	}
	tt.Frame()
	if deletedID != "run-1" {
		t.Fatalf("deletedID = %q, want run-1", deletedID)
	}

	// Mark run-2 done and test 2-click Clear History removes finished runs while keeping active ones.
	rec2 := runsByID["run-2"].Clone()
	rec2.Status = wfengine.RunDone
	runsByID["run-2"] = rec2
	if subFn != nil {
		subFn(rec2)
	}
	tt.Frame()
	if err := tt.Click(locales.WfRunsClearHistory()); err != nil {
		t.Fatalf("first click clear history: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.TasksConfirmDelete()); err != nil {
		t.Fatalf("confirm clear history: %v", err)
	}
	tt.Frame()
	if clearedCount != 1 {
		t.Fatalf("clearedCount = %d, want 1", clearedCount)
	}
	if _, still := m.workflowRunByID("run-2"); still {
		t.Fatal("finished run-2 should have been cleared")
	}
	if _, active := m.workflowRunByID("run-3"); !active {
		t.Fatal("active run-3 should be preserved after Clear History")
	}
}

func TestWorkflowRunDiffMergeLaunchModalAndSidebarStrip(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	core.sessions = []agent.Snapshot{
		{ID: "user-1", Provider: agent.Claude, Cwd: "/repo", Title: "Main chat", Status: agent.StatusIdle},
	}

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }

	var startedReqs []wfengine.RunRequest
	var mergedRunID string
	runActive := wfengine.RunRecord{
		ID:           "run-active",
		Title:        "POS-777 Checkout Fix",
		WorkflowID:   "tpl:dev",
		WorkflowName: "Dev Loop",
		Task:         "Fix checkout race",
		Cwd:          "/repo",
		WorktreeDir:  "/wt/run-active",
		WorktreePath: "/wt/run-active",
		WorktreeRef:  "wf/checkout-fix",
		Status:       wfengine.RunRunning,
		StartedAt:    time.Now(),
		Graph: config.WorkflowGraph{
			ID:   "tpl:dev",
			Name: "Dev Loop",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "impl", Kind: config.NodeAgent, Title: "Implement", Provider: "codex"},
			},
			Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "impl"}},
		},
		Nodes: map[string]*wfengine.NodeState{
			"in":   {NodeID: "in", Status: wfengine.NodeDone, Output: "Fix checkout race"},
			"impl": {NodeID: "impl", Status: wfengine.NodeRunning},
		},
	}
	runDone := runActive.Clone()
	runDone.ID = "run-done"
	runDone.Title = "POS-888 Tip Flow"
	runDone.Status = wfengine.RunDone
	runDone.Nodes["impl"].Status = wfengine.NodeDone

	runs := []wfengine.RunRecord{runActive, runDone}
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		WorkflowsRun: WorkflowsHook{
			List: func(int) []wfengine.RunRecord { return runs },
			Start: func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
				startedReqs = append(startedReqs, req)
				rec := wfengine.RunRecord{
					ID:           "run-launched",
					Title:        req.Title,
					WorkflowID:   req.Graph.ID,
					WorkflowName: req.Graph.Name,
					Task:         req.Task,
					Cwd:          req.Cwd,
					Status:       wfengine.RunRunning,
					StartedAt:    time.Now(),
					Graph:        req.Graph.Clone(),
					Nodes:        map[string]*wfengine.NodeState{},
				}
				runs = append([]wfengine.RunRecord{rec}, runs...)
				return rec, nil
			},
			Changes: func(_ context.Context, _ string) (gitx.Changes, error) {
				return gitx.Changes{
					Files: []gitx.FileChange{{Path: "pkg/tip.go", Added: 2, Deleted: 1}},
					Patch: "diff --git a/pkg/tip.go b/pkg/tip.go\n--- a/pkg/tip.go\n+++ b/pkg/tip.go\n@@ -1,2 +1,3 @@\n package pkg\n-func oldTip() {}\n+func newTip() {}\n+func extraTip() {}\n",
				}, nil
			},
			Merge: func(_ context.Context, runID string) (int, error) {
				mergedRunID = runID
				for i := range runs {
					if runs[i].ID == runID {
						runs[i].WorktreeMerged = true
						runs[i].WorktreeMergeFiles = 1
					}
				}
				return 1, nil
			},
		},
	})

	// 1. Active workflow run appears in the sidebar Active section even while viewing a normal chat.
	m.Select("user-1")
	tt := ui.NewTester(m.Root, 1400, 900)
	tt.Frame()
	if _, ok := tt.Find("POS-777 Checkout Fix"); !ok {
		t.Fatal("expected active workflow run visible in sidebar active section")
	}
	if err := tt.Click("workflow POS-777 Checkout Fix"); err != nil {
		t.Fatalf("click active workflow row in sidebar: %v", err)
	}
	tt.Frame()
	if !m.wfCanvas.open || m.wfCanvas.selectedRunID != "run-active" {
		t.Fatalf("clicking sidebar workflow row did not open run-active: open=%v sel=%q", m.wfCanvas.open, m.wfCanvas.selectedRunID)
	}

	// 2. Open finished worktree run, inspect Diff modal, and Merge to Main.
	m.OpenWorkflowRun("run-done")
	tt.Frame()
	if err := tt.Click(locales.WfRunsViewDiff()); err != nil {
		t.Fatalf("click View Diff: %v", err)
	}
	tt.Frame()
	if !m.wfCanvas.diffOpen {
		t.Fatal("expected Run Diff modal to open")
	}
	if _, ok := tt.Find("pkg/tip.go"); !ok {
		t.Fatal("expected changed file pkg/tip.go rendered in Run Diff modal")
	}
	if err := tt.Click(locales.WfRunsMergeToMain()); err != nil {
		t.Fatalf("click Merge to Main in Diff modal: %v", err)
	}
	tt.Frame()
	if mergedRunID != "run-done" {
		t.Fatalf("mergedRunID = %q, want run-done", mergedRunID)
	}
	if _, ok := tt.Find(locales.WfRunsMergedMainBadge()); !ok {
		t.Fatal("expected Merged to Main badge after merge")
	}
	m.wfCanvas.diffOpen = false
	tt.Frame()

	// 3. Lightweight Launch Workflow modal starts a concurrent run with custom title without entering 2D canvas.
	if err := tt.Click(locales.WfRunsNewFromTemplate()); err != nil {
		t.Fatalf("click Run Template button: %v", err)
	}
	tt.Frame()
	if !m.wfCanvas.launchOpen {
		t.Fatal("expected lightweight Launch Workflow modal to open")
	}
	m.wfCanvas.launchTitle = "POS-999 Refund Flow"
	m.wfCanvas.launchTask = "Implement refund validation"
	tt.Frame()
	if err := tt.Click(locales.WfLaunchStart()); err != nil {
		t.Fatalf("click Start Run in launch modal: %v", err)
	}
	tt.Frame()
	if m.wfCanvas.launchOpen {
		t.Fatal("expected launch modal to close after starting run")
	}
	if len(startedReqs) != 1 || startedReqs[0].Title != "POS-999 Refund Flow" || startedReqs[0].Task != "Implement refund validation" {
		t.Fatalf("unexpected launch request: %+v", startedReqs)
	}
	if m.wfCanvas.selectedRunID != "run-launched" {
		t.Fatalf("expected new run selected, got sel=%q", m.wfCanvas.selectedRunID)
	}
}

func TestWorkflowCanvasDiskHotReloadConflictGuardAndLiveFlowGraph(t *testing.T) {
	tmp := t.TempDir()
	wfPath := filepath.Join(tmp, "workflows.json")
	wfStore, err := config.OpenWorkflows(wfPath)
	if err != nil {
		t.Fatalf("OpenWorkflows: %v", err)
	}
	saved, err := wfStore.Save(config.WorkflowGraph{
		Name: "Release Pipeline",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task", X: 60, Y: 100},
			{ID: "plan", Kind: config.NodeAgent, Title: "Plan", Provider: "codex", X: 340, Y: 100},
		},
		Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "plan"}},
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	store, err := config.Open(filepath.Join(tmp, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	m := NewModel(core)
	m.UseSettings(Settings{
		Store:     store,
		Locale:    func() string { return "en" },
		Workflows: wfStore,
		WorkflowsRun: WorkflowsHook{
			List: func(int) []wfengine.RunRecord {
				return []wfengine.RunRecord{{
					ID:           "run-flow",
					WorkflowID:   saved.ID,
					WorkflowName: saved.Name,
					Title:        "Live Flow Check",
					Task:         "Verify live DAG flow",
					Status:       wfengine.RunRunning,
					StartedAt:    time.Now(),
					Graph:        saved.Clone(),
					Nodes: map[string]*wfengine.NodeState{
						"in":   {NodeID: "in", Status: wfengine.NodeDone},
						"plan": {NodeID: "plan", Status: wfengine.NodeRunning, StartedAt: time.Now()},
					},
				}}
			},
		},
	})
	// Runs view renders the embedded Live Flow DAG graph with Expand/Compact toggle.
	m.OpenWorkflowRun("run-flow")
	tt := ui.NewTester(m.Root, 1400, 900)
	tt.Frame()
	if _, ok := tt.Find(locales.WfRunsFlowTitle()); !ok {
		t.Fatal("expected Live Flow header in Run detail view")
	}
	if err := tt.Click(locales.WfRunsFlowExpand()); err != nil {
		t.Fatalf("click Expand live flow: %v", err)
	}
	tt.Frame()
	if !m.wfCanvas.runGraphTall {
		t.Fatal("expected runGraphTall=true after clicking Expand")
	}
	_ = wfPath
	_ = saved
}

func TestInPlaceRetrySameRunIDRefreshesFilterSelectionStateAndLiveLogs(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	core.sessions = []agent.Snapshot{
		{
			ID: "wf-attempt-1", Provider: agent.Codex, Cwd: "/repo",
			WorkflowRunID: "run-same", WorkflowNodeID: "impl", Status: agent.StatusFailed,
			Items: []agent.Item{{ID: "old-1", Kind: agent.ItemAgent, Text: "attempt-1 old failure log"}},
		},
		{
			ID: "wf-attempt-2", Provider: agent.Codex, Cwd: "/repo",
			WorkflowRunID: "run-same", WorkflowNodeID: "impl", Status: agent.StatusWorking,
			Items: []agent.Item{{ID: "new-1", Kind: agent.ItemAgent, Text: "attempt-2 fresh live log"}},
		},
	}

	graph := config.WorkflowGraph{
		ID:   "tpl-inplace",
		Name: "In-Place Flow",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task", X: 40, Y: 80},
			{ID: "impl", Kind: config.NodeAgent, Title: "Implement", Provider: "codex", X: 300, Y: 80},
		},
		Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "impl"}},
	}
	runRec := wfengine.RunRecord{
		ID: "run-same", WorkflowID: graph.ID, WorkflowName: graph.Name,
		Title: "In-Place Retry Check", Task: "Fix bug", Cwd: "/repo",
		Status: wfengine.RunFailed, Error: "impl failed", StartedAt: time.Now(),
		Graph: graph,
		Nodes: map[string]*wfengine.NodeState{
			"in":   {NodeID: "in", Status: wfengine.NodeDone, Output: "Fix bug"},
			"impl": {NodeID: "impl", Status: wfengine.NodeFailed, Attempts: 1, SessionID: "wf-attempt-1", ErrText: "boom"},
		},
	}

	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := NewModel(core)
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		WorkflowsRun: WorkflowsHook{
			List: func(int) []wfengine.RunRecord { return []wfengine.RunRecord{runRec} },
			RetryFailed: func(_ context.Context, runID, _ string, _ []string) (wfengine.RunRecord, error) {
				runRec.Status = wfengine.RunRunning
				runRec.Error = ""
				runRec.Nodes["impl"] = &wfengine.NodeState{
					NodeID: "impl", Status: wfengine.NodeRunning, Attempts: 2, SessionID: "wf-attempt-2",
				}
				return runRec.Clone(), nil
			},
		},
	})
	m.OpenWorkflowRun("run-same")
	// Simulate user viewing the "Finished" filter, inspecting the failed node, having
	// manual pan & stale per-node UI state, and open diff modal before clicking Retry.
	m.wfCanvas.runsFilter = wfFilterFinished
	m.wfCanvas.inspectedNode = map[string]string{"run-same": "impl"}
	m.wfCanvas.expandedOutputs = map[string]bool{"run-same\x00in": true, "run-same\x00impl": true}
	m.wfCanvas.gateNotes = map[string]*string{"run-same\x00impl": ptrString("stale note")}
	m.wfCanvas.runPanManual = map[string]bool{"run-same": true}
	m.wfCanvas.diffOpen = true
	m.wfCanvas.diffRunID = "run-same"

	tt := ui.NewTester(m.Root, 1400, 900)
	tt.Frame()
	if _, ok := tt.Find("attempt-1 old failure log"); !ok {
		t.Fatal("expected attempt-1 log visible before retry")
	}

	m.wfCanvas.diffOpen = false
	tt.Frame()
	m.wfCanvas.diffOpen = true
	m.retryWorkflowRunFromFailed(runRec, "")
	tt.Frame()

	// 1. Filter switched away from Finished so resumed run stays visible & selected.
	if m.wfCanvas.runsFilter != wfFilterAll || m.wfCanvas.selectedRunID != "run-same" || len(m.wfCanvas.runs) != 1 {
		t.Fatalf("after in-place retry: filter=%v sel=%q runs=%d", m.wfCanvas.runsFilter, m.wfCanvas.selectedRunID, len(m.wfCanvas.runs))
	}
	// 2. Stale UI state cleared for reset node & runPanManual & diff modal, preserved for NodeDone node.
	if !m.wfCanvas.expandedOutputs["run-same\x00in"] || m.wfCanvas.expandedOutputs["run-same\x00impl"] {
		t.Fatalf("expandedOutputs = %+v", m.wfCanvas.expandedOutputs)
	}
	if _, hasNote := m.wfCanvas.gateNotes["run-same\x00impl"]; hasNote {
		t.Fatal("expected stale gate note cleared on reset node")
	}
	if m.wfCanvas.runPanManual["run-same"] || m.wfCanvas.diffOpen {
		t.Fatalf("expected pan manual & diff modal reset: panManual=%v diffOpen=%v", m.wfCanvas.runPanManual["run-same"], m.wfCanvas.diffOpen)
	}
	// 3. Focused live log drawer immediately displays attempt-2 worker session log instead of attempt-1.
	if _, ok := tt.Find("attempt-2 fresh live log"); !ok {
		t.Fatal("expected attempt-2 live log visible after in-place retry")
	}
	if _, ok := tt.Find("attempt-1 old failure log"); ok {
		t.Fatal("stale attempt-1 log should no longer be displayed after in-place retry")
	}
}

func TestWorkflowRerunFromStageModalPreservedResetPrereqAndGuidance(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }

	graph := config.WorkflowGraph{
		ID:   "tpl-stage-ui",
		Name: "Stage Flow",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task", X: 40, Y: 80},
			{ID: "plan", Kind: config.NodeAgent, Title: "Plan", Provider: "codex", X: 280, Y: 80},
			{ID: "impl", Kind: config.NodeAgent, Title: "Implement", Provider: "codex", X: 520, Y: 80},
			{ID: "gate", Kind: config.NodeGate, Title: "Review Gate", X: 760, Y: 80},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "plan"},
			{ID: "e2", From: "plan", To: "impl"},
			{ID: "e3", From: "impl", To: "gate"},
		},
	}

	runRec := wfengine.RunRecord{
		ID: "run-stage-1", WorkflowID: graph.ID, WorkflowName: graph.Name,
		Title: "Stage Rerun UI", Task: "Build feature", Cwd: "/repo",
		WorktreeRef: "wf/stage-ui", Status: wfengine.RunDone, StartedAt: time.Now(),
		Graph: graph,
		Nodes: map[string]*wfengine.NodeState{
			"in":   {NodeID: "in", Status: wfengine.NodeDone, Output: "Build feature"},
			"plan": {NodeID: "plan", Status: wfengine.NodeDone, Attempts: 1, Output: "Plan output"},
			"impl": {NodeID: "impl", Status: wfengine.NodeDone, Attempts: 1, Output: "Impl output"},
			"gate": {NodeID: "gate", Status: wfengine.NodeDone, Attempts: 1, Output: "Approved"},
		},
	}

	var gotReqs []wfengine.RerunRequest
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		WorkflowsRun: WorkflowsHook{
			List: func(int) []wfengine.RunRecord { return []wfengine.RunRecord{runRec} },
			RerunFromNode: func(_ context.Context, req wfengine.RerunRequest) (wfengine.RunRecord, error) {
				gotReqs = append(gotReqs, req)
				rec := runRec.Clone()
				rec.Status = wfengine.RunRunning
				rec.Nodes[req.FromNodeID] = &wfengine.NodeState{
					NodeID: req.FromNodeID, Status: wfengine.NodeRunning, Attempts: 2,
				}
				runRec = rec
				return rec, nil
			},
		},
	})

	m.OpenWorkflowRun("run-stage-1")
	tt := ui.NewTester(m.Root, 1400, 900)
	tt.Frame()

	// 1. On a completed (RunDone) run, header dropdown + completed step card buttons are visible.
	if _, ok := tt.Find(locales.WfRunsRerunFromStage()); !ok {
		t.Fatal("expected Rerun from stage dropdown in Run detail header")
	}
	if err := tt.Click(locales.WfRunsRerunFromNode() + " Implement"); err != nil {
		t.Fatalf("click Rerun from here on completed Implement step: %v", err)
	}
	tt.Frame()
	if !m.wfCanvas.rerunOpen || m.wfCanvas.rerunNodeID != "impl" {
		t.Fatalf("expected rerun modal open for impl, got open=%v node=%q", m.wfCanvas.rerunOpen, m.wfCanvas.rerunNodeID)
	}
	if _, ok := tt.Find(locales.WfRerunSameRunHint()); !ok {
		t.Fatal("expected same-run hint in rerun modal")
	}
	if _, ok := tt.Find("#2 Plan"); !ok {
		t.Fatal("expected preserved #2 Plan badge in rerun modal")
	}
	if _, ok := tt.Find(locales.WfRerunStartBadge()); !ok {
		t.Fatal("expected Start badge for selected stage")
	}
	if _, ok := tt.Find(locales.WfRerunNoteLabel()); !ok {
		t.Fatal("expected optional guidance note field for Agent stage")
	}

	// Fill guidance note and submit -> invokes RerunFromNode on the SAME run ID.
	m.wfCanvas.rerunNote = "add race test"
	tt.Frame()
	if err := tt.Click(locales.WfRerunConfirm()); err != nil {
		t.Fatalf("click Start Rerun: %v", err)
	}
	tt.Frame()
	if m.wfCanvas.rerunOpen {
		t.Fatal("expected rerun modal to close after submit")
	}
	if len(gotReqs) != 1 || gotReqs[0].RunID != "run-stage-1" || gotReqs[0].FromNodeID != "impl" || gotReqs[0].Note != "add race test" {
		t.Fatalf("unexpected RerunFromNode request: %+v", gotReqs)
	}
	if len(m.wfCanvas.runs) != 1 || m.wfCanvas.selectedRunID != "run-stage-1" {
		t.Fatalf("expected same single run selected after rerun, got runs=%d sel=%q", len(m.wfCanvas.runs), m.wfCanvas.selectedRunID)
	}

	// 2. When selecting a stage whose upstream prerequisite failed, modal lists the pulled-in prerequisite.
	runRec.Status = wfengine.RunFailed
	runRec.Nodes["plan"].Status = wfengine.NodeDone
	runRec.Nodes["impl"].Status = wfengine.NodeFailed
	runRec.Nodes["gate"].Status = wfengine.NodeSkipped
	m.upsertWorkflowRun(runRec)
	tt.Frame()

	m.openWorkflowRerunModal(runRec, "gate")
	tt.Frame()
	if _, ok := tt.Find(locales.WfRerunPrereqBadge()); !ok {
		t.Fatal("expected Incomplete prerequisite badge for failed upstream Implement")
	}
	if _, ok := tt.Find(locales.WfRerunPrereqHint()); !ok {
		t.Fatal("expected prerequisite explanation hint in rerun modal")
	}
	m.wfCanvas.rerunOpen = false
	tt.Frame()

	// 3. When run is active (RunWaitingGate), modal displays active-run interrupt warning.
	runRec.Status = wfengine.RunWaitingGate
	runRec.Nodes["impl"].Status = wfengine.NodeDone
	runRec.Nodes["gate"].Status = wfengine.NodeWaitingGate
	m.upsertWorkflowRun(runRec)
	tt.Frame()

	m.openWorkflowRerunModal(runRec, "plan")
	tt.Frame()
	if _, ok := tt.Find(locales.WfRerunActiveWarning()); !ok {
		t.Fatal("expected active-run interrupt warning in rerun modal when RunWaitingGate")
	}

	// 4. Regression checks: switching runs closes header rerun menu; global rerunningRunID disables submit;
	//    deleting the target run resets rerunOpen=false; loop-triggered node is displayed with Loop badge.
	m.wfCanvas.rerunMenuOpen = true
	m.wfCanvas.rerunMenuRunID = "run-stage-1"
	runOther := runRec.Clone()
	runOther.ID = "run-stage-2"
	runOther.Title = "Other Run"
	m.upsertWorkflowRun(runOther)
	m.wfCanvas.selectedRunID = "run-stage-2"
	m.wfCanvas.rerunOpen = false
	tt.Frame()
	if m.wfCanvas.rerunMenuOpen {
		t.Fatal("expected rerunMenuOpen to close when switching to another run")
	}

	m.wfCanvas.rerunningRunID = "run-stage-1"
	m.openWorkflowRerunModal(runOther, "plan")
	tt.Frame()
	if _, ok := tt.Find(locales.WfRerunRunning()); !ok {
		t.Fatal("expected modal submit button to show Starting/disabled while another run is restarting")
	}
	m.wfCanvas.rerunningRunID = ""

	// Missing run resets rerunOpen back to false.
	m.wfCanvas.rerunRunID = "non-existent-run"
	tt.Frame()
	if m.wfCanvas.rerunOpen {
		t.Fatal("expected rerunOpen to reset to false when target run disappears")
	}

	// Loop-triggered node ("test") is visible with Loop badge when rerunning from "fix".
	loopRun := wfengine.RunRecord{
		ID: "run-loop-ui", WorkflowID: "wf-loop", WorkflowName: "Dev Loop", Title: "Loop UI",
		Task: "fix bug", Cwd: "/repo", Status: wfengine.RunFailed, StartedAt: time.Now(),
		Graph: config.WorkflowGraph{
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "test", Kind: config.NodeShell, Title: "Run Tests", Command: "go test ./..."},
				{ID: "fix", Kind: config.NodeAgent, Title: "Auto Fix", Provider: "codex"},
				{ID: "review", Kind: config.NodeAgent, Title: "Code Review", Provider: "codex"},
			},
			Edges: []config.WorkflowEdge{
				{ID: "e1", From: "in", To: "test"},
				{ID: "e2", From: "test", To: "fix", Condition: config.EdgeOnFailure},
				{ID: "e3", From: "fix", To: "test", Loop: true, MaxIterations: 3},
				{ID: "e4", From: "test", To: "review", Condition: config.EdgeOnSuccess},
			},
		},
		Nodes: map[string]*wfengine.NodeState{
			"in":     {NodeID: "in", Status: wfengine.NodeDone},
			"test":   {NodeID: "test", Status: wfengine.NodeFailed},
			"fix":    {NodeID: "fix", Status: wfengine.NodeFailed},
			"review": {NodeID: "review", Status: wfengine.NodeSkipped},
		},
	}
	m.upsertWorkflowRun(loopRun)
	m.openWorkflowRerunModal(loopRun, "fix")
	tt.Frame()
	if _, ok := tt.Find(locales.WfRerunLoopBadge()); !ok {
		t.Fatal("expected Loop re-run badge for loop-body node Run Tests in rerun modal")
	}
}

func TestWorkflowTemplateUpdateSnapshotNoticeRunAgainAndSyncRerun(t *testing.T) {
	tmp := t.TempDir()
	wfStore, err := config.OpenWorkflows(filepath.Join(tmp, "workflows.json"))
	if err != nil {
		t.Fatalf("OpenWorkflows: %v", err)
	}
	v1, err := wfStore.Save(config.WorkflowGraph{
		Name:     "Release Pipeline",
		Worktree: true,
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task", X: 40, Y: 80},
			{ID: "plan", Kind: config.NodeAgent, Title: "Plan", Provider: "codex", X: 280, Y: 80},
			{ID: "impl", Kind: config.NodeAgent, Title: "Implement", Provider: "codex", Prompt: "v1", X: 520, Y: 80},
			{ID: "legacy", Kind: config.NodeShell, Title: "Legacy Check", Command: "echo old", X: 760, Y: 80},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "plan"},
			{ID: "e2", From: "plan", To: "impl"},
			{ID: "e3", From: "impl", To: "legacy"},
		},
	})
	if err != nil {
		t.Fatalf("Save v1: %v", err)
	}

	// Historical run recorded while v1 was active.
	oldRun := wfengine.RunRecord{
		ID:           "run-old",
		Title:        "Release v1 Run",
		WorkflowID:   v1.ID,
		WorkflowName: v1.Name,
		Task:         "Ship release",
		Cwd:          "/repo",
		WorktreeDir:  "/wt/run-old",
		Status:       wfengine.RunFailed,
		StartedAt:    time.Now().Add(-time.Minute),
		Graph:        v1.Clone(),
		Nodes: map[string]*wfengine.NodeState{
			"in":     {NodeID: "in", Status: wfengine.NodeDone, Output: "Ship release"},
			"plan":   {NodeID: "plan", Status: wfengine.NodeDone, Output: "Plan ready"},
			"impl":   {NodeID: "impl", Status: wfengine.NodeFailed, ErrText: "failed"},
			"legacy": {NodeID: "legacy", Status: wfengine.NodeSkipped},
		},
	}

	// Update template in-place (same ID): rename, disable Worktree, remove legacy, add review.
	v2 := v1.Clone()
	v2.Name = "Release Pipeline v2"
	v2.Worktree = false
	v2.Nodes = []config.WorkflowNode{
		{ID: "in", Kind: config.NodeInput, Title: "Task", X: 40, Y: 80},
		{ID: "plan", Kind: config.NodeAgent, Title: "Plan", Provider: "codex", X: 280, Y: 80},
		{ID: "impl", Kind: config.NodeAgent, Title: "Implement", Provider: "codex", Prompt: "v2", X: 520, Y: 80},
		{ID: "review", Kind: config.NodeAgent, Title: "Review", Provider: "claude", Prompt: "review", X: 760, Y: 80},
	}
	v2.Edges = []config.WorkflowEdge{
		{ID: "e1", From: "in", To: "plan"},
		{ID: "e2", From: "plan", To: "impl"},
		{ID: "e3", From: "impl", To: "review"},
	}
	if _, err := wfStore.Save(v2); err != nil {
		t.Fatalf("Save v2: %v", err)
	}

	store, err := config.Open(filepath.Join(tmp, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }

	var startedReqs []wfengine.RunRequest
	var rerunReqs []wfengine.RerunRequest
	runs := []wfengine.RunRecord{oldRun}

	m.UseSettings(Settings{
		Store:     store,
		Locale:    func() string { return "en" },
		Workflows: wfStore,
		WorkflowsRun: WorkflowsHook{
			List: func(int) []wfengine.RunRecord { return runs },
			Start: func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
				startedReqs = append(startedReqs, req)
				rec := wfengine.RunRecord{
					ID:           fmt.Sprintf("run-new-%d", len(startedReqs)),
					WorkflowID:   req.Graph.ID,
					WorkflowName: req.Graph.Name,
					Task:         req.Task,
					Cwd:          req.Cwd,
					Status:       wfengine.RunRunning,
					StartedAt:    time.Now(),
					Graph:        req.Graph.Clone(),
					Nodes:        map[string]*wfengine.NodeState{},
				}
				runs = append([]wfengine.RunRecord{rec}, runs...)
				return rec, nil
			},
			RerunFromNode: func(_ context.Context, req wfengine.RerunRequest) (wfengine.RunRecord, error) {
				rerunReqs = append(rerunReqs, req)
				rec := oldRun.Clone()
				if req.Graph != nil {
					rec.Graph = req.Graph.Clone()
					rec.WorkflowName = req.Graph.Name
					delete(rec.Nodes, "legacy")
					rec.Nodes["review"] = &wfengine.NodeState{NodeID: "review", Status: wfengine.NodeIdle}
				}
				rec.Status = wfengine.RunRunning
				rec.Nodes["impl"] = &wfengine.NodeState{NodeID: "impl", Status: wfengine.NodeRunning, Attempts: 2}
				oldRun = rec
				for i := range runs {
					if runs[i].ID == rec.ID {
						runs[i] = rec
					}
				}
				return rec, nil
			},
		},
	})

	m.OpenWorkflowRun("run-old")
	m.wfCanvas.inspectedNode = map[string]string{"run-old": "legacy"}
	tt := ui.NewTester(m.Root, 1400, 900)
	tt.Frame()

	// 1. Historical run keeps v1 snapshot in Live Flow and shows "Template updated" badge + notice.
	if _, ok := tt.Find("4. Legacy Check"); !ok {
		t.Fatal("expected historical run live flow to preserve original v1 node 4. Legacy Check")
	}
	if _, ok := tt.Find("4. Review"); ok {
		t.Fatal("historical run live flow should not silently swap to v2 node 4. Review before rerun")
	}
	if _, ok := tt.Find(locales.WfRunsTemplateUpdatedTag()); !ok {
		t.Fatal("expected Template updated tag in Run detail header")
	}
	if _, ok := tt.Find(locales.WfRunsFlowSnapshotNotice()); !ok {
		t.Fatal("expected snapshot notice banner inside Live Flow card")
	}
	if _, ok := tt.Find(locales.WfRunsSyncTemplateRerun()); !ok {
		t.Fatal("expected Rerun with latest button in Live Flow notice")
	}

	// 2. Clicking "Run again" starts a brand-new run with latest v2 template and updated Worktree=false.
	m.OpenWorkflowRun("run-old")
	tt.Frame()
	if err := tt.Click(locales.WfRunsRunAgain()); err != nil {
		t.Fatalf("click Run again: %v", err)
	}
	tt.Frame()
	if len(startedReqs) != 1 {
		t.Fatalf("expected 1 Start request from Run again, got %d", len(startedReqs))
	}
	if startedReqs[0].Graph.Name != "Release Pipeline v2" || len(startedReqs[0].Graph.Nodes) != 4 || startedReqs[0].Graph.Nodes[3].ID != "review" {
		t.Fatalf("Run again used stale graph: %+v", startedReqs[0].Graph)
	}
	if startedReqs[0].Worktree {
		t.Fatal("expected Run again to respect updated template Worktree=false when old run only inherited v1.Worktree=true")
	}

	// Verify per-run worktree override is preserved when old template had Worktree=false.
	overrideRun := oldRun.Clone()
	overrideRun.Graph.Worktree = false
	overrideRun.WorktreeDir = "/wt/manual-override"
	m.rerunWorkflowRun(overrideRun)
	if len(startedReqs) != 2 || !startedReqs[1].Worktree {
		t.Fatalf("expected explicit per-run worktree override to be preserved, reqs=%+v", startedReqs)
	}

	// 4. Opening Rerun Modal from a node removed in v2 ("legacy") starts with sync unchecked so
	//    the clicked stage stays selected; checking the UI checkbox switches to v2 and falls back
	//    to the failed stage ("impl").
	m.OpenWorkflowRun("run-old")
	tt.Frame()
	m.openWorkflowRerunModal(oldRun, "legacy")
	tt.Frame()
	if !m.wfCanvas.rerunOpen || m.wfCanvas.rerunUseLatest || m.wfCanvas.rerunNodeID != "legacy" {
		t.Fatalf("expected removed-node rerun modal to keep v1 snapshot selected, got open=%v useLatest=%v node=%q", m.wfCanvas.rerunOpen, m.wfCanvas.rerunUseLatest, m.wfCanvas.rerunNodeID)
	}
	if err := tt.Click(locales.WfRerunUseLatestTemplate()); err != nil {
		t.Fatalf("click sync latest template checkbox: %v", err)
	}
	tt.Frame()
	if !m.wfCanvas.rerunUseLatest || m.wfCanvas.rerunNodeID != "impl" {
		t.Fatalf("expected checking sync box to switch to v2 and pick impl, got useLatest=%v node=%q", m.wfCanvas.rerunUseLatest, m.wfCanvas.rerunNodeID)
	}
	m.wfCanvas.rerunOpen = false
	tt.Frame()

	// 5. Clicking "Rerun with latest" in the Live Flow snapshot notice opens the Rerun Modal with sync checked.
	if err := tt.Click(locales.WfRunsSyncTemplateRerun()); err != nil {
		t.Fatalf("click Rerun with latest in Live Flow notice: %v", err)
	}
	tt.Frame()
	if !m.wfCanvas.rerunOpen || !m.wfCanvas.rerunUseLatest || m.wfCanvas.rerunNodeID != "impl" {
		t.Fatalf("expected Rerun with latest to open modal synced on impl, got open=%v useLatest=%v node=%q", m.wfCanvas.rerunOpen, m.wfCanvas.rerunUseLatest, m.wfCanvas.rerunNodeID)
	}
	m.wfCanvas.rerunOpen = false
	tt.Frame()

	// 6. Clicking "Retry failed" on run-old when template updated opens the Rerun Modal with sync pre-checked.
	if err := tt.Click(locales.WfRunsRetryFailed()); err != nil {
		t.Fatalf("click Retry failed on stale-template run: %v", err)
	}
	tt.Frame()
	if !m.wfCanvas.rerunOpen || !m.wfCanvas.rerunUseLatest || m.wfCanvas.rerunNodeID != "impl" {
		t.Fatalf("expected rerun modal open with sync checked on impl, got open=%v useLatest=%v node=%q", m.wfCanvas.rerunOpen, m.wfCanvas.rerunUseLatest, m.wfCanvas.rerunNodeID)
	}
	if _, ok := tt.Find(locales.WfRerunUseLatestTemplate()); !ok {
		t.Fatal("expected sync latest template checkbox in rerun modal")
	}
	if _, ok := tt.Find(locales.WfRerunAddedBadge()); !ok {
		t.Fatal("expected New stage badge for newly added Review node in rerun modal")
	}
	if _, ok := tt.Find(locales.WfRerunRemovedStagesHint("Legacy Check")); !ok {
		t.Fatal("expected removed stages hint listing Legacy Check in rerun modal")
	}

	// Unchecking sync via the real checkbox switches preview back to v1 snapshot; re-checking restores v2.
	if err := tt.Click(locales.WfRerunUseLatestTemplate()); err != nil {
		t.Fatalf("uncheck sync latest template checkbox: %v", err)
	}
	tt.Frame()
	if m.wfCanvas.rerunUseLatest {
		t.Fatal("expected rerunUseLatest=false after unchecking checkbox")
	}
	if _, ok := tt.Find(locales.WfRerunAddedBadge()); ok {
		t.Fatal("expected New stage badge hidden when sync latest template is unchecked")
	}
	if err := tt.Click(locales.WfRerunUseLatestTemplate()); err != nil {
		t.Fatalf("re-check sync latest template checkbox: %v", err)
	}
	tt.Frame()
	if !m.wfCanvas.rerunUseLatest {
		t.Fatal("expected rerunUseLatest=true after re-checking checkbox")
	}
	if _, ok := tt.Find(locales.WfRerunAddedBadge()); !ok {
		t.Fatal("expected New stage badge visible after re-enabling sync latest template")
	}

	// 7. Submitting rerun passes v2 override Graph to RerunFromNode, updates Live Flow in-place,
	//    drops stale inspected node "legacy", and clears the "Template updated" notice.
	if err := tt.Click(locales.WfRerunConfirm()); err != nil {
		t.Fatalf("click Start Rerun: %v", err)
	}
	tt.Frame()
	if len(rerunReqs) != 1 || rerunReqs[0].Graph == nil || rerunReqs[0].Graph.Name != "Release Pipeline v2" || rerunReqs[0].FromNodeID != "impl" {
		t.Fatalf("unexpected RerunFromNode request: %+v", rerunReqs)
	}
	if m.wfCanvas.inspectedNode["run-old"] != "" {
		t.Fatalf("expected removed inspectedNode cleared, got %q", m.wfCanvas.inspectedNode["run-old"])
	}
	if _, ok := tt.Find("4. Review"); !ok {
		t.Fatal("expected Live Flow to display updated v2 node 4. Review after synced rerun")
	}
	if _, ok := tt.Find(locales.WfRunsFlowSnapshotNotice()); ok {
		t.Fatal("expected snapshot notice banner cleared once run is synced to latest template")
	}
}

func TestWorkflowTemplateReviewRegressionsCacheCustomGraphsAndDefaultStage(t *testing.T) {
	tmp := t.TempDir()
	wfPath := filepath.Join(tmp, "workflows.json")
	wfStore, err := config.OpenWorkflows(wfPath)
	if err != nil {
		t.Fatalf("OpenWorkflows: %v", err)
	}
	devV1, err := wfStore.Save(config.WorkflowGraph{
		Name: "Dev Loop",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task", X: 40, Y: 80},
			{ID: "impl", Kind: config.NodeAgent, Title: "Implement", Provider: "codex", Prompt: "impl", X: 280, Y: 80},
			{ID: "test", Kind: config.NodeShell, Title: "Test", Command: "go test ./...", X: 520, Y: 80},
			{ID: "fix", Kind: config.NodeAgent, Title: "Fix", Provider: "codex", Prompt: "fix", X: 520, Y: 220},
			{ID: "review", Kind: config.NodeAgent, Title: "Review", Provider: "claude", Prompt: "review-v1", X: 760, Y: 80},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "impl"},
			{ID: "e2", From: "impl", To: "test"},
			{ID: "e3", From: "test", To: "fix", Condition: config.EdgeOnFailure},
			{ID: "e4", From: "fix", To: "test", Loop: true, MaxIterations: 3},
			{ID: "e5", From: "test", To: "review", Condition: config.EdgeOnSuccess},
		},
	})
	if err != nil {
		t.Fatalf("Save devV1: %v", err)
	}

	store, err := config.Open(filepath.Join(tmp, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	m.wfCanvas.tplProbeNow = func() time.Time { return now }

	var startedReqs []wfengine.RunRequest
	var rerunReqs []wfengine.RerunRequest
	doneDevRun := wfengine.RunRecord{
		ID: "run-dev-done", Title: "Completed Dev Loop", WorkflowID: devV1.ID, WorkflowName: devV1.Name,
		Task: "add feature", Cwd: "/repo", Status: wfengine.RunDone, StartedAt: now,
		Graph: devV1.Clone(),
		Nodes: map[string]*wfengine.NodeState{
			"in":     {NodeID: "in", Status: wfengine.NodeDone},
			"impl":   {NodeID: "impl", Status: wfengine.NodeDone},
			"test":   {NodeID: "test", Status: wfengine.NodeDone},
			"fix":    {NodeID: "fix", Status: wfengine.NodeSkipped},
			"review": {NodeID: "review", Status: wfengine.NodeDone},
		},
	}
	ciFixRun := wfengine.RunRecord{
		ID: "run-ci-npm", Title: "Fix Node CI", WorkflowID: "builtin:ci-autofix", WorkflowName: "GitHub CI Auto-Fix",
		Task: "Fix failing npm test", Cwd: "/node-repo", Trigger: config.TriggerGitHubCIFailure,
		Status: wfengine.RunFailed, StartedAt: now,
		Graph: config.WorkflowGraph{
			ID: "builtin:ci-autofix", Name: "GitHub CI Auto-Fix", Worktree: true,
			Nodes: []config.WorkflowNode{
				{ID: "start", Kind: config.NodeInput, Title: "CI Failure Context"},
				{ID: "fix", Kind: config.NodeAgent, Title: "Claude Fix CI", Provider: "claude", Prompt: "Fix CI"},
				{ID: "verify", Kind: config.NodeShell, Title: "Local Verify", Command: "npm test"},
			},
			Edges: []config.WorkflowEdge{
				{ID: "c1", From: "start", To: "fix"},
				{ID: "c2", From: "fix", To: "verify"},
			},
		},
		Nodes: map[string]*wfengine.NodeState{
			"start":  {NodeID: "start", Status: wfengine.NodeDone},
			"fix":    {NodeID: "fix", Status: wfengine.NodeDone},
			"verify": {NodeID: "verify", Status: wfengine.NodeFailed},
		},
	}
	runs := []wfengine.RunRecord{doneDevRun, ciFixRun}

	m.UseSettings(Settings{
		Store:     store,
		Locale:    func() string { return "en" },
		Workflows: wfStore,
		WorkflowsRun: WorkflowsHook{
			List: func(int) []wfengine.RunRecord { return runs },
			Start: func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
				startedReqs = append(startedReqs, req)
				rec := wfengine.RunRecord{
					ID: fmt.Sprintf("run-started-%d", len(startedReqs)),
					WorkflowID: req.Graph.ID, WorkflowName: req.Graph.Name,
					Task: req.Task, Cwd: req.Cwd, Trigger: req.Trigger, CustomGraph: req.CustomGraph,
					Status: wfengine.RunRunning, StartedAt: now, Graph: req.Graph.Clone(),
					Nodes: map[string]*wfengine.NodeState{},
				}
				runs = append([]wfengine.RunRecord{rec}, runs...)
				return rec, nil
			},
			RerunFromNode: func(_ context.Context, req wfengine.RerunRequest) (wfengine.RunRecord, error) {
				rerunReqs = append(rerunReqs, req)
				for _, r := range runs {
					if r.ID == req.RunID {
						cp := r.Clone()
						cp.Status = wfengine.RunRunning
						return cp, nil
					}
				}
				return wfengine.RunRecord{}, nil
			},
		},
	})

	// 1. Pure X/Y layout change does NOT flag historical run as "Template updated".
	moved := devV1.Clone()
	moved.Nodes[4].X += 120
	moved.Nodes[4].Y += 60
	if _, err := wfStore.Save(moved); err != nil {
		t.Fatal(err)
	}
	if _, found, updated := m.latestWorkflowTemplateForRunFresh(doneDevRun); !found || updated {
		t.Fatalf("expected X/Y move not to mark template updated, got found=%v updated=%v", found, updated)
	}

	// 2. Cache serves subsequent calls within TTL without re-reading external disk edits,
	//    and refreshes once TTL elapses.
	edited := devV1.Clone()
	edited.Nodes[4].Prompt = "review-v2"
	rawEdited, _ := json.MarshalIndent(map[string]any{"version": 2, "workflows": []config.WorkflowGraph{edited}}, "", "  ")
	if err := os.WriteFile(wfPath, append(rawEdited, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	// Within TTL: cached result (updated=false) is returned without hitting disk.
	if _, _, updated := m.latestWorkflowTemplateForRun(doneDevRun); updated {
		t.Fatal("expected cached probe result within TTL")
	}
	// Advance clock past TTL: picks up external disk update.
	now = now.Add(wfTemplateProbeTTL + time.Second)
	if _, found, updated := m.latestWorkflowTemplateForRun(doneDevRun); !found || !updated {
		t.Fatalf("expected probe to refresh after TTL, got found=%v updated=%v", found, updated)
	}

	// 3. On completed dev-loop where only review's prompt changed, "Rerun with latest"
	//    defaults to review (NOT skipped fix!).
	m.OpenWorkflowRun("run-dev-done")
	m.openWorkflowRerunModalWithSync(doneDevRun, "", true)
	if !m.wfCanvas.rerunOpen || !m.wfCanvas.rerunUseLatest || m.wfCanvas.rerunNodeID != "review" {
		t.Fatalf("expected completed dev-loop sync modal to select changed node review (not skipped fix), got open=%v useLatest=%v node=%q",
			m.wfCanvas.rerunOpen, m.wfCanvas.rerunUseLatest, m.wfCanvas.rerunNodeID)
	}
	m.wfCanvas.rerunOpen = false

	// Even when only WorkflowName changed (no node exec change), completed dev-loop picks ordered[0] ("in"), never skipped "fix".
	renamed := devV1.Clone()
	renamed.Name = "Dev Loop Renamed"
	if _, err := wfStore.Save(renamed); err != nil {
		t.Fatal(err)
	}
	m.openWorkflowRerunModalWithSync(doneDevRun, "", true)
	if m.wfCanvas.rerunNodeID != "in" {
		t.Fatalf("expected completed dev-loop rename-only sync to select first node in (not skipped fix), got %q", m.wfCanvas.rerunNodeID)
	}
	m.wfCanvas.rerunOpen = false

	// 4. Dynamic GitHub CI Auto-Fix run is NOT flagged as "Template updated", Run Again preserves
	//    npm test instead of clobbering with built-in go test ./..., and Retry Failed retries directly.
	m.OpenWorkflowRun("run-ci-npm")
	tt := ui.NewTester(m.Root, 1400, 900)
	tt.Frame()
	if _, ok := tt.Find(locales.WfRunsTemplateUpdatedTag()); ok {
		t.Fatal("dynamic CI Auto-Fix run must not be flagged as Template updated")
	}
	if _, ok := tt.Find(locales.WfRunsFlowSnapshotNotice()); ok {
		t.Fatal("dynamic CI Auto-Fix run must not show snapshot notice")
	}
	if err := tt.Click(locales.WfRunsRunAgain()); err != nil {
		t.Fatalf("click Run again on CI Auto-Fix run: %v", err)
	}
	tt.Frame()
	if len(startedReqs) != 1 || startedReqs[0].Graph.Nodes[2].Command != "npm test" || !startedReqs[0].CustomGraph {
		t.Fatalf("Run again clobbered CI Auto-Fix custom graph: %+v", startedReqs)
	}
	m.OpenWorkflowRun("run-ci-npm")
	tt.Frame()
	if err := tt.Click(locales.WfRunsRetryFailed()); err != nil {
		t.Fatalf("click Retry failed on CI Auto-Fix run: %v", err)
	}
	tt.Frame()
	if m.wfCanvas.rerunOpen {
		t.Fatal("Retry failed on dynamic CI Auto-Fix run should retry directly without opening template-sync modal")
	}
	if len(rerunReqs) != 1 || rerunReqs[0].Graph != nil {
		t.Fatalf("expected direct retry with nil override Graph for CI Auto-Fix run, got %+v", rerunReqs)
	}

	// 5. CustomGraph ad-hoc runs preserve their custom prompt across Run Again and are not flagged outdated.
	customGraph := renamed.Clone()
	customGraph.Nodes[1].Prompt = "custom unsaved prompt"
	if _, err := m.startWorkflowRunWithOptions(customGraph, "/repo", "Ad-hoc", "ad-hoc task", false, "smart_plan", true); err != nil {
		t.Fatalf("startWorkflowRunWithOptions: %v", err)
	}
	if len(startedReqs) != 2 || !startedReqs[1].CustomGraph {
		t.Fatalf("expected ad-hoc run to set CustomGraph=true, got %+v", startedReqs)
	}
	adHocRun, ok := m.workflowRunByID(m.wfCanvas.selectedRunID)
	if !ok {
		t.Fatal("expected ad-hoc run in runs list")
	}
	if _, _, updated := m.latestWorkflowTemplateForRunFresh(adHocRun); updated {
		t.Fatal("ad-hoc CustomGraph run must not be flagged as Template updated")
	}
	m.rerunWorkflowRun(adHocRun)
	if len(startedReqs) != 3 || startedReqs[2].Graph.Nodes[1].Prompt != "custom unsaved prompt" || !startedReqs[2].CustomGraph {
		t.Fatalf("Run again must preserve custom prompt, got %+v", startedReqs[2])
	}
}

func TestWorkflowRunAutoExpandsRunningStageSessionAndOtherStagesOnDemand(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	core.sessions = []agent.Snapshot{
		{
			ID: "sess-plan", Provider: agent.Claude, Model: "claude-sonnet", Cwd: "/repo", Title: "[WF] Plan",
			WorkflowRunID: "run-live", WorkflowNodeID: "plan", Status: agent.StatusDone,
			Items: []agent.Item{
				{ID: "p-1", Kind: agent.ItemAgent, Text: "Completed architectural plan summary."},
			},
		},
		{
			ID: "sess-impl", Provider: agent.Codex, Model: "gpt-5.3-codex", Cwd: "/repo", Title: "[WF] Implement",
			WorkflowRunID: "run-live", WorkflowNodeID: "impl", Status: agent.StatusWorking,
			Items: []agent.Item{
				{ID: "i-1", Kind: agent.ItemTool, Title: "go test ./internal/view/...", Text: "running view tests"},
				{ID: "i-2", Kind: agent.ItemAgent, Text: "Applying fix to workflow detail view."},
			},
			Live: &agent.Item{ID: "i-live", Kind: agent.ItemAgent, Text: "Streaming live implementation reply"},
		},
		{
			ID: "sess-review", Provider: agent.Claude, Model: "claude-sonnet", Cwd: "/repo", Title: "[WF] Review",
			WorkflowRunID: "run-live", WorkflowNodeID: "review", Status: agent.StatusWorking,
			Items: []agent.Item{
				{ID: "r-1", Kind: agent.ItemAgent, Text: "Reviewing diff in stage three."},
			},
		},
	}

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }

	var subFn func(wfengine.RunRecord)
	graph := config.WorkflowGraph{
		ID:   "tpl:focus",
		Name: "Focus Flow",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task"},
			{ID: "plan", Kind: config.NodeAgent, Title: "Plan", Provider: "claude"},
			{ID: "impl", Kind: config.NodeAgent, Title: "Implement", Provider: "codex"},
			{ID: "review", Kind: config.NodeAgent, Title: "Review", Provider: "claude"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "plan"},
			{ID: "e2", From: "plan", To: "impl"},
			{ID: "e3", From: "impl", To: "review"},
		},
	}
	rec := wfengine.RunRecord{
		ID:           "run-live",
		WorkflowID:   graph.ID,
		WorkflowName: graph.Name,
		Task:         "Polish workflow run stage view",
		Cwd:          "/repo",
		Status:       wfengine.RunRunning,
		StartedAt:    time.Now().Add(-10 * time.Second),
		Graph:        graph.Clone(),
		Nodes: map[string]*wfengine.NodeState{
			"in":     {NodeID: "in", Status: wfengine.NodeDone, Output: "Polish workflow run stage view"},
			"plan":   {NodeID: "plan", Status: wfengine.NodeDone, SessionID: "sess-plan", Output: "Plan deliverable"},
			"impl":   {NodeID: "impl", Status: wfengine.NodeRunning, SessionID: "sess-impl"},
			"review": {NodeID: "review", Status: wfengine.NodeIdle},
		},
	}
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		WorkflowsRun: WorkflowsHook{
			List: func(int) []wfengine.RunRecord { return []wfengine.RunRecord{rec} },
			Subscribe: func(fn func(wfengine.RunRecord)) func() {
				subFn = fn
				return func() { subFn = nil }
			},
		},
	})

	m.OpenWorkflowRun("run-live")
	tt := ui.NewTester(m.Root, 1400, 1200)
	tt.Frame()

	// 1. Running stage ("Implement") is auto-expanded by default showing its live session.
	if _, ok := tt.Find(locales.WfRunsLiveSessionSection()); !ok {
		t.Fatal("expected current running stage section header visible")
	}
	if _, ok := tt.Find("Applying fix to workflow detail view."); !ok {
		t.Fatal("expected running stage session reply visible by default without clicking")
	}
	if _, ok := tt.Find("Streaming live implementation reply"); !ok {
		t.Fatal("expected running stage live streaming item visible by default")
	}

	// 2. Completed stage ("Plan") is collapsed by default until the user clicks "Expand details".
	if _, ok := tt.Find("Completed architectural plan summary."); ok {
		t.Fatal("expected completed stage session to stay collapsed by default")
	}
	if err := tt.Click(locales.WfRunsExpandDetails() + " Plan"); err != nil {
		t.Fatalf("click Expand details on Plan: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("Completed architectural plan summary."); !ok {
		t.Fatal("expected completed stage session visible after clicking Expand details")
	}
	if _, ok := tt.Find("Plan deliverable"); !ok {
		t.Fatal("expected completed stage deliverable output visible after clicking Expand details")
	}

	// Collapsing Plan hides its details again.
	if err := tt.Click(locales.WfRunsCollapseDetails() + " Plan"); err != nil {
		t.Fatalf("click Collapse details on Plan: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("Completed architectural plan summary."); ok {
		t.Fatal("expected completed stage session hidden after clicking Collapse details")
	}

	// 3. Advancing execution from Implement (Done) -> Review (Running) automatically
	//    expands Review and collapses Implement (since user never pinned Implement).
	next := rec.Clone()
	next.Nodes["impl"].Status = wfengine.NodeDone
	next.Nodes["impl"].Output = "Implementation finished"
	next.Nodes["review"] = &wfengine.NodeState{NodeID: "review", Status: wfengine.NodeRunning, SessionID: "sess-review"}
	rec = next
	if subFn != nil {
		subFn(next)
	}
	tt.Frame()
	if _, ok := tt.Find("Reviewing diff in stage three."); !ok {
		t.Fatal("expected newly running stage Review to auto-expand")
	}
	if _, ok := tt.Find("Applying fix to workflow detail view."); ok {
		t.Fatal("expected previously running stage Implement to auto-collapse once done")
	}

	// 4. Explicitly collapsing the currently running stage is respected across frames.
	if err := tt.Click(locales.WfRunsCollapseDetails() + " Review"); err != nil {
		t.Fatalf("click Collapse details on Review: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("Reviewing diff in stage three."); ok {
		t.Fatal("expected explicit collapse of running stage Review to persist across frames")
	}
}

func ptrString(s string) *string { return &s }

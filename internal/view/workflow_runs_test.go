package view

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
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
				runSeq++
				id := fmt.Sprintf("run-%d", runSeq)
				prev := runsByID[runID]
				rec := prev.Clone()
				rec.ID = id
				rec.Status = wfengine.RunRunning
				rec.Trigger = "retry"
				runsByID[id] = rec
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
	if m.wfCanvas.tab != wfTabRuns || m.wfCanvas.selectedRunID != "run-2" {
		t.Fatalf("expected Runs tab with run-2 selected, got tab=%v selected=%q", m.wfCanvas.tab, m.wfCanvas.selectedRunID)
	}

	// Switching templates must NOT stop active engine runs.
	m.loadWorkflowGraph(tpl)
	if stoppedID != "" {
		t.Fatalf("loadWorkflowGraph unexpectedly stopped run %q", stoppedID)
	}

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
	if err := tt.Click(locales.WfRunsRetryFailed()); err != nil {
		t.Fatalf("click Retry failed: %v", err)
	}
	tt.Frame()
	if retryRunID != "run-1" || retryFromNode != "" || m.wfCanvas.selectedRunID != "run-4" {
		t.Fatalf("retry = (%q, %q) selected=%q, want (run-1, \"\") and run-4", retryRunID, retryFromNode, m.wfCanvas.selectedRunID)
	}

	// Switch back to failed run-1 and test deleting single run.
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

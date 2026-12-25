package view

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/dossier"
	"agent-desk/internal/todos"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

func TestRunsMonitorAdaptiveReplanApplyAndDismiss(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	m := NewModel(core)

	run := wfengine.RunRecord{
		ID:           "run-rp-1",
		Title:        "Fix 504 export timeout",
		WorkflowID:   "smart-plan:p1",
		WorkflowName: "Fix 504 export timeout",
		Task:         "Investigate 504 timeout",
		Status:       wfengine.RunWaitingGate,
		StartedAt:    time.Now(),
		CustomGraph:  true,
		DossierID:    "dos-rp-1",
		PendingReplan: &wfengine.PendingReplanInfo{
			Action:     "replace_remaining",
			Reason:     "Root cause is missing prod DB index; skip coding and draft ops reply.",
			FromNodeID: "s1",
			NewTitles:  []string{"Draft Ops Reply"},
			Questions:  []string{"Should we also update Jira PROJ-1428?"},
		},
		Graph: config.WorkflowGraph{
			ID:   "smart-plan:p1",
			Name: "Fix 504",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task Dossier"},
				{ID: "s1", Kind: config.NodeAgent, Title: "Analyze"},
			},
			Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "s1"}},
		},
		Nodes: map[string]*wfengine.NodeState{
			"in": {NodeID: "in", Status: wfengine.NodeDone},
			"s1": {NodeID: "s1", Status: wfengine.NodeDone, Output: "Missing DB index"},
		},
	}

	var approvedID, approvedNote, dismissedID string
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		WorkflowsRun: WorkflowsHook{
			List: func(int) []wfengine.RunRecord { return []wfengine.RunRecord{run} },
			ApproveReplan: func(runID, note string) (wfengine.RunRecord, error) {
				approvedID = runID
				approvedNote = note
				next := run.Clone()
				next.PendingReplan = nil
				next.Status = wfengine.RunRunning
				return next, nil
			},
			DismissReplan: func(runID string) (wfengine.RunRecord, error) {
				dismissedID = runID
				next := run.Clone()
				next.PendingReplan = nil
				next.Status = wfengine.RunRunning
				return next, nil
			},
		},
	})

	m.OpenWorkflowRun("run-rp-1")
	tt := ui.NewTester(m.Root, 1400, 1000)
	tt.Frame()

	if !tt.HasText(locales.WfRunsReplanTitle()) || !tt.HasText("Draft Ops Reply") || !tt.HasText("Should we also update Jira PROJ-1428?") {
		t.Fatalf("expected Adaptive Re-plan banner visible, got %v", tt.Texts())
	}

	*m.wfReplanNotePtr("run-rp-1") = "Yes, draft Jira comment too"
	tt.Frame()
	if err := tt.Click(locales.WfRunsReplanApply()); err != nil {
		t.Fatalf("click Apply Re-plan: %v", err)
	}
	tt.Frame()
	if approvedID != "run-rp-1" || approvedNote != "Yes, draft Jira comment too" {
		t.Fatalf("ApproveReplan = (%q, %q), want (run-rp-1, note)", approvedID, approvedNote)
	}
	if tt.HasText(locales.WfRunsReplanTitle()) {
		t.Fatal("expected Re-plan banner cleared after approval")
	}

	// Re-open pending replan and verify Dismiss path.
	m.upsertWorkflowRun(run)
	tt.Frame()
	if err := tt.Click(locales.WfRunsReplanDismiss()); err != nil {
		t.Fatalf("click Keep Original Plan: %v", err)
	}
	tt.Frame()
	if dismissedID != "run-rp-1" {
		t.Fatalf("DismissReplan = %q, want run-rp-1", dismissedID)
	}
}

func TestTodosDossierReplyArtifactUseAsReplyDraft(t *testing.T) {
	core := newFakeCore()
	todoSt := todos.NewMemoryStore()
	dStore := dossier.Open(filepath.Join(t.TempDir(), "dossiers"))

	item, err := todoSt.Save(todos.Item{
		Title:    "Investigate export timeout",
		Status:   todos.StatusDoing,
		Category: todos.CategoryDev,
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := dStore.EnsureForTodo(item)
	if err != nil {
		t.Fatal(err)
	}
	item, _ = todoSt.LinkDossier(item.ID, d.ID)
	_, _ = dStore.RecordFact(d.ID, dossier.RecordFactRequest{
		Statement: "Missing index idx_orders_exported_at on prod",
		Confirmed: true,
	})
	_, _ = dStore.WriteArtifact(d.ID, dossier.WriteArtifactRequest{
		Kind:              dossier.ArtifactReplyDraft,
		Title:             "WeCom Reply Draft",
		Summary:           "Explains DBA index fix",
		Content:           "Hi team, confirmed the 504 is due to a missing prod index. Please run CREATE INDEX CONCURRENTLY...",
		SupersedePrevious: true,
	})

	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.SetDossierStore(dStore)

	// Verify todoExecutionSummaryForReply draws structured facts + artifact summary from Dossier.
	summary := m.todoExecutionSummaryForReply(item)
	if !strings.Contains(summary, "Missing index idx_orders_exported_at") || !strings.Contains(summary, "reply_draft") {
		t.Fatalf("expected dossier summary in reply context, got %q", summary)
	}

	m.OpenTodos()
	m.todos.tab = todosTabActive
	m.ensureTodoSelection()
	m.todos.dossierTabByID = map[string]int{item.ID: dossierTabArtifacts}

	tt := ui.NewTester(m.Root, 1280, 2200)
	tt.Frame()

	if err := tt.Click(locales.TodosDossierUseAsReplyBtn()); err != nil {
		t.Fatalf("click Use as Reply Draft: %v", err)
	}
	tt.Frame()
	if !strings.Contains(m.todos.replyDraftText, "CREATE INDEX CONCURRENTLY") {
		t.Fatalf("replyDraftText = %q, expected full artifact reply body", m.todos.replyDraftText)
	}
}

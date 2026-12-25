package view

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/blocks"
	"agent-desk/internal/config"
	"agent-desk/internal/dossier"
	"agent-desk/internal/todos"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

func TestTodosDossierInspectorMultiSourceFactsArtifactsAndMemory(t *testing.T) {
	tmp := t.TempDir()
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}

	todoSt := todos.NewMemoryStore()
	dStore := dossier.Open(filepath.Join(tmp, "dossiers"))
	memStore, err := config.OpenMemories(filepath.Join(tmp, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	settingsStore, err := config.Open(filepath.Join(tmp, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}

	item, err := todoSt.Save(todos.Item{
		Title:      "Investigate slow report export",
		Status:     todos.StatusTodo,
		Category:   todos.CategoryDev,
		Priority:   todos.PriorityHigh,
		ProjectDir: "/repo/orders",
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := dStore.EnsureForTodo(item)
	if err != nil {
		t.Fatal(err)
	}
	item, _ = todoSt.LinkDossier(item.ID, d.ID)

	// Seed a hypothesis, an artifact, and a memory candidate as if produced by upstream blocks.
	if _, err := dStore.RecordFact(d.ID, dossier.RecordFactRequest{
		Statement:      "Missing composite index on orders(tenant_id, exported_at)",
		Confirmed:      false,
		ProducedByStep: "s1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := dStore.WriteArtifact(d.ID, dossier.WriteArtifactRequest{
		Kind:              dossier.ArtifactRootCause,
		Title:             "EXPLAIN ANALYZE Root Cause",
		Summary:           "Sequential scan taking 34s on orders table",
		Content:           "# Full Report\nSeq Scan on orders (cost=0..99999)",
		ProducedByStep:    "s1",
		SupersedePrevious: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := dStore.ProposeMemory(d.ID, dossier.MemoryCandidate{
		Category: config.MemoryCategoryPitfall,
		Title:    "Always index export cursor columns",
		Content:  "Orders table has 20M+ rows; export filters must use indexed cursor columns.",
	}); err != nil {
		t.Fatal(err)
	}

	var startedReq wfengine.RunRequest
	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.SetDossierStore(dStore)
	m.SetSmartPlanner(&blocks.Planner{Registry: blocks.NewRegistry()})
	m.UseSettings(Settings{
		Store:    settingsStore,
		Memories: memStore,
		Locale:   func() string { return "en" },
		WorkflowsRun: WorkflowsHook{
			Start: func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
				startedReq = req
				return wfengine.RunRecord{ID: "run-dos-1", DossierID: req.DossierID, Status: wfengine.RunRunning, Graph: req.Graph}, nil
			},
			Subscribe: func(func(wfengine.RunRecord)) func() { return func() {} },
		},
	})
	m.OpenTodos()
	m.todos.tab = todosTabActive
	m.ensureTodoSelection()

	tt := ui.NewTester(m.Root, 1280, 2400)
	tt.Frame()

	// 1. Dossier card auto-expands because dossier has hypotheses/artifacts/memories.
	if !tt.HasText(locales.TodosDossierTitle()) {
		t.Fatalf("expected Task Dossier card visible, got %v", tt.Texts())
	}

	// 2. Sources tab: append a Confluence design doc URL.
	m.todos.dossierNewSource = "https://acme.atlassian.net/wiki/spaces/ENG/pages/42"
	tt.Frame()
	if err := tt.Click(locales.TodosDossierAddSourceBtn()); err != nil {
		t.Fatalf("click Add Source: %v", err)
	}
	tt.Frame()
	refreshed, _, _ := dStore.Get(d.ID)
	if len(refreshed.Sources) != 1 || refreshed.Sources[0].Platform != todos.PlatformConfluence {
		t.Fatalf("expected confluence source persisted, got %+v", refreshed.Sources)
	}

	// 3. Facts & Decisions tab: lock a human decision AND promote hypothesis to confirmed fact.
	m.todos.dossierTabByID[item.ID] = dossierTabFacts
	m.todos.dossierNewDecision = "Do not lock orders table during migration"
	tt.Frame()
	if err := tt.Click(locales.TodosDossierAddDecisionBtn()); err != nil {
		t.Fatalf("click Lock Decision: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.TodosDossierConfirmFactBtn()); err != nil {
		t.Fatalf("click Confirm Fact: %v", err)
	}
	tt.Frame()
	refreshed, _, _ = dStore.Get(d.ID)
	if len(refreshed.Facts.Decisions) != 1 || len(refreshed.Facts.ConfirmedFacts) != 1 || len(refreshed.Facts.Hypotheses) != 0 {
		t.Fatalf("unexpected facts after promote & decision: %+v", refreshed.Facts)
	}

	// 4. Artifacts tab: view full artifact content.
	m.todos.dossierTabByID[item.ID] = dossierTabArtifacts
	tt.Frame()
	if err := tt.Click(locales.TodosDossierShowFull()); err != nil {
		t.Fatalf("click View Full artifact: %v", err)
	}
	tt.Frame()
	if !tt.HasText("# Full Report\nSeq Scan on orders (cost=0..99999)") {
		t.Fatalf("expected full artifact body rendered, got %v", tt.Texts())
	}

	// 5. Memory tab: promote candidate into shared config.MemoryStore.
	m.todos.dossierTabByID[item.ID] = dossierTabMemory
	tt.Frame()
	if err := tt.Click(locales.TodosDossierAcceptMemoryBtn()); err != nil {
		t.Fatalf("click Save to Project Memory: %v", err)
	}
	tt.Frame()
	mems := memStore.ListForProject("/repo/orders")
	if len(mems) != 1 || mems[0].Title != "Always index export cursor columns" {
		t.Fatalf("expected memory persisted to MemoryStore, got %+v", mems)
	}

	// 6. Launching Smart Plan passes DossierID into workflow.RunRequest.
	if err := tt.Click(locales.TodosSmartPlanGenerate()); err != nil {
		t.Fatalf("click Generate AI Plan: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.TodosSmartPlanStart()); err != nil {
		t.Fatalf("click Run Plan: %v", err)
	}
	tt.Frame()
	if startedReq.DossierID != d.ID {
		t.Fatalf("startedReq.DossierID = %q, want %q", startedReq.DossierID, d.ID)
	}
}

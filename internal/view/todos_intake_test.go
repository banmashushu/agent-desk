package view

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/blocks"
	"agent-desk/internal/config"
	"agent-desk/internal/dossier"
	"agent-desk/internal/intake"
	"agent-desk/internal/todos"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

func TestTodosOptionACaseRepositoryAutoClusterPrepSplitAndApprove(t *testing.T) {
	tmp := t.TempDir()
	goRepo := filepath.Join(tmp, "repo")
	_ = os.MkdirAll(filepath.Join(goRepo, ".git"), 0o700)
	_ = os.WriteFile(filepath.Join(goRepo, "go.mod"), []byte("module example.com/orders\n"), 0o600)

	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	todoSt := todos.NewMemoryStore()
	dStore := dossier.Open(filepath.Join(tmp, "dossiers"))
	cat := blocks.NewMemoryCatalog()
	settingsStore, err := config.Open(filepath.Join(tmp, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}

	intakeEng := intake.New(intake.Options{
		Todos:      todoSt,
		Dossiers:   dStore,
		Catalog:    cat,
		Planner:    &blocks.Planner{Catalog: cat},
		Providers:  func() []agent.Provider { return core.providers },
		DefaultCwd: func() string { return goRepo },
		RunReadOnlyAI: func(_ context.Context, prompt string) (string, error) {
			if strings.Contains(prompt, "READ-ONLY pre-analysis") {
				return `{"summary":"Order export 504 timeout clustered from WeCom and Jira PROJ-1428.","facts":["Affects 30-day export ranges"],"questions":[]}`, nil
			}
			return `{"matchId":"","reason":""}`, nil
		},
	})

	var startedReq wfengine.RunRequest
	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.SetDossierStore(dStore)
	m.SetBlocksCatalog(cat)
	m.SetSmartPlanner(&blocks.Planner{Catalog: cat})
	m.SetIntakeEngine(intakeEng)
	m.UseSettings(Settings{
		Store:  settingsStore,
		Locale: func() string { return "en" },
		WorkflowsRun: WorkflowsHook{
			Start: func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
				startedReq = req
				return wfengine.RunRecord{ID: "run-opt-a", DossierID: req.DossierID, Status: wfengine.RunRunning, Graph: req.Graph}, nil
			},
			Subscribe: func(func(wfengine.RunRecord)) func() { return func() {} },
		},
	})

	m.OpenTodos()
	tt := ui.NewTester(m.Root, 1400, 2400)
	tt.Frame()

	// 1. Drop Signal #1 into composer -> creates Case #1 & runs Option A read-only auto-prep!
	m.todos.quickAddTitle = "WeCom: Export orders 504 timeout PROJ-1428"
	m.todos.quickAddProject = goRepo
	m.createTodoFromComposer(false)
	tt.Frame()

	all := todoSt.List()
	if len(all) != 1 || all[0].PrepStatus != todos.PrepReady {
		t.Fatalf("expected 1 PrepReady Case, got %+v", all)
	}
	if !tt.HasText(locales.TodosPreAnalysisTitle()) || !tt.HasText(locales.TodosApproveAndExecuteBtn()) {
		t.Fatalf("expected AI Pre-Analysis card & Approve & Run Plan CTA, got %v", tt.Texts())
	}

	// 2. Drop Signal #2 mentioning the SAME PROJ-1428 -> automatically clusters into Case #1!
	m.todos.quickAddTitle = "https://acme.atlassian.net/browse/PROJ-1428"
	m.createTodoFromComposer(false)
	tt.Frame()

	if len(todoSt.List()) != 1 {
		t.Fatalf("expected Signal #2 clustered into Case #1 (total 1 Case), got %d", len(todoSt.List()))
	}
	if !tt.HasText(locales.TodosSourcesCountBadge("2")) {
		t.Fatalf("expected 2 sources badge on Case row, got %v", tt.Texts())
	}

	// 3. Switch to Ready (1) filter tab -> Case #1 is visible awaiting human approval.
	if err := tt.Click(locales.TodosTabReady("1")); err != nil {
		t.Fatalf("click Ready tab: %v", err)
	}
	tt.Frame()
	if !tt.HasText("PROJ-1428") {
		t.Fatalf("expected Case #1 in Ready tab")
	}

	// 4. Split source #2 out into an independent Case #2 using 1-click Split Out button.
	if err := tt.Click(locales.TodosSplitSourceBtn()); err != nil {
		t.Fatalf("click Split Out: %v", err)
	}
	tt.Frame()
	if len(todoSt.List()) != 2 {
		t.Fatalf("expected 2 Cases after Split Out, got %d", len(todoSt.List()))
	}

	// 5. Click Approve & Run Plan -> launches headless run with DossierID!
	if err := tt.Click(locales.TodosApproveAndExecuteBtn()); err != nil {
		t.Fatalf("click Approve & Run Plan: %v", err)
	}
	tt.Frame()
	if !startedReq.CustomGraph || startedReq.DossierID == "" {
		t.Fatalf("expected CustomGraph + DossierID launched on Approve & Run, got %+v", startedReq)
	}
}

func TestTodosAutoConsolidateOnOpenAndIgnoreReadyCase(t *testing.T) {
	tmp := t.TempDir()
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	todoSt := todos.NewMemoryStore()
	dStore := dossier.Open(filepath.Join(tmp, "dossiers"))
	cat := blocks.NewMemoryCatalog()

	// Seed two unmerged pre-existing items for POS-901.
	_, _ = todoSt.Save(todos.Item{
		Title:    "WeCom: POS-901 printer disconnect",
		Status:   todos.StatusTodo,
		Category: todos.CategoryDev,
		Source:   todos.Source{Platform: todos.PlatformWeCom, RawSnippet: "Kitchen printer drops on POS-901"},
	})
	_, _ = todoSt.Save(todos.Item{
		Title:    "Jira POS-901 printer drops",
		Status:   todos.StatusInbox,
		Category: todos.CategoryDev,
		Source:   todos.Source{Platform: todos.PlatformJira, Permalink: "https://acme.atlassian.net/browse/POS-901"},
	})

	intakeEng := intake.New(intake.Options{
		Todos:     todoSt,
		Dossiers:  dStore,
		Catalog:   cat,
		Planner:   &blocks.Planner{Catalog: cat},
		Providers: func() []agent.Provider { return core.providers },
	})

	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.SetDossierStore(dStore)
	m.SetBlocksCatalog(cat)
	m.SetIntakeEngine(intakeEng)

	// Opening Todos automatically consolidates the two POS-901 items into 1 PrepReady Case!
	m.OpenTodos()
	tt := ui.NewTester(m.Root, 1400, 2200)
	tt.Frame()

	all := todoSt.List()
	if len(all) != 1 || all[0].PrepStatus != todos.PrepReady {
		t.Fatalf("expected 1 auto-consolidated PrepReady Case, got %+v", all)
	}

	// Switch to Ready (1) tab and click Ignore -> Case is dismissed cleanly!
	if err := tt.Click(locales.TodosTabReady("1")); err != nil {
		t.Fatalf("click Ready tab: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.TodosIgnore()); err != nil {
		t.Fatalf("click Ignore on Ready case: %v", err)
	}
	tt.Frame()

	if len(todoSt.List()) != 0 {
		t.Fatalf("expected Ready case ignored and removed, got %+v", todoSt.List())
	}
}

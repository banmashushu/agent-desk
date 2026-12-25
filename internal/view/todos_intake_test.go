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

func TestQuickAddAndRunAIPreservesProviderWorktreeAndTodayPin(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	todoSt := todos.NewMemoryStore()
	dStore := dossier.NewMemoryStore()
	eng := intake.New(intake.Options{
		Todos:     todoSt,
		Dossiers:  dStore,
		Planner:   &blocks.Planner{Registry: blocks.NewRegistry()},
		Providers: func() []agent.Provider { return core.providers },
	})

	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.SetDossierStore(dStore)
	m.SetIntakeEngine(eng)
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
	})

	m.OpenTodos()
	m.todos.tab = todosTabToday
	m.todos.quickAddTitle = "Fix payment webhook retry"
	m.todos.quickAddProject = t.TempDir()
	m.todos.quickAddProvider = agent.Codex
	m.todos.quickAddWorktree = true

	m.createTodoFromComposer(true)

	all := todoSt.List()
	if len(all) != 1 {
		t.Fatalf("expected 1 case created, got %d", len(all))
	}
	got := all[0]
	if got.Provider != agent.Codex {
		t.Fatalf("Case Provider = %q, want codex", got.Provider)
	}
	if !got.Worktree {
		t.Fatal("Case Worktree = false, want true")
	}
	if !got.PinnedToday {
		t.Fatal("Case PinnedToday = false, want true")
	}
	if len(core.requests) != 1 {
		t.Fatalf("expected 1 agent session started, got %d", len(core.requests))
	}
	if core.requests[0].Provider != agent.Codex || !core.requests[0].Worktree {
		t.Fatalf("dispatched session = (provider=%q, worktree=%v), want (codex, true)", core.requests[0].Provider, core.requests[0].Worktree)
	}
}

func TestSlackSyncViaIntakeSkipsIgnoredMessages(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude}
	todoSt := todos.NewMemoryStore()
	dStore := dossier.NewMemoryStore()
	eng := intake.New(intake.Options{
		Todos:     todoSt,
		Dossiers:  dStore,
		Planner:   &blocks.Planner{Registry: blocks.NewRegistry()},
		Providers: func() []agent.Provider { return core.providers },
	})

	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.SetDossierStore(dStore)
	m.SetIntakeEngine(eng)

	msg := todos.Item{
		Title:  "Check staging alert on billing",
		Status: todos.StatusInbox,
		Source: todos.Source{
			Platform:    todos.PlatformSlack,
			ChannelID:   "C123",
			ChannelName: "#alerts",
			MessageTS:   "1700000001.000100",
			ThreadTS:    "1700000001.000100",
			Permalink:   "https://slack.example.com/archives/C123/p1700000001000100",
			RawSnippet:  "staging billing alert",
		},
	}

	var c1, m1 int
	m.ingestTodoItemsViaIntakeAsync([]todos.Item{msg}, func(c, mg int) { c1, m1 = c, mg })
	if c1 != 1 || m1 != 0 || len(todoSt.List()) != 1 {
		t.Fatalf("initial sync = (created=%d, merged=%d, list=%d), want (1,0,1)", c1, m1, len(todoSt.List()))
	}

	// Ignore the Case -> syncing the exact same Slack message again MUST skip it!
	m.ignoreTodoCase(todoSt.List()[0].ID)
	if len(todoSt.List()) != 0 {
		t.Fatalf("expected 0 items after ignore, got %d", len(todoSt.List()))
	}
	var c2, m2 int
	m.ingestTodoItemsViaIntakeAsync([]todos.Item{msg}, func(c, mg int) { c2, m2 = c, mg })
	if c2 != 0 || m2 != 0 || len(todoSt.List()) != 0 {
		t.Fatalf("ignored message was recreated! created=%d merged=%d list=%d", c2, m2, len(todoSt.List()))
	}

	// A genuinely newer reply in the same thread MUST still be imported.
	newerReply := msg
	newerReply.Title = "Escalated: billing now failing in prod"
	newerReply.Source.MessageTS = "1700000099.000200"
	newerReply.Source.Permalink = "https://slack.example.com/archives/C123/p1700000099000200"
	newerReply.Source.RawSnippet = "now failing in prod"
	var c3 int
	m.ingestTodoItemsViaIntakeAsync([]todos.Item{newerReply}, func(c, _ int) { c3 = c })
	if c3 != 1 || len(todoSt.List()) != 1 {
		t.Fatalf("expected newer thread reply imported, created=%d list=%d", c3, len(todoSt.List()))
	}
}

func TestQuickAddIntakeRunsSemanticClusteringOffUIThreadAndHydratesJiraWithNotes(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude}
	todoSt := todos.NewMemoryStore()
	dStore := dossier.NewMemoryStore()

	// Seed an existing Case so semanticCluster is eligible when rule matching misses.
	_, _ = todoSt.Save(todos.Item{Title: "Existing unrelated case", Status: todos.StatusTodo})

	bgRan := false
	aiRanOnUIThread := false
	inUICallback := false
	resolveCalls := 0
	var gotHint string
	var bgQueue []func()
	var mainQueue []func()

	eng := intake.New(intake.Options{
		Todos:     todoSt,
		Dossiers:  dStore,
		Planner:   &blocks.Planner{Registry: blocks.NewRegistry()},
		Providers: func() []agent.Provider { return core.providers },
		RunReadOnlyAI: func(_ context.Context, _ string) (string, error) {
			if inUICallback {
				aiRanOnUIThread = true
			}
			return `{"matchId":"","reason":""}`, nil
		},
		ResolveLink: func(_ context.Context, _, hint string) (todos.Item, error) {
			resolveCalls++
			gotHint = hint
			return todos.Item{
				Title:  "PROJ-404 Missing webhook signature",
				Notes:  "Fetched Jira description",
				Source: todos.Source{RawSnippet: "Full Jira description"},
			}, nil
		},
	})

	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.SetDossierStore(dStore)
	m.SetIntakeEngine(eng)
	m.background = func(fn func()) {
		bgRan = true
		bgQueue = append(bgQueue, fn)
	}
	m.post = func(fn func()) {
		mainQueue = append(mainQueue, fn)
	}

	m.todos.quickAddTitle = "https://jira.example.com/browse/PROJ-404"
	m.todos.quickAddNotes = "focus on HMAC verification"
	inUICallback = true
	m.createTodoFromComposer(false)
	inUICallback = false

	if !bgRan {
		t.Fatal("expected intake Ingest scheduled on background worker, not synchronously on UI thread")
	}
	if aiRanOnUIThread {
		t.Fatal("semanticCluster RunReadOnlyAI executed synchronously on the UI thread!")
	}

	// Drain queued background + main callbacks (Ingest -> main -> PrepCase -> main).
	for len(bgQueue) > 0 || len(mainQueue) > 0 {
		for len(bgQueue) > 0 {
			fn := bgQueue[0]
			bgQueue = bgQueue[1:]
			fn()
		}
		for len(mainQueue) > 0 {
			fn := mainQueue[0]
			mainQueue = mainQueue[1:]
			fn()
		}
	}

	if resolveCalls != 1 || gotHint != "focus on HMAC verification" {
		t.Fatalf("expected Jira link hydrated with user notes hint, calls=%d hint=%q", resolveCalls, gotHint)
	}
}

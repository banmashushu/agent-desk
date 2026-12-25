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

func TestSlackSyncViaIntakeRemembersAllClusteredSourcesOnIgnoreAndSwitchesToActiveTab(t *testing.T) {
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

	sigChannel := todos.Item{
		Title: "排查扫码点餐结算页白屏异常",
		Source: todos.Source{
			Platform:    todos.PlatformSlack,
			ChannelID:   "C01QA",
			ChannelName: "#qa-bugs",
			SenderName:  "alice",
			MessageTS:   "1735100100.000100",
			Permalink:   "https://slack.example.com/archives/C01QA/p1735100100000100",
			RawSnippet:  "@me 扫码点餐结算页偶发白屏异常，帮忙看下",
		},
	}
	sigDM := todos.Item{
		Title: "修复扫码点餐结算页白屏问题",
		Source: todos.Source{
			Platform:    todos.PlatformSlack,
			ChannelID:   "D01ALICE",
			ChannelName: "@alice",
			SenderName:  "alice",
			MessageTS:   "1735100150.000200",
			Permalink:   "https://slack.example.com/archives/D01ALICE/p1735100150000200",
			RawSnippet:  "扫码点餐结算页偶发白屏异常，私信再同步你一下",
		},
	}

	var capturedHints []string
	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.SetDossierStore(dStore)
	m.SetIntakeEngine(eng)
	m.SetTodoSlackSyncer(func(_ context.Context, _ todos.SlackSyncConfig, existingTitles []string, _ func(string)) (todos.SyncResult, error) {
		capturedHints = append([]string(nil), existingTitles...)
		return todos.SyncResult{
			Connector: "claude.ai Slack",
			Items:     []todos.Item{sigChannel, sigDM},
		}, nil
	}, nil)

	m.OpenTodos()
	m.todos.tab = todosTabReady

	// 1. Manual sync clusters both channel + DM signals into 1 Case and switches
	// from Ready to Active tab so newly synced items are immediately visible.
	m.TriggerSlackTodoSync(false)
	if len(todoSt.List()) != 1 {
		t.Fatalf("expected 1 clustered Case, got %d", len(todoSt.List()))
	}
	if m.todos.tab != todosTabActive {
		t.Fatalf("expected sync to switch tab to todosTabActive (%d), got %d", todosTabActive, m.todos.tab)
	}
	caseItem := todoSt.List()[0]
	if m.todos.selectedID != caseItem.ID {
		t.Fatalf("expected newly synced Case %q selected, got %q", caseItem.ID, m.todos.selectedID)
	}
	if len(caseItem.MergedSources) != 1 {
		t.Fatalf("expected secondary DM source recorded on MergedSources, got %+v", caseItem.MergedSources)
	}

	// 2. Syncing again while active skips BOTH primary and secondary merged DM sources.
	var c2, m2 int
	m.ingestTodoItemsViaIntakeAsync([]todos.Item{sigChannel, sigDM}, func(c, mg int) { c2, m2 = c, mg })
	if c2 != 0 || m2 != 0 {
		t.Fatalf("expected repeated sync of clustered sources to be skipped (0,0), got (%d,%d)", c2, m2)
	}

	// 3. Ignore the clustered Case -> next sync receives [IGNORED] prompt hint AND
	// neither primary channel message nor secondary merged DM can resurrect it!
	m.ignoreTodoCase(caseItem.ID)
	if len(todoSt.List()) != 0 {
		t.Fatalf("expected 0 items after ignoreTodoCase, got %d", len(todoSt.List()))
	}
	m.TriggerSlackTodoSync(false)
	if len(todoSt.List()) != 0 {
		t.Fatalf("ignored multi-source Case resurrected on re-sync: %+v", todoSt.List())
	}
	foundIgnoredHint := false
	for _, h := range capturedHints {
		if strings.HasPrefix(h, "[IGNORED] ") && strings.Contains(h, "扫码点餐结算页") {
			foundIgnoredHint = true
			break
		}
	}
	if !foundIgnoredHint {
		t.Fatalf("expected [IGNORED] hint passed to Slack sync prompt, got %v", capturedHints)
	}

	// 4. Ignored item appears in the dedicated Ignored (1) tab, supports 1-click
	// Restore (with Dossier intact), and Clear Ignored still keeps sync suppressed!
	if gotIg := len(todoSt.IgnoredList()); gotIg != 1 {
		t.Fatalf("IgnoredList() len = %d, want 1", gotIg)
	}
	tt := ui.NewTester(m.Root, 1400, 2200)
	tt.Frame()

	if err := tt.Click(locales.TodosTabIgnored("1")); err != nil {
		t.Fatalf("click Ignored (1) tab: %v", err)
	}
	tt.Frame()
	if !tt.HasText("排查扫码点餐结算页白屏异常") {
		t.Fatalf("expected ignored item visible on Ignored tab, got %v", tt.Texts())
	}

	// Click Restore on the row -> returns to Active Todos with Dossier preserved.
	if err := tt.Click(locales.TodosRestoreBtn() + " 排查扫码点餐结算页白屏异常"); err != nil {
		t.Fatalf("click Restore on ignored row: %v", err)
	}
	tt.Frame()
	if len(todoSt.List()) != 1 || len(todoSt.IgnoredList()) != 0 {
		t.Fatalf("after Restore: active=%d ignored=%d, want (1,0)", len(todoSt.List()), len(todoSt.IgnoredList()))
	}
	restored := todoSt.List()[0]
	if restored.DossierID == "" {
		t.Fatalf("expected DossierID preserved across Ignore -> Restore")
	}
	if _, ok, err := dStore.Get(restored.DossierID); err != nil || !ok {
		t.Fatalf("expected Dossier still present on disk after Restore, ok=%v err=%v", ok, err)
	}

	// Ignore again, then click Clear Ignored (1) -> card is cleared from Ignored tab,
	// AND re-syncing Slack STILL does not re-import it!
	m.ignoreTodoCase(restored.ID)
	tt.Frame()
	if err := tt.Click(locales.TodosClearIgnored("1")); err != nil {
		t.Fatalf("click Clear Ignored (1): %v", err)
	}
	tt.Frame()
	if len(todoSt.IgnoredList()) != 0 || len(todoSt.List()) != 0 {
		t.Fatalf("expected empty active & ignored lists after Clear Ignored, got active=%d ignored=%d", len(todoSt.List()), len(todoSt.IgnoredList()))
	}
	m.TriggerSlackTodoSync(false)
	if len(todoSt.List()) != 0 {
		t.Fatalf("cleared ignored Case resurrected on re-sync: %+v", todoSt.List())
	}
}

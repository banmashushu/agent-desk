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
	"agent-desk/internal/todos"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

func TestTodosSmartPlanGenerateEditAndLaunchRun(t *testing.T) {
	goRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(goRepo, "go.mod"), []byte("module example.com/orders\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(goRepo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}

	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	todoSt := todos.NewMemoryStore()
	saved, err := todoSt.Save(todos.Item{
		Title:      "Fix 504 timeout on order export",
		Notes:      "Triggered on 30-day ranges",
		Status:     todos.StatusTodo,
		Category:   todos.CategoryDev,
		Priority:   todos.PriorityHigh,
		ProjectDir: goRepo,
		Source: todos.Source{
			Platform:  todos.PlatformJira,
			Permalink: "https://jira.example.com/browse/PROJ-1428",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	dStore := dossier.Open(filepath.Join(t.TempDir(), "dossiers"))
	planner := &blocks.Planner{
		Registry: blocks.NewRegistry(),
		RunAI: func(_ context.Context, prompt string) (string, error) {
			if !strings.Contains(prompt, "PROJ-1428") {
				t.Errorf("planner prompt missing external source:\n%s", prompt)
			}
			return `{
				"rationale": "Gather Jira context, trace root cause read-only, then patch in worktree.",
				"worktree": false,
				"steps": [
					{"id": "s1", "blockId": "gather.external-context", "title": "Read PROJ-1428", "goal": "Pull ticket details", "provider": "claude"},
					{"id": "s2", "blockId": "analyze.root-cause", "title": "Locate 504 cause", "goal": "Trace SQL query", "provider": "claude", "dependsOn": ["s1"]},
					{"id": "s3", "blockId": "impl.code-change", "title": "Patch export query", "goal": "Add index & test", "provider": "codex", "dependsOn": ["s2"]}
				]
			}`, nil
		},
	}

	var startedReq wfengine.RunRequest
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.SetDossierStore(dStore)
	m.SetSmartPlanner(planner)
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		WorkflowsRun: WorkflowsHook{
			Start: func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
				startedReq = req
				return wfengine.RunRecord{
					ID:           "run-smart-1",
					Title:        req.Title,
					WorkflowID:   req.Graph.ID,
					WorkflowName: req.Graph.Name,
					Task:         req.Task,
					Cwd:          req.Cwd,
					CustomGraph:  req.CustomGraph,
					Status:       wfengine.RunRunning,
					Graph:        req.Graph.Clone(),
					Nodes:        map[string]*wfengine.NodeState{},
				}, nil
			},
			Subscribe: func(func(wfengine.RunRecord)) func() { return func() {} },
		},
	})
	m.OpenTodos()
	m.todos.tab = todosTabActive
	m.ensureTodoSelection()

	tt := ui.NewTester(m.Root, 1280, 2200)
	tt.Frame()

	// Smart Plan is the default mode on an unlinked Todo.
	if m.todos.execMode != todoExecSmartPlan {
		t.Fatalf("default execMode = %d, want todoExecSmartPlan (%d)", m.todos.execMode, todoExecSmartPlan)
	}
	if !tt.HasText(locales.TodosSmartPlanGenerate()) {
		t.Fatalf("expected Generate AI Plan CTA, got %v", tt.Texts())
	}

	// 1. Click Generate AI Plan -> creates dossier, runs planner, applies Policy (worktree + verify step).
	if err := tt.Click(locales.TodosSmartPlanGenerate()); err != nil {
		t.Fatalf("click Generate AI Plan: %v", err)
	}
	tt.Frame()

	plan := m.todos.smartPlanByID[saved.ID]
	if plan == nil {
		t.Fatal("expected generated Smart Plan stored for todo")
	}
	if !plan.Worktree {
		t.Fatal("expected PolicyEngine to force worktree=true for git Go repo")
	}
	if len(plan.Steps) != 4 {
		t.Fatalf("expected 4 steps (3 AI + 1 policy verify), got %d: %+v", len(plan.Steps), plan.Steps)
	}
	updatedTodo, _ := todoSt.ByID(saved.ID)
	if updatedTodo.DossierID == "" {
		t.Fatal("expected DossierID linked on todo")
	}
	if !tt.HasText("Read PROJ-1428") || !tt.HasText(locales.TodosSmartPlanPolicyBadge()) {
		t.Fatalf("expected generated steps & Policy badge visible, got %v", tt.Texts())
	}

	// 2. Click Run Plan -> compiles CustomGraph and starts headless run, opening Runs Monitor.
	if err := tt.Click(locales.TodosSmartPlanStart()); err != nil {
		t.Fatalf("click Run Plan: %v", err)
	}
	tt.Frame()

	if !startedReq.CustomGraph || !startedReq.Worktree || startedReq.Trigger != "smart_plan" {
		t.Fatalf("unexpected started run request: %+v", startedReq)
	}
	if len(startedReq.Graph.Nodes) != 5 { // 1 input + 4 steps
		t.Fatalf("expected 5 nodes in compiled graph, got %d", len(startedReq.Graph.Nodes))
	}
	for _, n := range startedReq.Graph.Nodes {
		if n.Kind == config.NodeAgent && n.Permission != "" {
			t.Fatalf("expected default Smart Plan agent node %s to inherit Settings permission (empty), got %q", n.ID, n.Permission)
		}
	}
	linkedTodo, _ := todoSt.ByID(saved.ID)
	if linkedTodo.LinkedWorkflowRunID != "run-smart-1" || linkedTodo.Status != todos.StatusDoing {
		t.Fatalf("expected todo linked to run-smart-1 in doing status, got %+v", linkedTodo)
	}
	if !m.wfCanvas.open || m.wfCanvas.selectedRunID != "run-smart-1" {
		t.Fatalf("expected Runs Monitor opened with run-smart-1 selected, got open=%v sel=%q", m.wfCanvas.open, m.wfCanvas.selectedRunID)
	}
}

func TestSettingsPlannerProviderAndModelPersistence(t *testing.T) {
	r := newSettingsRig(t)
	r.core.providers = []agent.Provider{agent.Claude, agent.Codex}
	r.core.models = map[agent.Provider][]agent.Model{
		agent.Codex: {{ID: "gpt-5.4-mini", Name: "GPT-5.4 Mini"}},
	}

	tt := openSettingsPage(t, r)
	if !tt.HasText(locales.SettingsPlannerTitle()) {
		t.Fatalf("expected Dynamic Task Planner card in Agents settings, got %v", tt.Texts())
	}

	// Persist explicit planner provider & model via settings store and verify rendering.
	cfgPath := filepath.Join(t.TempDir(), "planner-settings.json")
	pStore, err := config.Open(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cur := pStore.Get()
	cur.PlannerProvider = agent.Codex
	cur.PlannerModel = "gpt-5.4-mini"
	if err := pStore.Save(cur); err != nil {
		t.Fatal(err)
	}
	if err := r.store.Save(cur); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(locales.SettingsPlannerModel()) {
		t.Fatalf("expected Planner Model picker visible once provider is chosen, got %v", tt.Texts())
	}

	reloaded, err := config.Open(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.Get()
	if got.PlannerProvider != agent.Codex || got.PlannerModel != "gpt-5.4-mini" {
		t.Fatalf("persisted planner settings = (%q, %q), want (codex, gpt-5.4-mini)", got.PlannerProvider, got.PlannerModel)
	}
}

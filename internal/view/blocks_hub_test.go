package view

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/blocks"
	"agent-desk/internal/config"
	"agent-desk/internal/dossier"
	"agent-desk/internal/todos"
	"agent-desk/locales"
)

func TestBlocksHubDeclarativeCustomBlockCRUD(t *testing.T) {
	tmp := t.TempDir()
	cat, err := blocks.OpenCatalog(filepath.Join(tmp, "blocks.json"), filepath.Join(tmp, "playbooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := config.Open(filepath.Join(tmp, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}

	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	m := NewModel(core)
	m.SetBlocksCatalog(cat)
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
	})

	m.OpenWorkflowCanvas()
	tt := ui.NewTester(m.Root, 1400, 1200)
	tt.Frame()

	// 1. Switch to Blocks & Playbooks declarative hub tab.
	if err := tt.Click(locales.WfHubTabBlocks()); err != nil {
		t.Fatalf("click Blocks & Playbooks tab: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.BlocksHubPlaybooksTitle()) || !tt.HasText(locales.BlocksHubBlocksTitle()) {
		t.Fatalf("expected Soft Playbooks & Capability Blocks headings, got %v", tt.Texts())
	}

	// 2. Open New Custom Block form and save a deterministic shell check block.
	if err := tt.Click(locales.BlocksHubNewBlockBtn()); err != nil {
		t.Fatalf("click New Custom Block: %v", err)
	}
	tt.Frame()
	m.wfCanvas.blockDraftName = "MyGo Vet Check"
	m.wfCanvas.blockDraftCmd = "go tool mygo vet ."
	m.wfCanvas.blockDraftDesc = "Run MyGo static vet checks"
	tt.Frame()
	if err := tt.Click(locales.BlocksHubBlockSaveBtn()); err != nil {
		t.Fatalf("click Save Block: %v", err)
	}
	tt.Frame()

	// Verify persisted to blocks.json and rendered in catalog list.
	reloaded, err := blocks.OpenCatalog(filepath.Join(tmp, "blocks.json"), filepath.Join(tmp, "playbooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, b := range reloaded.Blocks() {
		if b.Name == "MyGo Vet Check" && b.Executor.Command == "go tool mygo vet ." {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("custom block not persisted to blocks.json")
	}
	if !tt.HasText("MyGo Vet Check") {
		t.Fatalf("expected saved custom block rendered in hub list")
	}
}

func TestTodosSmartPlanSelectPlaybookAndSaveAsPlaybook(t *testing.T) {
	tmp := t.TempDir()
	cat, err := blocks.OpenCatalog(filepath.Join(tmp, "blocks.json"), filepath.Join(tmp, "playbooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	todoSt := todos.NewMemoryStore()
	dStore := dossier.Open(filepath.Join(tmp, "dossiers"))
	saved, err := todoSt.Save(todos.Item{
		Title:    "Audit payment race condition",
		Status:   todos.StatusTodo,
		Category: todos.CategoryDev,
	})
	if err != nil {
		t.Fatal(err)
	}

	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex}
	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.SetDossierStore(dStore)
	m.SetBlocksCatalog(cat)

	m.OpenTodos()
	m.todos.tab = todosTabActive
	m.ensureTodoSelection()
	tt := ui.NewTester(m.Root, 1280, 2200)
	tt.Frame()

	// 1. Pick built-in "Read-Only Investigation & Reply" soft playbook and generate plan.
	if err := tt.Click(locales.PlaybookInvestigationName()); err != nil {
		t.Fatalf("click playbook pill: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.TodosSmartPlanGenerate()); err != nil {
		t.Fatalf("click Generate AI Plan: %v", err)
	}
	tt.Frame()

	plan := m.todos.smartPlanByID[saved.ID]
	if plan == nil || plan.PlaybookID != "playbook:readonly-investigation" {
		t.Fatalf("expected plan based on readonly-investigation playbook, got %+v", plan)
	}

	// 2. Click Save as Playbook and verify it persists to playbooks.json!
	if err := tt.Click(locales.TodosSmartPlanSavePlaybook()); err != nil {
		t.Fatalf("click Save as Playbook: %v", err)
	}
	tt.Frame()

	reloaded, err := blocks.OpenCatalog(filepath.Join(tmp, "blocks.json"), filepath.Join(tmp, "playbooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	savedPB := false
	for _, pb := range reloaded.Playbooks() {
		if pb.Name == "Audit payment race condition" && !pb.Builtin {
			savedPB = true
			break
		}
	}
	if !savedPB {
		t.Fatalf("expected custom playbook saved to playbooks.json, got %+v", reloaded.Playbooks())
	}
}

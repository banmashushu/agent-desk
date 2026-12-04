package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestMemoryHubDistillSaveAndSyncThreeRuleFiles(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := config.OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}

	r := newSettingsRig(t)
	m := r.m
	m.settings.hooks.Memories = st
	sessions := r.core.Sessions()
	sessions[0].Cwd = proj
	r.core.replace(sessions)
	m.Refresh()

	tt := newTester(t, m)
	m.OpenMemoryHub()
	tt.Frame()

	// Distill from current session populates the form.
	if err := tt.Click(locales.MemoryDistill()); err != nil {
		t.Fatalf("click distill: %v", err)
	}
	tt.Frame()
	if !m.memDlg.adding || m.memDlg.title == "" {
		t.Fatalf("expected distill to open prefilled form, got %+v", m.memDlg)
	}

	m.memDlg.title = "Use go tool mygo vet"
	m.memDlg.content = "Always run go tool mygo vet . before committing."
	tt.Frame()
	if err := tt.Click(locales.MemorySave()); err != nil {
		t.Fatalf("click save memory: %v", err)
	}
	tt.Frame()

	// Sync to AGENTS.md, CLAUDE.md, and .gemini/GEMINI.md.
	if err := tt.Click(locales.MemorySyncRules()); err != nil {
		t.Fatalf("click sync rules: %v", err)
	}
	tt.Frame()

	for _, rel := range config.MemorySyncTargets {
		raw, err := os.ReadFile(filepath.Join(proj, rel))
		if err != nil {
			t.Fatalf("missing synced file %s: %v", rel, err)
		}
		if !strings.Contains(string(raw), "Use go tool mygo vet") {
			t.Fatalf("%s missing memory content:\n%s", rel, string(raw))
		}
	}
}

func TestMemoryModalDraftInboxApproveIgnoreAndKBExport(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	settingsStore, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	mem, err := config.OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	d1, added, err := mem.AddDraft(config.MemoryEntry{
		Project:  proj,
		Category: config.MemoryCategoryPitfall,
		Title:    "Never run pkill agent-desk",
		Content:  "Run go tool mygo build -skip-dmg instead.",
		Paths:    []string{"internal/desktop/**"},
		Source:   "auto:user-correction",
	})
	if err != nil || !added {
		t.Fatalf("AddDraft d1 = (%v, %v)", added, err)
	}
	d2, added, err := mem.AddDraft(config.MemoryEntry{
		Project:  proj,
		Category: config.MemoryCategoryBuildTest,
		Title:    "Ignore transient failure",
		Content:  "Noise draft.",
		Source:   "auto:fail-fix",
	})
	if err != nil || !added {
		t.Fatalf("AddDraft d2 = (%v, %v)", added, err)
	}

	core := newFakeCore()
	core.sessions = []agent.Snapshot{{
		ID:       "s1",
		Title:    "Dev session",
		Provider: agent.Codex,
		Cwd:      proj,
		Repo:     proj,
	}}
	m := NewModel(core)
	m.UseSettings(Settings{
		Store:    settingsStore,
		Memories: mem,
		Locale:   func() string { return "en" },
	})
	m.Select("s1")

	// Sidebar shows draft badge count "2" before opening modal.
	tt := ui.NewTester(m.Root, 1280, 900)
	if !tt.HasText("2") {
		t.Fatalf("expected sidebar draft count badge 2; texts = %q", tt.Texts())
	}

	if err := tt.Click(locales.MemoryTitle()); err != nil {
		t.Fatalf("click sidebar knowledge base: %v", err)
	}
	// Since there are 2 drafts and 0 active entries, OpenMemoryHub lands on Drafts tab.
	if m.memDlg.tab != memoryTabDrafts {
		t.Fatalf("initial tab = %q, want %q", m.memDlg.tab, memoryTabDrafts)
	}

	// Approve d1 and ignore d2 directly through the modal buttons.
	if err := tt.Click("approve " + d1.ID); err != nil {
		t.Fatalf("click approve: %v", err)
	}
	if err := tt.Click("ignore " + d2.ID); err != nil {
		t.Fatalf("click ignore: %v", err)
	}

	if got := mem.DraftCountForProject(proj); got != 0 {
		t.Fatalf("remaining drafts = %d, want 0", got)
	}
	if got := len(mem.ListForProject(proj)); got != 1 {
		t.Fatalf("active entries = %d, want 1", got)
	}

	// Switch to Knowledge Base tab and click Export .md KB.
	if err := tt.Click(locales.MemoryTabActive()); err != nil {
		t.Fatalf("click active tab: %v", err)
	}
	if err := tt.Click(locales.MemoryExportKB()); err != nil {
		t.Fatalf("click export kb: %v", err)
	}

	if _, err := os.Stat(filepath.Join(proj, ".agent-desk", "kb", "INDEX.md")); err != nil {
		t.Fatalf("expected exported .agent-desk/kb/INDEX.md: %v", err)
	}
}

// A failed "ignore forever" write must surface an error toast and leave the
// draft in the inbox so the user can retry.
func TestMemoryModalIgnoreDraftFailureShowsErrorAndKeepsDraft(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	settingsStore, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	mem, err := config.OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	d, added, err := mem.AddDraft(config.MemoryEntry{
		Project:  proj,
		Category: config.MemoryCategoryBuildTest,
		Title:    "Ignore transient failure",
		Content:  "Noise draft.",
	})
	if err != nil || !added {
		t.Fatalf("AddDraft = (%v, %v)", added, err)
	}
	// Block the ignore list: a non-empty directory where the file should go.
	if err := os.MkdirAll(filepath.Join(dir, "memory-ignored.json", "blocker"), 0o755); err != nil {
		t.Fatal(err)
	}

	core := newFakeCore()
	core.sessions = []agent.Snapshot{{ID: "s1", Title: "Dev session", Provider: agent.Codex, Cwd: proj, Repo: proj}}
	m := NewModel(core)
	m.UseSettings(Settings{Store: settingsStore, Memories: mem, Locale: func() string { return "en" }})
	m.Select("s1")
	tt := ui.NewTester(m.Root, 1280, 900)
	if err := tt.Click(locales.MemoryTitle()); err != nil {
		t.Fatalf("click sidebar knowledge base: %v", err)
	}
	if err := tt.Click("ignore " + d.ID); err != nil {
		t.Fatalf("click ignore: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.MemorySaveFailed()) {
		t.Fatalf("no error toast after failed ignore; texts = %q", tt.Texts())
	}
	if tt.HasText(locales.MemoryDraftIgnored()) {
		t.Fatalf("success toast shown for a failed ignore; texts = %q", tt.Texts())
	}
	if got := mem.DraftCountForProject(proj); got != 1 {
		t.Fatalf("draft count after failed ignore = %d, want 1", got)
	}
}

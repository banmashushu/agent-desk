package view

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/locales"
)

func TestProjectRulesEditorSyncAndShortcutsModal(t *testing.T) {
	dir := t.TempDir()
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = dir
	core.replace(sessions)

	m := NewModel(core)
	tt := ui.NewTester(m.Root, 1280, 900)

	// Open Project Rules modal from sidebar project heading, write AGENTS.md, and save.
	if err := tt.Click(locales.RulesOpen(filepath.Base(dir))); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !m.rulesDlg.open {
		t.Fatal("rules modal did not open")
	}
	m.rulesDlg.content = "# Rules\nAlways run go test.\n"
	tt.Frame()
	if err := tt.Click(locales.EnvSave()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	raw, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil || string(raw) != "# Rules\nAlways run go test.\n" {
		t.Fatalf("saved AGENTS.md = %q, %v", raw, err)
	}
	m.rulesDlg.open = false
	tt.Frame()

	// Trigger Sync from CLI via Command Palette.
	m.OpenPalette()
	m.palette.query = "sync"
	tt.Frame()
	if err := tt.Click(locales.SyncSession()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !slices.Equal(core.synced, []string{sessions[0].ID}) {
		t.Fatalf("synced = %v", core.synced)
	}

	// Open Keyboard Shortcuts cheat sheet modal.
	m.OpenShortcuts()
	tt.Frame()
	if !tt.HasText(locales.ShortcutsTitle()) || !tt.HasText("⌘ K") || !tt.HasText("⌘ J") {
		t.Fatalf("shortcuts modal missing content; texts = %q", tt.Texts())
	}
}

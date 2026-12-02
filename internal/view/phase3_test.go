package view

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestMCPPanelImportModalAndDeleteArchived(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].MCPServers = []agent.MCPStatus{
		{Name: "github", Status: "failed", Error: "missing token"},
		{Name: "idea", Status: "connected"},
	}
	core.replace(sessions)
	core.external = []agent.ExternalSession{
		{Provider: agent.Codex, ProviderID: "cli-1", Title: "Fix cache bug", Cwd: "/src/api", UpdatedAt: time.Now()},
	}
	core.archived = []agent.Snapshot{
		{ID: "arch-1", Title: "Old experiment", Provider: agent.Claude, Status: agent.StatusDone},
	}

	m := NewModel(core)
	store, err := config.Open(t.TempDir() + "/settings.json")
	if err != nil {
		t.Fatal(err)
	}
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
	})
	tt := ui.NewTester(m.Root, 1280, 1800)

	// MCP section renders in side panel with connected count and error line.
	if !tt.HasText(locales.PanelMCP()) || !tt.HasText("1/2") || !tt.HasText("github") || !tt.HasText("missing token") {
		t.Fatalf("MCP panel missing; texts = %q", tt.Texts())
	}

	// Open Import CLI session modal and import the external session.
	if err := tt.Click(locales.ImportButton()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Fix cache bug") || !tt.HasText(filepath.FromSlash("/src/api")) {
		t.Fatalf("import modal missing item; texts = %q", tt.Texts())
	}
	if err := tt.Click(locales.ImportOpen() + " Fix cache bug"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.importDlg.open || len(core.imported) != 1 || core.imported[0].ProviderID != "cli-1" {
		t.Fatalf("import state: open=%v imported=%+v", m.importDlg.open, core.imported)
	}

	// Open Settings and permanently delete the archived session.
	m.OpenSettings()
	tt.Frame()
	if err := tt.Click(locales.SettingsDeleteArchived() + " Old experiment"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !slices.Equal(core.deletedArch, []string{"arch-1"}) || len(core.ArchivedSessions()) != 0 {
		t.Fatalf("deletedArch=%v remaining=%+v", core.deletedArch, core.ArchivedSessions())
	}
}

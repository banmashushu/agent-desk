package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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

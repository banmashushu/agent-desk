package view

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestOverviewStatsSnippetsLibraryAndDiffNav(t *testing.T) {
	dir := t.TempDir()
	store, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	snippets, err := config.OpenSnippets(filepath.Join(dir, "snippets.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := snippets.Add(config.Snippet{Name: "Perf check", Text: "Profile allocations and hot loops."}); err != nil {
		t.Fatal(err)
	}

	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Branch = "agent-desk/feature-1"
	sessions[0].Model = "claude-sonnet-4-6"
	sessions[0].Usage = agent.Usage{Input: 100_000, Cached: 75_000, Output: 5_000}
	core.replace(sessions)
	core.changes = map[string]changes.Result{
		sessions[0].ID: {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{
					{Path: "a.go", Status: "modified", Added: 3},
					{Path: "b.go", Status: "added", Added: 10},
				},
			},
		},
	}

	m := NewModel(core)
	m.UseSettings(Settings{
		Store:    store,
		Snippets: snippets,
		Locale:   func() string { return "en" },
	})
	tt := ui.NewTester(m.Root, 1280, 900)

	// Clickable branch badge in session header.
	if !tt.HasText("agent-desk/feature-1") {
		t.Fatalf("branch badge missing; texts = %q", tt.Texts())
	}

	// Snippets list includes built-ins plus saved custom snippet, and inserts into composer.
	all := m.allSnippets()
	if len(all) != 6 || all[5].name != "Perf check" {
		t.Fatalf("allSnippets = %+v", all)
	}
	m.insertSnippet(sessions[0].ID, all[5].text)
	if !strings.Contains(*m.draft(sessions[0].ID), "Profile allocations") {
		t.Fatalf("draft = %q", *m.draft(sessions[0].ID))
	}

	// Diff modal Next/Prev navigation steps across changed files.
	m.openDiffModal(core.changes[sessions[0].ID].Changes.Files)
	tt.Frame()
	if !tt.HasText("1 / 2") {
		t.Fatalf("diff file counter missing; texts = %q", tt.Texts())
	}
	if err := tt.Click(locales.DiffNextFile()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.diffFile != "b.go" || !tt.HasText("2 / 2") {
		t.Fatalf("after next file: diffFile=%q texts=%q", m.diffFile, tt.Texts())
	}
	m.diffOpen = false
	tt.Frame()

	// Overview stats show token totals, cache hit %, and estimated cost.
	m.OpenOverview()
	tt.Frame()
	if !tt.HasText(locales.OverviewStatCost()) || !tt.HasText("75%") || !tt.HasText("~$0.17") {
		t.Fatalf("overview stats missing; texts = %q", tt.Texts())
	}
}

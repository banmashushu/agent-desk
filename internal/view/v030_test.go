package view

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/buildinfo"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestGlobalSearchOpensFiltersAndJumps(t *testing.T) {
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{
			ID: "s1", Title: "Redis pool audit", Provider: agent.Claude, Cwd: "/repo/api", Status: agent.StatusDone,
			Items: []agent.Item{{ID: "i1", Kind: agent.ItemAgent, Text: "Fixed redis_timeout bug in pool.go"}},
		},
		{
			ID: "s2", Title: "Frontend layout", Provider: agent.Codex, Cwd: "/repo/web", Status: agent.StatusDone,
			Items: []agent.Item{{ID: "i2", Kind: agent.ItemAgent, Text: "Updated sidebar width"}},
		},
	})
	core.archived = []agent.Snapshot{
		{
			ID: "s3", Title: "Archived cache notes", Provider: agent.Codex, Cwd: "/repo/api", Status: agent.StatusDone,
			Items: []agent.Item{{ID: "i3", Kind: agent.ItemAgent, Text: "Old redis_timeout workaround"}},
		},
	}

	m := NewModel(core)
	m.Refresh()
	m.selected = "s2"
	tt := newTester(t, m)

	m.OpenGlobalSearch()
	m.globalSearch.query = "redis_timeout"
	tt.Frame()

	if !tt.HasText("Redis pool audit") || !tt.HasText("Archived cache notes") {
		t.Fatalf("global search missing hits: %q", tt.Texts())
	}
	// Clicking active hit selects s1, closes modal, opens find bar with query, and expands transcript.
	if err := tt.Click("Redis pool audit"); err != nil {
		t.Fatalf("click hit: %v", err)
	}
	tt.Frame()
	if m.selected != "s1" || m.globalSearch.open || !m.findOpen || m.findQuery != "redis_timeout" {
		t.Fatalf("after hit click: selected=%q open=%v findOpen=%v findQuery=%q", m.selected, m.globalSearch.open, m.findOpen, m.findQuery)
	}
}

func TestMergePreviewShowsConflictPrecheck(t *testing.T) {
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "parent", Title: "Main", Provider: agent.Codex, Cwd: "/repo", Status: agent.StatusDone},
		{ID: "child", ParentID: "parent", Title: "Fixer", Provider: agent.Claude, Cwd: "/wt/c", Worktree: "/wt/c", Branch: "agent-desk/fixer", Base: "1234567", Status: agent.StatusDone},
	})
	core.changes = map[string]changes.Result{
		"child": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{{Path: "main.go", Status: "modified", Added: 4, Deleted: 1}},
			},
		},
	}
	core.mergeConflicts = []string{"main.go"}

	m := NewModel(core)
	m.Refresh()
	m.selected = "parent"
	m.confirmMerge = "child"
	m.startMergeCheck("child")
	tt := newTester(t, m)

	if !tt.HasText(locales.MergeCheckConflictCount("1")) || !tt.HasText(locales.MergeCheckConflictBadge()) {
		t.Fatalf("merge preview missing conflict pre-check UI: %q", tt.Texts())
	}

	// Clean merge case
	core.mergeConflicts = nil
	m.startMergeCheck("child")
	tt.Frame()
	if !tt.HasText(locales.MergeCheckClean()) {
		t.Fatalf("merge preview missing clean badge: %q", tt.Texts())
	}
}

func TestLongTranscriptWindowingAndExpansion(t *testing.T) {
	items := make([]agent.Item, 0, 100)
	for i := range 100 {
		kind := agent.ItemUser
		if i%2 == 1 {
			kind = agent.ItemAgent
		}
		items = append(items, agent.Item{
			ID:   fmt.Sprintf("m-%03d", i),
			Kind: kind,
			Text: fmt.Sprintf("Message number %03d", i),
		})
	}
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "long", Title: "Long chat", Provider: agent.Codex, Cwd: "/repo", Status: agent.StatusDone, Items: items},
	})
	m := NewModel(core)
	m.Refresh()
	m.selected = "long"
	tt := newTester(t, m)
	// Scroll to the top of the virtualized transcript list where the banner sits.
	m.transcript("long").ScrollTo(0, ui.Start)
	tt.Frame()

	wantBanner := locales.TranscriptShowEarlier(strconv.Itoa(40), strconv.Itoa(40))
	if !tt.HasText(wantBanner) {
		t.Fatalf("missing load-earlier banner %q in long transcript", wantBanner)
	}
	// Clicking Show earlier reveals all 100 items (40 hidden <= step 60).
	if err := tt.Click(wantBanner); err != nil {
		t.Fatalf("click load earlier: %v", err)
	}
	tt.Frame()
	if tt.HasText(wantBanner) {
		t.Fatalf("load-earlier banner should disappear after expanding all hidden items")
	}
}

func TestAboutChangelogModalAndUpdateCheck(t *testing.T) {
	buildinfo.SetChangelog("# Changelog\n\n## v0.3.0\n- Global search")
	r := newSettingsRig(t)
	r.m.OpenSettings()
	tt := ui.NewTester(r.m.Root, 1280, 2600)

	if !tt.HasText(locales.AboutChangelog()) || !tt.HasText(locales.AboutCheckUpdates()) {
		t.Fatalf("About section missing Changelog / Check updates buttons")
	}
	if err := tt.Click(locales.AboutChangelog()); err != nil {
		t.Fatalf("click Changelog: %v", err)
	}
	tt.Frame()
	if !r.m.changelogOpen || !tt.HasText(locales.AboutChangelogTitle()) {
		t.Fatalf("changelog modal did not open")
	}
	r.m.changelogOpen = false
	r.m.finishUpdateCheck(buildinfo.UpdateResult{
		Current:      "v0.3.0",
		Latest:       "v0.4.0",
		ReleaseURL:   "https://github.com/banmashushu/agent-desk/releases/tag/v0.4.0",
		ReleaseNotes: "### Highlights\n- Auto release CI",
		HasUpdate:    true,
	}, nil)
	tt.Frame()
	if !tt.HasText("↑ v0.4.0") || !tt.HasText(locales.AboutOpenRelease()) {
		t.Fatalf("missing sidebar update badge or Open release button: %q", tt.Texts())
	}
}

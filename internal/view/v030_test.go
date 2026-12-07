package view

import (
	"context"
	"fmt"
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/buildinfo"
	"agent-desk/internal/changes"
	"agent-desk/internal/config"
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
		AssetName:    "agent-desk-0.4.0-darwin-arm64.zip",
		AssetURL:     "https://github.com/banmashushu/agent-desk/releases/download/v0.4.0/agent-desk-0.4.0-darwin-arm64.zip",
		HasUpdate:    true,
	}, nil)
	tt.Frame()
	if !tt.HasText("↑ v0.4.0") || !tt.HasText(locales.AboutOpenRelease()) || !tt.HasText(locales.AboutDownloadUpdate()) {
		t.Fatalf("missing sidebar update badge, Download & update, or Open release button: %q", tt.Texts())
	}
}

func TestSidebarNavCollapseTogglePersists(t *testing.T) {
	r := newSettingsRig(t)
	tt := newTester(t, r.m)

	// Expanded by default: full labeled rows are visible.
	if !tt.HasText(locales.WfCanvasOpen()) {
		t.Fatalf("expected expanded nav item %q", locales.WfCanvasOpen())
	}
	if err := tt.Click(locales.SidebarNavCollapse()); err != nil {
		t.Fatalf("click nav collapse: %v", err)
	}
	tt.Frame()
	if !r.store.Get().NavCollapsed || !r.m.isNavCollapsed() {
		t.Fatal("NavCollapsed should persist as true in settings store")
	}
	if !tt.HasText(locales.SidebarNavExpand()) {
		t.Fatalf("expected collapsed toggle label %q", locales.SidebarNavExpand())
	}
	// Clicking compact icon while collapsed still opens Skills Hub.
	if err := tt.Click(locales.SkillsNavTitle()); err != nil {
		t.Fatalf("click compact skills icon: %v", err)
	}
	tt.Frame()
	if !r.m.skillsDlg.open {
		t.Fatal("compact skills icon did not open Skills Hub")
	}
	// Expand again.
	r.m.skillsDlg.open = false
	tt.Frame()
	if err := tt.Click(locales.SidebarNavExpand()); err != nil {
		t.Fatalf("click nav expand: %v", err)
	}
	tt.Frame()
	if r.store.Get().NavCollapsed || !tt.HasText(locales.WfCanvasOpen()) {
		t.Fatalf("nav should be expanded again (persisted=%v)", r.store.Get().NavCollapsed)
	}
}

func TestSettingsCLIVersionProbeAndUpgrade(t *testing.T) {
	r := newSettingsRig(t)
	r.m.settings.hooks.InUse = config.Tools{
		Claude:      "/usr/local/bin/claude",
		Codex:       "/opt/homebrew/bin/codex",
		Antigravity: "/usr/local/bin/agy",
		Git:         "/usr/bin/git",
	}
	versions := map[string]string{
		"/usr/local/bin/claude":   "2.1.332 (Claude Code)",
		"/opt/homebrew/bin/codex": "codex-cli 0.172.0",
		"/usr/local/bin/agy":      "1.5.20",
	}
	latest := map[string]string{
		"claude":      "2.1.340",
		"codex":       "0.172.0",
		"antigravity": "",
	}
	var upgraded []string
	r.m.probeCLI = func(_ context.Context, bin string) string { return versions[bin] }
	r.m.probeCLILatest = func(_ context.Context, key, _ string) string { return latest[key] }
	r.m.upgradeCLI = func(_ context.Context, key, bin string) (string, error) {
		upgraded = append(upgraded, key)
		if key == "claude" {
			versions[bin] = "2.1.340 (Claude Code)"
		}
		return "updated", nil
	}

	r.m.OpenSettings()
	tt := ui.NewTester(r.m.Root, 1280, 2600)

	if !tt.HasText("2.1.332 (Claude Code)") || !tt.HasText("codex-cli 0.172.0") || !tt.HasText("1.5.20") {
		t.Fatalf("missing probed CLI versions in Settings: %q", tt.Texts())
	}
	// Codex is already up to date (0.172.0 == 0.172.0) and Antigravity has no
	// detected newer version, so neither should expose an Upgrade button.
	if err := tt.Click(locales.ToolUpgrade() + " Codex"); err == nil {
		t.Fatalf("expected no Upgrade button for up-to-date Codex")
	}
	if err := tt.Click(locales.ToolUpgrade() + " Antigravity"); err == nil {
		t.Fatalf("expected no Upgrade button when no newer version is detected")
	}
	if !tt.HasText(locales.ToolUpToDateBadge()) {
		t.Fatalf("expected %q badge for up-to-date CLI in %q", locales.ToolUpToDateBadge(), tt.Texts())
	}
	// Claude has a verified update (2.1.332 -> 2.1.340), so its Upgrade button appears.
	if err := tt.Click(locales.ToolUpgrade() + " Claude"); err != nil {
		t.Fatalf("click Upgrade Claude: %v", err)
	}
	tt.Frame()
	if len(upgraded) != 1 || upgraded[0] != "claude" {
		t.Fatalf("upgraded = %v, want [claude]", upgraded)
	}
	if !tt.HasText("2.1.340 (Claude Code)") {
		t.Fatalf("upgraded Claude version missing: %q", tt.Texts())
	}
	// Once upgraded to 2.1.340, Claude's Upgrade button disappears.
	if err := tt.Click(locales.ToolUpgrade() + " Claude"); err == nil {
		t.Fatalf("expected Upgrade Claude button to hide once already at latest version")
	}
}

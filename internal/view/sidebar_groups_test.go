package view

import (
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestTheSidebarGroupsSessionsByProject(t *testing.T) {
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "a1", Title: "Fix login", Cwd: "/src/shop", Provider: agent.Codex},
		{ID: "b1", Title: "Docs", Cwd: "/src/blog", Provider: agent.Claude},
		{ID: "a2", ParentID: "a1", Title: "Tests", Cwd: "/home/.agent-desk/worktrees/shop-1", Repo: "/src/shop", Provider: agent.Codex},
		{ID: "a3", Title: "Refactor", Cwd: "/home/.agent-desk/worktrees/shop-2/pkg", Repo: "/src/shop", Provider: agent.Claude},
	})
	m := NewModel(core)
	var got []string
	for _, it := range m.sidebarItems() {
		if it.row.ID == "" {
			got = append(got, "#"+filepath.ToSlash(it.project))
		} else {
			got = append(got, it.row.ID)
		}
	}
	wantCollapsed := []string{"#/src/shop", "a1", "a3", "#/src/blog", "b1"}
	if len(got) != len(wantCollapsed) {
		t.Fatalf("items (default collapsed children) = %v, want %v", got, wantCollapsed)
	}
	for i := range wantCollapsed {
		if got[i] != wantCollapsed[i] {
			t.Fatalf("items = %v, want %v", got, wantCollapsed)
		}
	}
	// Expanding a1's sub-agent tree reveals its child a2 under shop.
	m.childTreeOverride["a1"] = true
	got = nil
	for _, it := range m.sidebarItems() {
		if it.row.ID == "" {
			got = append(got, "#"+filepath.ToSlash(it.project))
		} else {
			got = append(got, it.row.ID)
		}
	}
	wantExpanded := []string{"#/src/shop", "a1", "a2", "a3", "#/src/blog", "b1"}
	if len(got) != len(wantExpanded) {
		t.Fatalf("items (expanded children) = %v, want %v", got, wantExpanded)
	}
	for i := range wantExpanded {
		if got[i] != wantExpanded[i] {
			t.Fatalf("items = %v, want %v", got, wantExpanded)
		}
	}
	tt := newTester(t, m)
	if !tt.HasText("shop") || !tt.HasText("blog") {
		t.Fatal("no project headings")
	}
	m.Select("a3")
	m.SelectAdjacent(1)
	if m.selected != "b1" {
		t.Fatalf("after the last of a project comes the next project's first, as shown: %q", m.selected)
	}
	single := NewModel(newFakeCore())
	var singleHeadings int
	for _, it := range single.sidebarItems() {
		if it.row.ID == "" {
			singleHeadings++
		}
	}
	if singleHeadings != 1 {
		t.Fatalf("single project headings = %d, want 1", singleHeadings)
	}
}

func TestTheHeaderOpensTheSessionsFolder(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = "/src/shop"
	core.replace(sessions)
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	var revealed, opened []string
	m.reveal = func(p string) { revealed = append(revealed, p) }
	m.openTerminal = func(p string) error { opened = append(opened, p); return errors.New("no terminal") }
	tt := newTester(t, m)
	clickSessionMenu(t, tt, locales.RevealFolder())
	tt.Frame()
	clickSessionMenu(t, tt, locales.OpenTerminal())
	tt.Frame()
	if len(revealed) != 1 || revealed[0] != "/src/shop" || len(opened) != 1 || opened[0] != "/src/shop" {
		t.Fatalf("revealed %v, opened %v", revealed, opened)
	}
	tt.Frame()
	if !tt.HasText(locales.OpenTerminalFailed()) {
		t.Fatalf("a failed terminal is not said: %q", tt.Texts())
	}
	if err := terminalAt("-a"); err == nil {
		t.Fatal("a folder that reads as a flag went to open")
	}
}

func TestFindStepsThroughTheTranscript(t *testing.T) {
	if got := findItems([]agent.Item{{Text: "Run the TESTS"}, {Title: "go test ./..."}, {Text: "nothing"}}, " test "); len(got) != 2 || got[1] != 1 {
		t.Fatalf("matches = %v", got)
	}
	if findItems([]agent.Item{{Text: "x"}}, "  ") != nil {
		t.Fatal("an empty query matched")
	}
	m := NewModel(newFakeCore())
	items := m.Menu(MenuHooks{Do: func(fn func()) { fn() }})
	choose(t, items, locales.MenuFind())
	if !m.findOpen {
		t.Fatal("the menu opens no find bar")
	}
	tt := newTester(t, m)
	tt.Type("tested")
	tt.Frame()
	if m.findQuery != "tested" || m.foundQuery != "tested" {
		t.Fatalf("query %q, found %q", m.findQuery, m.foundQuery)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(time.Second)
	if m.findOpen {
		t.Fatal("Escape keeps the find bar")
	}
}

func TestSidebarProjectFoldPinPersistenceLimitAndChildToggle(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	sessions := []agent.Snapshot{
		{ID: "p1-active", Title: "Active task", Cwd: "/src/alpha", Provider: agent.Codex, Status: agent.StatusWorking, UpdatedAt: now},
		{ID: "p1-parent", Title: "Parent", Cwd: "/src/alpha", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now.Add(-1 * time.Minute)},
		{ID: "p1-kid-done", ParentID: "p1-parent", Title: "Done kid", Cwd: "/src/alpha", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now.Add(-1 * time.Minute)},
	}
	// Add 6 more completed root sessions in /src/alpha so total idle trees = 7 (> defaultProjectVisibleTrees=5).
	for i := 1; i <= 6; i++ {
		sessions = append(sessions, agent.Snapshot{
			ID:        "p1-old-" + strconv.Itoa(i),
			Title:     "Old " + strconv.Itoa(i),
			Cwd:       "/src/alpha",
			Provider:  agent.Codex,
			Status:    agent.StatusDone,
			UpdatedAt: now.Add(-time.Duration(i+2) * time.Minute),
		})
	}
	sessions = append(sessions, agent.Snapshot{
		ID:        "p2-root",
		Title:     "Beta task",
		Cwd:       "/src/beta",
		Provider:  agent.Claude,
		Status:    agent.StatusDone,
		UpdatedAt: now.Add(-20 * time.Minute),
	})

	core := newFakeCore()
	core.replace(sessions)
	m := NewModel(core)
	m.UseSettings(Settings{Store: store, Locale: func() string { return "en" }})
	m.Select("p1-active")

	// 1) Idle sub-agent is collapsed by default, and excess idle trees in /src/alpha
	// are collapsed into a "Show 2 more…" row.
	items := m.sidebarItems()
	hasKid := false
	showMoreHidden := 0
	for _, it := range items {
		if it.row.ID == "p1-kid-done" {
			hasKid = true
		}
		if it.showMoreProject == filepath.Clean("/src/alpha") {
			showMoreHidden = it.hiddenCount
		}
	}
	if hasKid {
		t.Fatal("expected completed child session to be collapsed by default")
	}
	if showMoreHidden != 2 {
		t.Fatalf("showMoreHidden = %d, want 2", showMoreHidden)
	}

	// Clicking the child toggle pill expands p1-parent's child, and clicking Show more reveals remaining trees.
	tt := ui.NewTester(m.Root, 1280, 1400)
	tt.Frame()
	if err := tt.Click(locales.SidebarChildrenToggle() + " p1-parent"); err != nil {
		t.Fatalf("click child toggle: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Done kid") {
		t.Fatal("expected child session visible after clicking toggle pill")
	}
	if err := tt.Click(locales.SidebarShowMore("2")); err != nil {
		t.Fatalf("click show more: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Old 6") {
		t.Fatal("expected hidden old session visible after clicking Show more")
	}

	// 2) Pin /src/beta (moves to top) and fold /src/alpha, then verify both persist in settings.json.
	m.toggleProjectPinned("/src/beta")
	m.setProjectFolded("/src/alpha", true)
	if got := m.allSidebarProjects(); len(got) != 2 || got[0] != filepath.Clean("/src/beta") {
		t.Fatalf("pinned project not sorted first: %v", got)
	}

	// Reload into a brand-new Model to verify persistence across restarts.
	reopened := NewModel(core)
	reopened.UseSettings(Settings{Store: store, Locale: func() string { return "en" }})
	if !reopened.foldedProjects[filepath.Clean("/src/alpha")] {
		t.Fatal("expected folded /src/alpha persisted across restart")
	}
	if !reopened.pinnedProjects[filepath.Clean("/src/beta")] {
		t.Fatal("expected pinned /src/beta persisted across restart")
	}

	// 3) Single-project filter shows only the selected project (expanded even if folded).
	reopened.sidebarProject = filepath.Clean("/src/alpha")
	filtered := reopened.sidebarItems()
	for _, it := range filtered {
		if it.project == filepath.Clean("/src/beta") || it.row.ID == "p2-root" {
			t.Fatalf("filtered sidebar leaked /src/beta item: %+v", it)
		}
	}
	if len(filtered) <= 1 {
		t.Fatalf("expected focused folded project /src/alpha to expand its sessions, got %+v", filtered)
	}

	// 4) Archive finished in project archives all idle trees (7 roots + 1 child)
	// while keeping the active session and other projects untouched.
	m.archiveCompletedInProject("/src/alpha", headingStats(t, m, "/src/alpha").archivableIDs)
	if len(core.archived) != 8 {
		t.Fatalf("archived %d sessions, want 8 (7 finished roots + 1 child)", len(core.archived))
	}
	if len(core.Sessions()) != 2 {
		t.Fatalf("remaining sessions = %d, want 2 (p1-active + p2-root)", len(core.Sessions()))
	}
}

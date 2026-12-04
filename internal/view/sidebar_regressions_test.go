package view

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func headingStats(t *testing.T, m *Model, project string) projectGroupStats {
	t.Helper()
	for _, it := range m.sidebarItems() {
		if it.row.ID == "" && it.showMoreProject == "" && it.project == filepath.Clean(project) {
			return it.projectStats
		}
	}
	t.Fatalf("no heading for %s", project)
	return projectGroupStats{}
}

func archivedIDs(core *fakeCore) []string {
	var ids []string
	for _, s := range core.ArchivedSessions() {
		ids = append(ids, s.ID)
	}
	slices.Sort(ids)
	return ids
}

// D1: the project menu's "Archive finished (N)" archives exactly the N
// sessions it counted under the search, never a filtered-out, pinned, busy
// or assistant session.
func TestProjectArchiveFinishedArchivesExactlyWhatItCounts(t *testing.T) {
	now := time.Now()
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "s-hit", Title: "Fix needle", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusDone, UpdatedAt: now},
		{ID: "s-miss1", Title: "Docs", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusDone, UpdatedAt: now.Add(-time.Minute)},
		{ID: "s-miss2", Title: "Refactor", Cwd: "/src/shop", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now.Add(-2 * time.Minute)},
		{ID: "s-pin", Title: "needle pinned", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusDone, Pinned: true, UpdatedAt: now.Add(-3 * time.Minute)},
		{ID: "s-busy", Title: "needle busy", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusWorking, UpdatedAt: now.Add(-4 * time.Minute)},
		{ID: "s-comp", Title: "needle assistant", Cwd: "/src/shop", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now.Add(-5 * time.Minute)},
		{ID: "b-hit", Title: "needle blog", Cwd: "/src/blog", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now.Add(-6 * time.Minute)},
	})
	m := NewModel(core)
	m.companionFallback = config.Companion{Name: "Dot", SessionID: "s-comp"}
	m.Select("b-hit")
	m.sidebarQuery = "needle"

	st := headingStats(t, m, "/src/shop")
	if st.archivable != 1 || !slices.Equal(st.archivableIDs, []string{"s-hit"}) {
		t.Fatalf("menu scope = %d %v, want 1 [s-hit]", st.archivable, st.archivableIDs)
	}

	tt := newTester(t, m)
	tt.Frame()
	if err := tt.RightClick("shop"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// The project heading's menu is drawn in the window (lobe
	// overlay.ContextMenu), so its items are found and clicked as text.
	label := locales.SidebarArchiveProjectDone("1")
	if !tt.HasText(locales.SidebarPinProject()) || !tt.HasText(locales.SidebarCollapseOthers()) {
		t.Fatalf("the project menu did not open; texts=%q", tt.Texts())
	}
	if !tt.HasText(label) {
		t.Fatalf("the project menu should offer %q; texts=%q", label, tt.Texts())
	}
	if err := tt.Click(label); err != nil {
		t.Fatalf("project menu item: %v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if got := archivedIDs(core); !slices.Equal(got, []string{"s-hit"}) {
		t.Fatalf("archived %v, want exactly the counted [s-hit]", got)
	}
}

// D1: the IDs the menu counted are checked again when the archive runs.
func TestProjectArchiveFinishedRechecksEachSessionWhenItRuns(t *testing.T) {
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "a", Title: "A", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusDone},
		{ID: "b", Title: "B", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusDone},
		{ID: "c", Title: "C", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusDone},
		{ID: "x", Title: "X", Cwd: "/src/blog", Provider: agent.Codex, Status: agent.StatusDone},
	})
	m := NewModel(core)
	ids := headingStats(t, m, "/src/shop").archivableIDs
	if !slices.Equal(ids, []string{"a", "b", "c"}) {
		t.Fatalf("counted %v", ids)
	}
	// Meanwhile b starts working and c is pinned.
	core.replace([]agent.Snapshot{
		{ID: "a", Title: "A", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusDone},
		{ID: "b", Title: "B", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusWorking},
		{ID: "c", Title: "C", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusDone, Pinned: true},
		{ID: "x", Title: "X", Cwd: "/src/blog", Provider: agent.Codex, Status: agent.StatusDone},
	})
	m.Refresh()
	m.archiveCompletedInProject("/src/shop", append(ids, "x", "gone"))
	if got := archivedIDs(core); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("archived %v, want [a] (b busy, c pinned, x another project, gone missing)", got)
	}
}

// D2: a focused project with no match under a filter shows the empty state
// and stays focused; only a project no longer offered is dropped.
func TestFocusedProjectSurvivesAFilterWithoutMatches(t *testing.T) {
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "a1", Title: "Alpha idle", Cwd: "/src/a", Provider: agent.Codex, Status: agent.StatusDone},
		{ID: "b1", Title: "Beta running", Cwd: "/src/b", Provider: agent.Claude, Status: agent.StatusWorking},
	})
	m := NewModel(core)
	m.Select("a1")
	m.sidebarProject = filepath.Clean("/src/a")
	m.sidebarFilter = filterRunning
	if items := m.sidebarItems(); len(items) != 0 {
		t.Fatalf("focused /src/a has no running session; want no items (empty state), got %+v", items)
	}
	if m.sidebarProject != filepath.Clean("/src/a") {
		t.Fatalf("focus dropped to %q", m.sidebarProject)
	}
	tt := newTester(t, m)
	tt.Frame()
	if !tt.HasText(locales.SidebarNoMatch()) || tt.HasText("Beta running") {
		t.Fatalf("want the empty state for /src/a, not /src/b; texts=%q", tt.Texts())
	}
	m.sidebarFilter = filterAll
	tt.Frame()
	var rows []string
	for _, it := range m.sidebarItems() {
		if it.row.ID != "" {
			rows = append(rows, it.row.ID)
		}
	}
	if m.sidebarProject != filepath.Clean("/src/a") || !slices.Equal(rows, []string{"a1"}) {
		t.Fatalf("back on All: focus %q rows %v, want /src/a [a1]", m.sidebarProject, rows)
	}
	m.sidebarProject = filepath.Clean("/src/gone")
	m.sidebarItems()
	if m.sidebarProject != "" {
		t.Fatalf("a project not offered should be dropped, got %q", m.sidebarProject)
	}
}

func shownIDs(m *Model) []string {
	var ids []string
	for _, r := range m.shownRows() {
		ids = append(ids, r.ID)
	}
	return ids
}

// D3: opening a child of a tree folded by hand lists it, and the tree folds
// again as set once the user moves on; an unselected busy child does not
// override the manual fold.
func TestOpeningAChildOfAFoldedTreeShowsIt(t *testing.T) {
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "p", Title: "Parent", Cwd: "/src/x", Provider: agent.Codex, Status: agent.StatusDone},
		{ID: "k", ParentID: "p", Title: "Kid", Cwd: "/src/x", Provider: agent.Codex, Status: agent.StatusDone},
		{ID: "p2", Title: "Parent two", Cwd: "/src/x", Provider: agent.Codex, Status: agent.StatusDone},
		{ID: "k2", ParentID: "p2", Title: "Busy kid", Cwd: "/src/x", Provider: agent.Codex, Status: agent.StatusWorking},
		{ID: "q", Title: "Other", Cwd: "/src/x", Provider: agent.Codex, Status: agent.StatusDone},
	})
	m := NewModel(core)
	m.Select("p")
	m.childTreeOverride["p"] = false
	m.childTreeOverride["p2"] = false
	if slices.Contains(shownIDs(m), "k") || slices.Contains(shownIDs(m), "k2") {
		t.Fatalf("manual folds not kept: %v", shownIDs(m))
	}

	m.Select("k") // from the parent's chat
	if !slices.Contains(shownIDs(m), "k") {
		t.Fatalf("selected child hidden: %v", shownIDs(m))
	}
	if slices.Contains(shownIDs(m), "k2") {
		t.Fatal("an unselected busy child broke its tree's manual fold")
	}

	m.Select("q")
	if slices.Contains(shownIDs(m), "k") {
		t.Fatalf("the manual fold should return once the child is left: %v", shownIDs(m))
	}

	m.Select("p")
	m.OpenSplit("k")
	if !slices.Contains(shownIDs(m), "k") {
		t.Fatalf("child in the split hidden: %v", shownIDs(m))
	}
}

// D4: session and draft rows follow the interface's text size.
func TestSidebarRowTextFollowsTheInterfaceSize(t *testing.T) {
	def := *theme.Default().Tokens(false)
	if ti, sub := sidebarRowText(&def); ti != 13 || sub != 11 || sidebarRowHeight(&def) != 42 {
		t.Fatalf("default = %v/%v/%v, want 13/11/42", ti, sub, sidebarRowHeight(&def))
	}
	big := resized(def, config.MaxFontSize)
	ti, sub := sidebarRowText(&big)
	if ti != 21 || sub != 19 {
		t.Fatalf("at %v: %v/%v, want 21/19", config.MaxFontSize, ti, sub)
	}
	if h := sidebarRowHeight(&big); h < 1.25*(ti+sub)+8 {
		t.Fatalf("row height %v cannot hold two lines of %v and %v", h, ti, sub)
	}
}

// rowTester draws only what draw draws, under the default theme at the
// interface text size size: no title bar, chat, active-agents strip or other
// rows that could show the same text.
func rowTester(size float32, draw func(c *ui.Context, tk *theme.Tokens)) *ui.Tester {
	tt := ui.NewTester(func(c *ui.Context) {
		themeFor("", size).Apply(c)
		tk := theme.TokensOf(c)
		ui.Column(c).Width(320).Children(func() { draw(c, tk) })
	}, 400, 200)
	tt.Frame()
	return tt
}

type rowBoxes struct {
	row, title, sub ui.Rect
}

// sessionRowBoxes draws one unread session row alone: being unread, the
// row's button is named "<title>, <unread>", so the title text is the only
// element named just <title> and Find returns the text itself.
func sessionRowBoxes(t *testing.T, size float32) rowBoxes {
	t.Helper()
	m := NewModel(newFakeCore())
	s := agent.Snapshot{ID: "row-under-test", Title: "Readable title", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusDone, UpdatedAt: time.Now()}
	delete(m.seen, s.ID)
	if !m.unread(s) {
		t.Fatal("the row under test should be unread")
	}
	tt := rowTester(size, func(c *ui.Context, tk *theme.Tokens) {
		m.sessionRow(c, tk, sidebarItem{row: sessionRow{Snapshot: s}})
	})
	name := s.Title + ", " + locales.SessionUnread()
	sub := providerName(s.Provider) + " · " + sessionStatus(s)
	row, ok1 := tt.Find(name)
	title, ok2 := tt.Find(s.Title)
	subtitle, ok3 := tt.Find(sub)
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("size %v: row %v title %v subtitle %v; texts=%q", size, ok1, ok2, ok3, tt.Texts())
	}
	if title.H >= row.H*0.9 {
		t.Fatalf("size %v: %q found the row (%+v), not its title text", size, s.Title, title)
	}
	return rowBoxes{row, title, subtitle}
}

// draftRowBoxes draws the draft row alone. Its button and its title text
// both read the new-session title, so title is whichever Find returns; sub
// (provider · worktree) is unique.
func draftRowBoxes(t *testing.T, size float32) rowBoxes {
	t.Helper()
	m := NewModel(newFakeCore())
	m.newSession.worktree = true
	s := agent.Snapshot{ID: draftSessionID, Provider: agent.Codex}
	tt := rowTester(size, func(c *ui.Context, tk *theme.Tokens) {
		m.draftSidebarRow(c, tk, s)
	})
	first, ok1 := tt.Find(locales.NewSessionTitle())
	sub, ok2 := tt.Find(providerName(s.Provider) + " · " + locales.DraftWorktreeShort())
	if !ok1 || !ok2 {
		t.Fatalf("size %v: draft title %v subtitle %v; texts=%q", size, ok1, ok2, tt.Texts())
	}
	return rowBoxes{title: first, sub: sub}
}

// The title and the line under it grow with the interface's text size and
// stay apart and inside their row, for session rows and the draft row.
func TestSidebarRowsStayReadableAtTheLargestSize(t *testing.T) {
	small := sessionRowBoxes(t, config.DefaultFontSize)
	big := sessionRowBoxes(t, config.MaxFontSize)
	if big.title.H < small.title.H*1.3 || big.sub.H < small.sub.H*1.3 {
		t.Fatalf("session row text did not grow: title %v→%v, subtitle %v→%v", small.title.H, big.title.H, small.sub.H, big.sub.H)
	}
	for _, b := range []rowBoxes{small, big} {
		if b.sub.Y < b.title.Y+b.title.H-0.5 {
			t.Fatalf("subtitle %+v overlaps title %+v", b.sub, b.title)
		}
		if b.title.Y < b.row.Y-0.5 || b.sub.Y+b.sub.H > b.row.Y+b.row.H+0.5 {
			t.Fatalf("text outside its row: row %+v title %+v subtitle %+v", b.row, b.title, b.sub)
		}
	}
	if big.row.H <= small.row.H {
		t.Fatalf("the row did not grow with its text: %v→%v", small.row.H, big.row.H)
	}

	for _, size := range []float32{config.DefaultFontSize, config.MaxFontSize} {
		b := draftRowBoxes(t, size)
		tk := themeFor("", size).Tokens(false)
		titleSize, _ := sidebarRowText(tk)
		if b.title.H < sidebarRowHeight(tk)*0.9 {
			// Find returned the title text itself.
			if b.sub.Y < b.title.Y+b.title.H-0.5 {
				t.Fatalf("size %v: draft subtitle %+v overlaps title %+v", size, b.sub, b.title)
			}
		} else if b.sub.Y-b.title.Y < titleSize || b.sub.Y+b.sub.H > b.title.Y+b.title.H+0.5 {
			// Find returned the row's button: a title line at least
			// titleSize tall must fit between its top and the subtitle,
			// and the subtitle stays inside it.
			t.Fatalf("size %v: draft row %+v has no room for a %v title above subtitle %+v", size, b.title, titleSize, b.sub)
		}
	}
	ds, db := draftRowBoxes(t, config.DefaultFontSize), draftRowBoxes(t, config.MaxFontSize)
	if db.sub.H < ds.sub.H*1.3 || db.title.H <= ds.title.H {
		t.Fatalf("draft row did not grow: subtitle %v→%v, title %v→%v", ds.sub.H, db.sub.H, ds.title.H, db.title.H)
	}
}

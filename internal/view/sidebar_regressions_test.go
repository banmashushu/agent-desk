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
	label := locales.SidebarArchiveProjectDone("1")
	if !slices.Contains(tt.Menu(), label) {
		t.Fatalf("menu = %q, want %q", tt.Menu(), label)
	}
	if err := tt.ChooseMenuItem(label); err != nil {
		t.Fatal(err)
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

func sidebarRig(t *testing.T, size float32) (*Model, *ui.Tester) {
	t.Helper()
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	st := store.Get()
	st.Appearance.FontSize = size
	if err := store.Save(st); err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "r0", Title: "Shown in the chat", Cwd: "/src/shop", Provider: agent.Claude, Status: agent.StatusDone},
		{ID: "r1", Title: "Readable title", Cwd: "/src/shop", Provider: agent.Codex, Status: agent.StatusDone},
	})
	m := NewModel(core)
	m.UseSettings(Settings{Store: store, Locale: func() string { return "en" }})
	return m, ui.NewTester(m.Root, 1280, 820)
}

func TestSidebarRowsStayReadableAtTheLargestSize(t *testing.T) {
	small, smallT := sidebarRig(t, config.DefaultFontSize)
	big, bigT := sidebarRig(t, config.MaxFontSize)
	for _, m := range []*Model{small, big} {
		m.Select("r0") // r1 is drawn only in the sidebar
	}
	smallT.Frame()
	bigT.Frame()
	sub := providerName(agent.Codex) + " · " + sessionStatus(agent.Snapshot{Status: agent.StatusDone})
	st, ok1 := smallT.Find("Readable title")
	bt, ok2 := bigT.Find("Readable title")
	bs, ok3 := bigT.Find(sub)
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("rows not drawn: %v %v %v; texts=%q", ok1, ok2, ok3, bigT.Texts())
	}
	if bt.H < st.H*1.3 {
		t.Fatalf("title height %v at %v vs %v at %v: the row ignores the interface size", bt.H, config.MaxFontSize, st.H, config.DefaultFontSize)
	}
	if bs.Y < bt.Y+bt.H-0.5 {
		t.Fatalf("subtitle %+v overlaps title %+v at the largest size", bs, bt)
	}

	// The draft row too.
	for _, m := range []*Model{small, big} {
		m.openNewSessionAt(t.TempDir())
		m.newSession.worktree = true
	}
	smallT.Frame()
	bigT.Frame()
	draftSub := providerName(big.draftSnapshot().Provider) + " · " + locales.DraftWorktreeShort()
	ds, ok1 := smallT.Find(draftSub)
	db, ok2 := bigT.Find(draftSub)
	if !ok1 || !ok2 {
		t.Fatalf("draft rows not drawn: %v %v; texts=%q", ok1, ok2, bigT.Texts())
	}
	if db.H < ds.H*1.3 {
		t.Fatalf("draft subtitle height %v vs %v: the draft row ignores the interface size", db.H, ds.H)
	}
}

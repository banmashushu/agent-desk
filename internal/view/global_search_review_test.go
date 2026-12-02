package view

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/session"
	"agent-desk/internal/store"
	"agent-desk/locales"
	"github.com/egoist/mygo/ui"
)

// Real session persistence, manager search, and Desk archive/worktree semantics.
// Unrelated UI dependencies are supplied by the repo's test double. The session
// manager gets no CLI drivers and starts no external processes.
type reviewDiskCore struct {
	*fakeCore
	desk       *app.Desk
	restoreErr error
	queries    []string
}

func (c *reviewDiskCore) Sessions() []agent.Snapshot         { return c.desk.Sessions() }
func (c *reviewDiskCore) ArchivedSessions() []agent.Snapshot { return c.desk.ArchivedSessions() }
func (c *reviewDiskCore) SearchSessions(q string, archived bool, limit int) []agent.SessionSearchHit {
	c.queries = append(c.queries, q)
	return c.desk.SearchSessions(q, archived, limit)
}
func (c *reviewDiskCore) Unarchive(id string) error {
	c.restoreErr = c.desk.Unarchive(id)
	return c.restoreErr
}

type reviewSeed struct {
	id, title, parent, worktree, steps string
	archived                           bool
	provider                           agent.Provider
	items                              []agent.Item
}

func reviewStore(t *testing.T, seeds ...reviewSeed) *reviewDiskCore {
	t.Helper()
	dir := t.TempDir()
	st, err := store.OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	metas := make([]store.SessionMeta, 0, len(seeds))
	for i, seed := range seeds {
		who := seed.provider
		if who == "" {
			who = agent.Codex
		}
		metas = append(metas, store.SessionMeta{ID: seed.id, Title: seed.title, ParentID: seed.parent, Worktree: seed.worktree, StepsJSON: seed.steps, Cwd: dir, Archived: seed.archived, Provider: who, Status: agent.StatusDone, CreatedAt: time.Unix(10000, 0), UpdatedAt: time.Unix(int64(10000-i), 0)})
		if len(seed.items) == 0 {
			continue
		}
		l, err := st.OpenLog(seed.id)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range seed.items {
			if err := l.Append(it); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.PutAll(metas); err != nil {
		t.Fatal(err)
	}
	mgr := session.NewManager(session.Options{Store: st})
	t.Cleanup(mgr.Close)
	return &reviewDiskCore{fakeCore: newFakeCore(), desk: app.NewDesk(mgr, nil)}
}

func reviewSearch(t *testing.T, m *Model, tt *ui.Tester, q string) {
	t.Helper()
	if err := tt.Click(locales.GlobalSearchOpen()); err != nil {
		t.Fatal(err)
	}
	tt.Type(q)
	tt.Frame()
	if !m.globalSearch.open || m.globalSearch.query != q {
		t.Fatalf("open=%v query=%q; expected sidebar-opened, focused input %q", m.globalSearch.open, m.globalSearch.query, q)
	}
}

func reviewClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
}

func reviewRows(n int) []agent.Item {
	out := make([]agent.Item, n)
	for i := range out {
		out[i] = agent.Item{ID: strconv.Itoa(i), Kind: agent.ItemUser, Text: fmt.Sprintf("message %03d", i)}
	}
	return out
}

func TestReviewSearchLatestItem(t *testing.T) {
	rows := reviewRows(110)
	rows[3].Text = "first report of needle"
	rows[96].Text = "most recent report of needle"
	c := reviewStore(t, reviewSeed{id: "other", title: "Unrelated"}, reviewSeed{id: "history", title: "Reports", items: rows})
	m := NewModel(c)
	tt := newTester(t, m)
	reviewSearch(t, m, tt, "needle")
	if len(m.globalSearch.hits) != 1 || m.globalSearch.hits[0].ItemID != "96" || !tt.HasText(rows[96].Text) {
		t.Fatalf("unexpected hits: %+v", m.globalSearch.hits)
	}
	reviewClick(t, tt, "Reports")
	tt.Advance(time.Second)
	first, last := m.transcript("history").Visible()
	t.Logf("selected=%q result.item=%q result.snippet=%q visible rows=%d..%d findMatch=%d oldest visible=%v newest visible=%v", m.selected, m.globalSearch.hits[0].ItemID, m.globalSearch.hits[0].Snippet, first, last, m.findMatch, tt.HasText(rows[3].Text), tt.HasText(rows[96].Text))
	if !tt.HasText(rows[96].Text) {
		t.Fatal("click did not reveal the advertised result")
	}
}

func TestReviewSearchToolOutputReveal(t *testing.T) {
	c := reviewStore(t, reviewSeed{id: "other", title: "Unrelated"}, reviewSeed{id: "tools", title: "Chain", items: []agent.Item{
		{ID: "prompt", Kind: agent.ItemUser, Text: "Diagnose this environment"},
		{ID: "one", Kind: agent.ItemTool, Title: "test program", Text: "release probe key appears here"},
		{ID: "two", Kind: agent.ItemTool, Title: "inspect output", Text: "no issues"},
	}})
	m := NewModel(c)
	tt := newTester(t, m)
	reviewSearch(t, m, tt, "probe key")
	if !tt.HasText("release probe key appears here") {
		t.Fatal("missing search preview")
	}
	reviewClick(t, tt, "Chain")
	t.Logf("selected=%s groupOpen=%v itemOpen=%v exact output present=%v", m.selected, m.openToolGroups["tools/tg:one"], m.openTools["tools/one"], tt.HasText("release probe key appears here"))
	if !tt.HasText("release probe key appears here") {
		t.Fatal("searched output is still hidden after clicking the hit")
	}
}

func TestReviewSearchArchivedTree(t *testing.T) {
	c := reviewStore(t, reviewSeed{id: "other", title: "Unrelated"}, reviewSeed{id: "parent", title: "Past parent", archived: true}, reviewSeed{id: "child", title: "Past child", parent: "parent", archived: true, items: []agent.Item{{ID: "c", Kind: agent.ItemAgent, Text: "only the child has this needle"}}})
	m := NewModel(c)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)
	reviewSearch(t, m, tt, "needle")
	if len(m.globalSearch.hits) != 1 || !m.globalSearch.hits[0].Archived {
		t.Fatalf("unexpected hits %+v", m.globalSearch.hits)
	}
	reviewClick(t, tt, "Past child")
	t.Logf("selected=%q restoreErr=%v active=%d archived=%d toast=%v", m.selected, c.restoreErr, len(c.Sessions()), len(c.ArchivedSessions()), tt.HasText(locales.ArchiveFailed()))
	if m.selected != "child" {
		t.Fatal("archive search could not open the matching child")
	}
}

func TestReviewSearchRestoredWithoutWorktree(t *testing.T) {
	c := reviewStore(t, reviewSeed{id: "other", title: "Unrelated"}, reviewSeed{id: "arch", title: "Past standalone", archived: true, worktree: filepath.Join(t.TempDir(), "deleted-checkout"), items: []agent.Item{{ID: "a", Kind: agent.ItemAgent, Text: "archived needle"}}})
	m := NewModel(c)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)
	reviewSearch(t, m, tt, "needle")
	reviewClick(t, tt, "Past standalone")
	t.Logf("selected=%q restoreErr=%v active=%d archived=%d errorToast=%v", m.selected, c.restoreErr, len(c.Sessions()), len(c.ArchivedSessions()), tt.HasText(locales.ArchiveFailed()))
	if m.selected != "arch" {
		t.Fatal("session restored but search abandoned the jump")
	}
}

func TestReviewSearchFilterBeforeLimit(t *testing.T) {
	seeds := []reviewSeed{{id: "other", title: "Unrelated"}}
	for i := range 80 {
		seeds = append(seeds, reviewSeed{id: fmt.Sprintf("codex-%03d", i), title: fmt.Sprintf("common newer %03d", i), provider: agent.Codex, archived: true})
	}
	seeds = append(seeds, reviewSeed{id: "claude", title: "common older Claude item", provider: agent.Claude, archived: true})
	c := reviewStore(t, seeds...)
	m := NewModel(c)
	tt := newTester(t, m)
	reviewSearch(t, m, tt, "common")
	hits := c.SearchSessions("common", true, 1000)
	if len(hits) != 81 || hits[80].Provider != agent.Claude {
		t.Fatalf("test precondition: all hits=%d", len(hits))
	}
	reviewClick(t, tt, providerName(agent.Claude))
	t.Logf("all backend hits=%d returned=%d filtered=%q noMatches=%v", len(hits), len(m.globalSearch.hits), m.globalSearch.provider, tt.HasText(locales.GlobalSearchNoMatch()))
	if tt.HasText(locales.GlobalSearchNoMatch()) {
		t.Fatal("valid Claude hit outside first 80 results lost")
	}
}

func TestReviewSearchStaleClickable(t *testing.T) {
	c := reviewStore(t, reviewSeed{id: "other", title: "Unrelated"}, reviewSeed{id: "arch", title: "Past standalone", archived: true, items: []agent.Item{{ID: "a", Kind: agent.ItemAgent, Text: "only alpha is in the archive"}}})
	m := NewModel(c)
	tt := newTester(t, m)
	reviewSearch(t, m, tt, "alpha")
	var workers []func()
	m.post = func(f func()) { f() }
	m.background = func(f func()) { workers = append(workers, f) }
	tt.Type("s")
	tt.Frame()
	if m.globalSearch.query != "alphas" || !m.globalSearch.running || len(workers) != 1 {
		t.Fatalf("failed to park search: q=%q running=%t workers=%d", m.globalSearch.query, m.globalSearch.running, len(workers))
	}
	shown := tt.HasText("Past standalone")
	if !shown {
		t.Log("old hit not shown")
		return
	}
	reviewClick(t, tt, "Past standalone")
	t.Logf("new query=%q prior result clickable=%v jobs before restore execution=%d", m.globalSearch.query, shown, len(workers))
	if len(workers) != 2 {
		t.Fatalf("expected pending search and restore; got %d", len(workers))
	}
	for _, f := range workers {
		f()
	}
	tt.Frame()
	t.Logf("selected=%q archive now has %d sessions; transcript query=%q new search has %d hits", m.selected, len(c.ArchivedSessions()), m.findQuery, len(m.globalSearch.hits))
	if m.selected == "arch" && len(c.ArchivedSessions()) == 0 {
		t.Fatal("click on obsolete result restored an unrelated archived session")
	}
}

func TestReviewSearchSnippet(t *testing.T) {
	for _, sub := range []struct{ name, prefix string }{
		{"CRLF log", strings.Repeat("x\r\n", 180)}, {"Unicode (Kelvin signs)", strings.Repeat("K", 180)},
	} {
		t.Run(sub.name, func(t *testing.T) {
			c := reviewStore(t, reviewSeed{id: "log", title: "Transcript", archived: true, items: []agent.Item{{ID: "m", Kind: agent.ItemTool, Title: "read", Text: sub.prefix + "NEEDLE" + strings.Repeat("z", 300)}}})
			hits := c.SearchSessions("needle", true, 80)
			if len(hits) != 1 {
				t.Fatalf("backend hits=%d", len(hits))
			}
			t.Logf("snippet=%q", hits[0].Snippet)
			if !strings.Contains(hits[0].Snippet, "NEEDLE") {
				t.Fatal("result preview omitted its only match")
			}
		})
	}
}

func TestReviewWindowReadingWhileGrowing(t *testing.T) {
	for _, initial := range []int{80, 100} {
		t.Run(strconv.Itoa(initial), func(t *testing.T) {
			c := newFakeCore()
			rows := reviewRows(initial)
			s := agent.Snapshot{ID: "long", Title: "Long history", Provider: agent.Codex, Status: agent.StatusWorking, Items: rows}
			c.replace([]agent.Snapshot{s})
			m := NewModel(c)
			tt := newTester(t, m)
			list := m.transcript("long")
			// Reach early text via the list's normal scrolling mechanism; once
			// reading it, model an agent appending additional finished rows.
			at := 4
			before := at
			if initial > 80 {
				before = initial - 60 + at - 1
			}
			list.ScrollTo(at, ui.Start)
			tt.Frame()
			if !tt.HasText(rows[before].Text) || list.AtEnd() {
				t.Fatalf("reading precondition missing for %s", rows[before].Text)
			}
			total := initial + 1
			if initial > 80 {
				total += 16
			}
			s.Items = reviewRows(total)
			c.replace([]agent.Snapshot{s})
			m.Refresh()
			tt.Frame()
			tt.Advance(time.Second)
			f, l := list.Visible()
			t.Logf("appended %d: reading %q remains visible=%v new visual-row range=%d..%d first key=%v", total-initial, rows[before].Text, tt.HasText(rows[before].Text), f, l, list.Key(f))
			if !tt.HasText(rows[before].Text) {
				t.Fatal("incoming events removed the message being read from the visible window")
			}
		})
	}
}

func TestReviewWindowAfterGlobalFindCloses(t *testing.T) {
	rows := reviewRows(150)
	rows[100].Text = "searchable tail entry"
	c := reviewStore(t, reviewSeed{id: "other", title: "Unrelated"}, reviewSeed{id: "history", title: "Reports", items: rows})
	m := NewModel(c)
	tt := newTester(t, m)
	reviewSearch(t, m, tt, "searchable")
	reviewClick(t, tt, "Reports")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	list := m.transcript("history")
	list.ScrollTo(0, ui.Start)
	tt.Frame()
	t.Logf("findOpen=%v limit=%d row0=%v first ever message visible=%v", m.findOpen, m.transcriptLimit["history"], list.Key(0), tt.HasText(rows[0].Text))
	if m.findOpen {
		t.Fatal("test prerequisite: find bar stayed open")
	}
	if tt.HasText(rows[0].Text) {
		t.Fatal("a search of the visible tail permanently disabled the session's collapsed window")
	}
}

func TestReviewWindowShowEarlierAndLocalFind(t *testing.T) {
	rows := reviewRows(200)
	rows[4].Text = "rare old target"
	c := newFakeCore()
	c.replace([]agent.Snapshot{{ID: "long", Title: "Long history", Provider: agent.Codex, Items: rows}})
	m := NewModel(c)
	tt := newTester(t, m)
	list := m.transcript("long")
	list.ScrollTo(0, ui.Start)
	tt.Frame()
	banner := locales.TranscriptShowEarlier("60", "140")
	reviewClick(t, tt, banner)
	t.Logf("after earlier: limit=%d first visible key=%v", m.transcriptLimit["long"], list.Key(1))
	if m.transcriptLimit["long"] != 120 || list.Key(1) != itemKey("80") {
		t.Fatalf("first reveal did not load 60 earlier entries")
	}
	m.OpenFind()
	tt.Frame()
	tt.Type("rare old target")
	tt.Frame()
	t.Logf("local find: target visible=%v findMatch=%d", tt.HasText(rows[4].Text), m.findMatch)
	// Some MyGo List tests include out-of-view overscan. Check committed list
	// positions as well as whether the tree contains the target text.
	f, l := list.Visible()
	t.Logf("full rows visible=%d..%d, expected target index=4", f, l)
	if f > 4 || l < 4 {
		t.Error("local find reports a match without scrolling to the hidden old message")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	list.ScrollTo(0, ui.Start)
	tt.Frame()
	reviewClick(t, tt, locales.TranscriptShowAll())
	if list.Key(0) != itemKey("0") || m.transcriptLimit["long"] != -1 {
		t.Fatal("show all left a truncated transcript")
	}
}

func TestReviewSearchLateRestoreStealsSelection(t *testing.T) {
	c := reviewStore(t, reviewSeed{id: "other", title: "Current unrelated"}, reviewSeed{id: "new", title: "Second active choice", items: []agent.Item{{ID: "u", Kind: agent.ItemUser, Text: "second-query"}}}, reviewSeed{id: "old", title: "First archived choice", archived: true, items: []agent.Item{{ID: "v", Kind: agent.ItemUser, Text: "first-query"}}})
	m := NewModel(c)
	tt := newTester(t, m)
	reviewSearch(t, m, tt, "first-query")
	var jobs []func()
	m.post = func(f func()) { f() }
	m.background = func(f func()) { jobs = append(jobs, f) }
	reviewClick(t, tt, "First archived choice")
	if len(jobs) != 1 {
		t.Fatalf("could not park archive restore: got %d jobs", len(jobs))
	}
	oldRestore := jobs[0]
	m.background = func(f func()) { f() }
	reviewClick(t, tt, locales.GlobalSearchOpen())
	m.globalSearch.query = ""
	tt.Frame()
	tt.Type("second-query")
	tt.Frame()
	if m.globalSearch.query != "second-query" {
		t.Fatalf("search query=%q", m.globalSearch.query)
	}
	reviewClick(t, tt, "Second active choice")
	if m.selected != "new" {
		t.Fatalf("newer user selection=%s", m.selected)
	}
	oldRestore()
	tt.Frame()
	t.Logf("newer search chose new / second-query; delayed archive completion changed selected=%q and findQuery=%q", m.selected, m.findQuery)
	if m.selected != "new" {
		t.Fatal("obsolete restore completion stole the current session and find bar")
	}
}

func TestReviewSearchNewerResultsAndArchiveToggle(t *testing.T) {
	c := reviewStore(t, reviewSeed{id: "other", title: "Active common", items: []agent.Item{{ID: "a", Kind: agent.ItemUser, Text: "common rare"}}}, reviewSeed{id: "old", title: "Archived common", archived: true, items: []agent.Item{{ID: "b", Kind: agent.ItemAgent, Text: "common"}}})
	m := NewModel(c)
	tt := newTester(t, m)
	reviewSearch(t, m, tt, "common")
	if len(m.globalSearch.hits) != 2 {
		t.Fatalf("all=%d", len(m.globalSearch.hits))
	}
	reviewClick(t, tt, locales.GlobalSearchIncludeArchived())
	if len(m.globalSearch.hits) != 1 || m.globalSearch.hits[0].Archived {
		t.Fatalf("unexpected active hits=%+v", m.globalSearch.hits)
	}
	reviewClick(t, tt, locales.GlobalSearchIncludeArchived())
	var jobs []func()
	m.post = func(f func()) { f() }
	m.background = func(f func()) { jobs = append(jobs, f) }
	m.globalSearch.query = "absent"
	tt.Frame()
	m.globalSearch.query = "rare"
	tt.Frame()
	if len(jobs) != 2 {
		t.Fatalf("jobs=%d", len(jobs))
	}
	jobs[1]()
	jobs[0]()
	tt.Frame()
	t.Logf("reverse completions: query=%s result=%s count=%d", m.globalSearch.query, m.globalSearch.hits[0].SessionID, len(m.globalSearch.hits))
	if len(m.globalSearch.hits) != 1 || m.globalSearch.hits[0].SessionID != "other" {
		t.Fatal("older completion replaced newer query")
	}
}

func TestReviewSearchJobsAfterDialogClose(t *testing.T) {
	seeds := []reviewSeed{{id: "active", title: "Current"}}
	for i := range 5 {
		seeds = append(seeds, reviewSeed{id: fmt.Sprintf("archive%d", i), title: fmt.Sprintf("Past %d", i), archived: true, items: []agent.Item{{ID: "log", Kind: agent.ItemTool, Text: strings.Repeat("output ", 20000)}}})
	}
	c := reviewStore(t, seeds...)
	m := NewModel(c)
	tt := newTester(t, m)
	var jobs []func()
	m.post = func(f func()) { f() }
	m.background = func(f func()) { jobs = append(jobs, f) }
	reviewClick(t, tt, locales.GlobalSearchOpen())
	for _, letter := range "outlier" {
		tt.Type(string(letter))
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if m.globalSearch.open {
		t.Fatal("dialog still open")
	}
	for _, f := range jobs {
		f()
	}
	t.Logf("closed before pending jobs fired: jobs=%d executed real archive scans for %q", len(jobs), c.queries)
	if len(c.queries) > 1 {
		t.Fatal("abandoned search prefixes still run complete archived-history scans")
	}
}

func TestReviewSearchGreekCase(t *testing.T) {
	c := reviewStore(t, reviewSeed{id: "greek", title: "Transcript", items: []agent.Item{{ID: "m", Kind: agent.ItemUser, Text: "ΤΟ ΣΥΣΤΗΜΑ ΟΝΟΜΑΖΕΤΑΙ ΚΟΣΜΟΣ"}}})
	a := c.SearchSessions("ΚΟΣΜΟΣ", true, 80)
	b := c.SearchSessions("κοσμος", true, 80)
	t.Logf("all uppercase=%d same Greek word with final lowercase sigma=%d; EqualFold=%v", len(a), len(b), strings.EqualFold("ΚΟΣΜΟΣ", "κοσμος"))
	if len(a) != 1 || len(b) != 1 {
		t.Fatal("case-insensitive lookup misses lowercase final sigma")
	}
}

func TestReviewWindowLocalFindFromBottom(t *testing.T) {
	rows := reviewRows(200)
	rows[7].Text = "old unique content"
	c := newFakeCore()
	c.replace([]agent.Snapshot{{ID: "long", Title: "Long history", Provider: agent.Codex, Items: rows}})
	m := NewModel(c)
	tt := newTester(t, m)
	list := m.transcript("long")
	list.ScrollToEnd()
	tt.Frame()
	m.OpenFind()
	tt.Frame()
	beforeFirst, beforeLast := list.Visible()
	if beforeFirst < 150 || !list.AtEnd() {
		t.Fatalf("probe should begin at end; %d..%d", beforeFirst, beforeLast)
	}
	tt.Type("old unique content")
	tt.Frame()
	f, l := list.Visible()
	t.Logf("typed find from actual tail %d..%d; visible %d..%d; target=%d present=%v", beforeFirst, beforeLast, f, l, 7, tt.HasText(rows[7].Text))
	if f > 7 || l < 7 {
		t.Fatal("typed match did not scroll to hidden text")
	}
}

func TestReviewSearchMenuPaletteAndRestoreRoot(t *testing.T) {
	for _, entry := range []string{"menu", "palette"} {
		t.Run(entry, func(t *testing.T) {
			c := reviewStore(t, reviewSeed{id: "active", title: "Current"}, reviewSeed{id: "root", title: "Archived root", archived: true, items: []agent.Item{{ID: "a", Kind: agent.ItemUser, Text: "中文特殊内容🌏"}}}, reviewSeed{id: "kid", title: "Archived child", parent: "root", archived: true})
			m := NewModel(c)
			tt := newTester(t, m)
			menu := m.Menu(MenuHooks{Do: func(f func()) { f() }})
			if entry == "menu" {
				choose(t, menu, locales.GlobalSearchOpen())
			} else {
				choose(t, menu, locales.MenuPalette())
				tt.Frame()
				tt.Type("fulltext")
				tt.Frame()
				tt.Key(0, ui.KeyEnter)
			}
			tt.Frame()
			tt.Type("特殊内容🌏")
			tt.Frame()
			if !m.globalSearch.open || len(m.globalSearch.hits) != 1 || !m.globalSearch.hits[0].Archived {
				t.Fatalf("search entrance failed, open=%t hits=%+v", m.globalSearch.open, m.globalSearch.hits)
			}
			reviewClick(t, tt, "Archived root")
			t.Logf("selected=%s archived remaining=%d active=%d CJK and emoji visible=%t", m.selected, len(c.ArchivedSessions()), len(c.Sessions()), tt.HasText("中文特殊内容🌏"))
			if m.selected != "root" || len(c.ArchivedSessions()) != 0 || len(c.Sessions()) != 3 || !tt.HasText("中文特殊内容🌏") {
				t.Fatal("archived root or its content was not restored")
			}
		})
	}
}

func TestReviewSearchPaletteAnywhere(t *testing.T) {
	c := reviewStore(t, reviewSeed{id: "old", title: "Prior work", archived: true, items: []agent.Item{{ID: "u", Kind: agent.ItemUser, Text: "content"}}})
	m := NewModel(c)
	tt := newTester(t, m)
	choose(t, m.Menu(MenuHooks{Do: func(f func()) { f() }}), locales.MenuPalette())
	tt.Frame()
	tt.Type("fulltext")
	tt.Frame()
	t.Logf("active=%d archived=%d paletteQuery=%q action present=%v", len(c.Sessions()), len(c.ArchivedSessions()), m.palette.query, tt.HasText(locales.GlobalSearchTitle()))
	if !tt.HasText(locales.GlobalSearchTitle()) {
		t.Fatal("global search action disappears when only archived sessions remain")
	}
}

func TestReviewSearchTitleOrHiddenPlan(t *testing.T) {
	for _, kind := range []string{"title", "steps-tool"} {
		t.Run(kind, func(t *testing.T) {
			seed := reviewSeed{id: "target", title: "Other job", items: []agent.Item{{ID: "u", Kind: agent.ItemUser, Text: "Run diagnostics"}}}
			if kind == "title" {
				seed.title = "exact needle by title"
			} else {
				seed.steps = `[{"Title":"Deploy module","Status":"pending"}]`
				seed.items = append(seed.items, agent.Item{ID: "plan", Kind: agent.ItemTool, Title: "update_plan", Text: "exact needle in command output"})
			}
			c := reviewStore(t, reviewSeed{id: "starter", title: "Current"}, seed)
			m := NewModel(c)
			tt := newTester(t, m)
			reviewSearch(t, m, tt, "exact needle")
			if len(m.globalSearch.hits) != 1 {
				t.Fatalf("expected one global hit: %+v", m.globalSearch.hits)
			}
			reviewClick(t, tt, seed.title)
			s, _ := m.Selected()
			count := len(findEntryMatches(buildTranscriptEntries(s), m.findQuery))
			t.Logf("global ItemID=%q selected=%q findOpen=%t transcript matches=%d", m.globalSearch.hits[0].ItemID, m.selected, m.findOpen, count)
			if m.findOpen && count == 0 {
				t.Fatal("opening a global hit landed on a zero-match find bar")
			}
		})
	}
}

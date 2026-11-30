package view

import (
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func ids(rows []sessionRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out
}

func TestNewsSinceTheUserLookedShows(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core) // everything there at start counts as seen
	if m.unread(core.Sessions()[1]) {
		t.Fatal("a session there at start is news")
	}
	sessions := core.Sessions()
	sessions[1].Status, sessions[1].UpdatedAt = agent.StatusDone, time.Now() // the Codex task finished
	core.replace(sessions)
	m.Refresh()
	if !m.unread(m.sessions[1]) {
		t.Fatal("a finished session the user has not seen is not news")
	}
	tt := newTester(t, m)
	if !hasAccess(tt, "Codex task, "+locales.SessionUnread()) {
		t.Fatal("no mark on the unread session")
	}
	m.Select("s-codex")
	m.Refresh()
	m.Select("s-claude")
	if m.unread(m.sessions[1]) {
		t.Fatal("a session the user opened is still news")
	}
}

func TestTheSidebarNarrowsToWhatNeedsTheUser(t *testing.T) {
	core := parentCore() // s-claude (done) > kid-1 (working), kid-2 (waiting); s-codex (working)
	m := NewModel(core)
	m.sidebarFilter = filterAttention
	if got := ids(m.sidebarRows()); len(got) != 2 || got[0] != "s-claude" || got[1] != "kid-2" {
		t.Fatalf("for me = %v: the waiting agent, under its parent", got)
	}
	m.sidebarFilter = filterRunning
	if got := ids(m.sidebarRows()); len(got) != 4 || got[0] != "s-claude" {
		t.Fatalf("at work = %v", got)
	}
	m.sidebarFilter, m.sidebarQuery = filterAll, "  DOCS "
	if got := ids(m.sidebarRows()); len(got) != 2 || got[1] != "kid-2" {
		t.Fatalf("search = %v", got)
	}
	m.sidebarQuery = "nothing like this"
	tt := newTester(t, m)
	if !tt.HasText(locales.SidebarNoMatch()) {
		t.Fatal("an empty search does not say so")
	}
	m.sidebarQuery = ""
	tt.Frame()
	if err := tt.Click(locales.SidebarFilterRunning()); err != nil {
		t.Fatal(err)
	}
	if m.sidebarFilter != filterRunning {
		t.Fatalf("filter = %d", m.sidebarFilter)
	}
}

func TestAnArchivedSessionsDraftWaitsForIt(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	*m.draft("s-codex") = "half a thought"
	*m.draft("s-claude") = ""
	core.replace(core.Sessions()[:0])
	m.Refresh()
	if _, ok := m.drafts["s-codex"]; !ok {
		t.Fatal("a written draft went with its session")
	}
	if _, ok := m.drafts["s-claude"]; ok {
		t.Fatal("an empty draft stays")
	}
}

func TestOpeningASessionReadsItAndKeepsItListed(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	sessions := core.Sessions()
	sessions[1].Status, sessions[1].UpdatedAt = agent.StatusDone, time.Now()
	core.replace(sessions)
	m.Refresh()
	m.sidebarFilter = filterAttention
	m.Select("s-codex") // a click, with no refresh after it
	if got := ids(m.sidebarRows()); len(got) != 1 || got[0] != "s-codex" {
		t.Fatalf("the session shown left the list: %v", got)
	}
	m.Select("s-claude")
	if m.unread(m.sessions[1]) {
		t.Fatal("a session the user opened is still news")
	}
}

func TestNextSessionStaysInTheList(t *testing.T) {
	core := parentCore()
	m := NewModel(core) // s-claude selected
	m.sidebarFilter = filterRunning
	m.SelectAdjacent(1)
	if m.selected != "kid-1" {
		t.Fatalf("next = %q", m.selected)
	}
}

func TestSearchFindsSessionsByWhatWasSaid(t *testing.T) {
	m := NewModel(newFakeCore()) // the Claude session says "Refactored and tested."
	m.sidebarQuery = "REFACTORED"
	if got := ids(m.sidebarRows()); len(got) != 1 || got[0] != "s-claude" {
		t.Fatalf("search by a reply = %v", got)
	}
	long := agent.Snapshot{}
	for i := 0; i < searchedItems+5; i++ {
		long.Items = append(long.Items, agent.Item{Kind: agent.ItemAgent, Text: "x"})
	}
	long.Items[0].Text = "ancient"
	if transcriptHolds(long, "ancient") {
		t.Fatal("a search read past its bound")
	}
}

func TestASearchIsReadAgainOnlyWhenSomethingChanged(t *testing.T) {
	m := NewModel(newFakeCore())
	s := agent.Snapshot{ID: "a", Items: []agent.Item{{Kind: agent.ItemAgent, Text: "alpha"}}}
	if !m.searchTranscript(s, "alpha") || m.searchTranscript(s, "beta") {
		t.Fatal("the first searches are wrong")
	}
	stale := s
	stale.Items = []agent.Item{{Kind: agent.ItemAgent, Text: "beta"}} // same count: still the kept result
	if m.searchTranscript(stale, "beta") {
		t.Fatal("the kept result was not used")
	}
	grown := s.WithItem(agent.Item{Kind: agent.ItemAgent, Text: "beta"})
	if !m.searchTranscript(grown, "beta") {
		t.Fatal("a grown transcript was not read again")
	}
}

func TestTheSessionShownStaysOnlyIfItMatched(t *testing.T) {
	core := newFakeCore() // s-claude (done), s-codex (working)
	m := NewModel(core)   // s-claude selected: done, and looked at
	m.sidebarFilter = filterRunning
	if got := ids(m.sidebarRows()); len(got) != 1 || got[0] != "s-codex" {
		t.Fatalf("an idle session shown under Running = %v", got)
	}
	// One that matched while shown stays as it stops: here it finishes.
	m.Select("s-codex")
	sessions := core.Sessions()
	sessions[1].Status = agent.StatusDone
	core.replace(sessions)
	m.Refresh()
	if got := ids(m.sidebarRows()); len(got) != 1 || got[0] != "s-codex" {
		t.Fatalf("the session shown left as it finished: %v", got)
	}
	// Another filter, and back, forgets it.
	m.sidebarFilter = filterAttention
	m.sidebarRows()
	m.sidebarFilter = filterRunning
	if got := ids(m.sidebarRows()); len(got) != 0 {
		t.Fatalf("a finished session came back under Running: %v", got)
	}
}

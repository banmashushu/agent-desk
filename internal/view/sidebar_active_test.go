package view

import (
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestSidebarActiveSectionShowsWaitingWorkingUnreadAndHidesWhenEmpty(t *testing.T) {
	core := parentCore() // s-claude (done) > kid-1 (working), kid-2 (waiting); s-codex (working)
	m := NewModel(core)

	active := m.sidebarActiveSessions()
	if len(active) != 3 {
		t.Fatalf("expected 3 active sessions (waiting + 2 working), got %d", len(active))
	}
	// Waiting approval session sorts first.
	if active[0].ID != "kid-2" {
		t.Fatalf("expected waiting session kid-2 first, got %q", active[0].ID)
	}

	tt := newTester(t, m)
	if !tt.HasText(locales.SidebarActiveAgents("3")) {
		t.Fatalf("expected pinned running header in sidebar; texts = %q", tt.Texts())
	}

	// Clicking a row in the pinned strip selects that session.
	if err := tt.Click("active " + sessionTitle(active[0])); err != nil {
		t.Fatalf("click pinned active row: %v", err)
	}
	if m.selected != "kid-2" {
		t.Fatalf("expected kid-2 selected, got %q", m.selected)
	}

	// Switching to Running tab hides the pinned strip to avoid duplicate rows.
	m.sidebarFilter = filterRunning
	tt.Frame()
	if tt.HasText(locales.SidebarActiveAgents("3")) {
		t.Fatalf("expected pinned running strip hidden under Running filter")
	}

	// Back to All, mark everything idle & read -> strip hides completely (0 space).
	m.sidebarFilter = filterAll
	sessions := core.Sessions()
	now := time.Now()
	for i := range sessions {
		sessions[i].Status = agent.StatusDone
		sessions[i].Approvals = nil
		sessions[i].UpdatedAt = now
		m.seen[sessions[i].ID] = now
	}
	core.replace(sessions)
	m.Refresh()
	tt.Frame()
	if len(m.sidebarActiveSessions()) != 0 {
		t.Fatalf("expected 0 active sessions once all settled and read")
	}
	if tt.HasText(locales.SidebarActiveAgents("1")) {
		t.Fatalf("expected pinned strip absent when empty")
	}

	// A background session finishes unread -> appears in pinned strip until user clicks it.
	sessions[1].UpdatedAt = now.Add(time.Second)
	core.replace(sessions)
	m.Refresh()
	if got := m.sidebarActiveSessions(); len(got) != 1 || got[0].ID != sessions[1].ID {
		t.Fatalf("expected unread finished session in pinned strip, got %+v", got)
	}
	m.Select(sessions[1].ID)
	if got := m.sidebarActiveSessions(); len(got) != 0 {
		t.Fatalf("expected pinned strip cleared after reading finished session, got %+v", got)
	}
}

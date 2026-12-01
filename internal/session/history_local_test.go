package session

import (
	"testing"

	"agent-desk/internal/agent"
)

// hydrated is a new session that imported total history items.
func hydrated(t *testing.T, h *harness, total int) string {
	t.Helper()
	id := h.newSession()
	if err := h.m.queue(id, cmdHydrate{hist: window(total, total)}); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return len(s.Items) == total })
	return id
}

func syncWith(t *testing.T, h *harness, id string, hist agent.SessionHistory) {
	t.Helper()
	if err := h.m.queue(id, cmdHydrate{hist: hist, replace: true}); err != nil {
		t.Fatal(err)
	}
}

func lastIDs(s agent.Snapshot, n int) []string {
	out := make([]string, 0, n)
	for _, it := range s.Items[max(len(s.Items)-n, 0):] {
		out = append(out, it.ID)
	}
	return out
}

// TestASyncAfterALocalNoteTakesTheCLIsNewTurn keeps a note only agent-desk
// has, as a delegation, from counting as one of the CLI's items: it is not
// in that history, and counting it hid the CLI's next turn.
func TestASyncAfterALocalNoteTakesTheCLIsNewTurn(t *testing.T) {
	h := newHarness(t)
	id := hydrated(t, h, 400)
	note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteDelegated, Title: "claude", Text: "review it", Ref: "child"}
	if err := h.m.Record(id, []agent.Item{note}); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return len(s.Items) == 401 })
	// What marks the note must outlive a restart: it is read back from disk.
	h.m.Close()
	h.open()

	syncWith(t, h, id, window(401, 400))
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Items) == 402 })
	if got := lastIDs(s, 1); got[0] != "h-401" {
		t.Fatalf("the CLI's new turn did not come: %v", got)
	}
}

// TestNotesDeliveredAsAMessageCountOnceInASync counts results handed to the
// agent in one message as the one user message the CLI keeps of them: none
// would bring that message back as a duplicate, each would hide a turn.
func TestNotesDeliveredAsAMessageCountOnceInASync(t *testing.T) {
	h := newHarness(t)
	id := hydrated(t, h, 3)
	results := []agent.Item{
		{Kind: agent.ItemNote, Code: agent.NoteChildResult, Title: "a", Text: "done a", Ref: "c1"},
		{Kind: agent.ItemNote, Code: agent.NoteChildResult, Title: "b", Text: "done b", Ref: "c2"},
	}
	if err := h.m.Deliver(id, results, "[agent-desk] results"); err != nil {
		t.Fatal(err)
	}
	side := <-h.driver.started
	<-side.sent
	side.emit(agent.SessionStarted{ProviderID: "prov-1"}, agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, func(s agent.Snapshot) bool { return len(s.Items) == 5 && !s.Status.Busy() })

	// The CLI has the three, the results as one message, and two turns more.
	syncWith(t, h, id, window(6, 6))
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Items) >= 7 })
	if got := lastIDs(s, 2); len(s.Items) != 7 || got[0] != "h-5" || got[1] != "h-6" {
		t.Fatalf("sync brought %d items, ending %v", len(s.Items), got)
	}
}

func TestHistoryHaveCountsWhatTheAgentsHistoryHas(t *testing.T) {
	items := []agent.Item{
		{Kind: agent.ItemUser}, {Kind: agent.ItemAgent},
		{Kind: agent.ItemNote, Local: true},
		{Kind: agent.ItemNote, Code: agent.NoteTask}, // carried the message that handed it over
		{Kind: agent.ItemTool}, {Kind: agent.ItemThinking},
		// Written before notes were marked: a delegation never reaches the
		// agent, a child's result may have.
		{Kind: agent.ItemNote, Code: agent.NoteDelegated},
		{Kind: agent.ItemNote, Code: agent.NoteChildResult},
	}
	if got := historyHave(items); got != 6 {
		t.Fatalf("have = %d, want 6", got)
	}
}

// TestAForkKeepsWhereItsImportStarted keeps a fork of a long imported
// session counting its history from the same place: its agent's history is
// a copy of the original's, oldest turns and all, and counting from the
// start would bring its newest turns back twice.
func TestAForkKeepsWhereItsImportStarted(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	if err := h.m.queue(id, cmdHydrate{hist: window(1000, 400)}); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return len(s.Items) == 400 })
	waitFor(t, func() bool { return skippedOf(h, id) == 600 })

	fork, err := h.m.Fork(id)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return skippedOf(h, fork) >= 0 })
	if got := skippedOf(h, fork); got != 600 {
		t.Fatalf("the fork counts from %d, want 600", got)
	}
}

func skippedOf(h *harness, id string) int {
	for _, sm := range h.m.opts.Store.List() {
		if sm.ID == id {
			return sm.HistorySkipped
		}
	}
	return -1
}

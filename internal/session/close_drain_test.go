package session

import (
	"testing"

	"agent-desk/internal/agent"
)

// TestQuittingKeepsWhatWasAlreadyAccepted keeps a message and a rename that
// were accepted right before quitting: the actor may see the manager's
// context end before it reads them, and must still write them down.
func TestQuittingKeepsWhatWasAlreadyAccepted(t *testing.T) {
	for i := range 40 {
		h := newHarness(t)
		id := h.newSession()
		h.session(id, status(agent.StatusIdle))
		if err := h.m.Send(id, "hello"); err != nil {
			t.Fatal(err)
		}
		if err := h.m.Rename(id, "renamed"); err != nil {
			t.Fatal(err)
		}
		h.m.Close()

		h.open()
		s := h.session(id, func(agent.Snapshot) bool { return true })
		if s.Title != "renamed" {
			t.Fatalf("run %d: title after restart = %q, want %q", i, s.Title, "renamed")
		}
		if len(s.Items) == 0 || s.Items[0].Kind != agent.ItemUser || s.Items[0].Text != "hello" {
			t.Fatalf("run %d: items after restart = %+v, want the user's message", i, s.Items)
		}
		if s.Status.Busy() {
			t.Fatalf("run %d: status after restart = %v, want not busy", i, s.Status)
		}
		h.m.Close()
	}
}

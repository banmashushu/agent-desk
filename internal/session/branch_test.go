package session

import (
	"testing"

	"agent-desk/internal/agent"
)

// TestASessionFollowsItsWorktreesBranch keeps the branch a session is moved
// onto, as when it comes back from the archive on another branch, across a
// restart.
func TestASessionFollowsItsWorktreesBranch(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	h.session(id, status(agent.StatusIdle))
	if err := h.m.SetBranch(id, "feature"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.Branch == "feature" })
	h.m.Close()

	h.open()
	if s := h.session(id, func(agent.Snapshot) bool { return true }); s.Branch != "feature" {
		t.Fatalf("branch after restart = %q, want feature", s.Branch)
	}
	if err := h.m.SetBranch("nobody", "x"); err == nil {
		t.Fatal("set the branch of an unknown session")
	}
}

package session

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// TestASessionHeldElsewhereSaysSo tells the user another client holds the
// session, not just to try again: trying again fails until it lets go.
func TestASessionHeldElsewhereSaysSo(t *testing.T) {
	h := newHarness(t)
	h.driver.startErr = fmt.Errorf("%w: thread th-1 already has an active writer", agent.ErrHeldElsewhere)
	id := h.newSession()
	if err := h.m.Send(id, "hello"); err != nil {
		t.Fatal(err)
	}
	s := h.session(id, status(agent.StatusFailed))
	if last, _ := s.LastItem(); last.Code != agent.NoteHeldElsewhere {
		t.Fatalf("items = %+v", s.Items)
	}
}

// TestAnImportWorksAsTheUserStartsSessions gives an imported session the
// permission the user starts that agent's sessions with.
func TestAnImportWorksAsTheUserStartsSessions(t *testing.T) {
	h := newHarnessWith(t, func(o *Options) {
		o.StartPermission = func(agent.Provider) agent.Permission { return agent.PermissionAuto }
	})
	id, err := h.m.Import(agent.ExternalSession{Provider: agent.Codex, ProviderID: "th-7", Title: "CLI", Cwd: "/repo", UpdatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if s := h.session(id, status(agent.StatusIdle)); s.Permission != agent.PermissionAuto {
		t.Fatalf("imported at %q, want auto", s.Permission)
	}
}

// TestAParentGoingUpTakesItsAgentsUp has the agents a session started
// follow it up as they follow it down: letting a reviewer answer for the
// parent lets it answer for them.
func TestAParentGoingUpTakesItsAgentsUp(t *testing.T) {
	h := newHarness(t)
	root := h.newSession() // Codex, auto-edit
	kid := h.child(root)
	grandkid := h.child(kid)
	if err := h.m.SetPermission(root, agent.PermissionAuto); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{kid, grandkid} {
		h.session(id, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionAuto })
	}
	if err := h.m.SetPermission(root, agent.PermissionEdit); err != nil {
		t.Fatal(err)
	}
	h.session(grandkid, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionEdit })
}

// TestStoppingWorkLeftBetweenTurnsLetsTheAgentGo stops what still asks
// after the turn ended, as background agents of Claude's do: the agent is
// not in a turn to interrupt, so its process goes, and the asking with it.
func TestStoppingWorkLeftBetweenTurnsLetsTheAgentGo(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "fix it")
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	agentSide.emit(agent.ApprovalRequested{Approval: agent.Approval{ID: "a1", Kind: agent.ApprovalCommand, Title: "cat > x"}})
	h.session(id, status(agent.StatusWaiting))
	if err := h.m.Interrupt(id); err != nil {
		t.Fatal(err)
	}
	s := h.session(id, status(agent.StatusInterrupted))
	if len(s.Approvals) != 0 {
		t.Fatalf("approvals left = %+v", s.Approvals)
	}
	waitUntil(t, func() bool { _, _, closed := agentSide.state(); return closed })
}

// TestAnAgentListingASessionTwiceListsItOnce keeps one row per session:
// two would share one key in the import list, and one tick.
func TestAnAgentListingASessionTwiceListsItOnce(t *testing.T) {
	ext := agent.ExternalSession{Provider: agent.Codex, ProviderID: "th-2", Title: "CLI", Cwd: "/repo", UpdatedAt: time.Now()}
	drv := &listingDriver{fakeDriver: newFakeDriver(), external: []agent.ExternalSession{ext, ext}}
	h := newHarnessWith(t, func(o *Options) { o.Drivers = map[agent.Provider]agent.Driver{agent.Codex: drv} })
	listed, err := h.m.ListExternal(context.Background())
	if err != nil || len(listed) != 1 {
		t.Fatalf("listed = %+v, %v", listed, err)
	}
}

// claudeHarness has a Claude driver beside the Codex one.
func claudeHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessWith(t, func(o *Options) { o.Drivers[agent.Claude] = newFakeDriver() })
}

func (h *harness) spec(s Spec) string {
	h.t.Helper()
	if s.Cwd == "" {
		s.Cwd = "/repo"
	}
	id, err := h.m.Create(s)
	if err != nil {
		h.t.Fatal(err)
	}
	return id
}

// TestFollowingKeepsTheCarefulOneAboveAll keeps a Claude agent under a
// Codex one in plan when the Claude session above both plans: Codex has
// no plan, so it asks, but that buys the one under it nothing.
func TestFollowingKeepsTheCarefulOneAboveAll(t *testing.T) {
	h := claudeHarness(t)
	root := h.spec(Spec{Provider: agent.Claude, Permission: agent.PermissionEdit})
	kid := h.spec(Spec{Provider: agent.Codex, ParentID: root, Permission: agent.PermissionAsk})
	grandkid := h.spec(Spec{Provider: agent.Claude, ParentID: kid, Permission: agent.PermissionAsk})
	if err := h.m.SetPermission(root, agent.PermissionPlan); err != nil {
		t.Fatal(err)
	}
	h.session(kid, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionPlan })
	h.session(grandkid, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionPlan })
	// Codex cannot rise above a planning parent.
	if err := h.m.SetPermission(kid, agent.PermissionAsk); !errors.Is(err, ErrFreerThanParent) {
		t.Fatalf("Codex asking under a plan = %v, want ErrFreerThanParent", err)
	}
	if got := h.spec(Spec{Provider: agent.Claude, ParentID: kid, Permission: agent.PermissionAuto}); got != "" {
		h.session(got, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionPlan })
	}
}

// TestAChildIsBornNoFreerThanItsParentIsNow holds a new child to its
// parent's permission as it is when the child is made, whatever its spec
// says: the parent may have come down since the spec was written.
func TestAChildIsBornNoFreerThanItsParentIsNow(t *testing.T) {
	h := newHarness(t)
	root := h.newSession()
	if err := h.m.SetPermission(root, agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	kid := h.spec(Spec{Provider: agent.Codex, ParentID: root, Permission: agent.PermissionAuto})
	h.session(kid, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionAsk })
}

// TestChoosingThePermissionASessionHasChangesNothing leaves the agents
// under it as the user set them.
func TestChoosingThePermissionASessionHasChangesNothing(t *testing.T) {
	h := newHarness(t)
	root := h.newSession() // auto-edit
	kid := h.child(root)
	if err := h.m.SetPermission(kid, agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	h.session(kid, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionAsk })
	if err := h.m.SetPermission(root, agent.PermissionEdit); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	h.session(kid, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionAsk })
}

// TestStoppingAnApprovalInATurnInterruptsIt keeps a stop within a turn an
// interrupt: the agent stays, to take the next message.
func TestStoppingAnApprovalInATurnInterruptsIt(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "fix it")
	agentSide.emit(agent.ApprovalRequested{Approval: agent.Approval{ID: "a1", Kind: agent.ApprovalCommand, Title: "rm x"}})
	h.session(id, status(agent.StatusWaiting))
	if err := h.m.Interrupt(id); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { n, _, _ := agentSide.state(); return n == 1 })
	if _, _, closed := agentSide.state(); closed {
		t.Fatal("a stop within a turn let the agent go")
	}
}

// TestDenyingAndStoppingBetweenTurnsLetsTheAgentGo stops the work that
// asked after the turn, as the stop button does.
func TestDenyingAndStoppingBetweenTurnsLetsTheAgentGo(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "fix it")
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	agentSide.emit(agent.ApprovalRequested{Approval: agent.Approval{ID: "a1", Kind: agent.ApprovalCommand, Title: "cat > x",
		Options: []agent.Decision{agent.Allow, agent.DenyAndStop}}})
	h.session(id, status(agent.StatusWaiting))
	if err := h.m.Respond(id, "a1", agent.DenyAndStop); err != nil {
		t.Fatal(err)
	}
	h.session(id, status(agent.StatusInterrupted))
	waitUntil(t, func() bool { _, r, closed := agentSide.state(); return closed && r["a1"] == agent.DenyAndStop })
	// The next message starts the agent again.
	if err := h.m.Send(id, "go on"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { _, resumes := h.driver.counts(); return resumes == 1 })
}

// TestAModelNoAgentNamesIsRefused keeps a malformed model, as from a
// hand-edited setting, from a new session.
func TestAModelNoAgentNamesIsRefused(t *testing.T) {
	h := newHarness(t)
	if _, err := h.m.Create(Spec{Provider: agent.Codex, Cwd: "/repo", Model: "gpt 5; rm -rf"}); err == nil {
		t.Fatal("a malformed model was taken")
	}
}

// TestTheNewestOfASessionListedTwiceIsKept lists a session an agent lists
// twice as its latest.
func TestTheNewestOfASessionListedTwiceIsKept(t *testing.T) {
	old := agent.ExternalSession{Provider: agent.Codex, ProviderID: "th-3", Title: "old", Cwd: "/repo", UpdatedAt: time.Now().Add(-time.Hour)}
	newer := old
	newer.Title, newer.UpdatedAt = "new", time.Now()
	drv := &listingDriver{fakeDriver: newFakeDriver(), external: []agent.ExternalSession{old, newer}}
	h := newHarnessWith(t, func(o *Options) { o.Drivers = map[agent.Provider]agent.Driver{agent.Codex: drv} })
	listed, err := h.m.ListExternal(context.Background())
	if err != nil || len(listed) != 1 || listed[0].Title != "new" {
		t.Fatalf("listed = %+v, %v", listed, err)
	}
}

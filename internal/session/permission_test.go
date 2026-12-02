package session

import (
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestARunningAgentSwitchesPermission(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	if s := h.session(id, status(agent.StatusIdle)); s.Permission != agent.PermissionEdit {
		t.Fatalf("a Codex session starts at %q", s.Permission)
	}
	agentSide := h.sendAndStart(id, "hello")
	if err := h.m.SetPermission(id, agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionAsk })
	waitUntil(t, func() bool {
		agentSide.mu.Lock()
		defer agentSide.mu.Unlock()
		return len(agentSide.permissions) == 1 && agentSide.permissions[0] == agent.PermissionAsk
	})
	if starts, resumes := h.driver.counts(); starts != 1 || resumes != 0 {
		t.Fatalf("the agent was started again: %d starts, %d resumes", starts, resumes)
	}
	if err := h.m.SetPermission(id, agent.PermissionPlan); err != nil {
		t.Fatalf("Codex in plan mode = %v", err)
	}
	if err := h.m.SetPermission(id, "bypassPermissions"); !errors.Is(err, ErrNoSuchPermission) {
		t.Fatalf("Codex with invalid permission = %v", err)
	}
	if err := h.m.SetPermission("nobody", agent.PermissionAsk); !errors.Is(err, agent.ErrUnknownSession) {
		t.Fatalf("nobody = %v", err)
	}
}

func TestAnAgentThatCannotSwitchStartsAgainWithIt(t *testing.T) {
	h := newHarness(t)
	h.driver.fixed = true
	id := h.newSession()
	agentSide := h.sendAndStart(id, "hello")
	// Busy: the turn goes on, and the switch waits for the next one.
	if err := h.m.SetPermission(id, agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool {
		return len(s.Items) > 0 && s.Items[len(s.Items)-1].Code == agent.NotePermissionLater
	})
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	if err := h.m.Send(id, "next"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { _, resumes := h.driver.counts(); return resumes == 1 })
	if got := h.driver.openedWith(); len(got) != 2 || got[1] != agent.PermissionAsk {
		t.Fatalf("opened with %v", got)
	}
}

func TestAnIdleAgentThatCannotSwitchIsLetGo(t *testing.T) {
	h := newHarness(t)
	h.driver.fixed = true
	id := h.newSession()
	agentSide := h.sendAndStart(id, "hello")
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	if err := h.m.SetPermission(id, agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { _, _, closed := agentSide.state(); return closed })
	h.m.Close()
	h.open()
	if s := h.session(id, status(agent.StatusDone)); s.Permission != agent.PermissionAsk {
		t.Fatalf("after a restart = %q", s.Permission)
	}
}

func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestAParentComingDownBringsItsAgentsDown(t *testing.T) {
	h := newHarness(t)
	root := h.newSession() // Codex, auto-edit
	kid := h.child(root)   // Codex, from the harness: auto-edit too
	if err := h.m.SetPermission(kid, agent.PermissionEdit); err != nil {
		t.Fatal(err)
	}
	if err := h.m.SetPermission(root, agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	h.session(kid, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionAsk })
	if err := h.m.SetPermission(kid, agent.PermissionEdit); !errors.Is(err, ErrFreerThanParent) {
		t.Fatalf("an agent's session freer than its parent = %v", err)
	}
}

func TestAPermissionChosenWhileTheAgentStartsCatchesUp(t *testing.T) {
	h := newHarness(t)
	gate := make(chan struct{})
	h.driver.mu.Lock()
	h.driver.gate = gate
	h.driver.mu.Unlock()
	id := h.newSession()
	if err := h.m.Send(id, "hello"); err != nil {
		t.Fatal(err)
	}
	h.session(id, status(agent.StatusWorking))
	if err := h.m.SetPermission(id, agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionAsk })
	close(gate)
	s := <-h.driver.started
	waitUntil(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.permissions) == 1 && s.permissions[0] == agent.PermissionAsk
	})
	if got := h.driver.openedWith(); got[0] != agent.PermissionEdit {
		t.Fatalf("setup: the start began with %v", got)
	}
}

func TestAPermissionForTheNextTurnIsNoted(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "hello")
	agentSide.mu.Lock()
	agentSide.permErr = agent.ErrPermissionNextTurn
	agentSide.mu.Unlock()
	if err := h.m.SetPermission(id, agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool {
		return len(s.Items) > 0 && s.Items[len(s.Items)-1].Code == agent.NotePermissionLater
	})
	if _, _, closed := agentSide.state(); closed {
		t.Fatal("an agent that switches next turn was started again")
	}
}

func TestTheAgentsOwnModeShows(t *testing.T) {
	h := newHarness(t)
	id := h.newSession() // Codex here, but the actor only follows events
	agentSide := h.sendAndStart(id, "hello")
	agentSide.emit(agent.PermissionChanged{Permission: agent.PermissionAsk, Allowed: true})
	h.session(id, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionAsk })
	// A mode agent-desk never allows is switched back out of.
	agentSide.emit(agent.PermissionChanged{Allowed: false})
	waitUntil(t, func() bool {
		agentSide.mu.Lock()
		defer agentSide.mu.Unlock()
		return len(agentSide.permissions) == 1 && agentSide.permissions[0] == agent.PermissionAsk
	})
	if s := h.session(id, status(agent.StatusWorking)); s.Permission != agent.PermissionAsk {
		t.Fatalf("permission = %q", s.Permission)
	}
}

func TestALateReportOfTheStartModeDoesNotUndoTheUsersChoice(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "hello") // started at auto-edit
	if err := h.m.SetPermission(id, agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionAsk })
	agentSide.emit(agent.PermissionChanged{Permission: agent.PermissionEdit, Allowed: true}) // the start's mode, late
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	if s := h.session(id, status(agent.StatusDone)); s.Permission != agent.PermissionAsk {
		t.Fatalf("the late report undid the choice: %q", s.Permission)
	}
}

func TestAnAutoTheUserDidNotChooseIsSwitchedOutOf(t *testing.T) {
	h := newHarness(t)
	id := h.newSession() // auto-edit
	agentSide := h.sendAndStart(id, "hello")
	agentSide.emit(agent.PermissionChanged{Permission: agent.PermissionAuto, Allowed: true})
	waitUntil(t, func() bool {
		agentSide.mu.Lock()
		defer agentSide.mu.Unlock()
		return len(agentSide.permissions) == 1 && agentSide.permissions[0] == agent.PermissionEdit
	})
	if s := h.session(id, status(agent.StatusWorking)); s.Permission != agent.PermissionEdit {
		t.Fatalf("permission = %q", s.Permission)
	}
}

func TestAChildCannotRisePastAParentThatJustCameDown(t *testing.T) {
	h := newHarness(t)
	root := h.newSession()
	kid := h.child(root)
	if err := h.m.SetPermission(kid, agent.PermissionEdit); err != nil {
		t.Fatal(err)
	}
	if err := h.m.SetPermission(root, agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	// No wait: the root's actor may not have taken the change up yet.
	if err := h.m.SetPermission(kid, agent.PermissionEdit); !errors.Is(err, ErrFreerThanParent) {
		t.Fatalf("the kid rose past its parent = %v", err)
	}
	h.session(root, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionAsk })
	h.session(kid, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionAsk })
	waitUntil(t, func() bool {
		h.m.mu.Lock()
		defer h.m.mu.Unlock()
		return len(h.m.permits) == 0
	})
}

func TestOrthogonalPlanModePreservesAutoPermission(t *testing.T) {
	claudeDrv := newFakeDriver()
	h := newHarnessWith(t, func(o *Options) { o.Drivers[agent.Claude] = claudeDrv })
	id := h.spec(Spec{Provider: agent.Claude, Permission: agent.PermissionAuto})
	if err := h.m.Send(id, "hello"); err != nil {
		t.Fatal(err)
	}
	var agentSide *fakeSession
	select {
	case agentSide = <-claudeDrv.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the claude agent was never started")
	}
	if err := h.m.SetPlanMode(id, true); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.PlanMode && s.Permission == agent.PermissionAuto })
	waitUntil(t, func() bool {
		agentSide.mu.Lock()
		defer agentSide.mu.Unlock()
		return len(agentSide.permissions) == 1 && agentSide.permissions[0] == agent.PermissionPlan
	})
	// Confirmation of wire plan mode must not clobber preserved PermissionAuto.
	agentSide.emit(agent.PermissionChanged{Permission: agent.PermissionPlan, Allowed: true})
	// Turning PlanMode off restores PermissionAuto on the wire.
	if err := h.m.SetPlanMode(id, false); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return !s.PlanMode && s.Permission == agent.PermissionAuto })
	waitUntil(t, func() bool {
		agentSide.mu.Lock()
		defer agentSide.mu.Unlock()
		return len(agentSide.permissions) == 2 && agentSide.permissions[1] == agent.PermissionAuto
	})
}

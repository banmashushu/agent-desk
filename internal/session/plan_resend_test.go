package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

// recv waits for the next message an agent was sent.
func recv(t *testing.T, s *fakeSession) string {
	t.Helper()
	select {
	case got := <-s.sent:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("the agent was sent nothing")
		return ""
	}
}

func nextStarted(t *testing.T, d *fakeDriver) *fakeSession {
	t.Helper()
	select {
	case s := <-d.started:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("the agent was never started")
		return nil
	}
}

func TestAChildOfAPlanningParentStartsInPlanAndKeepsItsPermission(t *testing.T) {
	h := newHarness(t)
	root := h.spec(Spec{Provider: agent.Codex, Permission: agent.PermissionEdit})
	if err := h.m.SetPlanMode(root, true); err != nil {
		t.Fatal(err)
	}
	kid := h.child(root)
	h.session(kid, func(s agent.Snapshot) bool { return s.PlanMode && s.Permission == agent.PermissionEdit })

	h.sendAndStart(kid, "look around")
	h.driver.mu.Lock()
	opts := h.driver.starts[len(h.driver.starts)-1]
	h.driver.mu.Unlock()
	if !opts.PlanMode {
		t.Fatalf("the child started writable under a planning parent: %+v", opts)
	}

	if err := h.m.SetPlanMode(kid, false); !errors.Is(err, ErrFreerThanParent) {
		t.Fatalf("the child left its parent's plan = %v", err)
	}
	if err := h.m.SetPlanMode(root, false); err != nil {
		t.Fatal(err)
	}
	h.session(kid, func(s agent.Snapshot) bool { return !s.PlanMode && s.Permission == agent.PermissionEdit })
}

func TestPlanModeReachesTheTreeAndLeavesEachOwnChoice(t *testing.T) {
	h := newHarness(t)
	root := h.newSession()
	own := h.child(root)
	follows := h.child(root)
	grandkid := h.child(follows)
	if err := h.m.SetPlanMode(own, true); err != nil {
		t.Fatal(err)
	}
	if err := h.m.SetPlanMode(root, true); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{root, own, follows, grandkid} {
		h.session(id, func(s agent.Snapshot) bool { return s.PlanMode })
	}
	if err := h.m.SetPlanMode(root, false); err != nil {
		t.Fatal(err)
	}
	h.session(follows, func(s agent.Snapshot) bool { return !s.PlanMode && s.Permission == agent.PermissionEdit })
	h.session(grandkid, func(s agent.Snapshot) bool { return !s.PlanMode && s.Permission == agent.PermissionEdit })
	// The one that chose plan mode itself keeps it.
	if s := h.session(own, func(agent.Snapshot) bool { return true }); !s.PlanMode {
		t.Fatalf("its own plan mode was lost: %+v", s)
	}
}

func TestPlanModeOfAParentHoldsItsChildrenAfterARestart(t *testing.T) {
	h := newHarness(t)
	root := h.newSession()
	kid := h.child(root)
	if err := h.m.SetPlanMode(root, true); err != nil {
		t.Fatal(err)
	}
	h.session(kid, func(s agent.Snapshot) bool { return s.PlanMode })
	h.m.Close()
	h.open()
	h.session(kid, func(s agent.Snapshot) bool { return s.PlanMode && s.Permission == agent.PermissionEdit })
	for _, meta := range h.store.List() {
		if meta.ID == kid && meta.PlanMode {
			t.Fatalf("the child's own plan mode was written for its parent's: %+v", meta)
		}
	}
}

func TestAForkOfAPlanningSessionPlans(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	if err := h.m.SetPlanMode(id, true); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.PlanMode })
	fork, err := h.m.Fork(id)
	if err != nil {
		t.Fatal(err)
	}
	h.session(fork, func(s agent.Snapshot) bool { return s.PlanMode && s.Permission == agent.PermissionEdit })
}

// /plan <task> on a busy agent that switches only from its next turn: the
// task waits for that read-only turn instead of steering the running one.
func TestATaskForTheNextTurnsSettingsDoesNotSteerTheRunningTurn(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "write code")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"})
	h.session(id, status(agent.StatusWorking))
	agentSide.mu.Lock()
	agentSide.permErr = agent.ErrPermissionNextTurn
	agentSide.mu.Unlock()

	if err := h.m.SetPlanMode(id, true); err != nil {
		t.Fatal(err)
	}
	if err := h.m.Send(id, "plan this"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.PlanMode && len(s.Queued) == 1 })
	select {
	case got := <-agentSide.sent:
		t.Fatalf("the task steered the writable turn: %q", got)
	case <-time.After(50 * time.Millisecond):
	}
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	if got := recv(t, agentSide); got != "plan this" {
		t.Fatalf("next turn got %q", got)
	}
}

func TestAnEditAndResendSurvivesTheAgentGoingAway(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "typo prompt")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"})
	h.session(id, status(agent.StatusWorking))
	if err := h.m.InterruptAndSend(id, "fixed prompt", []string{"/tmp/fixture.txt"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { n, _, _ := agentSide.state(); return n == 1 })
	agentSide.emit(agent.Disconnected{Err: errBoom})

	next := nextStarted(t, h.driver)
	if got := recv(t, next); got != "fixed prompt [/tmp/fixture.txt]" {
		t.Fatalf("resent = %q", got)
	}
	h.session(id, func(s agent.Snapshot) bool {
		last, _ := s.LastItem()
		return last.Kind == agent.ItemUser && last.Text == "fixed prompt" && len(last.Files) == 1
	})
}

func TestAnEditAndResendSurvivesARestart(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "typo prompt")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"})
	h.session(id, status(agent.StatusWorking))
	if err := h.m.InterruptAndSend(id, "fixed prompt", []string{"/tmp/fixture.txt"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { n, _, _ := agentSide.state(); return n == 1 })
	h.m.Close()
	h.open()

	s := h.session(id, func(s agent.Snapshot) bool {
		return s.Status == agent.StatusInterrupted && len(s.Queued) == 1 &&
			s.Queued[0].Text == "fixed prompt" && len(s.Queued[0].Files) == 1
	})
	if err := h.m.SendQueuedNow(id, s.Queued[0].ID); err != nil {
		t.Fatal(err)
	}
	next := nextStarted(t, h.driver)
	if got := recv(t, next); got != "fixed prompt [/tmp/fixture.txt]" {
		t.Fatalf("resent = %q", got)
	}
	// Once it went, it is no longer kept for the next start.
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 0 })
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
}

// kept is the messages the store keeps for session id.
func kept(t *testing.T, h *harness, id string) []store.Resend {
	t.Helper()
	list, err := h.store.Resends(id)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// The message is on disk when InterruptAndSend returns, however long the
// agent takes to stop: a restart meanwhile brings it back, once.
func TestAnEditAndResendIsKeptBeforeASlowInterruptReturns(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "typo prompt")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"})
	h.session(id, status(agent.StatusWorking))
	gate := make(chan struct{})
	agentSide.mu.Lock()
	agentSide.interruptGate = gate
	agentSide.mu.Unlock()

	if err := h.m.InterruptAndSend(id, "fixed prompt", []string{"/tmp/fixture.txt"}); err != nil {
		t.Fatal(err)
	}
	if got := kept(t, h, id); len(got) != 1 || got[0].Text != "fixed prompt" || len(got[0].Files) != 1 {
		t.Fatalf("kept before the interrupt returned = %+v", got)
	}
	waitUntil(t, func() bool { n, _, _ := agentSide.state(); return n == 1 })
	close(gate)
	h.m.Close()
	h.open()
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	if s.Queued[0].Text != "fixed prompt" {
		t.Fatalf("queued = %+v", s.Queued)
	}
	if got := kept(t, h, id); len(got) != 1 {
		t.Fatalf("kept after restart = %+v", got)
	}
}

// When the message cannot be written down it is not taken: the caller keeps
// the text and files, and nothing reaches the agent.
func TestAnEditAndResendThatCannotBeSavedIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permissions are POSIX")
	}
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "typo prompt")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"})
	h.session(id, status(agent.StatusWorking))
	dir := filepath.Join(h.dir, "resend")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if err := h.m.InterruptAndSend(id, "fixed prompt", nil); !errors.Is(err, ErrNotKept) {
		t.Fatalf("unsaved InterruptAndSend = %v, want ErrNotKept", err)
	}
	time.Sleep(50 * time.Millisecond)
	if n, _, _ := agentSide.state(); n != 0 {
		t.Fatalf("an unsaved message interrupted the turn (%d)", n)
	}
	select {
	case got := <-agentSide.sent:
		t.Fatalf("an unsaved message was sent: %q", got)
	default:
	}
}

// Two messages accepted to go once the turn stops both go, one per turn,
// even when the first one's turn fails; each is forgotten once it went.
func TestEveryKeptMessageGoesThroughAFailedTurn(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "first try")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"})
	h.session(id, status(agent.StatusWorking))
	if err := h.m.InterruptAndSend(id, "edit one", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.m.InterruptAndSend(id, "edit two", nil); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { n, _, _ := agentSide.state(); return n == 2 })
	if got := kept(t, h, id); len(got) != 2 {
		t.Fatalf("kept = %+v", got)
	}
	agentSide.emit(agent.TurnEnded{Status: agent.StatusInterrupted})
	first := recv(t, agentSide)
	agentSide.emit(agent.TurnEnded{Status: agent.StatusFailed, Message: "boom"})
	second := recv(t, agentSide)
	if first != "edit two" || second != "edit one" {
		t.Fatalf("sent %q then %q", first, second)
	}
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
}

// Stop drops what the user had asked to send once the turn stopped, kept or
// not, as it always did; taking one off the queue forgets it too.
func TestStopAndRemovingDropKeptMessages(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "first try")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"})
	h.session(id, status(agent.StatusWorking))
	if err := h.m.InterruptAndSend(id, "edit", nil); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { n, _, _ := agentSide.state(); return n == 1 })
	if err := h.m.Interrupt(id); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
	agentSide.emit(agent.TurnEnded{Status: agent.StatusInterrupted})
	h.session(id, status(agent.StatusInterrupted))
	select {
	case got := <-agentSide.sent:
		t.Fatalf("a stopped message was sent: %q", got)
	case <-time.After(50 * time.Millisecond):
	}

	// A kept message brought back queued, then taken off.
	if err := h.store.AddResend(id, store.Resend{ID: "r1", Text: "left over"}); err != nil {
		t.Fatal(err)
	}
	h.m.Close()
	h.open()
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	if err := h.m.CancelQueued(id, s.Queued[0].ID); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
}

// A kept message whose item the transcript already holds went out before
// agent-desk stopped: it does not come back to be sent twice.
func TestAKeptMessageAlreadySentIsNotQueuedAgain(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "first try")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"})
	if err := h.m.InterruptAndSend(id, "edit", nil); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { n, _, _ := agentSide.state(); return n == 1 })
	rec := kept(t, h, id)
	agentSide.emit(agent.TurnEnded{Status: agent.StatusInterrupted})
	if got := recv(t, agentSide); got != "edit" {
		t.Fatalf("sent %q", got)
	}
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
	// As if agent-desk stopped between the transcript write and forgetting.
	if err := h.store.AddResend(id, rec[0]); err != nil {
		t.Fatal(err)
	}
	h.m.Close()
	h.open()
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 0 })
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
}

// An agent that cannot work in the mode chosen refuses to start, and the
// session says why, so the user can choose a mode it supports.
func TestAnAgentThatCannotHoldTheModeSaysWhy(t *testing.T) {
	h := newHarness(t)
	h.driver.startErr = fmt.Errorf("%w: mycli cannot work in \"ask\" mode; choose auto", agent.ErrPermissionUnsupported)
	id := h.newSession()
	if err := h.m.Send(id, "hello"); err != nil {
		t.Fatal(err)
	}
	s := h.session(id, status(agent.StatusFailed))
	last, _ := s.LastItem()
	if last.Code != agent.NoteAgentError || !strings.Contains(last.Text, "choose auto") {
		t.Fatalf("last = %+v", last)
	}
}

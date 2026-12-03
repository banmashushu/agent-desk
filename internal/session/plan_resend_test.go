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

// After a kept message went normally, its record is gone and a restart
// brings nothing back. A record marked Sent whose message the transcript
// holds is forgotten at the start, and never sent again.
func TestAKeptMessageThatWentIsNotQueuedAgain(t *testing.T) {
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
	h.m.Close()
	h.open()
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 0 })

	// As if agent-desk stopped after the agent took it, with the record
	// marked Sent but not yet forgotten.
	rec[0].Sent = true
	if err := h.store.AddResend(id, rec[0]); err != nil {
		t.Fatal(err)
	}
	h.m.Close()
	h.open()
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 0 })
	if n := countUser(s, "edit"); n != 1 {
		t.Fatalf("transcript has %d rows of the message", n)
	}
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
	if starts, resumes := h.driver.counts(); starts+resumes != 1 {
		t.Fatalf("the agent was started again (%d/%d)", starts, resumes)
	}
}

// countUser counts the user's rows with text in s's transcript.
func countUser(s agent.Snapshot, text string) int {
	n := 0
	for _, it := range s.Items {
		if it.Kind == agent.ItemUser && it.Text == text {
			n++
		}
	}
	return n
}

// The transcript (on disk) holds an accepted message the agent never took,
// as its start was still waiting when agent-desk stopped: it comes back
// queued, not taken for sent, and sending it adds no second row.
func TestAMessageInTheTranscriptButNeverTakenComesBackQueued(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	gate := make(chan struct{})
	h.driver.mu.Lock()
	h.driver.gate = gate
	h.driver.mu.Unlock()
	if err := h.m.InterruptAndSend(id, "held at start", []string{"/tmp/fixture.txt"}); err != nil {
		t.Fatal(err)
	}
	// Recorded in the transcript, the agent still starting.
	h.session(id, func(s agent.Snapshot) bool { return countUser(s, "held at start") == 1 })
	if got := kept(t, h, id); len(got) != 1 || got[0].Sent {
		t.Fatalf("kept while starting = %+v", got)
	}
	h.m.Close() // the start is given up
	close(gate)
	h.driver.mu.Lock()
	h.driver.gate = nil
	h.driver.mu.Unlock()

	h.open()
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	if q := s.Queued[0]; q.Text != "held at start" || len(q.Files) != 1 || !q.Kept || !q.FromUser {
		t.Fatalf("queued = %+v", q)
	}
	if n := countUser(s, "held at start"); n != 1 {
		t.Fatalf("transcript rows = %d", n)
	}
	// Sending it now writes no second record and no second row. The start
	// is held, so the record is checked before the agent can take it.
	gate2 := make(chan struct{})
	h.driver.mu.Lock()
	h.driver.gate = gate2
	h.driver.mu.Unlock()
	if err := h.m.SendQueuedNow(id, s.Queued[0].ID); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 0 }) // posted, starting
	if got := kept(t, h, id); len(got) != 1 {
		t.Fatalf("kept after the click = %+v", got)
	}
	close(gate2)
	next := nextStarted(t, h.driver)
	if got := recv(t, next); got != "held at start [/tmp/fixture.txt]" {
		t.Fatalf("sent %q", got)
	}
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
	s = h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 0 })
	if n := countUser(s, "held at start"); n != 1 {
		t.Fatalf("transcript rows after sending = %d", n)
	}
}

// The record is saved but the transcript cannot be written: the agent
// still gets the message, and the record, marked Sent, stays as its only
// copy until a start can put it in the transcript; it is not sent again.
func TestAKeptMessageOutlivesATranscriptThatCannotBeWritten(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permissions are POSIX")
	}
	h := newHarness(t)
	id := h.newSession() // no transcript file yet
	logs := filepath.Join(h.dir, "sessions")
	if err := os.Chmod(logs, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(logs, 0o700) })

	if err := h.m.InterruptAndSend(id, "unlogged", nil); err != nil {
		t.Fatal(err)
	}
	agentSide := nextStarted(t, h.driver)
	if got := recv(t, agentSide); got != "unlogged" {
		t.Fatalf("sent %q", got)
	}
	waitUntil(t, func() bool { got := kept(t, h, id); return len(got) == 1 && got[0].Sent })

	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	h.m.Close()
	if err := os.Chmod(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	h.open()
	s := h.session(id, func(s agent.Snapshot) bool { return countUser(s, "unlogged") == 1 })
	if len(s.Queued) != 0 {
		t.Fatalf("a message the agent took was queued again: %+v", s.Queued)
	}
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
	items, _, err := h.store.Items(id)
	if err != nil || len(items) == 0 || items[len(items)-1].Text != "unlogged" {
		t.Fatalf("transcript on disk = %+v, %v", items, err)
	}
	if starts, resumes := h.driver.counts(); starts+resumes != 1 {
		t.Fatalf("the agent was started again (%d/%d)", starts, resumes)
	}
}

// heldQueue makes a busy session hold what is sent to it until its turn
// ends (a plan mode its agent takes from the next turn), and returns the
// agent's side.
func heldQueue(t *testing.T, h *harness, id string) *fakeSession {
	t.Helper()
	agentSide := h.sendAndStart(id, "write code")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"})
	h.session(id, status(agent.StatusWorking))
	agentSide.mu.Lock()
	agentSide.permErr = agent.ErrPermissionNextTurn
	agentSide.mu.Unlock()
	if err := h.m.SetPlanMode(id, true); err != nil {
		t.Fatal(err)
	}
	return agentSide
}

// Clicking "send now" on one of the user's queued messages, twice, while the
// session's goroutine is stuck in the agent's interrupt, writes one record
// under one ID; a restart then brings back that one message, once.
func TestSendNowOnAQueuedMessageKeepsOneRecord(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := heldQueue(t, h, id)
	if err := h.m.Send(id, "queued msg"); err != nil {
		t.Fatal(err)
	}
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	q := s.Queued[0]
	if !q.FromUser || q.Kept {
		t.Fatalf("queued = %+v", q)
	}
	gate := make(chan struct{})
	agentSide.mu.Lock()
	agentSide.interruptGate = gate
	agentSide.mu.Unlock()

	if err := h.m.SendQueuedNow(id, q.ID); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { n, _, _ := agentSide.state(); return n == 1 }) // the actor is stuck
	if err := h.m.SendQueuedNow(id, q.ID); err != nil {
		t.Fatal(err)
	}
	got := kept(t, h, id)
	if len(got) != 1 || got[0].Text != "queued msg" || got[0].Sent {
		t.Fatalf("kept while the actor is stuck = %+v", got)
	}
	rid := got[0].ID

	go func() { time.Sleep(100 * time.Millisecond); close(gate) }()
	h.m.Close()
	h.open()
	s = h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	if s.Queued[0].Text != "queued msg" || !s.Queued[0].Kept {
		t.Fatalf("queued after restart = %+v", s.Queued)
	}
	if got := kept(t, h, id); len(got) != 1 || got[0].ID != rid {
		t.Fatalf("kept after restart = %+v", got)
	}
}

// A message brought back after a restart is sent now under its own record:
// the click writes nothing new, even while the session's goroutine is busy.
// A queued delivery (a child's result) is not the user's: no record at all.
func TestSendNowWritesNoRecordForKeptOrDeliveredMessages(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	if err := h.store.AddResend(id, store.Resend{ID: "r1", Text: "restored"}); err != nil {
		t.Fatal(err)
	}
	h.m.Close()
	h.open()
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	gate := make(chan struct{})
	h.driver.mu.Lock()
	h.driver.gate = gate
	h.driver.mu.Unlock()
	if err := h.m.SendQueuedNow(id, s.Queued[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := h.m.SendQueuedNow(id, s.Queued[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := kept(t, h, id); len(got) != 1 || got[0].ID != "r1" {
		t.Fatalf("kept after clicks on a restored message = %+v", got)
	}
	close(gate)
	next := nextStarted(t, h.driver)
	if got := recv(t, next); got != "restored" {
		t.Fatalf("sent %q", got)
	}
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })

	// A child's result held in the queue, with its acknowledgement.
	h2 := newHarness(t)
	id2 := h2.newSession()
	heldQueue(t, h2, id2)
	acked := make(chan struct{}, 1)
	note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteChildResult, Ref: "kid", Text: "done"}
	if err := h2.m.DeliverWithAck(id2, []agent.Item{note}, "child result", func() { acked <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	s2 := h2.session(id2, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	if s2.Queued[0].FromUser {
		t.Fatalf("a delivery shows as the user's: %+v", s2.Queued[0])
	}
	if err := h2.m.SendQueuedNow(id2, s2.Queued[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := kept(t, h2, id2); len(got) != 0 {
		t.Fatalf("a delivery was kept as the user's message: %+v", got)
	}
}

// clickTwiceAroundTurnEnd queues the user's message, clicks "send now" on
// it, and while the agent's interrupt holds the session's goroutine, queues
// the turn's end and then a second click on the same, still shown, message.
// It returns the agent's side and the gate that lets the interrupt return.
// The session goroutine then takes the turn's end (which sends the message)
// before the second click, in that order.
func clickTwiceAroundTurnEnd(t *testing.T, h *harness, id string) (*fakeSession, chan struct{}) {
	t.Helper()
	agentSide := heldQueue(t, h, id)
	if err := h.m.Send(id, "queued msg"); err != nil {
		t.Fatal(err)
	}
	q := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 }).Queued[0]
	gate := make(chan struct{})
	agentSide.mu.Lock()
	agentSide.interruptGate = gate
	agentSide.mu.Unlock()
	if err := h.m.SendQueuedNow(id, q.ID); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { n, _, _ := agentSide.state(); return n == 1 })
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	if err := h.m.SendQueuedNow(id, q.ID); err != nil { // the queue still shows it
		t.Fatal(err)
	}
	if got := kept(t, h, id); len(got) != 1 {
		t.Fatalf("kept after two clicks = %+v", got)
	}
	return agentSide, gate
}

// The control: the agent takes the message and the transcript holds it;
// the late second click leaves nothing behind, and a restart shows nothing.
func TestALateSecondClickAfterTheMessageWentLeavesNoRecord(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide, gate := clickTwiceAroundTurnEnd(t, h, id)
	close(gate)
	if got := recv(t, agentSide); got != "queued msg" {
		t.Fatalf("sent %q", got)
	}
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
	h.m.Close()
	h.open()
	s := h.session(id, func(s agent.Snapshot) bool { return true })
	if len(s.Queued) != 0 || countUser(s, "queued msg") != 1 {
		t.Fatalf("after restart queued = %+v, rows = %d", s.Queued, countUser(s, "queued msg"))
	}
}

// The agent refuses the message: its row is in the transcript but it was
// never taken. The late second click must not forget the record, and a
// restart brings the message back, once.
func TestALateSecondClickKeepsTheRecordOfAMessageTheAgentRefused(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide, gate := clickTwiceAroundTurnEnd(t, h, id)
	agentSide.mu.Lock()
	agentSide.sendErr = errBoom
	agentSide.mu.Unlock()
	close(gate)
	// The failure is published after the batch holding both the turn's
	// end and the second click.
	h.session(id, status(agent.StatusFailed))
	if got := kept(t, h, id); len(got) != 1 || got[0].Sent {
		t.Fatalf("kept after the refusal = %+v", got)
	}
	h.m.Close()
	h.open()
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	if s.Queued[0].Text != "queued msg" || !s.Queued[0].Kept || countUser(s, "queued msg") != 1 {
		t.Fatalf("after restart queued = %+v, rows = %d", s.Queued, countUser(s, "queued msg"))
	}
}

// The agent takes the message but the transcript cannot be written: the
// record, marked Sent, is its only copy. The late second click must not
// forget it; the next start writes it into the transcript, sending nothing.
func TestALateSecondClickKeepsASentRecordTheTranscriptLacks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permissions are POSIX")
	}
	h := newHarness(t)
	logs := filepath.Join(h.dir, "sessions")
	if err := os.Chmod(logs, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(logs, 0o700) })
	id := h.newSession() // its transcript cannot be opened
	agentSide, gate := clickTwiceAroundTurnEnd(t, h, id)
	close(gate)
	if got := recv(t, agentSide); got != "queued msg" {
		t.Fatalf("sent %q", got)
	}
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone}) // after the second click
	h.session(id, status(agent.StatusDone))
	if got := kept(t, h, id); len(got) != 1 || !got[0].Sent {
		t.Fatalf("kept after the agent took it = %+v", got)
	}
	h.m.Close()
	if err := os.Chmod(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	starts, resumes := h.driver.counts()
	h.open()
	s := h.session(id, func(s agent.Snapshot) bool { return countUser(s, "queued msg") == 1 })
	if len(s.Queued) != 0 {
		t.Fatalf("a message the agent took was queued again: %+v", s.Queued)
	}
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
	if s2, r2 := h.driver.counts(); s2 != starts || r2 != resumes {
		t.Fatal("the agent was started again for a message it had")
	}
}

// A click whose message was gone before it was taken (a stale queue on
// screen) made its own record: the session forgets it, so no ghost of a
// message that already went comes back. A record that was there before the
// click is another's and stays.
func TestAStaleClickForgetsOnlyTheRecordItMade(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	for _, r := range []store.Resend{{ID: "made-now", Text: "went already"}, {ID: "earlier", Text: "on its way"}} {
		if err := h.store.AddResend(id, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.m.queue(id, cmdSendQueuedNow{queueID: "q-made-now", resendID: "made-now", fresh: true}); err != nil {
		t.Fatal(err)
	}
	if err := h.m.queue(id, cmdSendQueuedNow{queueID: "q-earlier", resendID: "earlier"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { got := kept(t, h, id); return len(got) == 1 && got[0].ID == "earlier" })
	h.m.Close()
	h.open()
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	if s.Queued[0].Text != "on its way" {
		t.Fatalf("queued = %+v", s.Queued)
	}
}

// A user's message recorded in the transcript and then held again by the
// session's own dispatch (hold(nil, out): Claude takes one message at a
// time) stays the user's: sending it now keeps it on disk under its row,
// and after a restart it goes with no second row.
//
// No normal input reaches this today for a user message (send holds the
// user's messages while a Claude turn runs, before they are recorded; only
// deliveries follow a message into a.queued), so the test builds the state
// with the session's own posting and dispatch code on an actor it then
// starts: postWithAck twice while the agent starts, then the start's
// result, as the session's goroutine would take them.
func TestAUserMessageHeldAfterItWasRecordedIsKeptWithItsRow(t *testing.T) {
	claudeDrv := newFakeDriver()
	h := newHarnessWith(t, func(o *Options) { o.Drivers[agent.Claude] = claudeDrv })
	now := time.Now()
	meta := store.SessionMeta{ID: newID(), Provider: agent.Claude, Cwd: "/repo", Permission: agent.PermissionAsk,
		Status: agent.StatusIdle, CreatedAt: now, UpdatedAt: now}
	a := newActor(h.m, meta, store.SessionMeta{}, nil)
	ctx := h.m.ctx
	one, _ := newOutgoing("one", nil)
	two, _ := newOutgoing("two", []string{"/tmp/fixture.txt"})
	a.postWithAck(ctx, []agent.Item{{Kind: agent.ItemUser, Text: "one"}}, one, nil) // starts the agent
	a.postWithAck(ctx, []agent.Item{{Kind: agent.ItemUser, Text: "two", Files: two.files}}, two, nil)
	for started := false; !started; {
		select {
		case <-a.inbox.wake:
		case <-time.After(5 * time.Second):
			t.Fatal("the agent never started")
		}
		for _, msg := range a.inbox.drain() {
			if _, ok := msg.(startResult); ok {
				started = true
			}
			a.handle(ctx, msg)
		}
	}
	first := nextStarted(t, claudeDrv)
	if got := recv(t, first); got != "one" {
		t.Fatalf("sent %q", got)
	}
	if len(a.pendingQueue) != 1 || len(a.pendingQueue[0].items) != 0 || !userEntry(a.pendingQueue[0]) {
		t.Fatalf("dispatch held = %+v", a.pendingQueue)
	}
	h.m.mu.Lock()
	h.m.actors[meta.ID] = a
	h.m.plans[meta.ID] = false
	h.m.mu.Unlock()
	go a.run(h.m.ctx)
	id := meta.ID

	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	row := ""
	for _, it := range s.Items {
		if it.Kind == agent.ItemUser && it.Text == "two" {
			row = it.ID
		}
	}
	if q := s.Queued[0]; !q.FromUser || q.ItemID == "" || q.ItemID != row || len(q.Files) != 1 {
		t.Fatalf("queued = %+v, row %q", q, row)
	}
	if err := h.m.SendQueuedNow(id, s.Queued[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := kept(t, h, id); len(got) != 1 || got[0].ItemID != row || got[0].Text != "two" || len(got[0].Files) != 1 {
		t.Fatalf("kept = %+v", got)
	}
	h.m.Close()
	h.open()
	s = h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	if countUser(s, "two") != 1 {
		t.Fatalf("rows after restart = %d", countUser(s, "two"))
	}
	if err := h.m.SendQueuedNow(id, s.Queued[0].ID); err != nil {
		t.Fatal(err)
	}
	next := nextStarted(t, claudeDrv)
	if got := recv(t, next); got != "two [/tmp/fixture.txt]" {
		t.Fatalf("sent %q", got)
	}
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
	s = h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 0 })
	if countUser(s, "two") != 1 {
		t.Fatalf("rows after sending = %d", countUser(s, "two"))
	}
}

// A child's result that follows the user's message into a starting Claude
// session is held by the same dispatch: it is not the user's, and sending
// it now keeps nothing on disk.
func TestADeliveryHeldByDispatchIsNotKeptAsTheUsers(t *testing.T) {
	claudeDrv := newFakeDriver()
	h := newHarnessWith(t, func(o *Options) { o.Drivers[agent.Claude] = claudeDrv })
	id := h.spec(Spec{Provider: agent.Claude, Permission: agent.PermissionAsk})
	gate := make(chan struct{})
	claudeDrv.mu.Lock()
	claudeDrv.gate = gate
	claudeDrv.mu.Unlock()
	if err := h.m.Send(id, "one"); err != nil {
		t.Fatal(err)
	}
	acked := make(chan struct{}, 1)
	note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteChildResult, Ref: "kid", Text: "done"}
	if err := h.m.DeliverWithAck(id, []agent.Item{note}, "child result", func() { acked <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-acked:
	case <-time.After(5 * time.Second):
		t.Fatal("the result was never recorded")
	}
	close(gate)
	side := nextStarted(t, claudeDrv)
	if got := recv(t, side); got != "one" {
		t.Fatalf("sent %q", got)
	}
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	if s.Queued[0].FromUser || s.Queued[0].Text != "child result" {
		t.Fatalf("held = %+v", s.Queued[0])
	}
	if err := h.m.SendQueuedNow(id, s.Queued[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := kept(t, h, id); len(got) != 0 {
		t.Fatalf("a delivery was kept as the user's: %+v", got)
	}
}

// restored puts kept messages in the store of a new session and restarts:
// they come back queued, waiting for the user.
func restored(t *testing.T, h *harness, recs ...store.Resend) string {
	t.Helper()
	id := h.newSession()
	for _, r := range recs {
		if err := h.store.AddResend(id, r); err != nil {
			t.Fatal(err)
		}
	}
	h.m.Close()
	h.open()
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == len(recs) })
	return id
}

func queuedTexts(s agent.Snapshot) []string {
	var out []string
	for _, q := range s.Queued {
		out = append(out, q.Text)
	}
	return out
}

// Changing plan mode or permission is no word to send what came back after
// a restart: the setting is taken, the agent is not started, and the
// messages and their records stay.
func TestRestoredMessagesWaitThroughSettingChanges(t *testing.T) {
	h := newHarness(t)
	id := restored(t, h,
		store.Resend{ID: "r1", Text: "first left over", Files: []string{"/tmp/a.txt"}},
		store.Resend{ID: "r2", Text: "second left over"})
	if err := h.m.SetPlanMode(id, true); err != nil {
		t.Fatal(err)
	}
	if err := h.m.SetPermission(id, agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	// releaseHeld runs in the same step that takes each setting, before
	// the snapshot that shows it.
	s := h.session(id, func(s agent.Snapshot) bool { return s.PlanMode && s.Permission == agent.PermissionAsk })
	if got := queuedTexts(s); len(got) != 2 || got[0] != "first left over" || s.Status.Busy() {
		t.Fatalf("after the settings: queued = %v, status = %v", got, s.Status)
	}
	if starts, resumes := h.driver.counts(); starts+resumes != 0 {
		t.Fatal("a setting started the agent")
	}
	if got := kept(t, h, id); len(got) != 2 {
		t.Fatalf("kept = %+v", got)
	}
}

// A child's result reaching an idle session goes on its own, and is
// acknowledged; the messages that came back after a restart stay queued
// through its turn. "Send now" on one sends that one alone, once.
func TestAChildResultDoesNotSendRestoredMessages(t *testing.T) {
	h := newHarness(t)
	id := restored(t, h,
		store.Resend{ID: "r1", Text: "first left over", Files: []string{"/tmp/a.txt"}},
		store.Resend{ID: "r2", Text: "second left over"})
	acked := make(chan struct{}, 1)
	note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteChildResult, Ref: "kid", Text: "done"}
	if err := h.m.DeliverWithAck(id, []agent.Item{note}, "child result", func() { acked <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	side := nextStarted(t, h.driver) // started for the result alone
	if got := recv(t, side); got != "child result" {
		t.Fatalf("sent %q", got)
	}
	select {
	case <-acked:
	case <-time.After(5 * time.Second):
		t.Fatal("the result was never acknowledged")
	}
	side.emit(agent.TurnEnded{Status: agent.StatusDone})
	// The turn's end releases what may go in the same step, before the
	// snapshot that shows it done.
	s := h.session(id, status(agent.StatusDone))
	if got := queuedTexts(s); len(got) != 2 || len(s.Queued[0].Files) != 1 {
		t.Fatalf("after the result's turn: queued = %+v", s.Queued)
	}
	if got := kept(t, h, id); len(got) != 2 {
		t.Fatalf("kept = %+v", got)
	}

	// The user sends the second one now: it alone goes.
	var second string
	for _, q := range s.Queued {
		if q.Text == "second left over" {
			second = q.ID
		}
	}
	if err := h.m.SendQueuedNow(id, second); err != nil {
		t.Fatal(err)
	}
	if got := recv(t, side); got != "second left over" {
		t.Fatalf("sent %q", got)
	}
	side.emit(agent.TurnEnded{Status: agent.StatusDone})
	s = h.session(id, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone && len(s.Queued) == 1 })
	if s.Queued[0].Text != "first left over" || len(s.Queued[0].Files) != 1 {
		t.Fatalf("still queued = %+v", s.Queued)
	}
	waitUntil(t, func() bool { got := kept(t, h, id); return len(got) == 1 && got[0].ID == "r1" })
	select {
	case got := <-side.sent:
		t.Fatalf("also sent %q", got)
	default:
	}
}

// A new message from the user lets what came back go first, in its order,
// then the new one, a turn each.
func TestANewMessageFromTheUserSendsRestoredOnesFirst(t *testing.T) {
	h := newHarness(t)
	id := restored(t, h, store.Resend{ID: "r1", Text: "one"}, store.Resend{ID: "r2", Text: "two"})
	if err := h.m.Send(id, "three"); err != nil {
		t.Fatal(err)
	}
	side := nextStarted(t, h.driver)
	for i, want := range []string{"one", "two", "three"} {
		if got := recv(t, side); got != want {
			t.Fatalf("message %d = %q, want %q", i, got, want)
		}
		side.emit(agent.TurnEnded{Status: agent.StatusDone})
	}
	h.session(id, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone && len(s.Queued) == 0 })
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
}

// Restarting again sends nothing on its own; Stop then drops what waited,
// records and all, as before.
func TestRestoredMessagesSurviveAnotherRestartAndStopDropsThem(t *testing.T) {
	h := newHarness(t)
	id := restored(t, h, store.Resend{ID: "r1", Text: "left over"})
	h.m.Close()
	h.open()
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	if s.Status.Busy() {
		t.Fatalf("status after a second restart = %v", s.Status)
	}
	if err := h.m.Interrupt(id); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 0 })
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
	if starts, resumes := h.driver.counts(); starts+resumes != 0 {
		t.Fatal("the agent was started")
	}
}

// restoredAs is restored for a session of agent p.
func restoredAs(t *testing.T, h *harness, p agent.Provider, recs ...store.Resend) string {
	t.Helper()
	id := h.spec(Spec{Provider: p, Permission: agent.PermissionAsk})
	for _, r := range recs {
		if err := h.store.AddResend(id, r); err != nil {
			t.Fatal(err)
		}
	}
	h.m.Close()
	h.open()
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == len(recs) })
	return id
}

// Compacting a Claude or Antigravity session sends "/compact" through the
// session's own sending: no word from the user to send what came back after
// a restart. Only "/compact" goes; the old messages, their files and their
// records stay.
func TestCompactingDoesNotSendRestoredMessages(t *testing.T) {
	for _, p := range []agent.Provider{agent.Claude, agent.Antigravity} {
		t.Run(string(p), func(t *testing.T) {
			drv := newFakeDriver()
			h := newHarnessWith(t, func(o *Options) { o.Drivers[p] = drv })
			id := restoredAs(t, h, p,
				store.Resend{ID: "r1", Text: "first left over", Files: []string{"/tmp/a.txt"}},
				store.Resend{ID: "r2", Text: "second left over"})
			if err := h.m.Compact(id); err != nil {
				t.Fatal(err)
			}
			side := nextStarted(t, drv)
			if got := recv(t, side); got != "/compact" {
				t.Fatalf("sent %q", got)
			}
			side.emit(agent.TurnEnded{Status: agent.StatusDone})
			// The turn's end releases what may go before the snapshot that
			// shows it done.
			s := h.session(id, status(agent.StatusDone))
			if got := queuedTexts(s); len(got) != 2 || got[0] != "first left over" || len(s.Queued[0].Files) != 1 {
				t.Fatalf("queued = %+v", s.Queued)
			}
			if got := kept(t, h, id); len(got) != 2 {
				t.Fatalf("kept = %+v", got)
			}
			select {
			case got := <-side.sent:
				t.Fatalf("also sent %q", got)
			default:
			}
		})
	}
}

// While a child's result keeps a Codex turn running, the user sends C and
// then D: both wait behind what came back after a restart (A, B), which the
// user's sending lets go; none steers into the result's turn. Then each
// goes once, a turn each: A, B, C, D.
func TestAUserMessageDuringABusyTurnWaitsBehindRestoredOnes(t *testing.T) {
	h := newHarness(t)
	id := restored(t, h,
		store.Resend{ID: "r1", Text: "A", Files: []string{"/tmp/a.txt"}},
		store.Resend{ID: "r2", Text: "B"})
	acked := make(chan struct{}, 1)
	note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteChildResult, Ref: "kid", Text: "done"}
	if err := h.m.DeliverWithAck(id, []agent.Item{note}, "child result", func() { acked <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	side := nextStarted(t, h.driver)
	if got := recv(t, side); got != "child result" {
		t.Fatalf("sent %q", got)
	}
	<-acked
	h.session(id, status(agent.StatusWorking)) // the result's turn runs

	if err := h.m.SendFiles(id, "C", []string{"/tmp/c.txt"}); err != nil {
		t.Fatal(err)
	}
	// The snapshot showing C queued comes after the step that took it.
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 3 })
	if err := h.m.Send(id, "D"); err != nil {
		t.Fatal(err)
	}
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 4 })
	if got := queuedTexts(s); got[0] != "A" || got[1] != "B" || got[2] != "C" || got[3] != "D" ||
		len(s.Queued[0].Files) != 1 || len(s.Queued[2].Files) != 1 {
		t.Fatalf("queued = %+v", s.Queued)
	}
	select {
	case got := <-side.sent:
		t.Fatalf("steered into the result's turn: %q", got)
	default:
	}
	for _, want := range []string{"A [/tmp/a.txt]", "B", "C [/tmp/c.txt]", "D"} {
		side.emit(agent.TurnEnded{Status: agent.StatusDone})
		if got := recv(t, side); got != want {
			t.Fatalf("sent %q, want %q", got, want)
		}
	}
	side.emit(agent.TurnEnded{Status: agent.StatusDone})
	s = h.session(id, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone && len(s.Queued) == 0 })
	select {
	case got := <-side.sent:
		t.Fatalf("sent again: %q", got)
	default:
	}
	for _, text := range []string{"A", "B", "C", "D"} {
		if n := countUser(s, text); n != 1 {
			t.Fatalf("%s has %d rows", text, n)
		}
	}
	waitUntil(t, func() bool { return len(kept(t, h, id)) == 0 })
}

// The control: with nothing of the user's waiting, a message sent while a
// Codex turn runs steers into that turn at once.
func TestWithNothingWaitingAUserMessageSteers(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	side := h.sendAndStart(id, "first")
	side.emit(agent.TurnStarted{TurnID: "t1"})
	h.session(id, status(agent.StatusWorking))
	if err := h.m.Send(id, "steer"); err != nil {
		t.Fatal(err)
	}
	if got := recv(t, side); got != "steer" {
		t.Fatalf("sent %q", got)
	}
	if s := h.session(id, func(agent.Snapshot) bool { return true }); len(s.Queued) != 0 {
		t.Fatalf("queued = %+v", s.Queued)
	}
}

package session

import (
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestATurnStreamsAndIsKept(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	if s := h.session(id, status(agent.StatusIdle)); s.Cwd != "/repo" || s.Provider != agent.Codex || s.Title != "" {
		t.Fatalf("new session = %+v", s)
	}
	agentSide := h.sendAndStart(id, "fix the export\nplease")
	if opts := h.driver.starts[0]; opts.Cwd != "/repo" {
		t.Fatalf("start options = %+v", opts)
	}
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Items) == 1 && s.Model != "" })
	if s.Items[0].Kind != agent.ItemUser || s.Title != "fix the export" || s.Model != "model-x" {
		t.Fatalf("after send = %+v", s)
	}

	agentSide.emit(
		agent.TurnStarted{TurnID: "t1"},
		agent.ItemStarted{Item: agent.Item{ID: "m1", Kind: agent.ItemAgent}},
		agent.ItemDelta{ID: "m1", Delta: "Look"},
		agent.ItemDelta{ID: "m1", Delta: "ing"},
	)
	s = h.session(id, func(s agent.Snapshot) bool { return s.Live != nil && s.Live.Text == "Looking" })
	if s.Status != agent.StatusWorking {
		t.Fatalf("status while streaming = %v", s.Status)
	}
	agentSide.emit(
		agent.ItemCompleted{Item: agent.Item{ID: "m1", Kind: agent.ItemAgent, Text: "Looking done"}},
		agent.TurnEnded{Status: agent.StatusDone},
	)
	s = h.session(id, status(agent.StatusDone))
	if s.Live != nil || len(s.Items) != 2 || s.Items[1].Text != "Looking done" {
		t.Fatalf("after the turn = %+v", s)
	}

	// Everything survives a restart.
	h.m.Close()
	h.open()
	s = h.session(id, status(agent.StatusDone))
	if len(s.Items) != 2 || s.Title != "fix the export" || s.Items[1].Text != "Looking done" {
		t.Fatalf("after restart = %+v", s)
	}
	if meta := h.store.List()[0]; meta.ProviderID != "prov-1" {
		t.Fatalf("stored meta = %+v", meta)
	}
}

func TestApprovalsWaitForTheUser(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "run it")
	approval := agent.Approval{ID: "a1", Kind: agent.ApprovalCommand, Title: "rm -rf build", Options: []agent.Decision{agent.Allow, agent.Deny}}
	agentSide.emit(agent.TurnStarted{TurnID: "t1"}, agent.ApprovalRequested{Approval: approval})
	s := h.session(id, status(agent.StatusWaiting))
	if len(s.Approvals) != 1 || s.Approvals[0].Title != "rm -rf build" {
		t.Fatalf("approvals = %+v", s.Approvals)
	}
	if err := h.m.Respond(id, "a1", agent.Deny); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, r, _ := agentSide.state(); return r["a1"] == agent.Deny })
	agentSide.emit(agent.ApprovalResolved{ID: "a1"})
	s = h.session(id, status(agent.StatusWorking))
	if len(s.Approvals) != 0 {
		t.Fatalf("approvals after resolve = %+v", s.Approvals)
	}
	if err := h.m.Respond(id, "a1", "maybe"); err == nil {
		t.Fatal("an unknown decision is refused")
	}
}

func TestSendingAgainReusesTheSession(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "first")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"})
	if err := h.m.Send(id, "  steer this  "); err != nil {
		t.Fatal(err)
	}
	if got := <-agentSide.sent; got != "steer this" {
		t.Fatalf("second send = %q", got)
	}
	if starts, _ := h.driver.counts(); starts != 1 {
		t.Fatalf("starts = %d", starts)
	}
	if err := h.m.Interrupt(id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { n, _, _ := agentSide.state(); return n == 1 })
}

func TestABusySessionIsInterruptedByARestart(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "long job")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"}, agent.ItemStarted{Item: agent.Item{ID: "m1", Kind: agent.ItemAgent, Text: "half"}})
	h.session(id, func(s agent.Snapshot) bool { return s.Live != nil })
	h.m.Close()
	if _, _, closed := agentSide.state(); !closed {
		t.Fatal("closing the manager closes its sessions")
	}
	h.open()
	s := h.session(id, status(agent.StatusInterrupted))
	if len(s.Items) != 2 || s.Items[1].Text != "half" {
		t.Fatalf("the partial reply is kept: %+v", s.Items)
	}
	// The next message resumes the agent's own session.
	if err := h.m.Send(id, "go on"); err != nil {
		t.Fatal(err)
	}
	<-h.driver.started
	if _, resumes := h.driver.counts(); resumes != 1 || h.driver.resumes[0] != "prov-1" {
		t.Fatalf("resumes = %v", h.driver.resumes)
	}
}

func TestDisconnectEndsTheTurnAndResumesLater(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "work")
	agentSide.emit(
		agent.TurnStarted{TurnID: "t1"},
		agent.ApprovalRequested{Approval: agent.Approval{ID: "a1", Options: []agent.Decision{agent.Allow}}},
		agent.Disconnected{Err: errBoom},
	)
	s := h.session(id, status(agent.StatusInterrupted))
	last, _ := s.LastItem()
	if last.Code != agent.NoteDisconnected || len(s.Approvals) != 0 {
		t.Fatalf("after disconnect = %+v", s)
	}
	// Late events from the old connection are ignored.
	agentSide.emit(agent.TurnStarted{TurnID: "t2"})
	if err := h.m.Send(id, "again"); err != nil {
		t.Fatal(err)
	}
	next := <-h.driver.started
	if got := <-next.sent; got != "again" {
		t.Fatalf("resumed send = %q", got)
	}
	if s := h.session(id, func(s agent.Snapshot) bool { return len(s.Items) == 3 }); s.Status != agent.StatusWorking {
		t.Fatalf("status = %v", s.Status)
	}
}

func TestFailuresBecomeNotes(t *testing.T) {
	h := newHarness(t)
	h.driver.startErr = errBoom
	id := h.newSession()
	if err := h.m.Send(id, "hello"); err != nil {
		t.Fatal(err)
	}
	s := h.session(id, status(agent.StatusFailed))
	if last, _ := s.LastItem(); last.Code != agent.NoteSendFailed {
		t.Fatalf("items = %+v", s.Items)
	}

	h.driver.startErr = nil
	if err := h.m.Send(id, "retry"); err != nil {
		t.Fatal(err)
	}
	agentSide := <-h.driver.started
	<-agentSide.sent
	agentSide.emit(agent.TurnStarted{TurnID: "t1"}, agent.Notice{Message: "slow down", Retrying: true},
		agent.TurnEnded{Status: agent.StatusFailed, Message: "usage limit reached"})
	s = h.session(id, status(agent.StatusFailed))
	if last, _ := s.LastItem(); last.Code != agent.NoteAgentError || last.Text != "usage limit reached" {
		t.Fatalf("items = %+v", s.Items)
	}
	agentSide.mu.Lock()
	agentSide.sendErr = errBoom
	agentSide.mu.Unlock()
	if err := h.m.Send(id, "third"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool {
		last, _ := s.LastItem()
		return s.Status == agent.StatusFailed && last.Code == agent.NoteSendFailed && len(s.Items) == 6
	})
}

func TestBadRequestsAreRefused(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	if err := h.m.Send(id, " \n "); !errors.Is(err, agent.ErrEmptyMessage) {
		t.Fatalf("blank send = %v", err)
	}
	for _, err := range []error{h.m.Send("nope", "hi"), h.m.Interrupt("nope"), h.m.Respond("nope", "a", agent.Allow)} {
		if !errors.Is(err, agent.ErrUnknownSession) {
			t.Fatalf("unknown session = %v", err)
		}
	}
	if got := h.m.Providers(); len(got) != 1 || got[0] != agent.Codex {
		t.Fatalf("providers = %v", got)
	}
	if _, err := h.m.NewSession(agent.Claude, "/repo", ""); err == nil {
		t.Fatal("a provider without a driver is refused")
	}
	if _, err := h.m.NewSession(agent.Codex, "relative/dir", ""); err == nil {
		t.Fatal("a relative working directory is refused")
	}
	if err := h.m.Interrupt(id); err != nil {
		t.Fatalf("interrupting an idle session = %v", err)
	}
}

func TestChangesAreAnnounced(t *testing.T) {
	h := newHarness(t)
	calls := make(chan struct{}, 64)
	cancel := h.m.Subscribe(func() { calls <- struct{}{} })
	defer cancel()
	id := h.newSession()
	select {
	case <-calls:
	case <-time.After(5 * time.Second):
		t.Fatal("no change announced for a new session")
	}
	sessions := h.m.Sessions()
	if len(sessions) != 1 || sessions[0].ID != id {
		t.Fatalf("sessions = %+v", sessions)
	}
}

func TestNewestSessionComesFirst(t *testing.T) {
	h := newHarness(t)
	first := h.newSession()
	second := h.newSession()
	if got := h.m.Sessions(); got[0].ID != second || got[1].ID != first {
		t.Fatalf("order = %s, %s", got[0].ID, got[1].ID)
	}
	h.sendAndStart(first, "bump")
	h.session(first, func(s agent.Snapshot) bool { return len(s.Items) == 1 })
	if got := h.m.Sessions(); got[0].ID != first {
		t.Fatalf("activity should move a session up: %s", got[0].ID)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition never held")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

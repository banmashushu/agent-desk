package session

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agent-desk/internal/agent"
)

func TestOverlappingItemsKeepTheirOutput(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "build and test")
	agentSide.emit(
		agent.TurnStarted{TurnID: "t1"},
		agent.ItemStarted{Item: agent.Item{ID: "a", Kind: agent.ItemTool, Title: "go build"}},
		agent.ItemStarted{Item: agent.Item{ID: "b", Kind: agent.ItemTool, Title: "go vet"}},
		agent.ItemDelta{ID: "a", Delta: "compiling"},
	)
	h.session(id, func(s agent.Snapshot) bool { return s.Live != nil && s.Live.ID == "b" })
	agentSide.emit(agent.ItemCompleted{Item: agent.Item{ID: "b", Kind: agent.ItemTool, Title: "go vet", Text: "ok"}})
	s := h.session(id, func(s agent.Snapshot) bool { return s.Live != nil && s.Live.ID == "a" })
	if s.Live.Text != "compiling" {
		t.Fatalf("the older item comes back with its output: %+v", s.Live)
	}
	agentSide.emit(
		agent.ItemCompleted{Item: agent.Item{ID: "a", Kind: agent.ItemTool, Title: "go build", Text: "error", Failed: true}},
		agent.TurnEnded{Status: agent.StatusDone},
	)
	s = h.session(id, status(agent.StatusDone))
	if len(s.Items) != 3 || s.Items[1].ID != "b" || s.Items[2].ID != "a" || s.Items[2].Text != "error" || !s.Items[2].Failed {
		t.Fatalf("items = %+v", s.Items)
	}
}

func TestSendFailureDuringATurnKeepsTheTurn(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "work")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"},
		agent.ItemStarted{Item: agent.Item{ID: "m", Kind: agent.ItemAgent, Text: "thinking"}},
		agent.ApprovalRequested{Approval: agent.Approval{ID: "a1", Options: []agent.Decision{agent.Allow}}})
	h.session(id, status(agent.StatusWaiting))
	agentSide.mu.Lock()
	agentSide.sendErr = errBoom
	agentSide.mu.Unlock()
	if err := h.m.Send(id, "also this"); err != nil {
		t.Fatal(err)
	}
	s := h.session(id, func(s agent.Snapshot) bool { last, _ := s.LastItem(); return last.Code == agent.NoteSendFailed })
	if s.Status != agent.StatusWaiting || len(s.Approvals) != 1 || s.Live == nil {
		t.Fatalf("the running turn should be untouched: %+v", s)
	}
	if err := h.m.Respond(id, "a1", agent.Allow); err != nil {
		t.Fatal(err)
	}
	agentSide.emit(agent.ItemCompleted{Item: agent.Item{ID: "m", Kind: agent.ItemAgent, Text: "thinking done"}})
	s = h.session(id, func(s agent.Snapshot) bool { return s.Live == nil })
	if last, _ := s.LastItem(); last.Text != "thinking done" {
		t.Fatalf("the reply finishes normally: %+v", s.Items)
	}
}

func TestSendWhileWaitingStaysWaiting(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "work")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"},
		agent.ApprovalRequested{Approval: agent.Approval{ID: "a1", Options: []agent.Decision{agent.Allow}}})
	h.session(id, status(agent.StatusWaiting))
	if err := h.m.Send(id, "note this"); err != nil {
		t.Fatal(err)
	}
	<-agentSide.sent
	if s := h.session(id, func(s agent.Snapshot) bool { return len(s.Items) == 2 }); s.Status != agent.StatusWaiting {
		t.Fatalf("status = %v", s.Status)
	}
}

func TestAFailedTurnNotesItsErrorOnce(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "go")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"},
		agent.Notice{Message: "quota exceeded"},
		agent.TurnEnded{Status: agent.StatusFailed, Message: "quota exceeded"})
	s := h.session(id, status(agent.StatusFailed))
	notes := 0
	for _, it := range s.Items {
		if it.Code == agent.NoteAgentError {
			notes++
		}
	}
	if notes != 1 {
		t.Fatalf("items = %+v", s.Items)
	}

	// A long error, such as an upstream reply's body, is cut short.
	if err := h.m.Send(id, "again"); err != nil {
		t.Fatal(err)
	}
	<-agentSide.sent
	agentSide.emit(agent.TurnStarted{TurnID: "t2"}, agent.TurnEnded{Status: agent.StatusFailed, Message: strings.Repeat("é", 5000)})
	s = h.session(id, func(s agent.Snapshot) bool {
		last, _ := s.LastItem()
		return last.Code == agent.NoteAgentError && len(s.Items) == 4
	})
	if last, _ := s.LastItem(); len(last.Text) > maxNoteText+8 || !utf8.ValidString(last.Text) {
		t.Fatalf("note is %d bytes", len(last.Text))
	}
}

func TestLiveTextIsBounded(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "spam")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"}, agent.ItemStarted{Item: agent.Item{ID: "c", Kind: agent.ItemTool}})
	chunk := strings.Repeat("界", 1000)
	for i := 0; i < 40; i++ {
		agentSide.emit(agent.ItemDelta{ID: "c", Delta: chunk})
	}
	agentSide.emit(agent.ItemDelta{ID: "c", Delta: "END"})
	s := h.session(id, func(s agent.Snapshot) bool { return s.Live != nil && strings.HasSuffix(s.Live.Text, "END") })
	if len(s.Live.Text) > maxLiveText+16 || !utf8.ValidString(s.Live.Text) {
		t.Fatalf("live text is %d bytes", len(s.Live.Text))
	}
}

func TestStopCancelsASlowStart(t *testing.T) {
	h := newHarness(t)
	h.driver.gate = make(chan struct{})
	id := h.newSession()
	if err := h.m.Send(id, "first"); err != nil {
		t.Fatal(err)
	}
	h.session(id, status(agent.StatusWorking))
	if err := h.m.Interrupt(id); err != nil {
		t.Fatal(err)
	}
	s := h.session(id, status(agent.StatusInterrupted))
	if last, _ := s.LastItem(); last.Code != agent.NoteNotSent {
		t.Fatalf("the unsent message is noted, not failed: %+v", s.Items)
	}
	// Messages sent while the agent starts reach it in order.
	close(h.driver.gate)
	if err := h.m.Send(id, "one"); err != nil {
		t.Fatal(err)
	}
	if err := h.m.Send(id, "two"); err != nil {
		t.Fatal(err)
	}
	agentSide := <-h.driver.started
	if a, b := <-agentSide.sent, <-agentSide.sent; a != "one" || b != "two" {
		t.Fatalf("sent %q then %q", a, b)
	}
}

func TestADisconnectWhileStartingIsNotedOnce(t *testing.T) {
	h := newHarness(t)
	h.driver.gate = make(chan struct{})
	id := h.newSession()
	if err := h.m.Send(id, "first"); err != nil {
		t.Fatal(err)
	}
	h.session(id, status(agent.StatusWorking))
	// The starting connection reports it went away, then the start returns.
	a := h.m.actors[id]
	a.inbox.push(event{gen: 1, e: agent.Disconnected{Err: errBoom}})
	s := h.session(id, status(agent.StatusInterrupted))
	close(h.driver.gate)
	// The start is abandoned: either it never finishes, or the session it
	// made is closed and gets nothing.
	select {
	case late := <-h.driver.started:
		waitFor(t, func() bool { _, _, closed := late.state(); return closed })
		select {
		case text := <-late.sent:
			t.Fatalf("a message reached a connection that went away: %q", text)
		case <-time.After(50 * time.Millisecond):
		}
	case <-time.After(100 * time.Millisecond):
	}
	s = h.session(id, status(agent.StatusInterrupted))
	notes := 0
	for _, it := range s.Items {
		if it.Kind == agent.ItemNote {
			notes++
		}
	}
	if notes != 1 {
		t.Fatalf("items = %+v", s.Items)
	}
}

func TestASessionStartedDuringCloseIsClosed(t *testing.T) {
	h := newHarness(t)
	h.driver.gate = make(chan struct{})
	id := h.newSession()
	if err := h.m.Send(id, "first"); err != nil {
		t.Fatal(err)
	}
	h.session(id, status(agent.StatusWorking))
	a := h.m.actors[id]
	h.m.Close()
	// A start that finishes after its actor is gone must not leave a session open.
	late := &fakeSession{sent: make(chan string, 1)}
	if a.inbox.push(startResult{gen: a.gen, sess: late}) {
		t.Fatal("a closed actor's inbox takes no messages")
	}
}

func TestDroppedMessagesAreNoted(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "first")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"}, agent.Dropped{Count: 2}, agent.TurnEnded{Status: agent.StatusInterrupted})
	s := h.session(id, status(agent.StatusInterrupted))
	if last, _ := s.LastItem(); last.Code != agent.NoteNotSent {
		t.Fatalf("items = %+v", s.Items)
	}
}

func TestAnApprovalBetweenTurnsLeavesTheStatusAsItWas(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "first")
	agentSide.emit(agent.TurnStarted{TurnID: "t1"}, agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	agentSide.emit(agent.ApprovalRequested{Approval: agent.Approval{ID: "bg", Options: []agent.Decision{agent.Allow}}})
	h.session(id, status(agent.StatusWaiting))
	agentSide.emit(agent.ApprovalResolved{ID: "bg"})
	h.session(id, status(agent.StatusDone))
}

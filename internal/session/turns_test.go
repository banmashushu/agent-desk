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

func TestWarningNoticeUsesNoteWarningNotAgentError(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "check")
	agentSide.emit(
		agent.TurnStarted{TurnID: "t1"},
		agent.Notice{Message: "Guardian flagged command", Warning: true},
		agent.Notice{Message: "Guardian flagged command", Warning: true}, // consecutive duplicate ignored
		agent.TurnEnded{Status: agent.StatusDone},
	)
	s := h.session(id, status(agent.StatusDone))
	var warnings, errs int
	for _, it := range s.Items {
		if it.Kind != agent.ItemNote {
			continue
		}
		if it.Code == agent.NoteWarning {
			warnings++
			if it.Text != "Guardian flagged command" {
				t.Fatalf("warning text = %q", it.Text)
			}
		}
		if it.Code == agent.NoteAgentError {
			errs++
		}
	}
	if warnings != 1 || errs != 0 {
		t.Fatalf("warnings=%d errs=%d items=%+v", warnings, errs, s.Items)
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

func TestNewTurnClearsPreviousStepsButSteerKeepsLiveSteps(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "turn 1")
	stale := []agent.Step{
		{Title: "step 1", Status: agent.StepDone},
		{Title: "step 2", Status: agent.StepInProgress},
	}
	agentSide.emit(agent.TurnStarted{TurnID: "t1"}, agent.PlanUpdated{Steps: stale})
	h.session(id, func(s agent.Snapshot) bool {
		return s.Status == agent.StatusWorking && len(s.Steps) == 2
	})

	// Steering while turn 1 is still working must preserve turn 1's live steps.
	if err := h.m.Send(id, "steer mid-turn"); err != nil {
		t.Fatal(err)
	}
	if got := <-agentSide.sent; got != "steer mid-turn" {
		t.Fatalf("steer = %q", got)
	}
	snap := h.session(id, func(s agent.Snapshot) bool {
		return len(s.Items) >= 2
	})
	if len(snap.Steps) != 2 {
		t.Fatalf("steer cleared active steps: %+v", snap.Steps)
	}

	// Finish turn 1 leaving an unfinished in_progress step behind.
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, func(s agent.Snapshot) bool {
		return s.Status == agent.StatusDone && len(s.Steps) == 2
	})

	// Starting turn 2 must immediately clear the previous turn's stale steps
	// before any new TurnStarted or PlanUpdated arrives.
	if err := h.m.Send(id, "turn 2"); err != nil {
		t.Fatal(err)
	}
	if got := <-agentSide.sent; got != "turn 2" {
		t.Fatalf("turn 2 = %q", got)
	}
	h.session(id, func(s agent.Snapshot) bool {
		return s.Status == agent.StatusWorking && len(s.Steps) == 0
	})

	// A fresh PlanUpdated in turn 2 renders normally, and an autonomous next
	// TurnStarted also clears prior steps.
	fresh := []agent.Step{{Title: "turn 2 work", Status: agent.StepInProgress}}
	agentSide.emit(agent.TurnStarted{TurnID: "t2"}, agent.PlanUpdated{Steps: fresh})
	h.session(id, func(s agent.Snapshot) bool {
		return len(s.Steps) == 1 && s.Steps[0].Title == "turn 2 work"
	})
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))

	agentSide.emit(agent.TurnStarted{TurnID: "t3"})
	h.session(id, func(s agent.Snapshot) bool {
		return s.Status == agent.StatusWorking && len(s.Steps) == 0
	})
}

func TestPromptContextInjectedOnlyOnTurnOneWithoutPollutingTranscript(t *testing.T) {
	calls := 0
	h := newHarnessWith(t, func(o *Options) {
		o.PromptContext = func(projectDir, userText string, files []string) string {
			calls++
			return "<project_knowledge>\n- [build] Never pkill agent-desk\n</project_knowledge>"
		}
	})
	id := h.newSession()

	// Turn 1: agent receives injected context + user text, while transcript keeps clean user text.
	if err := h.m.Send(id, "fix sidebar"); err != nil {
		t.Fatal(err)
	}
	agentSide := <-h.driver.started
	wire1 := <-agentSide.sent
	if !strings.Contains(wire1, "<project_knowledge>") || !strings.HasSuffix(wire1, "fix sidebar") {
		t.Fatalf("turn 1 wire text missing context or user text: %q", wire1)
	}
	agentSide.emit(agent.TurnStarted{TurnID: "t1"}, agent.TurnEnded{Status: agent.StatusDone})
	snap1 := h.session(id, status(agent.StatusDone))
	if snap1.Title != "fix sidebar" {
		t.Fatalf("session title polluted: %q", snap1.Title)
	}
	if len(snap1.Items) == 0 || snap1.Items[0].Text != "fix sidebar" {
		t.Fatalf("transcript user bubble polluted: %+v", snap1.Items)
	}

	// Turn 2: PromptContext must NOT be called or prepended again.
	if err := h.m.Send(id, "second question"); err != nil {
		t.Fatal(err)
	}
	wire2 := <-agentSide.sent
	if wire2 != "second question" {
		t.Fatalf("turn 2 wire text = %q, want plain %q", wire2, "second question")
	}
	if calls != 1 {
		t.Fatalf("PromptContext called %d times, want 1", calls)
	}
}

func TestDiscoveredACPAgentQueuesFollowUpWhileBusy(t *testing.T) {
	zcode := agent.Provider("zcode")
	agent.RegisterProviderInfo(agent.ProviderInfo{
		ID:       zcode,
		Name:     "ZCode",
		Protocol: agent.ProtocolACP,
		Enabled:  true,
	})
	defer agent.UnregisterProviderInfo(zcode)

	zdrv := newFakeDriver()
	h := newHarnessWith(t, func(o *Options) {
		o.Drivers[zcode] = zdrv
	})
	id, err := h.m.NewSession(zcode, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.m.Send(id, "first turn"); err != nil {
		t.Fatal(err)
	}
	agentSide := <-zdrv.started
	if got := <-agentSide.sent; got != "first turn" {
		t.Fatalf("first turn = %q", got)
	}
	agentSide.emit(agent.TurnStarted{TurnID: "t1"})
	h.session(id, status(agent.StatusWorking))

	// Sending a second message while ZCode (ACP) is busy MUST queue instead of steering immediately.
	if err := h.m.Send(id, "queued follow-up"); err != nil {
		t.Fatal(err)
	}
	snap := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	if snap.Queued[0].Text != "queued follow-up" {
		t.Fatalf("queued = %+v", snap.Queued)
	}
	select {
	case steered := <-agentSide.sent:
		t.Fatalf("discovered ACP agent steered mid-turn instead of queuing: %q", steered)
	default:
	}

	// Once turn 1 finishes, the queued follow-up is delivered automatically.
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	if got := <-agentSide.sent; got != "queued follow-up" {
		t.Fatalf("released queued message = %q, want %q", got, "queued follow-up")
	}
}

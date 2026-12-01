package session

import (
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

// TestWorkLeftInTheBackgroundShowsAndStops shows how many tasks the agent
// still runs after its turn, and a stop ends them, with the agent.
func TestWorkLeftInTheBackgroundShowsAndStops(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "fix it all")
	three := []agent.BackgroundTask{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d", Status: "completed"}}
	agentSide.emit(agent.BackgroundTasks{Tasks: three}, agent.TurnEnded{Status: agent.StatusDone})
	s := h.session(id, status(agent.StatusDone))
	if n := s.BackgroundRunning(); n != 3 || len(s.Background) != 4 {
		t.Fatalf("background = %+v", s.Background)
	}
	if err := h.m.Interrupt(id); err != nil {
		t.Fatal(err)
	}
	s = h.session(id, status(agent.StatusInterrupted))
	if len(s.Background) != 0 {
		t.Fatalf("background after a stop = %+v", s.Background)
	}
	waitUntil(t, func() bool { _, _, closed := agentSide.state(); return closed })
}

// TestAnAgentWithBackgroundWorkIsNotLetGoWhenIdle keeps an idle Claude
// process while its background tasks run, and while the turn that reports
// them may yet come: letting it go would end them.
func TestAnAgentWithBackgroundWorkIsNotLetGoWhenIdle(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drv := newFakeDriver()
	m := NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Claude: drv},
		IdleTimeout: 20 * time.Millisecond, BackgroundGrace: 100 * time.Millisecond})
	defer m.Close()
	id, err := m.NewSession(agent.Claude, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Send(id, "first"); err != nil {
		t.Fatal(err)
	}
	s1 := <-drv.started
	<-s1.sent
	s1.emit(agent.SessionStarted{ProviderID: "claude-1"}, agent.TurnStarted{TurnID: "t1"},
		agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a"}}}, agent.TurnEnded{Status: agent.StatusDone})
	time.Sleep(150 * time.Millisecond)
	if _, _, closed := s1.state(); closed {
		t.Fatal("the agent was let go with a task still running")
	}
	s1.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "completed"}}})
	time.Sleep(50 * time.Millisecond)
	if _, _, closed := s1.state(); closed {
		t.Fatal("the agent was let go before it could report its task")
	}
	waitFor(t, func() bool { _, _, closed := s1.state(); return closed })
}

// TestBackgroundWorkEndingEndsTheTurnForWatchers tells those who watch
// turns when the work a turn left running ends, as when a turn ends.
func TestBackgroundWorkEndingEndsTheTurnForWatchers(t *testing.T) {
	ended := make(chan agent.Snapshot, 8)
	h := newHarnessWith(t, func(o *Options) {
		o.OnTurnEnded = func(s agent.Snapshot) { ended <- s }
		o.BackgroundGrace = 30 * time.Millisecond
	})
	id := h.newSession()
	agentSide := h.sendAndStart(id, "fix it all")
	agentSide.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a"}}}, agent.TurnEnded{Status: agent.StatusDone})
	if s := <-ended; !s.AtWork() {
		t.Fatalf("the turn's end shows no work left: %+v", s.Background)
	}
	agentSide.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "completed"}}})
	select {
	case s := <-ended:
		if s.AtWork() {
			t.Fatalf("still at work: %+v", s.Background)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no one heard the background work end")
	}
}

// TestAChangeWaitsForTheBackgroundWork keeps an agent whose tasks run in
// the background when a change needs it started again: starting it again
// would end them. It starts again once they are over.
func TestAChangeWaitsForTheBackgroundWork(t *testing.T) {
	h := newHarness(t)
	h.driver.fixed = true // cannot switch permission while it runs
	id := h.newSession()
	agentSide := h.sendAndStart(id, "fix it all")
	agentSide.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a"}}}, agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	if err := h.m.SetPermission(id, agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionAsk })
	time.Sleep(50 * time.Millisecond)
	if _, _, closed := agentSide.state(); closed {
		t.Fatal("the change ended the agent's background work")
	}
	agentSide.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "completed"}}})
	if err := h.m.Send(id, "next"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { _, resumes := h.driver.counts(); return resumes == 1 })
	if got := h.driver.openedWith(); got[len(got)-1] != agent.PermissionAsk {
		t.Fatalf("opened with %v", got)
	}
}

// TestTheAgentsOwnReportTurnEndsTheWork waits, once background work ended,
// for the turn the agent starts to report it: that turn's end is the one
// those who watch turns hear, not the grace's.
func TestTheAgentsOwnReportTurnEndsTheWork(t *testing.T) {
	ended := make(chan agent.Snapshot, 8)
	h := newHarnessWith(t, func(o *Options) {
		o.OnTurnEnded = func(s agent.Snapshot) { ended <- s }
		o.BackgroundGrace = 200 * time.Millisecond
	})
	id := h.newSession()
	agentSide := h.sendAndStart(id, "fix it all")
	agentSide.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a"}}}, agent.TurnEnded{Status: agent.StatusDone})
	<-ended
	agentSide.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "completed"}}}, agent.TurnStarted{TurnID: "t2"})
	time.Sleep(400 * time.Millisecond) // past the grace, in the report's turn
	select {
	case s := <-ended:
		t.Fatalf("the grace ended a turn the agent still ran: %+v", s.Status)
	default:
	}
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	if s := <-ended; s.Status != agent.StatusDone || s.AtWork() {
		t.Fatalf("ended as %+v", s)
	}
}

// TestAnAgentGoneWithItsBackgroundWorkEndsTheTurn tells those who watch
// turns when the agent's process ends with work still running in the
// background: no turn will report it.
func TestAnAgentGoneWithItsBackgroundWorkEndsTheTurn(t *testing.T) {
	ended := make(chan agent.Snapshot, 8)
	h := newHarnessWith(t, func(o *Options) { o.OnTurnEnded = func(s agent.Snapshot) { ended <- s } })
	id := h.newSession()
	agentSide := h.sendAndStart(id, "fix it all")
	agentSide.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a"}}}, agent.TurnEnded{Status: agent.StatusDone})
	<-ended
	agentSide.emit(agent.Disconnected{Err: errBoom})
	select {
	case s := <-ended:
		if s.AtWork() {
			t.Fatalf("still at work: %+v", s.Background)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no one heard the agent go")
	}
}

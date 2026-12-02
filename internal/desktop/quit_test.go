package desktop

import (
	"sync/atomic"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

type quitEvent struct{ prevented bool }

func (e *quitEvent) PreventDefault() { e.prevented = true }

func TestAQuitWithNothingAtWorkGoesOn(t *testing.T) {
	g := &quitGuard{busy: func() int { return 0 }, ask: func(int, bool) bool { t.Fatal("asked"); return false }}
	e := &quitEvent{}
	g.before(e, false)
	if e.prevented {
		t.Fatal("held a quit with nothing at work")
	}
}

func TestTheSystemEndingTheSessionIsNeverHeld(t *testing.T) {
	g := &quitGuard{busy: func() int { return 3 }}
	e := &quitEvent{}
	g.before(e, true)
	if e.prevented {
		t.Fatal("held a logout")
	}
}

func TestAQuitWaitsForTheUsersAnswer(t *testing.T) {
	answers := make(chan bool)
	var asked, quits atomic.Int32
	quitDone := make(chan struct{}, 1)
	g := &quitGuard{
		busy: func() int { return 2 },
		ask:  func(n int, restart bool) bool { asked.Add(1); return <-answers },
		quit: func() { quits.Add(1); quitDone <- struct{}{} },
	}
	e := &quitEvent{}
	g.before(e, false)
	if !e.prevented {
		t.Fatal("a quit with sessions at work went on unasked")
	}
	g.before(&quitEvent{}, false) // Cmd+Q again while the question is up
	answers <- false
	waitUntil(t, func() bool { return !g.asking.Load() })
	if quits.Load() != 0 {
		t.Fatal("quit after a no")
	}
	g.before(&quitEvent{}, false)
	answers <- true
	<-quitDone
	if asked.Load() != 2 {
		t.Fatalf("asked %d times", asked.Load())
	}
	e = &quitEvent{}
	g.before(e, false) // the quit the yes started
	if e.prevented {
		t.Fatal("the confirmed quit was held again")
	}
}

func TestBusySessionsCountsTurnsInProgress(t *testing.T) {
	got := busySessions([]agent.Snapshot{{Status: agent.StatusWorking}, {Status: agent.StatusWaiting}, {Status: agent.StatusDone}, {}})
	if got != 2 {
		t.Fatalf("busy = %d", got)
	}
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestARestartHeldForTheQuestionStillRestarts(t *testing.T) {
	answers := make(chan bool)
	var restarts, quits atomic.Int32
	done := make(chan struct{}, 2)
	var asked []bool
	g := &quitGuard{busy: func() int { return 1 }}
	g.ask = func(_ int, restart bool) bool { asked = append(asked, restart); return <-answers }
	g.quit = func() { quits.Add(1); done <- struct{}{} }
	// Relaunch starts a quit, which the guard holds, as MyGo does.
	g.relaunch = func() {
		restarts.Add(1)
		e := &quitEvent{}
		g.before(e, false)
		if !e.prevented {
			done <- struct{}{}
		}
	}
	g.restart()
	answers <- false
	waitUntil(t, func() bool { return !g.asking.Load() })
	if g.restarting.Load() {
		t.Fatal("a no still remembers the restart")
	}
	g.restart()
	answers <- true
	<-done
	if restarts.Load() != 3 || quits.Load() != 0 || len(asked) != 2 || !asked[0] || !asked[1] {
		t.Fatalf("restarts %d quits %d asked %v", restarts.Load(), quits.Load(), asked)
	}
}

func TestACanceledRestartIsForgotten(t *testing.T) {
	g := &quitGuard{relaunch: func() {}}
	g.restart()
	g.asking.Store(true)
	g.canceled() // the guard's own hold
	if !g.restarting.Load() {
		t.Fatal("a restart held for the question was forgotten")
	}
	g.asking.Store(false)
	g.canceled() // canceled by something else
	if g.restarting.Load() {
		t.Fatal("a canceled restart is still remembered")
	}
}

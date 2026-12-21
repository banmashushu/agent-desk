package changes

import (
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// timers holds the functions Source scheduled, to run when the test says.
type timers struct {
	mu  sync.Mutex
	fns []func()
}

func (tm *timers) after(_ time.Duration, f func()) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.fns = append(tm.fns, f)
}

func (tm *timers) fire() int {
	tm.mu.Lock()
	fns := tm.fns
	tm.fns = nil
	tm.mu.Unlock()
	for _, f := range fns {
		f()
	}
	return len(fns)
}

func waitCount(t *testing.T, l *fakeLister, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for l.count() != want {
		if time.Now().After(deadline) {
			t.Fatalf("reads = %d, want %d", l.count(), want)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestASaveRightAfterAReadIsReadOnceTheGapIsOver keeps the last save of a
// burst: a refresh too soon after a read is owed, not dropped.
func TestASaveRightAfterAReadIsReadOnceTheGapIsOver(t *testing.T) {
	l := &fakeLister{}
	clk := &clock{t: time.Unix(1000, 0)}
	tm := &timers{}
	s := New(l, clk.now)
	s.after = tm.after
	snap := agent.Snapshot{ID: "s1", Cwd: "/repo"}
	s.Refresh(snap)
	waitState(t, s, snap, Ready)
	waitCount(t, l, 1)
	clk.add(time.Second)
	s.Refresh(snap) // a save a second after the read
	s.Refresh(snap) // and another: one read pays both
	if l.count() != 1 {
		t.Fatal("a refresh inside the gap read at once")
	}
	if n := tm.fire(); n != 1 {
		t.Fatalf("timers = %d, want the one owed read", n)
	}
	waitCount(t, l, 2)
	waitState(t, s, snap, Ready)
	if n := tm.fire(); n != 0 {
		t.Fatalf("a paid read is owed again: %d", n)
	}
}

// TestARefreshDuringAReadIsReadAfterIt keeps a save made while a read is
// under way, which that read may have missed.
func TestARefreshDuringAReadIsReadAfterIt(t *testing.T) {
	gate := make(chan struct{})
	l := &fakeLister{gate: gate}
	clk := &clock{t: time.Unix(1000, 0)}
	tm := &timers{}
	s := New(l, clk.now)
	s.after = tm.after
	snap := agent.Snapshot{ID: "s1", Cwd: "/repo"}
	s.Refresh(snap)
	waitCount(t, l, 1)
	clk.add(5 * time.Second)
	s.Refresh(snap) // while the read waits on the gate
	l.mu.Lock()
	l.gate = nil
	l.mu.Unlock()
	close(gate)
	waitState(t, s, snap, Ready)
	deadline := time.Now().Add(5 * time.Second)
	for tm.fire() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the refresh made during the read was dropped")
		}
		time.Sleep(time.Millisecond)
	}
	waitCount(t, l, 2)
}

func TestCloseCancelsInFlightReadAndStopsPendingTimers(t *testing.T) {
	gate := make(chan struct{})
	l := &fakeLister{gate: gate}
	s := New(l, time.Now)
	snap := agent.Snapshot{ID: "s1", Cwd: "/repo"}

	s.Get(snap)
	s.Refresh(snap) // Queues owed refresh behind in-flight read.
	waitCount(t, l, 1)

	// Close must cancel the blocked read's context, drain active goroutines to 0,
	// and suppress any owed follow-up read.
	done := make(chan struct{})
	go func() {
		s.Close()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		close(gate)
		t.Fatal("Source.Close() did not cancel and drain in-flight read")
	}

	s.Get(snap)
	s.Refresh(snap)
	time.Sleep(20 * time.Millisecond)
	if got := l.count(); got != 1 {
		t.Fatalf("expected no further reads after Close(), got %d", got)
	}
}

package orchestrator

import (
	"io"
	"log/slog"
	"testing"

	"agent-desk/internal/agent"
)

func TestOrchestratorCloseStopsRealTimersAndIsIdempotent(t *testing.T) {
	f := newFake()
	// Use real time.AfterFunc (After: nil) with explicit MaxTreeTime to exercise
	// production timer tracking for both budget and settle timers.
	o := New(Options{
		Sessions:    f,
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		MaxTreeTime: MaxTreeTime,
	})

	childID, err := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "do work"})
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	// Finish child turn so both the 2h MaxTreeTime timer and settleDelay timer are active.
	f.finish(o, childID, "done", agent.StatusDone)

	o.timerMu.Lock()
	activeBefore := len(o.timers)
	o.timerMu.Unlock()
	if activeBefore < 2 {
		t.Fatalf("expected at least 2 active timers (budget + settle), got %d", activeBefore)
	}

	o.Close()

	o.timerMu.Lock()
	activeAfter := len(o.timers)
	closed := o.closed
	o.timerMu.Unlock()
	if !closed {
		t.Fatal("o.closed = false after Close()")
	}
	if activeAfter != 0 {
		t.Fatalf("expected 0 active timers after Close(), got %d", activeAfter)
	}

	// Idempotent second Close().
	o.Close()

	// Scheduling new timers after Close() must be a no-op.
	o.TurnEnded(f.snaps[childID])
	o.timerMu.Lock()
	activePost := len(o.timers)
	o.timerMu.Unlock()
	if activePost != 0 {
		t.Fatalf("expected 0 timers scheduled after Close(), got %d", activePost)
	}
}

func TestOrchestratorClosePreventsPendingCallbacksFromRunning(t *testing.T) {
	o, f, tm := newOrch(t)
	childID, err := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "do work"})
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	f.setStatus(childID, agent.StatusWorking)
	f.finish(o, childID, "result", agent.StatusDone)

	deliveriesBefore := len(f.deliveries())
	o.Close()

	// Firing already-queued settle/flush and 2h budget timers after Close() must do nothing.
	tm.fire()
	tm.timeUp()

	if got := f.deliveries(); len(got) != deliveriesBefore {
		t.Fatalf("expected no new deliveries after Close() (before=%d), got %+v", deliveriesBefore, got)
	}
	if got := f.stopped(); len(got) != 0 {
		t.Fatalf("expected 0 stops after Close(), got %+v", got)
	}
	if got := f.recorded(); len(got) != 0 {
		t.Fatalf("expected 0 recorded notes after Close(), got %+v", got)
	}
}

func TestOrchestratorCloseNilSafe(t *testing.T) {
	var o *Orchestrator
	o.Close()
}

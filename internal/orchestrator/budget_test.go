package orchestrator

import (
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestATreeAtWorkRunsOutOfTime(t *testing.T) {
	o, f, tm := newOrch(t)
	id, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "x"})
	f.setStatus(id, agent.StatusWorking)
	tm.timeUp()
	if got := f.stopped(); !slices.Equal(got, []string{id}) {
		t.Fatalf("stopped = %v", got)
	}
	notes := f.recorded()
	if len(notes) != 1 || notes[0].id != "root" || notes[0].notes[0].Code != agent.NoteOutOfTime {
		t.Fatalf("notes = %+v", notes)
	}
	if _, err := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "y"}); !errors.Is(err, ErrOutOfTime) {
		t.Fatalf("create = %v", err)
	}
	if err := o.SendPrompt("root", id, "y"); !errors.Is(err, ErrOutOfTime) {
		t.Fatalf("send = %v", err)
	}
	o.UserSent("root")
	if _, err := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "y"}); err != nil {
		t.Fatalf("after the user wrote: %v", err)
	}
}

func TestAQuietTreeOnlyStopsItsClock(t *testing.T) {
	o, f, tm := newOrch(t)
	id, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "x"})
	f.finish(o, id, "done", agent.StatusDone)
	tm.fire()
	tm.timeUp()
	if len(f.stopped()) != 0 || len(f.recorded()) != 0 {
		t.Fatal("nothing to stop, nothing to say")
	}
	if _, err := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "y"}); err != nil {
		t.Fatal(err)
	}
	if len(tm.take(long)) != 1 {
		t.Fatal("the next task starts the clock again")
	}
}

func TestTheUserWindsTheClockBack(t *testing.T) {
	o, f, tm := newOrch(t)
	id, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "x"})
	f.setStatus(id, agent.StatusWorking)
	old := tm.take(long)
	o.mu.Lock()
	o.delivered["root"] = MaxDeliveries
	o.mu.Unlock()
	o.UserSent("root")
	for _, t := range old {
		t.f()
	}
	if len(f.stopped()) != 0 {
		t.Fatal("a clock wound back does nothing")
	}
	f.finish(o, id, "result", agent.StatusDone)
	tm.fire()
	d := f.deliveries()
	if d[len(d)-1].id != "root" {
		t.Fatal("the deliveries were renewed too")
	}
	tm.timeUp()
	if len(f.stopped()) != 0 {
		t.Fatal("the renewed clock found the tree quiet")
	}
}

func TestAdoptedChildrenRunOnTheClock(t *testing.T) {
	f, tm := newFake(), &timers{}
	f.snaps["kid"] = agent.Snapshot{ID: "kid", ParentID: "root", Reporting: true, Status: agent.StatusWorking}
	o := New(Options{Sessions: f, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), After: tm.after})
	f.onStop = o.Interrupted
	tm.timeUp()
	if got := f.stopped(); !slices.Equal(got, []string{"kid"}) {
		t.Fatalf("stopped = %v", got)
	}
}

// long picks the trees' clocks.
func long(d time.Duration) bool { return d >= MaxTreeTime }

// take removes the waiting timers due picks, and returns them.
func (tm *timers) take(due func(time.Duration) bool) []timer {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	var picked, rest []timer
	for _, t := range tm.fns {
		if due(t.d) {
			picked = append(picked, t)
		} else {
			rest = append(rest, t)
		}
	}
	tm.fns = rest
	return picked
}

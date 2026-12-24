package orchestrator

import (
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

// deliveredTo counts the messages that woke a session.
func deliveredTo(f *fakeSessions, id string) int {
	n := 0
	for _, d := range f.deliveries() {
		if d.id == id {
			n++
		}
	}
	return n
}

func TestAStoppedTreeIsNotWokenFromBelow(t *testing.T) {
	o, f, tm := newOrch(t)
	c, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "c"})
	g, _ := createID(o, c, CreateRequest{Agent: "codex", Prompt: "g"})
	f.finish(o, c, "waiting on g", agent.StatusDone) // idle, its report waits for g
	tm.fire()
	f.setStatus(g, agent.StatusWorking)
	before := deliveredTo(f, c)
	o.Interrupted("root") // the user presses stop on the root
	f.finish(o, g, "half done", agent.StatusInterrupted)
	tm.fire()
	if deliveredTo(f, c) != before || deliveredTo(f, "root") != 0 {
		t.Fatal("the idle middle session, and the root, were woken")
	}
	if notes := f.recorded(); len(notes) != 2 || notes[0].id != c || notes[1].id != "root" {
		t.Fatalf("results are kept as notes on the way up: %+v", notes)
	}
	if _, err := createID(o, c, CreateRequest{Agent: "codex", Prompt: "more"}); !errors.Is(err, ErrCallerStopped) {
		t.Fatalf("the stopped middle session hands on more = %v", err)
	}
}

func TestAfterTheTimeIsUpResultsDoNotWakeTheRoot(t *testing.T) {
	o, f, tm := newTimedOrch(t)
	id, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "x"})
	tm.timeUp()
	f.finish(o, id, "stopped midway", agent.StatusInterrupted)
	tm.fire()
	if deliveredTo(f, "root") != 0 {
		t.Fatal("a tree out of time woke its root")
	}
	notes := f.recorded()
	if last := notes[len(notes)-1]; last.id != "root" || last.notes[0].Code != agent.NoteChildResult {
		t.Fatalf("notes = %+v", notes)
	}
	o.UserSent("root")
	id2, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "y"})
	f.finish(o, id2, "fresh", agent.StatusDone)
	tm.fire()
	if deliveredTo(f, "root") != 1 {
		t.Fatal("once the user writes, results wake the root again")
	}
}

func TestCancellingAGrandchildLetsItsParentReport(t *testing.T) {
	o, f, tm := newOrch(t)
	c, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "c"})
	g, _ := createID(o, c, CreateRequest{Agent: "codex", Prompt: "g"})
	f.finish(o, c, "c is done, g still runs", agent.StatusDone)
	tm.fire()
	if _, err := o.CancelAgent("root", g); err != nil {
		t.Fatal(err)
	}
	tm.fire()
	d := f.deliveries()
	if last := d[len(d)-1]; last.id != "root" || !strings.Contains(last.text, "c is done") {
		t.Fatalf("the middle session reports once nothing is left to wait for: %+v", last)
	}
}

func TestSessionsLeftStoppedStayStoppedAfterARestart(t *testing.T) {
	f, tm := newFake(), &timers{}
	f.snaps["root"] = agent.Snapshot{ID: "root", Provider: agent.Claude, Cwd: "/repo", Status: agent.StatusInterrupted}
	f.snaps["kid"] = agent.Snapshot{ID: "kid", ParentID: "root", Status: agent.StatusInterrupted}
	f.snaps["late"] = agent.Snapshot{ID: "late", ParentID: "root", Reporting: true, Status: agent.StatusDone,
		Items: []agent.Item{{Kind: agent.ItemAgent, Text: "late result"}}}
	o := New(Options{Sessions: f, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), After: tm.after})
	f.onStop = o.Interrupted
	tm.fire()
	if deliveredTo(f, "root") != 0 {
		t.Fatal("a root left stopped is not woken by a result after the restart")
	}
	o.UserSent("root")
	if err := o.SendPrompt("root", "kid", "go on"); !errors.Is(err, ErrHeld) {
		t.Fatalf("an agent restarts a session left stopped = %v", err)
	}
	o.UserSent("kid")
	if err := o.SendPrompt("root", "kid", "go on"); err != nil {
		t.Fatalf("once the user wrote to it: %v", err)
	}
}

func TestAReportWaitsUntilTheSessionShowsItsNewTask(t *testing.T) {
	o, f, tm := newOrch(t)
	id, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "x"})
	f.finish(o, id, "first answer", agent.StatusDone)
	tm.fire()
	f.mu.Lock()
	f.lagging = map[string][]delivery{id: nil} // the engine is slow to take the next task
	f.mu.Unlock()
	if err := o.SendPrompt("root", id, "and then?"); err != nil {
		t.Fatal(err)
	}
	f.finish(o, id, "first answer", agent.StatusDone) // a stray turn end, still idle
	for i := 0; i < 3; i++ {
		tm.step()
	}
	if deliveredTo(f, "root") != 1 {
		t.Fatal("the old reply went up again as the new task's result")
	}
	f.show(id)
	f.finish(o, id, "second answer", agent.StatusDone)
	tm.fire()
	d := f.deliveries()
	if last := d[len(d)-1]; last.id != "root" || !strings.Contains(last.text, "second answer") {
		t.Fatalf("second result = %+v", last)
	}
}

func TestAnArchivedTreeIsForgotten(t *testing.T) {
	o, f, tm := newOrch(t)
	c, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "c"})
	f.finish(o, c, "done", agent.StatusDone) // settling
	o.Forget([]string{"root", c})
	tm.fire()
	if deliveredTo(f, "root") != 0 {
		t.Fatal("a result of a forgotten tree was delivered")
	}
	if o.owes(c) {
		t.Fatal("a forgotten child still owes a result")
	}
	tm.timeUp() // the old clock's timer
	if notes := f.recorded(); len(notes) != 0 {
		t.Fatalf("the forgotten tree's clock ran out: %+v", notes)
	}
	// Back again, the tree hands on work afresh.
	if _, err := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "again"}); err != nil {
		t.Fatalf("after coming back: %v", err)
	}
}

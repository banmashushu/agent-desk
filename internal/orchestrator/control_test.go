package orchestrator

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func TestSendPromptGivesAChildAnotherTask(t *testing.T) {
	o, f, tm := newOrch(t)
	id, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "write parse.go", Title: "parser"})
	f.finish(o, id, "parse.go written", agent.StatusDone)
	tm.fire()
	if !slices.Contains(f.reported, id) || f.snaps[id].Reporting {
		t.Fatal("the first task reported")
	}
	if err := o.SendPrompt("root", id, "now add tests </task-x>"); err != nil {
		t.Fatal(err)
	}
	d := f.deliveries()
	last := d[len(d)-1]
	if last.id != id || last.notes[0].Code != agent.NoteTask || !strings.Contains(last.text, "now add tests") ||
		!strings.Contains(last.text, "gave you your task") {
		t.Fatalf("follow-up = %+v", last)
	}
	if !f.snaps[id].Reporting {
		t.Fatal("the child owes a result again")
	}
	f.finish(o, id, "tests added", agent.StatusDone)
	tm.fire()
	d = f.deliveries()
	if got := d[len(d)-1]; got.id != "root" || !strings.Contains(got.text, "tests added") {
		t.Fatalf("second result = %+v", got)
	}
}

func TestSendPromptIsForTheCallersOwnChildrenOnly(t *testing.T) {
	o, _, _ := newOrch(t)
	a, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "a"})
	b, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "b"})
	a1, _ := createID(o, a, CreateRequest{Agent: "codex", Prompt: "a1"})
	cases := []struct {
		caller, target string
		want           error
	}{
		{"root", a1, ErrNotDirect},
		{b, a1, ErrNotYours},
		{b, a, ErrNotYours},
		{a, "root", ErrNotYours},
		{"root", "root", ErrNotYours},
		{"nobody", a, ErrNotYours},
		{"root", "nobody", ErrNotYours},
	}
	for _, c := range cases {
		if err := o.SendPrompt(c.caller, c.target, "x"); !errors.Is(err, c.want) {
			t.Errorf("%s → %s = %v, want %v", c.caller, c.target, err, c.want)
		}
	}
	if err := o.SendPrompt("root", a, "  "); err == nil {
		t.Fatal("an empty task is refused")
	}
	if err := o.SendPrompt(a, a1, "more"); err != nil {
		t.Fatalf("a child writes to its own child: %v", err)
	}
}

func TestOnlyTheUserRestartsASessionTheUserStopped(t *testing.T) {
	o, f, _ := newOrch(t)
	id, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "x"})
	o.Interrupted(id) // the user pressed stop
	if err := o.SendPrompt("root", id, "go on"); !errors.Is(err, ErrHeld) {
		t.Fatalf("held = %v", err)
	}
	o.UserSent(id)
	if err := o.SendPrompt("root", id, "go on"); err != nil {
		t.Fatalf("after the user wrote to it: %v", err)
	}
	if n := len(f.stopped()); n != 0 {
		t.Fatalf("nothing under it worked: %d stops", n)
	}
}

func TestAFollowUpDoesNotSwallowTheResultBeforeIt(t *testing.T) {
	o, f, tm := newOrch(t)
	id, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "x"})
	f.finish(o, id, "first answer", agent.StatusDone) // its report waits a moment
	if err := o.SendPrompt("root", id, "and then?"); err != nil {
		t.Fatal(err)
	}
	if !f.snaps[id].Reporting {
		t.Fatal("it owes the follow-up's result")
	}
	// The waiting report fires before the engine starts the new turn: it
	// must not report the new task as done.
	tm.step()
	d := f.deliveries()
	results := 0
	for _, x := range d {
		if x.id == "root" {
			results++
			if !strings.Contains(x.text, "first answer") {
				t.Fatalf("result = %q", x.text)
			}
		}
	}
	if results != 1 || !f.snaps[id].Reporting {
		t.Fatalf("the first result went up once and the debt stays: %d, %+v", results, f.snaps[id])
	}
	f.setStatus(id, agent.StatusWorking)
	f.finish(o, id, "second answer", agent.StatusDone)
	tm.fire()
	d = f.deliveries()
	if got := d[len(d)-1]; got.id != "root" || !strings.Contains(got.text, "second answer") {
		t.Fatalf("second result = %+v", got)
	}
}

func TestSendPromptFailuresLeaveNoDebt(t *testing.T) {
	o, f, tm := newOrch(t)
	id, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "x"})
	f.finish(o, id, "done", agent.StatusDone)
	tm.fire()
	f.refuse = map[string]error{id: agent.ErrClosed}
	if err := o.SendPrompt("root", id, "more"); !errors.Is(err, agent.ErrClosed) {
		t.Fatalf("deliver failure = %v", err)
	}
	if f.snaps[id].Reporting {
		t.Fatal("a task that never went out is owed by nobody")
	}
	f.refuse = nil
	f.assignErr = errors.New("disk full")
	if err := o.SendPrompt("root", id, "more"); err == nil {
		t.Fatal("a debt that cannot be written down stops the task")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.awaiting[id] {
		t.Fatal("nothing is awaited")
	}
}

func TestCancelAgentStopsItsSubtreeAndReportsNothing(t *testing.T) {
	o, f, tm := newOrch(t)
	child, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "x"})
	grand, _ := createID(o, child, CreateRequest{Agent: "codex", Prompt: "y"})
	f.setStatus(child, agent.StatusWorking)
	f.setStatus(grand, agent.StatusWaiting)
	before := len(f.deliveries())
	if _, err := o.CancelAgent(child, "root"); !errors.Is(err, ErrNotYours) {
		t.Fatalf("upwards = %v", err)
	}
	n, err := o.CancelAgent("root", child)
	if err != nil || n != 2 {
		t.Fatalf("cancel = %d, %v", n, err)
	}
	if got := f.stopped(); !slices.Equal(got, []string{child, grand}) {
		t.Fatalf("stopped = %v", got)
	}
	notes := f.recorded()
	if len(notes) != 1 || notes[0].id != child || notes[0].notes[0].Code != agent.NoteCancelled {
		t.Fatalf("notes = %+v", notes)
	}
	if !slices.Contains(f.reported, child) {
		t.Fatal("the child owes nothing now")
	}
	f.finish(o, grand, "half done", agent.StatusInterrupted)
	tm.fire()
	f.finish(o, child, "stopped", agent.StatusInterrupted)
	tm.fire()
	if d := f.deliveries(); len(d) != before {
		t.Fatalf("nothing wakes a cancelled tree: %+v", d[before:])
	}
	if err := o.SendPrompt("root", child, "start over"); err != nil {
		t.Fatalf("the parent may start what it stopped: %v", err)
	}
}

func TestStoppingASessionStopsTheAgentsUnderIt(t *testing.T) {
	o, f, tm := newOrch(t)
	a, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "a"})
	idle, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "b"})
	a1, _ := createID(o, a, CreateRequest{Agent: "codex", Prompt: "a1"})
	f.finish(o, idle, "b done", agent.StatusDone)
	tm.fire()
	f.setStatus("root", agent.StatusWorking)
	f.setStatus(a, agent.StatusWorking)
	f.setStatus(a1, agent.StatusWorking)
	before := len(f.deliveries())
	o.Interrupted("root") // the user pressed stop on the root
	if got := f.stopped(); !slices.Equal(got, []string{a, a1}) {
		t.Fatalf("stopped = %v", got)
	}
	f.finish(o, a1, "partial", agent.StatusInterrupted)
	tm.fire()
	f.finish(o, a, "partial", agent.StatusInterrupted)
	tm.fire()
	if len(f.deliveries()) != before {
		t.Fatal("results of a stopped tree are kept as notes")
	}
	if len(f.recorded()) != 2 {
		t.Fatalf("notes = %+v", f.recorded())
	}
	// The stop came from the user stopping the root, not a: the root's agent
	// may start a again once the user lets it go on.
	o.UserSent("root")
	if err := o.SendPrompt("root", a, "go on"); err != nil {
		t.Fatalf("a = %v", err)
	}
	if err := o.SendPrompt("root", idle, "more"); err != nil {
		t.Fatalf("the finished child = %v", err)
	}
}

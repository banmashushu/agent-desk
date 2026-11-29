package orchestrator

import (
	"errors"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func TestTheUserHandsATaskToAnotherAgent(t *testing.T) {
	o, f, tm := newOrch(t)
	res, err := o.Delegate("root", CreateRequest{Agent: "codex", Prompt: "write the parser tests"})
	if err != nil {
		t.Fatal(err)
	}
	notes := f.recorded()
	if len(notes) != 1 || notes[0].id != "root" || notes[0].notes[0].Code != agent.NoteDelegated || notes[0].notes[0].Ref != res.ID {
		t.Fatalf("the parent keeps no note of the hand-off: %+v", notes)
	}
	if f.snaps[res.ID].Permission != agent.PermissionAsk {
		t.Fatalf("a Codex child of a Claude session that asks = %q", f.snaps[res.ID].Permission)
	}
	d := f.deliveries()
	if first := d[0]; first.id != res.ID || !strings.Contains(first.text, "The user hands you") {
		t.Fatalf("the child is told the task is the user's: %+v", first)
	}
	f.finish(o, res.ID, "12 tests added", agent.StatusDone)
	tm.fire()
	d = f.deliveries()
	last := d[len(d)-1]
	if last.id != "root" || !strings.Contains(last.text, "12 tests added") ||
		!strings.Contains(last.text, `this task from this session: "write the parser tests"`) {
		t.Fatalf("the result goes back to the parent with the task it answers: %+v", last)
	}
}

func TestAHandOffKeepsTheLimits(t *testing.T) {
	o, _, _ := newOrch(t)
	if _, err := o.Delegate("root", CreateRequest{Agent: "codex", Prompt: "  "}); err == nil {
		t.Fatal("handed off an empty task")
	}
	c, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "c"})
	g, _ := createID(o, c, CreateRequest{Agent: "codex", Prompt: "g"})
	if _, err := o.Delegate(g, CreateRequest{Agent: "codex", Prompt: "deeper"}); !errors.Is(err, ErrTooDeep) {
		t.Fatalf("too deep = %v", err)
	}
	if _, err := o.Delegate("root", CreateRequest{Agent: "gemini", Prompt: "x"}); err == nil {
		t.Fatal("handed to an agent that is not there")
	}
}

func TestAHandOffWakesAStoppedSession(t *testing.T) {
	o, _, _ := newOrch(t)
	o.Interrupted("root") // the user stopped it
	if _, err := o.Delegate("root", CreateRequest{Agent: "codex", Prompt: "go on"}); err != nil {
		t.Fatalf("the user's own hand-off after a stop = %v", err)
	}
}

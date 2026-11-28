package orchestrator

import (
	"errors"
	"io"
	"log/slog"
	"testing"

	"agent-desk/internal/agent"
)

func TestAChildIsNeverFreerThanItsParent(t *testing.T) {
	o, f, _ := newOrch(t) // root is a Claude session, which asks for everything
	id, err := o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if !f.snaps[id].Restricted || !f.snaps[id].Reporting {
		t.Fatalf("a Codex child of a Claude session = %+v", f.snaps[id])
	}
	f.mu.Lock()
	f.snaps["free"] = agent.Snapshot{ID: "free", Provider: agent.Codex, Cwd: "/repo"}
	f.mu.Unlock()
	free, _ := o.CreateAgent("free", CreateRequest{Agent: "codex", Prompt: "y"})
	if f.snaps[free].Restricted {
		t.Fatal("a Codex child of an ordinary Codex session keeps Codex's defaults")
	}
	grand, _ := o.CreateAgent(id, CreateRequest{Agent: "codex", Prompt: "z"})
	if !f.snaps[grand].Restricted {
		t.Fatal("a child of a restricted session is restricted")
	}
}

func TestAReportIsMarkedOnlyOnceDelivered(t *testing.T) {
	o, f, tm := newOrch(t)
	id, _ := o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "x"})
	f.mu.Lock()
	f.deliverErr = errBoom
	f.mu.Unlock()
	f.finish(o, id, "done", agent.StatusDone)
	tm.fire()
	if len(f.reported) != 0 || !f.snaps[id].Reporting {
		t.Fatal("a result that did not get through is still owed, for a restart to report")
	}
	other, _ := o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "y"})
	f.mu.Lock()
	f.deliverErr = nil
	f.mu.Unlock()
	f.finish(o, other, "done", agent.StatusDone)
	tm.fire()
	if len(f.reported) != 1 || f.reported[0] != other || f.snaps[other].Reporting {
		t.Fatalf("reported = %v", f.reported)
	}
}

func TestChildrenThatOweAReportAreTakenUpAgainAfterARestart(t *testing.T) {
	f, tm := newFake(), &timers{}
	f.snaps["kid"] = agent.Snapshot{
		ID: "kid", Title: "tests", ParentID: "root", Provider: agent.Codex, Status: agent.StatusInterrupted, Reporting: true,
		Items: []agent.Item{{ID: "t", Kind: agent.ItemNote, Code: agent.NoteTask, Text: "x"}, {ID: "r", Kind: agent.ItemAgent, Text: "half way"}},
	}
	New(Options{Sessions: f, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), After: tm.after})
	tm.fire()
	tm.fire()
	d := f.deliveries()
	if len(d) != 1 || d[0].id != "root" || d[0].notes[0].Text != "half way" {
		t.Fatalf("delivered = %+v", d)
	}
}

func TestTheReportStopsAtResultsItWasGiven(t *testing.T) {
	s := agent.Snapshot{Items: []agent.Item{
		{Kind: agent.ItemNote, Code: agent.NoteTask},
		{Kind: agent.ItemAgent, Text: "I handed it on"},
		{Kind: agent.ItemNote, Code: agent.NoteChildResult, Text: "grandchild result"},
	}}
	if got := turnResult(s); got != "(no reply)" {
		t.Fatalf("result = %q", got)
	}
}

var errBoom = errors.New("boom")

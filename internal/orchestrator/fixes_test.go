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
	id, err := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if f.snaps[id].Permission != agent.PermissionAsk || !f.snaps[id].Reporting {
		t.Fatalf("a Codex child of a Claude session = %+v", f.snaps[id])
	}
	f.mu.Lock()
	f.snaps["free"] = agent.Snapshot{ID: "free", Provider: agent.Codex, Cwd: "/repo"}
	f.mu.Unlock()
	free, _ := createID(o, "free", CreateRequest{Agent: "codex", Prompt: "y"})
	if f.snaps[free].Permission != agent.PermissionEdit {
		t.Fatal("a Codex child of an ordinary Codex session keeps Codex's defaults")
	}
	grand, _ := createID(o, id, CreateRequest{Agent: "codex", Prompt: "z"})
	if f.snaps[grand].Permission != agent.PermissionAsk {
		t.Fatal("a child of a session that asks asks too")
	}
	cases := []struct {
		parent     agent.Provider
		parentPerm agent.Permission
		child      agent.Provider
		want       agent.Permission
	}{
		// Claude's auto-edit asks before commands; Codex's does not: under
		// it a Codex child asks.
		{agent.Claude, agent.PermissionEdit, agent.Codex, agent.PermissionAsk},
		{agent.Claude, agent.PermissionPlan, agent.Codex, agent.PermissionAsk}, // Codex has no plan
		{agent.Claude, agent.PermissionPlan, agent.Claude, agent.PermissionPlan},
		// Children follow their parent, however the user starts their agent.
		{agent.Codex, agent.PermissionEdit, agent.Claude, agent.PermissionEdit},
		{agent.Codex, agent.PermissionEdit, agent.Codex, agent.PermissionEdit},
		{agent.Codex, agent.PermissionAsk, agent.Claude, agent.PermissionAsk},
		{agent.Codex, "", agent.Codex, agent.PermissionEdit},
		// Under a session the user lets its reviewer answer for, agents
		// let it answer for them too.
		{agent.Claude, agent.PermissionAuto, agent.Codex, agent.PermissionAuto},
		{agent.Codex, agent.PermissionAuto, agent.Claude, agent.PermissionAuto},
	}
	for _, c := range cases {
		got := childPermission(agent.Snapshot{Provider: c.parent, Permission: c.parentPerm}, c.child)
		if got != c.want {
			t.Errorf("%s/%q parent, %s child = %q, want %q", c.parent, c.parentPerm, c.child, got, c.want)
		}
	}
}

// TestChildrenRunTheModelTheUserChoseForThem starts a child on the model
// the user chose for its agent's children, and on the agent's default
// when the user chose none.
func TestChildrenRunTheModelTheUserChoseForThem(t *testing.T) {
	f, tm := newFake(), &timers{}
	f.snaps["root"] = agent.Snapshot{ID: "root", Provider: agent.Codex, Cwd: "/repo", Permission: agent.PermissionEdit}
	models := map[agent.Provider]string{agent.Claude: "claude-sonnet-5-5"}
	o := New(Options{Sessions: f, After: tm.after, ChildModel: func(p agent.Provider) string { return models[p] }})
	claude, err := createID(o, "root", CreateRequest{Agent: "claude", Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	codex, err := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "y"})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.snaps[claude].ModelChoice; got != "claude-sonnet-5-5" {
		t.Fatalf("a Claude child runs %q", got)
	}
	if got := f.snaps[codex].ModelChoice; got != "" {
		t.Fatalf("a Codex child runs %q, want the default", got)
	}
}

func TestAReportIsMarkedOnlyOnceDelivered(t *testing.T) {
	o, f, tm := newOrch(t)
	id, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "x"})
	f.mu.Lock()
	f.deliverErr = errBoom
	f.mu.Unlock()
	f.finish(o, id, "done", agent.StatusDone)
	tm.fire()
	if len(f.reported) != 0 || !f.snaps[id].Reporting {
		t.Fatal("a result that did not get through is still owed, for a restart to report")
	}
	other, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "y"})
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

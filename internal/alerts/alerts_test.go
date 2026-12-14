package alerts

import (
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func snap(id string, st agent.Status, approvals ...string) agent.Snapshot {
	s := agent.Snapshot{ID: id, Title: "Task " + id, Status: st}
	for _, a := range approvals {
		s.Approvals = append(s.Approvals, agent.Approval{ID: a, Title: "run " + a})
	}
	return s
}

func TestTheFirstLookOnlyRemembers(t *testing.T) {
	var w Watcher
	if got := w.Look([]agent.Snapshot{snap("a", agent.StatusWaiting, "x")}); len(got) != 0 {
		t.Fatalf("alerts for what was there at start: %+v", got)
	}
	if got := w.Look([]agent.Snapshot{snap("a", agent.StatusWaiting, "x")}); len(got) != 0 {
		t.Fatalf("alerts for nothing new: %+v", got)
	}
}

func TestEachNewApprovalIsAnAlert(t *testing.T) {
	var w Watcher
	w.Look(nil)
	got := w.Look([]agent.Snapshot{snap("a", agent.StatusWaiting, "x", "y")})
	if len(got) != 2 || got[0] != (Alert{ID: "a/x", Kind: Approval, SessionID: "a", Session: "Task a", Detail: "run x"}) || got[1].ID != "a/y" {
		t.Fatalf("alerts = %+v", got)
	}
	if got := w.Look([]agent.Snapshot{snap("a", agent.StatusWaiting, "y")}); len(got) != 0 {
		t.Fatalf("an answered approval alerted again: %+v", got)
	}
	if got := w.Look([]agent.Snapshot{snap("a", agent.StatusWaiting, "y", "x")}); len(got) != 1 || got[0].ID != "a/x" {
		t.Fatalf("asked again: %+v", got)
	}
}

func TestAUserSessionThatFinishesIsAnAlert(t *testing.T) {
	var w Watcher
	w.Look([]agent.Snapshot{snap("a", agent.StatusWorking), snap("b", agent.StatusWorking), snap("c", agent.StatusWorking)})
	done := snap("a", agent.StatusDone)
	done.Items = []agent.Item{{Kind: agent.ItemAgent, Text: "first"}, {Kind: agent.ItemAgent, Text: strings.Repeat("long ", 100)}}
	failed := snap("b", agent.StatusFailed)
	stopped := snap("c", agent.StatusInterrupted)
	got := w.Look([]agent.Snapshot{done, failed, stopped})
	if len(got) != 2 || got[0].ID != "a/done" || got[0].Kind != Finished || got[1].Kind != Failed {
		t.Fatalf("alerts = %+v", got)
	}
	if n := len([]rune(got[0].Detail)); n > maxDetail+1 || !strings.HasPrefix(got[0].Detail, "long") {
		t.Fatalf("detail = %q (%d runes)", got[0].Detail, n)
	}
	if got := w.Look([]agent.Snapshot{done, failed, stopped}); len(got) != 0 {
		t.Fatalf("a finished session alerted twice: %+v", got)
	}
}

func TestAgentsSessionsFinishingAreNotAlerts(t *testing.T) {
	var w Watcher
	child := snap("kid", agent.StatusWorking)
	child.ParentID = "a"
	w.Look([]agent.Snapshot{child})
	child.Status = agent.StatusDone
	if got := w.Look([]agent.Snapshot{child}); len(got) != 0 {
		t.Fatalf("a child's result reaches its parent, not the user: %+v", got)
	}
}

func TestAnUntitledSessionHasNoTitle(t *testing.T) {
	var w Watcher
	w.Look(nil)
	s := snap("a", agent.StatusWaiting, "x")
	s.Title = ""
	if got := w.Look([]agent.Snapshot{s}); len(got) != 1 || got[0].Session != "" {
		t.Fatalf("alerts = %+v", got)
	}
}

func TestWaitingCountsEveryApproval(t *testing.T) {
	if got := Waiting([]agent.Snapshot{snap("a", agent.StatusWaiting, "x", "y"), snap("b", agent.StatusIdle), snap("c", agent.StatusWaiting, "z")}); got != 3 {
		t.Fatalf("waiting = %d", got)
	}
}

func TestMidTurnAsyncQuestionAlertsOnceWhileWorking(t *testing.T) {
	var w Watcher
	s := snap("a", agent.StatusWorking)
	w.Look([]agent.Snapshot{s})

	s.Items = []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "go"},
		{
			ID: "call-1", Kind: agent.ItemAgent, Text: "Pick one",
			Questions: []agent.Question{{ID: "call-1-q1", Text: "Where to open Gantt?"}},
		},
		{ID: "a2", Kind: agent.ItemAgent, Text: "Working on default meanwhile..."},
	}
	got := w.Look([]agent.Snapshot{s})
	if len(got) != 1 || got[0] != (Alert{ID: "a/q/call-1", Kind: Approval, SessionID: "a", Session: "Task a", Detail: "Where to open Gantt?"}) {
		t.Fatalf("alerts = %+v", got)
	}
	// Same question stays silent on subsequent polls.
	if got := w.Look([]agent.Snapshot{s}); len(got) != 0 {
		t.Fatalf("duplicate async question alert: %+v", got)
	}
	// An idle/lazy-reloaded session with a historical structured question must not fire an approval alert.
	idle := snap("hist", agent.StatusDone)
	idle.Items = s.Items
	if got := w.Look([]agent.Snapshot{s, idle}); len(got) != 0 {
		t.Fatalf("historical idle question alerted: %+v", got)
	}
}

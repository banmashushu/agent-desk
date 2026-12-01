package session

import (
	"errors"
	"slices"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// claudeIdleWithRunningTask is a Claude session in Edit whose turn ended
// while a background task of its agent still runs, and whose agent
// declines switching permission while it runs.
func claudeIdleWithRunningTask(t *testing.T) (*harness, string, *fakeSession) {
	t.Helper()
	h := newHarnessWith(t, func(o *Options) {
		o.Drivers[agent.Claude] = o.Drivers[agent.Codex]
		o.BackgroundGrace = 20 * time.Millisecond
	})
	id, err := h.m.Create(Spec{Provider: agent.Claude, Cwd: "/tmp", Permission: agent.PermissionEdit})
	if err != nil {
		t.Fatal(err)
	}
	side := h.sendAndStart(id, "prepare report")
	side.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "running"}}},
		agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone && s.BackgroundRunning() == 1 })
	side.mu.Lock()
	side.permErr = errors.New("provider declined changing mode live")
	side.mu.Unlock()
	if err := h.m.SetPermission(id, agent.PermissionPlan); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.Permission == agent.PermissionPlan })
	return h, id, side
}

// expectNothingSent fails if the old agent process gets a message.
func expectNothingSent(t *testing.T, h *harness, old *fakeSession) {
	t.Helper()
	select {
	case got := <-old.sent:
		t.Fatalf("old process received %q after declining plan mode; start permissions = %v", got, h.driver.openedWith())
	case <-time.After(100 * time.Millisecond):
	}
}

// expectRestartedInPlan waits for the agent to start again in Plan and
// returns what it was first sent.
func expectRestartedInPlan(t *testing.T, h *harness, old *fakeSession) string {
	t.Helper()
	select {
	case next := <-h.driver.started:
		if _, _, closed := old.state(); !closed {
			t.Fatal("the old process was not closed before the restart")
		}
		if got := h.driver.openedWith(); !slices.Equal(got, []agent.Permission{agent.PermissionEdit, agent.PermissionPlan}) {
			t.Fatalf("start permissions = %v, want [edit plan]", got)
		}
		select {
		case got := <-next.sent:
			return got
		case <-time.After(5 * time.Second):
			t.Fatal("the restarted agent never got the held message")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the agent was never started again with the new permission")
	}
	return ""
}

func TestMessageWaitsForThePermissionRestartWhileBackgroundTasksRun(t *testing.T) {
	h, id, old := claudeIdleWithRunningTask(t)
	if err := h.m.Send(id, "status?"); err != nil {
		t.Fatal(err)
	}
	expectNothingSent(t, h, old)
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	if s.Queued[0].Text != "status?" {
		t.Fatalf("queued = %+v, want the held message", s.Queued)
	}

	// The task ends and the agent starts no turn of its own: once the grace
	// is up, the agent starts again in Plan and takes the message.
	old.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "completed"}}})
	if got := expectRestartedInPlan(t, h, old); got != "status?" {
		t.Fatalf("restarted agent got %q, want %q", got, "status?")
	}
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 0 && s.Status == agent.StatusWorking })
}

func TestHeldMessageGoesOutAfterTheAgentsOwnReportTurn(t *testing.T) {
	h, id, old := claudeIdleWithRunningTask(t)
	if err := h.m.Send(id, "status?"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })

	// The task ends and the agent reports on it in a turn of its own; the
	// held message waits for that turn, then goes to an agent in Plan.
	old.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "completed"}}},
		agent.TurnStarted{TurnID: "report"})
	expectNothingSent(t, h, old)
	old.emit(agent.TurnEnded{Status: agent.StatusDone})
	if got := expectRestartedInPlan(t, h, old); got != "status?" {
		t.Fatalf("restarted agent got %q, want %q", got, "status?")
	}
}

func TestHeldMessageGoesOutWhenThePermissionSwitchesBackLive(t *testing.T) {
	h, id, old := claudeIdleWithRunningTask(t)
	if err := h.m.Send(id, "status?"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })

	// Back to Edit, which the running agent has: nothing to restart for.
	old.mu.Lock()
	old.permErr = nil
	old.mu.Unlock()
	if err := h.m.SetPermission(id, agent.PermissionEdit); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-old.sent:
		if got != "status?" {
			t.Fatalf("agent got %q, want %q", got, "status?")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the held message never went out")
	}
	if _, _, closed := old.state(); closed {
		t.Fatal("the agent was restarted although it runs with the chosen permission")
	}
}

// countItems counts the transcript's items that match.
func countItems(s agent.Snapshot, match func(agent.Item) bool) int {
	n := 0
	for _, it := range s.Items {
		if match(it) {
			n++
		}
	}
	return n
}

func TestDeliveredTaskWaitsForThePermissionRestart(t *testing.T) {
	h, id, old := claudeIdleWithRunningTask(t)
	note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteTask, Text: "report progress"}
	if err := h.m.Deliver(id, []agent.Item{note}, "report progress"); err != nil {
		t.Fatal(err)
	}
	expectNothingSent(t, h, old)
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })

	old.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "completed"}}})
	if got := expectRestartedInPlan(t, h, old); got != "report progress" {
		t.Fatalf("restarted agent got %q, want the delivered task", got)
	}
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 0 && s.Status == agent.StatusWorking })
	isTask := func(it agent.Item) bool { return it.Code == agent.NoteTask && it.Text == "report progress" }
	if n := countItems(s, isTask); n != 1 {
		t.Fatalf("the task's note shows %d times; items = %+v", n, s.Items)
	}
}

func TestQueuedMessageWaitsAcrossAnEarlyTurnOfTheAgentsOwn(t *testing.T) {
	h, id, old := claudeIdleWithRunningTask(t)
	if err := h.m.Send(id, "send queued status"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })

	// A turn of the agent's own ends while its task still runs: the old
	// process still may not take the message.
	old.emit(agent.TurnStarted{TurnID: "report-one-of-two"}, agent.TurnEnded{Status: agent.StatusDone})
	expectNothingSent(t, h, old)
	h.session(id, func(s agent.Snapshot) bool {
		return s.Status == agent.StatusDone && len(s.Queued) == 1 && s.BackgroundRunning() == 1
	})

	old.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "completed"}}})
	if got := expectRestartedInPlan(t, h, old); got != "send queued status" {
		t.Fatalf("restarted agent got %q", got)
	}
	s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 0 })
	isMsg := func(it agent.Item) bool { return it.Kind == agent.ItemUser && it.Text == "send queued status" }
	if n := countItems(s, isMsg); n != 1 {
		t.Fatalf("the message shows %d times; items = %+v", n, s.Items)
	}
}

func TestHeldMessagesAndDeliveriesKeepTheirOrderAfterTheRestart(t *testing.T) {
	h, id, old := claudeIdleWithRunningTask(t)
	if err := h.m.Send(id, "first"); err != nil {
		t.Fatal(err)
	}
	note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteTask, Text: "second"}
	if err := h.m.Deliver(id, []agent.Item{note}, "second"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 2 })
	expectNothingSent(t, h, old)

	old.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "completed"}}})
	var next *fakeSession
	select {
	case next = <-h.driver.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent was never started again")
	}
	if got := <-next.sent; got != "first" {
		t.Fatalf("first after the restart = %q", got)
	}
	select {
	case got := <-next.sent:
		t.Fatalf("%q went out while the first turn ran", got)
	case <-time.After(50 * time.Millisecond):
	}
	next.emit(agent.TurnEnded{Status: agent.StatusDone})
	select {
	case got := <-next.sent:
		if got != "second" {
			t.Fatalf("second after the restart = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the delivered task never went out")
	}
	if got := h.driver.openedWith(); !slices.Equal(got, []agent.Permission{agent.PermissionEdit, agent.PermissionPlan}) {
		t.Fatalf("start permissions = %v", got)
	}
}

func TestSendQueuedNowKeepsDelegatedTaskUntilPermissionRestart(t *testing.T) {
	for _, tc := range []struct {
		name    string
		running bool
	}{{"between turns", false}, {"interrupting a turn", true}} {
		t.Run(tc.name, func(t *testing.T) {
			h, id, old := claudeIdleWithRunningTask(t)
			if tc.running {
				old.emit(agent.TurnStarted{TurnID: "autonomous"})
				h.session(id, status(agent.StatusWorking))
			}
			note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteTask, Text: "follow up"}
			const payload = "delegated follow-up message"
			if err := h.m.Deliver(id, []agent.Item{note}, payload); err != nil {
				t.Fatal(err)
			}
			s := h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
			if err := h.m.SendQueuedNow(id, s.Queued[0].ID); err != nil {
				t.Fatal(err)
			}
			if tc.running {
				waitUntil(t, func() bool {
					interrupts, _, _ := old.state()
					return interrupts == 1
				})
				old.emit(agent.TurnEnded{Status: agent.StatusInterrupted})
			}
			expectNothingSent(t, h, old)
			old.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "completed"}}})
			if got := expectRestartedInPlan(t, h, old); got != payload {
				t.Fatalf("promoted task = %q, want %q", got, payload)
			}
			s = h.session(id, func(s agent.Snapshot) bool { return s.Status == agent.StatusWorking && len(s.Queued) == 0 })
			if n := countItems(s, func(it agent.Item) bool { return it.Code == note.Code && it.Text == note.Text }); n != 1 {
				t.Fatalf("promoted task recorded %d times; items = %+v", n, s.Items)
			}
		})
	}
}

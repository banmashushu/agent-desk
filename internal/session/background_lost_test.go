package session

import (
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// claudeWithBackgroundTask starts a Claude session whose turn ended with a
// task left running in the background.
func claudeWithBackgroundTask(t *testing.T, ended chan agent.Snapshot) (*harness, string, *fakeSession) {
	t.Helper()
	h := newHarnessWith(t, func(o *Options) {
		o.Drivers[agent.Claude] = o.Drivers[agent.Codex]
		if ended != nil {
			o.OnTurnEnded = func(s agent.Snapshot) { ended <- s }
		}
	})
	id, err := h.m.Create(Spec{Provider: agent.Claude, Cwd: "/tmp", Permission: agent.PermissionEdit})
	if err != nil {
		t.Fatal(err)
	}
	side := h.sendAndStart(id, "prepare report")
	side.emit(agent.ItemCompleted{Item: agent.Item{ID: "agent1", Kind: agent.ItemAgent, Text: "work is in progress"}},
		agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "running"}}},
		agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone && s.BackgroundRunning() == 1 })
	return h, id, side
}

// TestADisconnectRecordsLostBackgroundTasks ends the turn of an agent that
// went away with tasks in the background as interrupted, its tasks
// stopped: they did not get done.
func TestADisconnectRecordsLostBackgroundTasks(t *testing.T) {
	ended := make(chan agent.Snapshot, 10)
	_, _, side := claudeWithBackgroundTask(t, ended)
	<-ended
	side.emit(agent.Disconnected{Err: errors.New("provider exited")})
	select {
	case s := <-ended:
		if s.Status != agent.StatusInterrupted || s.AtWork() {
			t.Fatalf("status = %v, at work = %v, want interrupted and not at work", s.Status, s.AtWork())
		}
		if len(s.Background) != 1 || s.Background[0].Status != "stopped" {
			t.Fatalf("background = %+v, want the task stopped", s.Background)
		}
	case <-time.After(time.Second):
		t.Fatal("lost task was not reported")
	}
}

// TestQuittingRecordsLostBackgroundTasks leaves a session whose tasks ran
// in the background as agent-desk quit interrupted, not done.
func TestQuittingRecordsLostBackgroundTasks(t *testing.T) {
	h, id, _ := claudeWithBackgroundTask(t, nil)
	h.m.Close()
	h.open()
	s := h.session(id, func(agent.Snapshot) bool { return true })
	if s.Status != agent.StatusInterrupted {
		t.Fatalf("reopened status = %v, want interrupted", s.Status)
	}
}

// TestAProviderDropSettlesThePendingReport ends the turn of an agent that
// went away after its background work ended but before it reported on it:
// no report will come, so no one may wait for it.
func TestAProviderDropSettlesThePendingReport(t *testing.T) {
	ended := make(chan agent.Snapshot, 10)
	h := newHarnessWith(t, func(o *Options) {
		o.Drivers[agent.Claude] = o.Drivers[agent.Codex]
		o.BackgroundGrace = time.Minute // only the drop may settle it
		o.OnTurnEnded = func(s agent.Snapshot) { ended <- s }
	})
	id, err := h.m.NewSession(agent.Claude, "/tmp", "")
	if err != nil {
		t.Fatal(err)
	}
	side := h.sendAndStart(id, "summarize after the task")
	side.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "running"}}},
		agent.TurnEnded{Status: agent.StatusDone})
	if prior := <-ended; !prior.AtWork() {
		t.Fatal("missing running task")
	}
	side.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "completed"}}})
	if s := h.session(id, func(s agent.Snapshot) bool {
		return len(s.Background) == 1 && s.BackgroundRunning() == 0
	}); !s.ReportDue || !s.AtWork() {
		t.Fatalf("report due = %v, at work = %v while the report may yet come", s.ReportDue, s.AtWork())
	}
	side.emit(agent.Disconnected{Err: errors.New("provider exited")})
	select {
	case s := <-ended:
		if s.AtWork() {
			t.Fatalf("still at work after the drop: %+v", s)
		}
	case <-time.After(time.Second):
		t.Fatal("the drop did not settle the pending report")
	}
}

// TestEvictionKeepsTheFinishedTaskCard keeps the card of a task that
// ended when the idle agent's process is let go, until the user's next
// turn.
func TestEvictionKeepsTheFinishedTaskCard(t *testing.T) {
	h := newHarnessWith(t, func(o *Options) {
		o.Drivers[agent.Claude] = o.Drivers[agent.Codex]
		o.IdleTimeout = 30 * time.Millisecond
		o.BackgroundGrace = 30 * time.Millisecond // eviction waits for the report's grace
	})
	id, err := h.m.NewSession(agent.Claude, "/tmp", "")
	if err != nil {
		t.Fatal(err)
	}
	side := h.sendAndStart(id, "summarize")
	side.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "running"}}},
		agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, func(s agent.Snapshot) bool { return s.BackgroundRunning() == 1 })
	side.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "a", Status: "completed", Summary: "finished"}}})
	waitUntil(t, func() bool { _, _, closed := side.state(); return closed })
	s := h.session(id, func(s agent.Snapshot) bool { return !s.AtWork() })
	if len(s.Background) != 1 || s.Background[0].Status != "completed" {
		t.Fatalf("background after eviction = %+v, want the completed card", s.Background)
	}
	h.sendAndStart(id, "next")
	if s := h.session(id, status(agent.StatusWorking)); len(s.Background) != 0 {
		t.Fatalf("background after the user's next turn = %+v", s.Background)
	}
}

package codex

import (
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/session"
	"agent-desk/internal/store"
)

// resumingManager is a session manager over a Codex thread that was used
// before, so a message resumes it first.
func resumingManager(t *testing.T) (*session.Manager, *fakeServer, string) {
	t.Helper()
	c, srv := newClientPair(t, Options{})
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "compact-order-session"
	if err := st.Put(store.SessionMeta{ID: id, Provider: agent.Codex, ProviderID: tid, Status: agent.StatusDone, Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	m := session.NewManager(session.Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Codex: driverFor(c)}})
	t.Cleanup(m.Close)
	return m, srv, id
}

// settled renames the session and waits for that to show, so all asked
// of it before has been taken; then it returns the snapshot.
func settled(t *testing.T, m *session.Manager, id, title string) agent.Snapshot {
	t.Helper()
	if err := m.Rename(id, title); err != nil {
		t.Fatal(err)
	}
	return waitSnapshot(t, m, id, func(s agent.Snapshot) bool { return s.Title == title })
}

func waitSnapshot(t *testing.T, m *session.Manager, id string, ok func(agent.Snapshot) bool) agent.Snapshot {
	t.Helper()
	var last agent.Snapshot
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		for _, s := range m.Sessions() {
			if s.ID == id {
				last = s
				if ok(s) {
					return s
				}
			}
		}
	}
	t.Fatalf("session never got there; last = %+v", last)
	return agent.Snapshot{}
}

func noSendFailed(t *testing.T, s agent.Snapshot) {
	t.Helper()
	for _, it := range s.Items {
		if it.Code == agent.NoteSendFailed {
			t.Fatalf("a message was rejected; items = %+v", s.Items)
		}
	}
}

func TestCompactWhileResumingRunsAfterTheMessageAcceptedBeforeIt(t *testing.T) {
	m, srv, id := resumingManager(t)
	if err := m.Send(id, "previously accepted task"); err != nil {
		t.Fatal(err)
	}
	resume := srv.expect("thread/resume")
	if err := m.Compact(id); err != nil {
		t.Fatal(err)
	}
	settled(t, m, id, "compact asked")
	srv.reply(resume, `{"thread":{"id":"th-1"},"model":"test","cwd":"/tmp"}`)

	// The task goes first, as a turn of its own.
	start := srv.expect("turn/start")
	srv.reply(start, `{"turn":{"id":"task1"}}`)
	srv.notify("turn/started", `{"threadId":"th-1","turn":{"id":"task1","status":"inProgress"}}`)
	if s := settled(t, m, id, "task running"); s.Status != agent.StatusWorking {
		t.Fatalf("status while the task runs = %v", s.Status)
	}
	srv.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"task1","status":"completed"}}`)

	// Then the compaction, once the task's turn is over.
	compact := srv.expect("thread/compact/start")
	srv.notify("turn/started", `{"threadId":"th-1","turn":{"id":"compact1","status":"inProgress"}}`)
	srv.reply(compact, `{}`)
	srv.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"compact1","status":"completed"}}`)
	s := waitSnapshot(t, m, id, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone })
	noSendFailed(t, s)
}

func TestMessageAfterCompactWhileResumingWaitsForTheCompaction(t *testing.T) {
	m, srv, id := resumingManager(t)
	if err := m.Compact(id); err != nil {
		t.Fatal(err)
	}
	resume := srv.expect("thread/resume")
	if err := m.Send(id, "after compact"); err != nil {
		t.Fatal(err)
	}
	settled(t, m, id, "message sent")
	srv.reply(resume, `{"thread":{"id":"th-1"},"model":"test","cwd":"/tmp"}`)

	compact := srv.expect("thread/compact/start")
	srv.notify("turn/started", `{"threadId":"th-1","turn":{"id":"compact1","status":"inProgress"}}`)
	srv.reply(compact, `{}`)
	settled(t, m, id, "compacting")
	srv.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"compact1","status":"completed"}}`)

	// The message goes as a new turn once the compaction is over, not as a
	// steer into it.
	start := srv.expect("turn/start")
	srv.reply(start, `{"turn":{"id":"task1"}}`)
	srv.notify("turn/started", `{"threadId":"th-1","turn":{"id":"task1","status":"inProgress"}}`)
	srv.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"task1","status":"completed"}}`)
	s := waitSnapshot(t, m, id, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone })
	noSendFailed(t, s)
}

func TestCompactWhileATurnRunsWaitsForItsEnd(t *testing.T) {
	m, srv, id := resumingManager(t)
	if err := m.Send(id, "long task"); err != nil {
		t.Fatal(err)
	}
	srv.reply(srv.expect("thread/resume"), `{"thread":{"id":"th-1"},"model":"test","cwd":"/tmp"}`)
	srv.reply(srv.expect("turn/start"), `{"turn":{"id":"task1"}}`)
	srv.notify("turn/started", `{"threadId":"th-1","turn":{"id":"task1","status":"inProgress"}}`)
	settled(t, m, id, "task running")

	if err := m.Compact(id); err != nil {
		t.Fatal(err)
	}
	if s := settled(t, m, id, "compact asked"); s.Status != agent.StatusWorking {
		t.Fatalf("the running turn's status became %v", s.Status)
	}
	srv.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"task1","status":"completed"}}`)

	compact := srv.expect("thread/compact/start")
	srv.notify("turn/started", `{"threadId":"th-1","turn":{"id":"compact1","status":"inProgress"}}`)
	srv.reply(compact, `{}`)
	srv.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"compact1","status":"completed"}}`)
	s := waitSnapshot(t, m, id, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone })
	noSendFailed(t, s)
}

func TestStopWhileResumingForCompactCancelsIt(t *testing.T) {
	m, srv, id := resumingManager(t)
	if err := m.Compact(id); err != nil {
		t.Fatal(err)
	}
	resume := srv.expect("thread/resume")
	if err := m.Interrupt(id); err != nil {
		t.Fatal(err)
	}
	if s := settled(t, m, id, "stopped"); s.Status != agent.StatusInterrupted {
		t.Fatalf("status after stop = %v", s.Status)
	}
	srv.reply(resume, `{"thread":{"id":"th-1"},"model":"test"}`)

	// The next message resumes again and goes out as a turn; no compaction.
	if err := m.Send(id, "ordinary next turn"); err != nil {
		t.Fatal(err)
	}
	srv.reply(srv.expect("thread/resume"), `{"thread":{"id":"th-1"},"model":"test"}`)
	srv.reply(srv.expect("turn/start"), `{"turn":{"id":"ordinary"}}`)
}

func TestStopAfterCompactAckInterruptsTheCompactionTurn(t *testing.T) {
	m, srv, id := resumingManager(t)
	if err := m.Compact(id); err != nil {
		t.Fatal(err)
	}
	srv.reply(srv.expect("thread/resume"), `{"thread":{"id":"th-1"},"model":"test"}`)
	srv.reply(srv.expect("thread/compact/start"), `{}`)
	if s := settled(t, m, id, "compact acknowledged"); s.Status != agent.StatusWorking {
		t.Fatalf("status before stop = %v", s.Status)
	}
	if err := m.Interrupt(id); err != nil {
		t.Fatal(err)
	}
	settled(t, m, id, "stopped early")

	srv.notify("turn/started", `{"threadId":"th-1","turn":{"id":"compact1","status":"inProgress"}}`)
	stop := srv.expect("turn/interrupt")
	if p := stop["params"].(map[string]any); p["turnId"] != "compact1" {
		t.Fatalf("interrupted turn %v, want compact1", p["turnId"])
	}
	srv.reply(stop, `{}`)
	srv.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"compact1","status":"interrupted"}}`)
	waitSnapshot(t, m, id, func(s agent.Snapshot) bool { return s.Status == agent.StatusInterrupted })

	// The next turn is the user's, and nothing stops it.
	if err := m.Send(id, "ordinary next turn"); err != nil {
		t.Fatal(err)
	}
	srv.reply(srv.expect("turn/start"), `{"turn":{"id":"t2"}}`)
	srv.notify("turn/started", `{"threadId":"th-1","turn":{"id":"t2","status":"inProgress"}}`)
	if err := m.Send(id, "steer it"); err != nil {
		t.Fatal(err)
	}
	srv.reply(srv.expect("turn/steer"), `{}`)
	srv.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"t2","status":"completed"}}`)
	s := waitSnapshot(t, m, id, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone })
	noSendFailed(t, s)
}

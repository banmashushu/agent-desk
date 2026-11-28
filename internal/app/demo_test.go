package app

import (
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/session"
)

var fixedNow = func() time.Time { return time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC) }

func TestDemoStartsWithBothProviders(t *testing.T) {
	d := NewDemo(fixedNow)
	sessions := d.Sessions()
	if len(sessions) < 2 {
		t.Fatalf("want at least 2 demo sessions, got %d", len(sessions))
	}
	seen := map[agent.Provider]bool{}
	for _, s := range sessions {
		seen[s.Provider] = true
		if s.ID == "" || s.Title == "" {
			t.Errorf("demo session missing id or title: %+v", s)
		}
	}
	if !seen[agent.Claude] || !seen[agent.Codex] {
		t.Errorf("want a Claude and a Codex session, got %v", seen)
	}
}

func TestDemoSendAppendsMessageAndReply(t *testing.T) {
	d := NewDemo(fixedNow)
	id := d.Sessions()[0].ID
	before := len(d.Sessions()[0].Items)

	if err := d.Send(id, "  run the tests  "); err != nil {
		t.Fatal(err)
	}

	s := d.Sessions()[0]
	if len(s.Items) != before+2 {
		t.Fatalf("want 2 new items, got %d", len(s.Items)-before)
	}
	user := s.Items[before]
	if user.Kind != agent.ItemUser || user.Text != "run the tests" {
		t.Errorf("user item = %+v", user)
	}
	if reply := s.Items[before+1]; reply.Kind != agent.ItemAgent || reply.Text == "" {
		t.Errorf("reply item = %+v", reply)
	}
	if s.Status != agent.StatusDone {
		t.Errorf("status = %v, want done", s.Status)
	}
}

func TestDemoSendRejectsBadInput(t *testing.T) {
	d := NewDemo(fixedNow)
	id := d.Sessions()[0].ID

	if err := d.Send(id, "   "); !errors.Is(err, ErrEmptyMessage) {
		t.Errorf("empty message: err = %v", err)
	}
	if err := d.Send("missing", "hi"); !errors.Is(err, ErrUnknownSession) {
		t.Errorf("unknown session: err = %v", err)
	}
}

func TestDemoNotifiesSubscribers(t *testing.T) {
	d := NewDemo(fixedNow)
	calls := 0
	cancel := d.Subscribe(func() { calls++ })

	if err := d.Send(d.Sessions()[0].ID, "one"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d after a send, want 1", calls)
	}

	cancel()
	if err := d.Send(d.Sessions()[0].ID, "two"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d after cancel, want 1", calls)
	}
	cancel() // a second cancel is harmless
}

func TestDemoFailedSendDoesNotNotify(t *testing.T) {
	d := NewDemo(fixedNow)
	calls := 0
	d.Subscribe(func() { calls++ })
	_ = d.Send("missing", "hi")
	_ = d.Send(d.Sessions()[0].ID, " ")
	if calls != 0 {
		t.Fatalf("calls = %d, want 0", calls)
	}
}

func TestDemoSessionsNewestFirst(t *testing.T) {
	clock := fixedNow()
	d := NewDemo(func() time.Time { clock = clock.Add(time.Minute); return clock })
	last := d.Sessions()[len(d.Sessions())-1]

	if err := d.Send(last.ID, "bump"); err != nil {
		t.Fatal(err)
	}

	if first := d.Sessions()[0]; first.ID != last.ID {
		t.Fatalf("first = %q, want the session just sent to (%q)", first.ID, last.ID)
	}
}

func TestDemoSessionsAreSnapshots(t *testing.T) {
	d := NewDemo(fixedNow)
	held := d.Sessions()
	before := len(held[0].Items)

	if err := d.Send(held[0].ID, "hello"); err != nil {
		t.Fatal(err)
	}

	if len(held[0].Items) != before {
		t.Fatalf("a held snapshot changed after Send: %d -> %d items", before, len(held[0].Items))
	}
}

func TestDemoNewSessionAndControls(t *testing.T) {
	d := NewDemo(fixedNow)
	id, err := d.Create(session.Spec{Provider: agent.Codex, Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if s := byID(d.Sessions(), id); s.Cwd != "/repo" || s.Provider != agent.Codex || s.Status != agent.StatusIdle {
		t.Fatalf("new session = %+v", s)
	}
	if _, err := d.Create(session.Spec{Provider: "robot", Cwd: "/repo"}); err == nil {
		t.Fatal("an unknown provider is refused")
	}
	if err := d.Interrupt(id); err != nil {
		t.Fatal(err)
	}
	if err := d.Respond(id, "a1", agent.Allow); !errors.Is(err, agent.ErrNoApproval) {
		t.Fatalf("respond = %v", err)
	}
	if err := d.Interrupt("missing"); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("interrupt unknown = %v", err)
	}
	if err := d.Respond("missing", "a1", agent.Allow); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("respond unknown = %v", err)
	}
}

func byID(sessions []agent.Snapshot, id string) agent.Snapshot {
	for _, s := range sessions {
		if s.ID == id {
			return s
		}
	}
	return agent.Snapshot{}
}

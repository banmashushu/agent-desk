package session

import (
	"context"
	"sync"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

type forkingDriver struct {
	*fakeDriver
	mu     sync.Mutex
	forked []string
}

func (f *forkingDriver) Fork(ctx context.Context, providerID string, opts agent.StartOptions) (agent.Session, error) {
	f.mu.Lock()
	f.forked = append(f.forked, providerID)
	f.mu.Unlock()
	return f.fakeDriver.Start(ctx, opts)
}

func TestClaudeBusyQueueIsVisibleCancelableAndDrainsOnDone(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drv := newFakeDriver()
	m := NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Claude: drv}})
	defer m.Close()

	id, err := m.NewSession(agent.Claude, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Send(id, "turn one"); err != nil {
		t.Fatal(err)
	}
	s1 := <-drv.started
	if got := <-s1.sent; got != "turn one" {
		t.Fatalf("first sent = %q", got)
	}
	s1.emit(agent.TurnStarted{TurnID: "t1"})

	// Follow-up user messages queue visibly while Claude is busy.
	if err := m.Send(id, "cancel me"); err != nil {
		t.Fatal(err)
	}
	if err := m.Send(id, "run next"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		for _, s := range m.Sessions() {
			if s.ID == id && len(s.Queued) == 2 {
				return true
			}
		}
		return false
	})
	var firstQ string
	for _, s := range m.Sessions() {
		if s.ID == id {
			firstQ = s.Queued[0].ID
		}
	}
	if err := m.CancelQueued(id, firstQ); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		for _, s := range m.Sessions() {
			if s.ID == id && len(s.Queued) == 1 && s.Queued[0].Text == "run next" {
				return true
			}
		}
		return false
	})

	// Finishing turn 1 automatically drains "run next".
	s1.emit(agent.TurnEnded{Status: agent.StatusDone})
	if got := <-s1.sent; got != "run next" {
		t.Fatalf("next drained = %q, want run next", got)
	}
	waitFor(t, func() bool {
		for _, s := range m.Sessions() {
			if s.ID == id && len(s.Queued) == 0 {
				return true
			}
		}
		return false
	})
}

func TestForkCopiesTranscriptAndCallsDriverFork(t *testing.T) {
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drv := &forkingDriver{fakeDriver: newFakeDriver()}
	m := NewManager(Options{Store: st, Drivers: map[agent.Provider]agent.Driver{agent.Codex: drv}})
	defer m.Close()

	orig, err := m.NewSession(agent.Codex, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Send(orig, "initial task"); err != nil {
		t.Fatal(err)
	}
	s1 := <-drv.started
	<-s1.sent
	s1.emit(
		agent.SessionStarted{ProviderID: "prov-orig", Model: "gpt"},
		agent.TurnStarted{TurnID: "t1"},
		agent.ItemCompleted{Item: agent.Item{ID: "a1", Kind: agent.ItemAgent, Text: "done"}},
		agent.TurnEnded{Status: agent.StatusDone},
	)
	waitFor(t, func() bool {
		for _, s := range m.Sessions() {
			if s.ID == orig && s.Status == agent.StatusDone {
				return true
			}
		}
		return false
	})

	forkID, err := m.Fork(orig)
	if err != nil {
		t.Fatal(err)
	}
	var forkSnap agent.Snapshot
	for _, s := range m.Sessions() {
		if s.ID == forkID {
			forkSnap = s
		}
	}
	if len(forkSnap.Items) != 2 || forkSnap.Title != "initial task (fork)" {
		t.Fatalf("fork snapshot = %+v", forkSnap)
	}

	// Sending to the fork invokes Driver.Fork with "prov-orig".
	if err := m.Send(forkID, "try plan B"); err != nil {
		t.Fatal(err)
	}
	s2 := <-drv.started
	if got := <-s2.sent; got != "try plan B" {
		t.Fatalf("fork sent = %q", got)
	}
	drv.mu.Lock()
	forked := append([]string(nil), drv.forked...)
	drv.mu.Unlock()
	if len(forked) != 1 || forked[0] != "prov-orig" {
		t.Fatalf("driver Fork calls = %v, want [prov-orig]", forked)
	}
}

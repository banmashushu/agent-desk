package session

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

type uniqueIDDriver struct {
	mu      sync.Mutex
	nextID  int
	starts  []string
	resumes []string
	started chan *fakeSession
}

func newUniqueIDDriver() *uniqueIDDriver {
	return &uniqueIDDriver{started: make(chan *fakeSession, 32)}
}

func (d *uniqueIDDriver) Start(_ context.Context, opts agent.StartOptions) (agent.Session, error) {
	d.mu.Lock()
	d.nextID++
	pid := fmt.Sprintf("prov-%d", d.nextID)
	d.starts = append(d.starts, pid)
	d.mu.Unlock()
	s := &fakeSession{onEvent: opts.OnEvent, sent: make(chan string, 16)}
	opts.OnEvent(agent.SessionStarted{ProviderID: pid, Model: "claude-test"})
	d.started <- s
	return s, nil
}

func (d *uniqueIDDriver) Resume(_ context.Context, id string, opts agent.StartOptions) (agent.Session, error) {
	d.mu.Lock()
	d.resumes = append(d.resumes, id)
	d.mu.Unlock()
	s := &fakeSession{onEvent: opts.OnEvent, sent: make(chan string, 16)}
	opts.OnEvent(agent.SessionStarted{ProviderID: id, Model: "claude-test"})
	d.started <- s
	return s, nil
}

func (d *uniqueIDDriver) counts() (starts, resumes []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.starts...), append([]string(nil), d.resumes...)
}

func openEvictionManager(t *testing.T, drv agent.Driver, maxActive int) (*Manager, func() time.Time) {
	t.Helper()
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	clock := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	now := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		clock = clock.Add(time.Second)
		return clock
	}
	m := NewManager(Options{
		Store:                 st,
		Drivers:               map[agent.Provider]agent.Driver{agent.Claude: drv},
		Now:                   now,
		Logger:                slog.New(slog.NewTextHandler(io.Discard, nil)),
		IdleTimeout:           -1, // disable idle timer to isolate concurrency slot LRU eviction
		MaxActiveSubprocesses: maxActive,
	})
	t.Cleanup(m.Close)
	return m, now
}

func waitSnap(t *testing.T, m *Manager, id string, ok func(agent.Snapshot) bool) agent.Snapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last agent.Snapshot
	for time.Now().Before(deadline) {
		for _, s := range m.Sessions() {
			if s.ID == id {
				last = s
				if ok(s) {
					return s
				}
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("session %s never reached expected state; last=%+v", id, last)
	return agent.Snapshot{}
}

func TestConcurrencySlotLRUEvictionAndSeamlessResume(t *testing.T) {
	drv := newUniqueIDDriver()
	m, _ := openEvictionManager(t, drv, 2)

	idA, err := m.NewSession(agent.Claude, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	idB, err := m.NewSession(agent.Claude, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	idC, err := m.NewSession(agent.Claude, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}

	// Run turn on A -> idle.
	if err := m.Send(idA, "hello A"); err != nil {
		t.Fatal(err)
	}
	sA := <-drv.started
	if got := <-sA.sent; got != "hello A" {
		t.Fatalf("A got %q", got)
	}
	sA.emit(
		agent.TurnStarted{TurnID: "tA1"},
		agent.ItemCompleted{Item: agent.Item{ID: "a1", Kind: agent.ItemAgent, Text: "reply A"}},
		agent.TurnEnded{Status: agent.StatusDone},
	)
	snapA := waitSnap(t, m, idA, status(agent.StatusDone))
	provA := snapA.ProviderID
	if provA == "" {
		t.Fatal("expected A ProviderID to be recorded")
	}

	// Run turn on B -> idle (newer than A).
	if err := m.Send(idB, "hello B"); err != nil {
		t.Fatal(err)
	}
	sB := <-drv.started
	if got := <-sB.sent; got != "hello B" {
		t.Fatalf("B got %q", got)
	}
	sB.emit(
		agent.TurnStarted{TurnID: "tB1"},
		agent.ItemCompleted{Item: agent.Item{ID: "b1", Kind: agent.ItemAgent, Text: "reply B"}},
		agent.TurnEnded{Status: agent.StatusDone},
	)
	waitSnap(t, m, idB, status(agent.StatusDone))

	actA, err := m.actor(idA)
	if err != nil {
		t.Fatal(err)
	}
	actB, err := m.actor(idB)
	if err != nil {
		t.Fatal(err)
	}
	if !actA.hasLiveProc() || !actA.isIdle() || !actB.hasLiveProc() || !actB.isIdle() {
		t.Fatalf("expected A and B live+idle: A=(live=%v,idle=%v) B=(live=%v,idle=%v)",
			actA.hasLiveProc(), actA.isIdle(), actB.hasLiveProc(), actB.isIdle())
	}
	if !actA.lastActivity().Before(actB.lastActivity()) {
		t.Fatalf("expected A.lastActivity (%v) < B.lastActivity (%v)", actA.lastActivity(), actB.lastActivity())
	}

	// Run turn on C -> cap is 2, so A (LRU idle) must be evicted while B stays live.
	if err := m.Send(idC, "hello C"); err != nil {
		t.Fatal(err)
	}
	sC := <-drv.started
	if got := <-sC.sent; got != "hello C" {
		t.Fatalf("C got %q", got)
	}

	_, _, closedA := sA.state()
	_, _, closedB := sB.state()
	if !closedA {
		t.Fatal("expected LRU idle subprocess A to be evicted and closed before C started")
	}
	if closedB {
		t.Fatal("expected more-recently-used subprocess B to remain live")
	}
	if actA.hasLiveProc() {
		t.Fatal("expected A.hasLiveProc() == false after eviction")
	}
	if !actB.hasLiveProc() {
		t.Fatal("expected B.hasLiveProc() == true")
	}

	// Finish turn on C so B (now oldest idle) and C are the 2 live subprocesses.
	sC.emit(
		agent.TurnStarted{TurnID: "tC1"},
		agent.TurnEnded{Status: agent.StatusDone},
	)
	waitSnap(t, m, idC, status(agent.StatusDone))

	// Send a follow-up message to A -> must seamlessly resume A via provA,
	// preserving A's prior transcript, and evicting B (now LRU idle).
	if err := m.Send(idA, "follow-up A"); err != nil {
		t.Fatal(err)
	}
	sA2 := <-drv.started
	if got := <-sA2.sent; got != "follow-up A" {
		t.Fatalf("resumed A got %q", got)
	}
	sA2.emit(
		agent.TurnStarted{TurnID: "tA2"},
		agent.ItemCompleted{Item: agent.Item{ID: "a2", Kind: agent.ItemAgent, Text: "reply A2"}},
		agent.TurnEnded{Status: agent.StatusDone},
	)
	snapA2 := waitSnap(t, m, idA, func(s agent.Snapshot) bool {
		return s.Status == agent.StatusDone && len(s.Items) >= 4
	})

	_, resumes := drv.counts()
	if len(resumes) != 1 || resumes[0] != provA {
		t.Fatalf("resumes = %v, want [%s]", resumes, provA)
	}
	_, _, closedB = sB.state()
	_, _, closedC := sC.state()
	if !closedB {
		t.Fatal("expected B (now LRU idle) to be evicted when A resumed")
	}
	if closedC {
		t.Fatal("expected C (most recently active) to stay live when A resumed")
	}
	if snapA2.ProviderID != provA {
		t.Fatalf("A ProviderID = %q, want %q", snapA2.ProviderID, provA)
	}
}

func TestConcurrencySlotNeverKillsBusyOrWaitingSessions(t *testing.T) {
	drv := newUniqueIDDriver()
	m, _ := openEvictionManager(t, drv, 2)

	idA, err := m.NewSession(agent.Claude, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	idB, err := m.NewSession(agent.Claude, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	idC, err := m.NewSession(agent.Claude, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}

	// Session A is actively running (StatusWorking).
	if err := m.Send(idA, "long task A"); err != nil {
		t.Fatal(err)
	}
	sA := <-drv.started
	<-sA.sent
	sA.emit(agent.TurnStarted{TurnID: "tA"})
	waitSnap(t, m, idA, status(agent.StatusWorking))

	// Session B is waiting on user approval (StatusWaiting).
	if err := m.Send(idB, "approval task B"); err != nil {
		t.Fatal(err)
	}
	sB := <-drv.started
	<-sB.sent
	sB.emit(
		agent.TurnStarted{TurnID: "tB"},
		agent.ApprovalRequested{Approval: agent.Approval{ID: "ap-1", Kind: agent.ApprovalCommand, Title: "run cmd"}},
	)
	waitSnap(t, m, idB, status(agent.StatusWaiting))

	// Session C starts while A (Working) and B (Waiting) occupy both slots.
	// Neither A nor B may be forcefully killed; C must still start gracefully.
	if err := m.Send(idC, "task C"); err != nil {
		t.Fatal(err)
	}
	sC := <-drv.started
	if got := <-sC.sent; got != "task C" {
		t.Fatalf("C got %q", got)
	}

	_, _, closedA := sA.state()
	_, _, closedB := sB.state()
	if closedA {
		t.Fatal("actively running session A must NOT be evicted")
	}
	if closedB {
		t.Fatal("approval-waiting session B must NOT be evicted")
	}
}

func TestConcurrencySlotNegativeMeansUnlimited(t *testing.T) {
	drv := newUniqueIDDriver()
	m, _ := openEvictionManager(t, drv, -1)

	var sessions []*fakeSession
	for i := 0; i < 3; i++ {
		id, err := m.NewSession(agent.Claude, "/repo", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Send(id, fmt.Sprintf("msg-%d", i)); err != nil {
			t.Fatal(err)
		}
		s := <-drv.started
		<-s.sent
		s.emit(agent.TurnStarted{TurnID: fmt.Sprintf("t%d", i)}, agent.TurnEnded{Status: agent.StatusDone})
		waitSnap(t, m, id, status(agent.StatusDone))
		sessions = append(sessions, s)
	}

	for i, s := range sessions {
		if _, _, closed := s.state(); closed {
			t.Fatalf("session %d was unexpectedly closed with MaxActiveSubprocesses=-1", i)
		}
	}
}

func TestConcurrencySlotConcurrentStartsRaceFree(t *testing.T) {
	drv := newUniqueIDDriver()
	m, _ := openEvictionManager(t, drv, 2)

	// Warm up 2 idle sessions A and B.
	var idleSessions []*fakeSession
	for i := 0; i < 2; i++ {
		id, err := m.NewSession(agent.Claude, "/repo", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Send(id, fmt.Sprintf("idle-%d", i)); err != nil {
			t.Fatal(err)
		}
		s := <-drv.started
		<-s.sent
		s.emit(agent.TurnStarted{TurnID: fmt.Sprintf("ti-%d", i)}, agent.TurnEnded{Status: agent.StatusDone})
		waitSnap(t, m, id, status(agent.StatusDone))
		idleSessions = append(idleSessions, s)
	}

	// Start C and D concurrently from separate goroutines.
	idC, err := m.NewSession(agent.Claude, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	idD, err := m.NewSession(agent.Claude, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := m.Send(idC, "concurrent-C"); err != nil {
			t.Errorf("send C: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		if err := m.Send(idD, "concurrent-D"); err != nil {
			t.Errorf("send D: %v", err)
		}
	}()
	wg.Wait()

	// Both C and D must start without deadlock.
	for i := 0; i < 2; i++ {
		select {
		case s := <-drv.started:
			<-s.sent
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for concurrent session %d to start", i)
		}
	}

	// Both previously idle sessions should have been evicted to stay within cap 2.
	closedCount := 0
	for _, s := range idleSessions {
		if _, _, closed := s.state(); closed {
			closedCount++
		}
	}
	if closedCount != 2 {
		t.Fatalf("closedCount = %d, want 2 idle subprocesses evicted", closedCount)
	}
}

func TestIdleEvictionClosesLogAndUsesTighterDefaults(t *testing.T) {
	if defaultMaxActiveSubprocesses != 5 {
		t.Fatalf("defaultMaxActiveSubprocesses = %d, want 5", defaultMaxActiveSubprocesses)
	}
	if defaultIdleTimeout != 5*time.Minute {
		t.Fatalf("defaultIdleTimeout = %v, want 5m", defaultIdleTimeout)
	}

	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drv := newUniqueIDDriver()
	m := NewManager(Options{
		Store:                 st,
		Drivers:               map[agent.Provider]agent.Driver{agent.Claude: drv},
		Logger:                slog.New(slog.NewTextHandler(io.Discard, nil)),
		IdleTimeout:           25 * time.Millisecond,
		MaxActiveSubprocesses: -1,
	})
	defer m.Close()

	id, err := m.NewSession(agent.Claude, "/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Send(id, "turn 1"); err != nil {
		t.Fatal(err)
	}
	s1 := <-drv.started
	<-s1.sent
	s1.emit(
		agent.TurnStarted{TurnID: "t1"},
		agent.ItemCompleted{Item: agent.Item{ID: "a1", Kind: agent.ItemAgent, Text: "reply 1"}},
		agent.TurnEnded{Status: agent.StatusDone},
	)
	waitSnap(t, m, id, status(agent.StatusDone))

	// Wait for idle timeout eviction to close both subprocess and transcript log FD.
	act, err := m.actor(id)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		_, _, closed := s1.state()
		return closed && !act.hasLiveProc()
	})

	// Transcript items stay visible for an already-selected session.
	snapAfterEvict := waitSnap(t, m, id, func(s agent.Snapshot) bool {
		return len(s.Items) >= 2
	})
	if len(snapAfterEvict.Items) < 2 {
		t.Fatalf("expected items to remain visible after idle eviction, got %d", len(snapAfterEvict.Items))
	}

	// Sending a follow-up resumes the session and lazily reopens the log FD to persist turn 2.
	if err := m.Send(id, "turn 2"); err != nil {
		t.Fatal(err)
	}
	s2 := <-drv.started
	if got := <-s2.sent; got != "turn 2" {
		t.Fatalf("resumed turn got %q, want turn 2", got)
	}
	s2.emit(
		agent.TurnStarted{TurnID: "t2"},
		agent.ItemCompleted{Item: agent.Item{ID: "a2", Kind: agent.ItemAgent, Text: "reply 2"}},
		agent.TurnEnded{Status: agent.StatusDone},
	)
	waitSnap(t, m, id, func(s agent.Snapshot) bool {
		return s.Status == agent.StatusDone && len(s.Items) >= 4
	})

	diskItems, _, err := st.Items(id)
	if err != nil {
		t.Fatalf("Store.Items: %v", err)
	}
	if len(diskItems) < 4 {
		t.Fatalf("expected >=4 persisted items after reopening log, got %d", len(diskItems))
	}
}

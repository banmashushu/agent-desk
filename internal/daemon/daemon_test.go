package daemon

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/quota"
)

type fakeHost struct {
	mu       sync.Mutex
	sessions []agent.Snapshot
	subs     map[int]func()
	nextSub  int
	sent     []string
}

func (h *fakeHost) Sessions() []agent.Snapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.sessions)
}

func (h *fakeHost) Providers() []agent.Provider {
	return []agent.Provider{agent.Codex, agent.Claude}
}

func (h *fakeHost) Quotas() []quota.Snapshot {
	return []quota.Snapshot{{Provider: agent.Claude, Available: true}}
}

func (h *fakeHost) NewSession(req app.NewSessionRequest) (string, error) {
	h.mu.Lock()
	id := "s-daemon-1"
	h.sessions = append(h.sessions, agent.Snapshot{
		ID:       id,
		Provider: req.Provider,
		Cwd:      req.Cwd,
		Status:   agent.StatusWorking,
	})
	h.mu.Unlock()
	h.notify()
	return id, nil
}

func (h *fakeHost) Send(sessionID, text string) error {
	h.mu.Lock()
	h.sent = append(h.sent, sessionID+":"+text)
	for i := range h.sessions {
		if h.sessions[i].ID == sessionID {
			h.sessions[i].Items = append(h.sessions[i].Items, agent.Item{Kind: agent.ItemUser, Text: text})
		}
	}
	h.mu.Unlock()
	h.notify()
	return nil
}

func (h *fakeHost) Interrupt(sessionID string) error {
	h.mu.Lock()
	for i := range h.sessions {
		if h.sessions[i].ID == sessionID {
			h.sessions[i].Status = agent.StatusInterrupted
		}
	}
	h.mu.Unlock()
	h.notify()
	return nil
}

func (h *fakeHost) Respond(string, string, agent.Decision) error { return nil }

func (h *fakeHost) Subscribe(fn func()) func() {
	h.mu.Lock()
	if h.subs == nil {
		h.subs = map[int]func(){}
	}
	h.nextSub++
	id := h.nextSub
	h.subs[id] = fn
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		delete(h.subs, id)
		h.mu.Unlock()
	}
}

func (h *fakeHost) notify() {
	h.mu.Lock()
	var fns []func()
	for _, fn := range h.subs {
		fns = append(fns, fn)
	}
	h.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func TestDaemonAuthRPCEventReplayAndReconnect(t *testing.T) {
	dir := t.TempDir()
	host := &fakeHost{}
	srv, err := Start(dir, "0.6.7-test", host, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Bad token must be rejected.
	bad := NewClient(dir).WithToken("wrong-token")
	if _, err := bad.Ping(ctx); err == nil {
		t.Fatal("expected unauthorized error with bad token")
	}

	// Authenticated client can ping, create, and send.
	cli := NewClient(dir)
	st, err := cli.Ping(ctx)
	if err != nil || !st.Running || st.Version != "0.6.7-test" {
		t.Fatalf("Ping = %+v, err=%v", st, err)
	}
	id, err := cli.CreateSession(ctx, app.NewSessionRequest{Provider: agent.Claude, Cwd: "/tmp"})
	if err != nil || id != "s-daemon-1" {
		t.Fatalf("CreateSession = %q, err=%v", id, err)
	}
	if err := cli.Send(ctx, id, "keep running while UI restarts"); err != nil {
		t.Fatalf("Send: %v", err)
	}

	// Simulate UI restart: a brand-new client connects and subscribes from seq 0
	// and receives the replayed live session events without interrupting the session.
	subCtx, subCancel := context.WithCancel(ctx)
	gotCh := make(chan Event, 8)
	go func() {
		_ = NewClient(dir).Subscribe(subCtx, 0, func(ev Event) {
			if ev.Kind == "sessions" {
				gotCh <- ev
			}
		})
	}()

	select {
	case ev := <-gotCh:
		var snaps []agent.Snapshot
		if err := json.Unmarshal(ev.Payload, &snaps); err != nil {
			t.Fatalf("unmarshal event payload: %v", err)
		}
		if len(snaps) != 1 || snaps[0].ID != "s-daemon-1" {
			t.Fatalf("replayed sessions = %+v", snaps)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for replayed sessions event")
	}
	subCancel()

	// Graceful shutdown cleans up and closes Done().
	if err := cli.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case <-srv.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("server did not shut down after shutdown RPC")
	}
}

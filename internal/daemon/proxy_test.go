package daemon

import (
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
)

func TestCoreProxySurvivesSimulatedUIRestart(t *testing.T) {
	dir := t.TempDir()
	host := &fakeHost{}
	srv, err := Start(dir, "0.7.0-test", host, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close()

	// UI instance #1 attaches to the daemon, starts a session, sends a message, then exits.
	proxy1, err := NewCoreProxy(nil, dir)
	if err != nil {
		t.Fatalf("NewCoreProxy #1: %v", err)
	}
	id, err := proxy1.NewSession(app.NewSessionRequest{Provider: agent.Claude, Cwd: "/repo"})
	if err != nil || id == "" {
		t.Fatalf("NewSession = %q, err=%v", id, err)
	}
	if err := proxy1.Send(id, "first prompt before UI restart"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	proxy1.Close() // Simulate desktop UI restarting while daemon keeps running.

	// Daemon continues working while UI is offline.
	_ = host.Send(id, "progress while UI was restarting")

	// UI instance #2 re-attaches and immediately sees intact live session & live updates.
	proxy2, err := NewCoreProxy(nil, dir)
	if err != nil {
		t.Fatalf("NewCoreProxy #2: %v", err)
	}
	defer proxy2.Close()

	snaps := proxy2.Sessions()
	if len(snaps) != 1 || len(snaps[0].Items) < 2 {
		t.Fatalf("re-attached sessions = %+v, want intact session with >=2 items", snaps)
	}

	gotUpdate := make(chan struct{}, 2)
	unsub := proxy2.Subscribe(func() {
		select {
		case gotUpdate <- struct{}{}:
		default:
		}
	})
	defer unsub()

	_ = host.Send(id, "live event after reconnect")
	select {
	case <-gotUpdate:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for live daemon push after reconnect")
	}
}

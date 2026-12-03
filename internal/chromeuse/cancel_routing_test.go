package chromeuse

import (
	"context"
	"strings"
	"sync"
	"testing"

	"agent-desk/internal/config"
)

// Two sessions each control their own (synthetic) bridge tab; B acted last.
func newTwoSessionManager(t *testing.T) (*Manager, *[]string, *sync.Mutex) {
	t.Helper()
	cfg := config.DefaultBrowserUse()
	cfg.Enabled = true
	cfg.AutoLaunch = false
	m := NewManager(func() config.BrowserUseSettings { return cfg }, nil)
	t.Cleanup(m.Close)
	a := &tabState{targetID: "fixture-A", viaBridge: true}
	b := &tabState{targetID: "fixture-B", viaBridge: true}
	m.sessions["task-A"] = a
	m.byBridgeTab[a.targetID] = a
	m.sessions["task-B"] = b
	m.byBridgeTab[b.targetID] = b
	m.markActive("task-A", "read", "fixture", "https://example.invalid/a", true, nil)
	m.markActive("task-B", "read", "fixture", "https://example.invalid/b", true, nil)
	var mu sync.Mutex
	var interrupted []string
	m.SetOnUserCancel(func(id string) {
		mu.Lock()
		interrupted = append(interrupted, id)
		mu.Unlock()
	})
	return m, &interrupted, &mu
}

func TestCancelTabInterruptsOnlyItsOwner(t *testing.T) {
	m, interrupted, mu := newTwoSessionManager(t)
	m.handleBridgeDetach("fixture-A", "canceled_by_user")

	mu.Lock()
	got := append([]string(nil), (*interrupted)...)
	mu.Unlock()
	if len(got) != 1 || got[0] != "task-A" {
		t.Fatalf("cancel of A's tab must interrupt exactly task-A, got %v", got)
	}
	// task-A is blocked; task-B keeps working and keeps its tab.
	if err := m.checkNotStopped("task-A"); err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("task-A must be stopped, got %v", err)
	}
	if err := m.checkNotStopped("task-B"); err != nil {
		t.Fatalf("task-B must not be stopped: %v", err)
	}
	m.mu.Lock()
	_, aKept := m.sessions["task-A"]
	_, bKept := m.sessions["task-B"]
	stopped := m.stopped
	active, activeSession := m.active, m.activeSession
	m.mu.Unlock()
	if aKept || !bKept {
		t.Fatalf("expected only task-A's tab state dropped (a=%v b=%v)", aKept, bKept)
	}
	if stopped {
		t.Fatalf("a per-tab cancel must not trip the global breaker")
	}
	if !active || activeSession != "task-B" {
		t.Fatalf("task-B should still be shown as active, got %v %q", active, activeSession)
	}
	if _, err := m.Click(context.Background(), "task-A", "e1"); err == nil {
		t.Fatalf("task-A tool calls must be refused after its tab was canceled")
	}
	// Read-only tools must not open or attach a fresh tab for task-A either.
	if _, err := m.Snapshot(context.Background(), "task-A"); err == nil {
		t.Fatalf("task-A snapshot must be refused after its tab was canceled")
	}

	// The user's next turn for task-A lifts only its own stop.
	m.ClearSessionStop("task-A")
	if err := m.checkNotStopped("task-A"); err != nil {
		t.Fatalf("ClearSessionStop: %v", err)
	}
}

func TestCancelActiveSessionsTabClearsActiveIndicator(t *testing.T) {
	m, interrupted, mu := newTwoSessionManager(t)
	var updates []StatusUpdate
	m.SetOnStatus(func(u StatusUpdate) { updates = append(updates, u) })
	m.handleBridgeDetach("fixture-B", "canceled_by_user")
	mu.Lock()
	got := append([]string(nil), (*interrupted)...)
	mu.Unlock()
	if len(got) != 1 || got[0] != "task-B" {
		t.Fatalf("expected task-B interrupted, got %v", got)
	}
	if m.IsActive() {
		t.Fatalf("active indicator must clear when the active session's tab is canceled")
	}
	if len(updates) == 0 || updates[len(updates)-1].Active {
		t.Fatalf("expected an inactive status update, got %+v", updates)
	}
	if err := m.checkNotStopped("task-A"); err != nil {
		t.Fatalf("task-A must keep working: %v", err)
	}
}

func TestDetachWithoutUserCancelOrOwnerInterruptsNobody(t *testing.T) {
	m, interrupted, mu := newTwoSessionManager(t)
	m.handleBridgeDetach("fixture-A", "target_closed")
	m.handleBridgeDetach("fixture-unknown", "canceled_by_user")
	mu.Lock()
	n := len(*interrupted)
	mu.Unlock()
	if n != 0 {
		t.Fatalf("no session should be interrupted, got %v", *interrupted)
	}
	if err := m.checkNotStopped("task-A"); err != nil {
		t.Fatalf("closing a tab is not a user cancel: %v", err)
	}
	if err := m.checkNotStopped("task-B"); err != nil {
		t.Fatal(err)
	}
}

func TestCancelSharedTabInterruptsEveryOwner(t *testing.T) {
	m, interrupted, mu := newTwoSessionManager(t)
	shared := &tabState{targetID: "fixture-A", viaBridge: true}
	m.mu.Lock()
	m.sessions["task-C"] = shared
	m.mu.Unlock()
	m.handleBridgeDetach("fixture-A", "canceled_by_user")
	mu.Lock()
	got := strings.Join(*interrupted, ",")
	mu.Unlock()
	if got != "task-A,task-C" {
		t.Fatalf("every owner of the canceled tab should be interrupted, got %q", got)
	}
	if err := m.checkNotStopped("task-B"); err != nil {
		t.Fatal(err)
	}
}

func TestGlobalEmergencyStopKeepsGlobalSemantics(t *testing.T) {
	m, _, _ := newTwoSessionManager(t)
	if sid := m.EmergencyStop(); sid != "task-B" {
		t.Fatalf("EmergencyStop returns the last active session, got %q", sid)
	}
	for _, sid := range []string{"task-A", "task-B"} {
		if err := m.checkNotStopped(sid); err == nil {
			t.Fatalf("global stop must block %s", sid)
		}
	}
	m.ClearEmergencyStop()
	if err := m.checkNotStopped("task-A"); err != nil {
		t.Fatal(err)
	}
}

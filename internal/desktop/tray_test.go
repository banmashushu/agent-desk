package desktop

import (
	"sync"
	"testing"
	"time"
)

// TestDeskChangesReachTheTrayOnTheMainThread hands the tray's update to the
// main thread, once however many changes come before it runs.
func TestDeskChangesReachTheTrayOnTheMainThread(t *testing.T) {
	var queued []func()
	tc := &trayController{shell: &shell{}}
	tc.onMain = func(f func()) { queued = append(queued, f) }
	tc.onDeskChange()
	tc.onDeskChange()
	tc.onDeskChange()
	if len(queued) != 1 {
		t.Fatalf("queued = %d, want one look for the burst", len(queued))
	}
	queued[0]() // the main thread looks: no tray here, so nothing to set
	tc.onDeskChange()
	if len(queued) != 2 {
		t.Fatalf("a change after the look was not queued: %d", len(queued))
	}
}

func TestTrayDeskChangeThrottleCoalescesBurstAndStopsOnDestroy(t *testing.T) {
	var (
		mu     sync.Mutex
		queued []func()
	)
	done := make(chan struct{}, 4)
	tc := &trayController{
		shell:              &shell{},
		minRefreshInterval: 20 * time.Millisecond,
		onMain: func(f func()) {
			mu.Lock()
			queued = append(queued, f)
			mu.Unlock()
			done <- struct{}{}
		},
	}

	// Rapid burst should coalesce into a single scheduled main-thread sync.
	for range 25 {
		tc.onDeskChange()
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for throttled tray sync")
	}
	mu.Lock()
	got := len(queued)
	fn := queued[0]
	mu.Unlock()
	if got != 1 {
		t.Fatalf("queued = %d, want 1 for burst", got)
	}
	fn()

	// Destroying stops any pending throttle timer without firing late callbacks.
	tc.onDeskChange()
	tc.destroy()
	select {
	case <-done:
		t.Fatal("expected no tray sync after destroy")
	case <-time.After(60 * time.Millisecond):
	}
}

func TestTrayToggleBounceGuardAndDeferredFlyoutAction(t *testing.T) {
	base := time.Date(2026, 12, 11, 10, 50, 0, 0, time.UTC)
	now := base
	var queued []func()
	tc := &trayController{
		shell:       &shell{},
		now:         func() time.Time { return now },
		reopenGuard: 180 * time.Millisecond,
		onMain:      func(f func()) { queued = append(queued, f) },
	}

	if tc.shouldSkipToggleBounce(now) {
		t.Fatal("fresh controller should not skip toggle")
	}
	tc.lastClosedAt = base
	if !tc.shouldSkipToggleBounce(base.Add(50 * time.Millisecond)) {
		t.Fatal("expected bounce guard to skip click 50ms after close")
	}
	if tc.shouldSkipToggleBounce(base.Add(200 * time.Millisecond)) {
		t.Fatal("expected bounce guard to expire after 180ms")
	}

	ran := false
	tc.deferFlyoutAction(func() { ran = true })
	if ran {
		t.Fatal("deferFlyoutAction ran synchronously inside frame callback")
	}
	if len(queued) != 1 {
		t.Fatalf("queued = %d, want 1", len(queued))
	}
	queued[0]()
	if !ran {
		t.Fatal("deferred flyout action did not run on next main-loop turn")
	}
}

func TestFormatTrayTitle(t *testing.T) {
	if got := formatTrayTitle(0, 0); got != "" {
		t.Fatalf("idle title = %q, want empty", got)
	}
	if got := formatTrayTitle(2, 0); got != "● 2" {
		t.Fatalf("working title = %q, want ● 2", got)
	}
	if got := formatTrayTitle(2, 1); got != "⚠ 1" {
		t.Fatalf("waiting title = %q, want ⚠ 1", got)
	}
}

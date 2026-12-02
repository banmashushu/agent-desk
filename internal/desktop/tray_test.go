package desktop

import "testing"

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

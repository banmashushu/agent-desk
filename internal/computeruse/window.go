package computeruse

import (
	"fmt"
	"strings"

	nativecu "agent-desk/modules/computeruse"
)

// verifyWindowOwnership confirms that an explicit windowID currently exists and
// belongs to bundleID (which the caller already cleared through CheckBundleID).
// windowID <= 0 means "let the native layer pick the app's default window",
// which the native resolver restricts to bundleID itself, so it is accepted.
//
// The native layer repeats the owner-PID check right before capture; this Go
// check makes a mismatched, closed or unattributable window fail fast and is
// what unit tests exercise with synthetic window metadata.
func verifyWindowOwnership(c nativecu.Controller, bundleID string, windowID int) error {
	if windowID <= 0 {
		return nil
	}
	wins, err := c.ListWindows(bundleID)
	if err != nil {
		return fmt.Errorf("computeruse: cannot verify owner of window %d: %w", windowID, err)
	}
	want := strings.ToLower(strings.TrimSpace(bundleID))
	for _, w := range wins {
		if w.WindowID != windowID {
			continue
		}
		owner := strings.ToLower(strings.TrimSpace(w.BundleID))
		if owner == "" || w.PID <= 0 {
			return fmt.Errorf("computeruse: window %d has no attributable owner process; refusing", windowID)
		}
		if owner != want {
			return fmt.Errorf("computeruse: window %d belongs to %q, not %q; refusing", windowID, w.BundleID, bundleID)
		}
		return nil
	}
	// listWindows only reports normal-layer, visible windows of at least
	// 50x50, so a tiny or overlay window of the app is refused here too.
	return fmt.Errorf("computeruse: window %d is closed, not a regular window, or not owned by %q; refusing (call computer_list_windows for valid ids)", windowID, bundleID)
}

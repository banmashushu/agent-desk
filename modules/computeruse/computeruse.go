// Package computeruse provides background-first macOS desktop observation and
// control via ScreenCaptureKit, Accessibility (AXUIElement), and PID-targeted
// CoreGraphics events (CGEvent.postToPid). On non-macOS platforms, NewController
// returns errors.ErrUnsupported.
package computeruse

// PermissionStatus reports macOS TCC grants needed by Computer Use.
type PermissionStatus struct {
	ScreenRecording bool
	Accessibility   bool
}

// AppInfo describes a running desktop GUI application.
type AppInfo struct {
	Name     string
	BundleID string
	PID      int
	Active   bool
}

// WindowInfo describes a desktop window (including occluded background windows).
type WindowInfo struct {
	WindowID int
	Title    string
	BundleID string
	PID      int
	X        float64
	Y        float64
	Width    float64
	Height   float64
	OnScreen bool
}

// Controller drives macOS desktop applications with a background-first pipeline
// that avoids stealing the user's cursor or active window focus by default.
//
//mygo:native
type Controller interface {
	// CheckPermissions reports Screen Recording and Accessibility TCC states.
	CheckPermissions() (PermissionStatus, error)
	// RequestPermissions prompts for the requested macOS TCC permissions.
	RequestPermissions(screen, accessibility bool) (PermissionStatus, error)
	// ListApps lists running regular GUI applications.
	ListApps() ([]AppInfo, error)
	// ListWindows lists normal windows (including background/occluded ones).
	ListWindows(bundleID string) ([]WindowInfo, error)
	// UITree reads a compact AXUIElement accessibility tree for bundleID in
	// the background and caches stable refs (ax1, ax2, ...) for actions.
	UITree(bundleID string, maxDepth int) (string, error)
	// Screenshot captures a background window of bundleID (or windowID) as PNG.
	Screenshot(bundleID string, windowID int, maxWidth int) ([]byte, error)
	// PerformAction executes an AXUIElement action (e.g. AXPress) on a cached
	// ref completely in the background without moving the cursor or stealing focus.
	PerformAction(bundleID, ref, action string) error
	// SetValue writes text directly into a control's AXValue in the background.
	SetValue(bundleID, ref, value string) error
	// Click delivers a mouse click via CGEvent.postToPid (background) by default,
	// or with automatic focus/cursor restore when allowForeground is true.
	Click(bundleID string, windowID int, x, y float64, button string, clicks int, allowForeground bool) error
	// TypeText delivers Unicode text via CGEvent.postToPid by default.
	TypeText(bundleID, text string, allowForeground bool) error
	// PressKey delivers a key or modifier combo via CGEvent.postToPid by default.
	PressKey(bundleID, combo string, allowForeground bool) error
	// Scroll delivers a scroll wheel event via CGEvent.postToPid by default.
	Scroll(bundleID string, x, y, dx, dy float64, allowForeground bool) error
	// SetStopHandler registers the callback invoked when the user clicks Stop
	// on the floating non-activating status HUD.
	SetStopHandler(onStop func()) error
	// ShowStatusHUD shows or updates a Codex-style floating non-activating status
	// pill at the top of the screen without stealing focus.
	ShowStatusHUD(title, subtitle string) error
	// HideStatusHUD dismisses the floating status pill and virtual cursor overlay.
	HideStatusHUD() error
	// ShowVirtualCursor glides a click-through virtual pointer to screen point (x, y)
	// with an optional tag and click ripple, never moving the user's real cursor.
	ShowVirtualCursor(x, y float64, label string, ripple bool) error
}

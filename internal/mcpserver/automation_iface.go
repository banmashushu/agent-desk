package mcpserver

import "context"

// SessionPolicy describes which optional automation tools a session may see
// and invoke on the current request.
type SessionPolicy struct {
	PlanMode           bool
	PlanToolEnabled    bool
	BrowserEnabled     bool
	BrowserAllowEvalJS bool
	ComputerEnabled    bool
}

// BrowserTab describes a Chrome tab visible over CDP.
type BrowserTab struct {
	TargetID string `json:"target_id"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Current  bool   `json:"current,omitempty"`
}

// BrowserSnapshot is a compact accessibility-tree snapshot of a tab.
type BrowserSnapshot struct {
	TargetID string `json:"target_id"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Tree     string `json:"tree"`
}

// BrowserController drives Chrome in the background over CDP without stealing
// the user's cursor or active window focus.
type BrowserController interface {
	ListTabs(ctx context.Context, sessionID string) ([]BrowserTab, error)
	NewTab(ctx context.Context, sessionID, rawURL string) (BrowserTab, error)
	SelectTab(ctx context.Context, sessionID, targetID string) (BrowserTab, error)
	Navigate(ctx context.Context, sessionID, rawURL string) (BrowserTab, error)
	Snapshot(ctx context.Context, sessionID string) (BrowserSnapshot, error)
	Screenshot(ctx context.Context, sessionID string, fullPage bool) ([]byte, string, error)
	Click(ctx context.Context, sessionID, ref string) (string, error)
	Type(ctx context.Context, sessionID, ref, text string, submit bool) (string, error)
	PressKey(ctx context.Context, sessionID, key string) (string, error)
	Scroll(ctx context.Context, sessionID string, dx, dy float64) (string, error)
	ConsoleAndNetwork(ctx context.Context, sessionID string, limit int) (string, error)
	EvalJS(ctx context.Context, sessionID, expression string) (string, error)
}

// DesktopApp describes a running desktop GUI application.
type DesktopApp struct {
	Name     string `json:"name"`
	BundleID string `json:"bundle_id"`
	PID      int    `json:"pid"`
	Active   bool   `json:"active,omitempty"`
}

// DesktopWindow describes a window owned by a desktop application.
type DesktopWindow struct {
	WindowID int     `json:"window_id"`
	Title    string  `json:"title"`
	BundleID string  `json:"bundle_id"`
	PID      int     `json:"pid"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Width    float64 `json:"width"`
	Height   float64 `json:"height"`
	OnScreen bool    `json:"on_screen"`
}

// ComputerController drives desktop apps using a background-first pipeline:
// Tier 1 AXUIElement semantic actions, Tier 2 PID-targeted CGEvent delivery,
// and optional Tier 3 foreground fallback with automatic focus/cursor restore.
type ComputerController interface {
	ListApps(ctx context.Context, sessionID string) ([]DesktopApp, error)
	ListWindows(ctx context.Context, sessionID, bundleID string) ([]DesktopWindow, error)
	UITree(ctx context.Context, sessionID, bundleID string, maxDepth int) (string, error)
	Screenshot(ctx context.Context, sessionID, bundleID string, windowID int) ([]byte, string, error)
	PerformAction(ctx context.Context, sessionID, bundleID, ref, action string) (string, error)
	SetValue(ctx context.Context, sessionID, bundleID, ref, value string) (string, error)
	Click(ctx context.Context, sessionID, bundleID string, windowID int, x, y float64, button string, clicks int, allowForeground bool) (string, error)
	TypeText(ctx context.Context, sessionID, bundleID, text string, allowForeground bool) (string, error)
	PressKey(ctx context.Context, sessionID, bundleID, combo string, allowForeground bool) (string, error)
	Scroll(ctx context.Context, sessionID, bundleID string, x, y, dx, dy float64, allowForeground bool) (string, error)
}

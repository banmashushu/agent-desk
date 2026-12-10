// Package computeruse wraps the native macOS background-first desktop controller
// with Bundle ID governance, zero-focus-steal enforcement, and an emergency stop
// breaker.
package computeruse

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"agent-desk/internal/config"
	"agent-desk/internal/mcpserver"
	nativecu "agent-desk/modules/computeruse"
)

const activePillHold = 6 * time.Second

// StatusUpdate reports live Computer Use activity to the desktop titlebar.
type StatusUpdate struct {
	Active    bool
	SessionID string
	BundleID  string
}

// Manager implements mcpserver.ComputerController.
type Manager struct {
	settings func() config.ComputerUseSettings
	logger   *slog.Logger
	onStatus func(StatusUpdate)

	mu            sync.Mutex
	ctrl          nativecu.Controller
	initAttempted bool
	initErr       error
	stopped       bool
	active        bool
	activeSession string
	activeBundle  string
	idleTimer     *time.Timer
}

// NewManager creates a Computer Use manager backed by the native module.
func NewManager(settings func() config.ComputerUseSettings, logger *slog.Logger, onStatus func(StatusUpdate)) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{
		settings: settings,
		logger:   logger,
		onStatus: onStatus,
	}
}

// NewManagerWithController creates a Manager using a supplied controller (for tests).
func NewManagerWithController(ctrl nativecu.Controller, settings func() config.ComputerUseSettings, onStatus func(StatusUpdate)) *Manager {
	return &Manager{
		settings:      settings,
		logger:        slog.Default(),
		onStatus:      onStatus,
		ctrl:          ctrl,
		initAttempted: true,
	}
}

func (m *Manager) controller() (nativecu.Controller, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctrl != nil {
		return m.ctrl, nil
	}
	if m.initAttempted {
		return nil, m.initErr
	}
	m.initAttempted = true
	c, err := nativecu.NewController()
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			m.initErr = errors.New("computeruse: native desktop control is currently supported on macOS only")
		} else {
			m.initErr = err
		}
		return nil, m.initErr
	}
	m.ctrl = c
	return c, nil
}

// CheckPermissions reports macOS TCC Screen Recording and Accessibility states.
func (m *Manager) CheckPermissions() (nativecu.PermissionStatus, error) {
	c, err := m.controller()
	if err != nil {
		return nativecu.PermissionStatus{}, err
	}
	return c.CheckPermissions()
}

// RequestPermissions triggers macOS TCC prompts / System Settings panes.
func (m *Manager) RequestPermissions(screen, accessibility bool) (nativecu.PermissionStatus, error) {
	c, err := m.controller()
	if err != nil {
		return nativecu.PermissionStatus{}, err
	}
	return c.RequestPermissions(screen, accessibility)
}

// SetStopHandler registers the callback invoked when the user clicks Stop on
// the floating macOS status HUD.
func (m *Manager) SetStopHandler(onStop func()) {
	c, err := m.controller()
	if err != nil {
		return
	}
	_ = c.SetStopHandler(onStop)
}

// ShowHUD shows or updates the non-activating floating top status pill.
func (m *Manager) ShowHUD(title, subtitle string) {
	c, err := m.controller()
	if err != nil {
		return
	}
	_ = c.ShowStatusHUD(title, subtitle)
}

// HideHUD dismisses the floating status pill and virtual pointer overlay.
func (m *Manager) HideHUD() {
	c, err := m.controller()
	if err != nil {
		return
	}
	_ = c.HideStatusHUD()
}

// ShowVirtualCursor glides the click-through virtual pointer to screen (x, y).
func (m *Manager) ShowVirtualCursor(x, y float64, label string, ripple bool) {
	c, err := m.controller()
	if err != nil {
		return
	}
	_ = c.ShowVirtualCursor(x, y, label, ripple)
}

// IsActive reports whether Computer Use currently holds the active indicator.
func (m *Manager) IsActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

// EmergencyStop trips the breaker immediately, clears the active banner, and
// returns the sessionID that was last controlling the desktop (if any).
func (m *Manager) EmergencyStop() string {
	m.mu.Lock()
	m.stopped = true
	sid := m.activeSession
	wasActive := m.active
	m.active = false
	m.activeSession = ""
	m.activeBundle = ""
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	cb := m.onStatus
	m.mu.Unlock()

	m.HideHUD()
	if wasActive && cb != nil {
		cb(StatusUpdate{Active: false})
	}
	return sid
}

// ClearEmergencyStop resets the breaker (e.g. when the user sends a new turn).
func (m *Manager) ClearEmergencyStop() {
	m.mu.Lock()
	m.stopped = false
	m.mu.Unlock()
}

func (m *Manager) checkNotStopped() error {
	m.mu.Lock()
	stopped := m.stopped
	m.mu.Unlock()
	if stopped {
		return errors.New("computeruse: halted by user emergency stop; wait for the user's next instruction")
	}
	return nil
}

func (m *Manager) beginAction(sessionID, bundleID, actionDesc string) (nativecu.Controller, config.ComputerUseSettings, error) {
	cfg := m.settings()
	if err := CheckBundleID(bundleID, cfg); err != nil {
		return nil, cfg, err
	}
	if err := m.checkNotStopped(); err != nil {
		return nil, cfg, err
	}

	c, err := m.controller()
	if err != nil {
		return nil, cfg, err
	}
	m.markActive(sessionID, bundleID, actionDesc)
	return c, cfg, nil
}

func (m *Manager) markActive(sessionID, bundleID, actionDesc string) {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	m.active = true
	m.activeSession = sessionID
	m.activeBundle = bundleID
	if m.idleTimer != nil {
		m.idleTimer.Stop()
	}
	m.idleTimer = time.AfterFunc(activePillHold, func() {
		m.mu.Lock()
		if !m.active {
			m.mu.Unlock()
			return
		}
		m.active = false
		m.activeSession = ""
		m.activeBundle = ""
		m.idleTimer = nil
		cb := m.onStatus
		m.mu.Unlock()
		m.HideHUD()
		if cb != nil {
			cb(StatusUpdate{Active: false})
		}
	})
	cb := m.onStatus
	m.mu.Unlock()
	m.ShowHUD("Agent 正在后台操作 "+shortBundleName(bundleID), actionDesc)
	if cb != nil {
		cb(StatusUpdate{Active: true, SessionID: sessionID, BundleID: bundleID})
	}
}

func shortBundleName(bundleID string) string {
	if bundleID == "" {
		return "桌面应用"
	}
	for i := len(bundleID) - 1; i >= 0; i-- {
		if bundleID[i] == '.' && i+1 < len(bundleID) {
			return bundleID[i+1:]
		}
	}
	return bundleID
}

func (m *Manager) ListApps(_ context.Context, _ string) ([]mcpserver.DesktopApp, error) {
	if err := m.checkNotStopped(); err != nil {
		return nil, err
	}
	c, err := m.controller()
	if err != nil {
		return nil, err
	}
	apps, err := c.ListApps()
	if err != nil {
		return nil, err
	}
	cfg := m.settings()
	out := make([]mcpserver.DesktopApp, 0, len(apps))
	for _, a := range apps {
		if CheckBundleID(a.BundleID, cfg) != nil {
			continue
		}
		out = append(out, mcpserver.DesktopApp{
			Name:     a.Name,
			BundleID: a.BundleID,
			PID:      a.PID,
			Active:   a.Active,
		})
	}
	return out, nil
}

func (m *Manager) ListWindows(_ context.Context, _ string, bundleID string) ([]mcpserver.DesktopWindow, error) {
	if err := m.checkNotStopped(); err != nil {
		return nil, err
	}
	cfg := m.settings()
	if bundleID != "" {
		if err := CheckBundleID(bundleID, cfg); err != nil {
			return nil, err
		}
	}
	c, err := m.controller()
	if err != nil {
		return nil, err
	}
	wins, err := c.ListWindows(bundleID)
	if err != nil {
		return nil, err
	}
	out := make([]mcpserver.DesktopWindow, 0, len(wins))
	for _, w := range wins {
		if CheckBundleID(w.BundleID, cfg) != nil {
			continue
		}
		out = append(out, mcpserver.DesktopWindow{
			WindowID: w.WindowID,
			Title:    w.Title,
			BundleID: w.BundleID,
			PID:      w.PID,
			X:        w.X,
			Y:        w.Y,
			Width:    w.Width,
			Height:   w.Height,
			OnScreen: w.OnScreen,
		})
	}
	return out, nil
}

func (m *Manager) UITree(_ context.Context, sessionID string, bundleID string, maxDepth int) (string, error) {
	if err := m.checkNotStopped(); err != nil {
		return "", err
	}
	cfg := m.settings()
	if err := CheckBundleID(bundleID, cfg); err != nil {
		return "", err
	}
	c, err := m.controller()
	if err != nil {
		return "", err
	}
	m.markActive(sessionID, bundleID, "读取界面结构")
	return c.UITree(bundleID, maxDepth)
}

func (m *Manager) Screenshot(_ context.Context, sessionID string, bundleID string, windowID int) ([]byte, string, error) {
	if err := m.checkNotStopped(); err != nil {
		return nil, "", err
	}
	cfg := m.settings()
	if err := CheckBundleID(bundleID, cfg); err != nil {
		return nil, "", err
	}
	c, err := m.controller()
	if err != nil {
		return nil, "", err
	}
	if err := verifyWindowOwnership(c, bundleID, windowID); err != nil {
		return nil, "", err
	}
	m.markActive(sessionID, bundleID, "后台截屏查看")
	pngBytes, err := c.Screenshot(bundleID, windowID, 1280)
	if err != nil {
		return nil, "", err
	}
	return pngBytes, fmt.Sprintf("Background window screenshot of %s (window=%d)", bundleID, windowID), nil
}

func (m *Manager) PerformAction(_ context.Context, sessionID, bundleID, ref, action string) (string, error) {
	if action == "" {
		action = "AXPress"
	}
	c, _, err := m.beginAction(sessionID, bundleID, action+" · "+ref)
	if err != nil {
		return "", err
	}
	if err := c.PerformAction(bundleID, ref, action); err != nil {
		return "", err
	}
	return fmt.Sprintf("Performed background %s on %s in %s (zero focus steal).", action, ref, bundleID), nil
}

func (m *Manager) SetValue(_ context.Context, sessionID, bundleID, ref, value string) (string, error) {
	c, _, err := m.beginAction(sessionID, bundleID, "写入内容 · "+ref)
	if err != nil {
		return "", err
	}
	if err := c.SetValue(bundleID, ref, value); err != nil {
		return "", err
	}
	return fmt.Sprintf("Set value on %s in %s in background (zero focus steal).", ref, bundleID), nil
}

func (m *Manager) Click(_ context.Context, sessionID, bundleID string, windowID int, x, y float64, button string, clicks int, allowForeground bool) (string, error) {
	// Policy first, then window ownership, and only then mark activity, so a
	// refused click never shows the HUD.
	if err := CheckBundleID(bundleID, m.settings()); err != nil {
		return "", err
	}
	if windowID > 0 {
		vc, err := m.controller()
		if err != nil {
			return "", err
		}
		if err := verifyWindowOwnership(vc, bundleID, windowID); err != nil {
			return "", err
		}
	}
	c, cfg, err := m.beginAction(sessionID, bundleID, fmt.Sprintf("后台点击 (%.0f, %.0f)", x, y))
	if err != nil {
		return "", err
	}
	fg := allowForeground && cfg.AllowForegroundTakeover
	if err := c.Click(bundleID, windowID, x, y, button, clicks, fg); err != nil {
		return "", err
	}
	mode := "background PID"
	if fg {
		mode = "foreground fallback with auto-restore"
	}
	return fmt.Sprintf("Clicked %s at (%.0f, %.0f) via %s.", bundleID, x, y, mode), nil
}

func (m *Manager) TypeText(_ context.Context, sessionID, bundleID, text string, allowForeground bool) (string, error) {
	c, cfg, err := m.beginAction(sessionID, bundleID, "后台输入文本")
	if err != nil {
		return "", err
	}
	fg := allowForeground && cfg.AllowForegroundTakeover
	if err := c.TypeText(bundleID, text, fg); err != nil {
		return "", err
	}
	return fmt.Sprintf("Typed %d chars to %s in background.", len([]rune(text)), bundleID), nil
}

func (m *Manager) PressKey(_ context.Context, sessionID, bundleID, combo string, allowForeground bool) (string, error) {
	c, cfg, err := m.beginAction(sessionID, bundleID, "按键 · "+combo)
	if err != nil {
		return "", err
	}
	fg := allowForeground && cfg.AllowForegroundTakeover
	if err := c.PressKey(bundleID, combo, fg); err != nil {
		return "", err
	}
	return fmt.Sprintf("Sent key %q to %s in background.", combo, bundleID), nil
}

func (m *Manager) Scroll(_ context.Context, sessionID, bundleID string, x, y, dx, dy float64, allowForeground bool) (string, error) {
	c, cfg, err := m.beginAction(sessionID, bundleID, "后台滚动")
	if err != nil {
		return "", err
	}
	fg := allowForeground && cfg.AllowForegroundTakeover
	if err := c.Scroll(bundleID, x, y, dx, dy, fg); err != nil {
		return "", err
	}
	return fmt.Sprintf("Scrolled %s by (%.0f, %.0f) in background.", bundleID, dx, dy), nil
}

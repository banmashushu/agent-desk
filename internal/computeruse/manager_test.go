package computeruse

import (
	"context"
	"strings"
	"testing"

	"agent-desk/internal/config"
	nativecu "agent-desk/modules/computeruse"
)

type fakeNativeController struct {
	lastForeground bool
	lastAction     string
	lastValue      string
	hudShown       int
	hudHidden      int
	windows        []nativecu.WindowInfo
	shotCalls      int
	clickCalls     int
}

func (f *fakeNativeController) CheckPermissions() (nativecu.PermissionStatus, error) {
	return nativecu.PermissionStatus{ScreenRecording: true, Accessibility: true}, nil
}
func (f *fakeNativeController) RequestPermissions(bool, bool) (nativecu.PermissionStatus, error) {
	return nativecu.PermissionStatus{ScreenRecording: true, Accessibility: true}, nil
}
func (f *fakeNativeController) ListApps() ([]nativecu.AppInfo, error) {
	return []nativecu.AppInfo{
		{Name: "Notes", BundleID: "com.apple.Notes", PID: 10},
		{Name: "1Password", BundleID: "com.1password.1password", PID: 11},
	}, nil
}
func (f *fakeNativeController) ListWindows(string) ([]nativecu.WindowInfo, error) {
	if f.windows != nil {
		return f.windows, nil
	}
	return []nativecu.WindowInfo{{WindowID: 1, BundleID: "com.apple.Notes", PID: 10, Title: "Note"}}, nil
}
func (f *fakeNativeController) UITree(string, int) (string, error) {
	return `[ax1] AXButton "New Note"`, nil
}
func (f *fakeNativeController) Screenshot(string, int, int) ([]byte, error) {
	f.shotCalls++
	return []byte("png"), nil
}
func (f *fakeNativeController) PerformAction(_, ref, action string) error {
	f.lastAction = ref + ":" + action
	return nil
}
func (f *fakeNativeController) SetValue(_, ref, value string) error {
	f.lastValue = ref + "=" + value
	return nil
}
func (f *fakeNativeController) Click(_ string, _ int, _, _ float64, _ string, _ int, fg bool) error {
	f.clickCalls++
	f.lastForeground = fg
	return nil
}
func (f *fakeNativeController) TypeText(_, _ string, fg bool) error {
	f.lastForeground = fg
	return nil
}
func (f *fakeNativeController) PressKey(_, _ string, fg bool) error {
	f.lastForeground = fg
	return nil
}
func (f *fakeNativeController) Scroll(_ string, _, _, _, _ float64, fg bool) error {
	f.lastForeground = fg
	return nil
}
func (f *fakeNativeController) SetStopHandler(func()) error { return nil }
func (f *fakeNativeController) ShowStatusHUD(string, string) error {
	f.hudShown++
	return nil
}
func (f *fakeNativeController) HideStatusHUD() error {
	f.hudHidden++
	return nil
}
func (f *fakeNativeController) ShowVirtualCursor(float64, float64, string, bool) error { return nil }

func TestPolicyAndBackgroundFirstEnforcement(t *testing.T) {
	fake := &fakeNativeController{}
	cfg := config.DefaultComputerUse()
	cfg.Enabled = true
	var updates []StatusUpdate
	mgr := NewManagerWithController(fake, func() config.ComputerUseSettings { return cfg }, func(u StatusUpdate) {
		updates = append(updates, u)
	})

	ctx := context.Background()
	// 1. Default denylist hides 1Password from ListApps and blocks actions.
	apps, err := mgr.ListApps(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 || apps[0].BundleID != "com.apple.Notes" {
		t.Fatalf("expected 1Password filtered out, got %+v", apps)
	}
	if _, err := mgr.PerformAction(ctx, "s1", "com.1password.1password", "ax1", "AXPress"); err == nil {
		t.Fatalf("expected 1Password action to be blocked")
	}

	// 2. Tier 1 AX action works completely in background.
	if _, err := mgr.PerformAction(ctx, "s1", "com.apple.Notes", "ax1", "AXPress"); err != nil {
		t.Fatalf("PerformAction: %v", err)
	}
	if fake.lastAction != "ax1:AXPress" {
		t.Fatalf("unexpected lastAction %q", fake.lastAction)
	}

	// 3. Even when caller requests allowForeground=true, setting AllowForegroundTakeover=false forces background mode!
	if _, err := mgr.Click(ctx, "s1", "com.apple.Notes", 0, 100, 200, "left", 1, true); err != nil {
		t.Fatalf("Click: %v", err)
	}
	if fake.lastForeground {
		t.Fatalf("AllowForegroundTakeover=false must prevent foreground takeover")
	}

	// 4. EmergencyStop returns active session and blocks further actions until cleared.
	stoppedSession := mgr.EmergencyStop()
	if stoppedSession != "s1" {
		t.Fatalf("expected EmergencyStop to return session s1, got %q", stoppedSession)
	}
	if _, err := mgr.SetValue(ctx, "s1", "com.apple.Notes", "ax2", "hello"); err == nil || !strings.Contains(err.Error(), "emergency stop") {
		t.Fatalf("expected emergency stop error, got %v", err)
	}
	mgr.ClearEmergencyStop()
	if _, err := mgr.SetValue(ctx, "s1", "com.apple.Notes", "ax2", "hello"); err != nil {
		t.Fatalf("SetValue after ClearEmergencyStop: %v", err)
	}
	if len(updates) < 2 || !updates[0].Active || updates[len(updates)-1].Active != true {
		t.Fatalf("expected status updates, got %+v", updates)
	}
	if fake.hudShown == 0 || fake.hudHidden == 0 {
		t.Fatalf("expected floating HUD shown and hidden on emergency stop, got shown=%d hidden=%d", fake.hudShown, fake.hudHidden)
	}
}

package computeruse

import (
	"context"
	"strings"
	"testing"

	"agent-desk/internal/config"
	nativecu "agent-desk/modules/computeruse"
)

// Synthetic window metadata only: no real windows are listed or captured.
func newWindowTestManager(wins []nativecu.WindowInfo, mutate func(*config.ComputerUseSettings)) (*Manager, *fakeNativeController) {
	fake := &fakeNativeController{windows: wins}
	cfg := config.DefaultComputerUse()
	cfg.Enabled = true
	if mutate != nil {
		mutate(&cfg)
	}
	return NewManagerWithController(fake, func() config.ComputerUseSettings { return cfg }, nil), fake
}

func syntheticWindows() []nativecu.WindowInfo {
	return []nativecu.WindowInfo{
		{WindowID: 101, BundleID: "com.example.Editor", PID: 501, Title: "Doc"},
		{WindowID: 202, BundleID: "com.example.Vault", PID: 502, Title: "Secrets"},
		{WindowID: 303, BundleID: "", PID: 0, Title: "orphan"},
	}
}

func TestScreenshotAcceptsOwnedAndDefaultWindow(t *testing.T) {
	mgr, fake := newWindowTestManager(syntheticWindows(), nil)
	ctx := context.Background()
	if _, _, err := mgr.Screenshot(ctx, "s1", "com.example.Editor", 101); err != nil {
		t.Fatalf("owned window must be captured: %v", err)
	}
	// Bundle IDs compare case-insensitively, matching CheckBundleID.
	if _, _, err := mgr.Screenshot(ctx, "s1", "COM.EXAMPLE.EDITOR", 101); err != nil {
		t.Fatalf("case-insensitive owner match: %v", err)
	}
	if _, _, err := mgr.Screenshot(ctx, "s1", "com.example.Editor", 0); err != nil {
		t.Fatalf("default window (0) must still be delegated to native resolver: %v", err)
	}
	if fake.shotCalls != 3 {
		t.Fatalf("expected 3 native captures, got %d", fake.shotCalls)
	}
}

func TestScreenshotRejectsForeignClosedOrUnattributedWindow(t *testing.T) {
	cases := []struct {
		name     string
		windowID int
		want     string
	}{
		{"window of another app", 202, "belongs to"},
		{"closed window", 999, "not owned by"},
		{"unattributable owner", 303, "no attributable owner"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mgr, fake := newWindowTestManager(syntheticWindows(), nil)
			_, _, err := mgr.Screenshot(context.Background(), "s1", "com.example.Editor", tc.windowID)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q error, got %v", tc.want, err)
			}
			if fake.shotCalls != 0 {
				t.Fatalf("native capture must not run for a rejected window")
			}
			if mgr.IsActive() {
				t.Fatalf("rejected screenshot must not mark computer use active")
			}
		})
	}
}

func TestScreenshotKeepsDenyAndAllowListSemantics(t *testing.T) {
	// Denylisted app is refused before window metadata is even consulted.
	mgr, fake := newWindowTestManager(syntheticWindows(), func(c *config.ComputerUseSettings) {
		c.DeniedBundleIDs = "com.example.vault"
	})
	if _, _, err := mgr.Screenshot(context.Background(), "s1", "com.example.Vault", 202); err == nil {
		t.Fatalf("denylisted app must stay blocked")
	}
	// Allowlisted app with its own window: allowed.
	mgr2, _ := newWindowTestManager(syntheticWindows(), func(c *config.ComputerUseSettings) {
		c.AllowedBundleIDs = "com.example.editor"
	})
	if _, _, err := mgr2.Screenshot(context.Background(), "s1", "com.example.Editor", 101); err != nil {
		t.Fatalf("allowlisted app window: %v", err)
	}
	// Allowlisted bundle naming a window of a non-allowlisted app: refused.
	if _, _, err := mgr2.Screenshot(context.Background(), "s1", "com.example.Editor", 202); err == nil {
		t.Fatalf("window owned by a non-allowlisted app must be refused")
	}
	if fake.shotCalls != 0 {
		t.Fatalf("no capture expected for denylisted app")
	}
}

func TestClickRejectsWindowOfAnotherApp(t *testing.T) {
	mgr, fake := newWindowTestManager(syntheticWindows(), nil)
	ctx := context.Background()
	if _, err := mgr.Click(ctx, "s1", "com.example.Editor", 202, 1, 1, "left", 1, false); err == nil {
		t.Fatalf("click with another app's window id must be refused")
	}
	if fake.clickCalls != 0 {
		t.Fatalf("native click must not run for a foreign window")
	}
	if mgr.IsActive() {
		t.Fatalf("a refused click must not mark computer use active")
	}
	if _, err := mgr.Click(ctx, "s1", "com.example.Editor", 101, 1, 1, "left", 1, false); err != nil {
		t.Fatalf("click on owned window: %v", err)
	}
	if _, err := mgr.Click(ctx, "s1", "com.example.Editor", 0, 1, 1, "left", 1, false); err != nil {
		t.Fatalf("click without window id: %v", err)
	}
}

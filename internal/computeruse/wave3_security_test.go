package computeruse

import (
	"context"
	"strings"
	"testing"

	"agent-desk/internal/config"
)

func TestEmergencyStopBlocksReadOnlyToolsAndNeverRelightsHUD(t *testing.T) {
	fake := &fakeNativeController{}
	cfg := config.DefaultComputerUse()
	cfg.Enabled = true
	mgr := NewManagerWithController(fake, func() config.ComputerUseSettings { return cfg }, nil)

	ctx := context.Background()
	mgr.EmergencyStop()

	if _, err := mgr.ListApps(ctx, "s1"); err == nil || !strings.Contains(err.Error(), "emergency stop") {
		t.Fatalf("ListApps after EmergencyStop: err=%v, want emergency stop", err)
	}
	if _, err := mgr.ListWindows(ctx, "s1", "com.apple.Notes"); err == nil || !strings.Contains(err.Error(), "emergency stop") {
		t.Fatalf("ListWindows after EmergencyStop: err=%v, want emergency stop", err)
	}
	if _, err := mgr.UITree(ctx, "s1", "com.apple.Notes", 4); err == nil || !strings.Contains(err.Error(), "emergency stop") {
		t.Fatalf("UITree after EmergencyStop: err=%v, want emergency stop", err)
	}
	if _, _, err := mgr.Screenshot(ctx, "s1", "com.apple.Notes", 1); err == nil || !strings.Contains(err.Error(), "emergency stop") {
		t.Fatalf("Screenshot after EmergencyStop: err=%v, want emergency stop", err)
	}
	if fake.hudShown != 0 || fake.shotCalls != 0 || mgr.IsActive() {
		t.Fatalf("read-only tools must not re-light HUD or capture during emergency stop: hudShown=%d shotCalls=%d active=%v",
			fake.hudShown, fake.shotCalls, mgr.IsActive())
	}

	mgr.ClearEmergencyStop()
	if apps, err := mgr.ListApps(ctx, "s1"); err != nil || len(apps) == 0 {
		t.Fatalf("ListApps after ClearEmergencyStop = (%+v, %v)", apps, err)
	}
	if _, err := mgr.UITree(ctx, "s1", "com.apple.Notes", 4); err != nil {
		t.Fatalf("UITree after ClearEmergencyStop: %v", err)
	}
	if _, _, err := mgr.Screenshot(ctx, "s1", "com.apple.Notes", 1); err != nil {
		t.Fatalf("Screenshot after ClearEmergencyStop: %v", err)
	}
}

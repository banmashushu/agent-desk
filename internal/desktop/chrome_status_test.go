package desktop

import "testing"

func TestChromeIdleKeepsGlobalIndicatorsWhileAnotherSessionDrives(t *testing.T) {
	// A finished while B still drives another tab: only A's preview goes.
	if fx := chromeIdleEffectsFor("task-B", false); fx.hideHUD || fx.clearControl {
		t.Fatalf("B is still active: HUD and emergency stop must stay, got %+v", fx)
	}
	// Computer Use still running keeps the shared indicators too.
	if fx := chromeIdleEffectsFor("", true); fx.hideHUD || fx.clearControl {
		t.Fatalf("Computer Use active: keep indicators, got %+v", fx)
	}
}

func TestChromeIdleClearsGlobalIndicatorsWhenNothingRemains(t *testing.T) {
	fx := chromeIdleEffectsFor("", false)
	if !fx.hideHUD || !fx.clearControl {
		t.Fatalf("no activity left: HUD and emergency stop must clear, got %+v", fx)
	}
}

package desktop

import (
	"testing"

	"agent-desk/internal/chromeuse"
)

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

func gateResult(g *chromeSeqGate, seq uint64, sid string) (global, session bool) {
	g.apply(seq, sid, func(gl, se bool) { global, session = gl, se })
	return
}

// Late updates must not overwrite newer state: neither the global indicators
// (a late idle after a newer activity) nor a session's preview.
func TestChromeSeqGateDropsLateUpdates(t *testing.T) {
	var g chromeSeqGate
	if gl, se := gateResult(&g, 5, "task-B"); !gl || !se {
		t.Fatal("first update applies")
	}
	// An older idle for A arrives late: too old for the global indicators,
	// still the newest news about A's own preview.
	if gl, se := gateResult(&g, 4, "task-A"); gl || !se {
		t.Fatalf("late A update: global=%v session=%v", gl, se)
	}
	// An even older A frame after that is dropped entirely.
	if gl, se := gateResult(&g, 3, "task-A"); gl || se {
		t.Fatalf("stale A frame must be dropped: global=%v session=%v", gl, se)
	}
	// Unordered (seq 0) decisions taken from live state always apply.
	if gl, se := gateResult(&g, 0, "task-A"); !gl || !se {
		t.Fatal("seq 0 always applies")
	}
	if gl, _ := gateResult(&g, 6, "task-B"); !gl {
		t.Fatal("newer update applies")
	}
}

func TestChromeReleasePlanKeepsBusyAndCarriesGenerations(t *testing.T) {
	bound := []chromeuse.SessionBinding{
		{SessionID: "busy", Gen: 3},
		{SessionID: "done", Gen: 7},
		{SessionID: "closed", Gen: 9}, // removed session: absent from busy
	}
	plan := chromeReleasePlan(bound, map[string]bool{"busy": true})
	if len(plan) != 2 || plan[0] != bound[1] || plan[1] != bound[2] {
		t.Fatalf("plan %+v", plan)
	}
}

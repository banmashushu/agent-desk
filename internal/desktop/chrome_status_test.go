package desktop

import (
	"testing"

	"agent-desk/internal/chromeuse"
	"agent-desk/internal/view"
)

// fakeHUD and fakeUI record the state the consumers leave behind.
type fakeHUD struct {
	shown    bool
	subtitle string
}

func (h *fakeHUD) ShowHUD(_, subtitle string) { h.shown, h.subtitle = true, subtitle }
func (h *fakeHUD) HideHUD()                   { h.shown, h.subtitle = false, "" }

type fakeUI struct {
	control  bool
	previews map[string]string // session -> "active" | "idle"
}

func (u *fakeUI) SetComputerControlActive(active bool, _ string) { u.control = active }

func (u *fakeUI) UpdateChromePreview(f view.ChromeLiveFrame) {
	if u.previews == nil {
		u.previews = map[string]string{}
	}
	switch {
	case f.Active:
		u.previews[f.SessionID] = "active"
	case f.Released:
		delete(u.previews, f.SessionID)
	default:
		if _, ok := u.previews[f.SessionID]; ok {
			u.previews[f.SessionID] = "idle"
		}
	}
}

// consumers mirrors the shell: HUD and window each behind their own gate.
type consumers struct {
	hudGate, uiGate chromeSeqGate
	hud             fakeHUD
	ui              fakeUI
	computerActive  bool
}

func (c *consumers) deliver(u chromeuse.StatusUpdate) {
	consumeChromeHUD(&c.hudGate, &c.hud, u, c.computerActive)
	consumeChromeUI(&c.uiGate, &c.ui, u, c.computerActive)
}

func activeA(seq uint64) chromeuse.StatusUpdate {
	return chromeuse.StatusUpdate{Active: true, SessionID: "task-A", ActiveSession: "task-A", ActiveLabel: "a.example.invalid · 点击", Host: "a.example.invalid", Action: "点击", Seq: seq}
}

// A's Active(n) is delivered after B's release(n+1) that names A as still
// active: the newer snapshot alone must show A's HUD and emergency stop.
func TestNewerSnapshotRestoresActiveIndicatorsWhenOlderActiveArrivesLate(t *testing.T) {
	var c consumers // HUD and titlebar start off
	c.deliver(chromeuse.StatusUpdate{Released: true, SessionID: "task-B", ActiveSession: "task-A", ActiveLabel: "a.example.invalid · 点击", Seq: 6})
	c.deliver(activeA(5)) // late
	if !c.hud.shown || c.hud.subtitle != "a.example.invalid · 点击" {
		t.Fatalf("HUD must show A's activity, got %+v", c.hud)
	}
	if !c.ui.control {
		t.Fatal("titlebar emergency stop must be shown while A runs")
	}
	if c.ui.previews["task-A"] != "active" {
		t.Fatalf("A's own preview still applies in A's order, got %v", c.ui.previews)
	}
	if _, ok := c.ui.previews["task-B"]; ok {
		t.Fatal("B's preview is released")
	}
}

// When nothing is left, the newest update clears, and an older Active that
// arrives afterwards cannot turn the indicators back on.
func TestNewerIdleClearsAndLateActiveCannotRevive(t *testing.T) {
	var c consumers
	c.deliver(activeA(1))
	c.deliver(chromeuse.StatusUpdate{SessionID: "task-A", Released: true, Seq: 3})
	c.deliver(activeA(2)) // late frame of the finished turn
	if c.hud.shown || c.ui.control {
		t.Fatalf("indicators must stay off: hud=%+v control=%v", c.hud, c.ui.control)
	}
	if _, ok := c.ui.previews["task-A"]; ok {
		t.Fatal("a late frame must not revive A's released preview")
	}
}

// Another session's release keeps the indicators of the one still running.
func TestReleaseOfOneSessionKeepsOthersIndicators(t *testing.T) {
	var c consumers
	c.deliver(activeA(1))
	c.deliver(chromeuse.StatusUpdate{Active: true, SessionID: "task-B", ActiveSession: "task-B", ActiveLabel: "b · 输入", Seq: 2})
	c.deliver(chromeuse.StatusUpdate{Released: true, SessionID: "task-B", ActiveSession: "task-A", ActiveLabel: "a.example.invalid · 点击", Seq: 3})
	if !c.hud.shown || !c.ui.control || c.hud.subtitle != "a.example.invalid · 点击" {
		t.Fatalf("A still runs: hud=%+v control=%v", c.hud, c.ui.control)
	}
	c.deliver(chromeuse.StatusUpdate{SessionID: "task-A", Seq: 4}) // A's hold expires
	if c.hud.shown || c.ui.control {
		t.Fatal("nothing left: indicators clear")
	}
	if c.ui.previews["task-A"] != "idle" {
		t.Fatalf("A's preview goes idle, got %v", c.ui.previews)
	}
}

// With Computer Use still active, Chrome going idle leaves its HUD/pill.
func TestChromeIdleLeavesComputerUseIndicators(t *testing.T) {
	c := consumers{computerActive: true}
	c.hud.shown, c.ui.control = true, true // Computer Use's own indicators
	c.deliver(chromeuse.StatusUpdate{SessionID: "task-A", Released: true, Seq: 1})
	if !c.hud.shown || !c.ui.control {
		t.Fatal("Computer Use's indicators must stay")
	}
}

// A cancel's sequenced release removes the session's preview, unless a
// newer frame of the same session (the user continued it) already arrived.
func TestLateCancelKeepsNewerSameSessionFrame(t *testing.T) {
	var c consumers
	c.deliver(activeA(4))
	cancel := chromeuse.StatusUpdate{Released: true, SessionID: "task-A", Seq: 5}
	c.deliver(activeA(7)) // newer frame of A's next turn arrives first
	c.deliver(cancel)     // the old cancel's cleanup arrives late
	if c.ui.previews["task-A"] != "active" {
		t.Fatalf("late cancel removed A's newer frame: %v", c.ui.previews)
	}
	if !c.hud.shown || !c.ui.control {
		t.Fatal("A's newer activity keeps the shared indicators")
	}
}

func TestCancelWithoutNewerFrameClearsPreview(t *testing.T) {
	var c consumers
	c.deliver(activeA(4))
	c.deliver(chromeuse.StatusUpdate{Released: true, SessionID: "task-A", Seq: 5})
	if _, ok := c.ui.previews["task-A"]; ok {
		t.Fatal("cancel must clear A's preview")
	}
	if c.hud.shown || c.ui.control {
		t.Fatal("nothing left active")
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

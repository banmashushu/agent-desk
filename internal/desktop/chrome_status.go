package desktop

import (
	"sync"

	"agent-desk/internal/chromeuse"
	"agent-desk/internal/view"
)

// The shared Chrome indicators (floating HUD, titlebar control pill with
// the emergency stop) are applied from each update's own snapshot of what is
// still running (ActiveSession / ActiveLabel), not as a delta. With the
// sequence gate keeping only the newest update, whichever update is newest
// therefore yields the right indicators on its own, even if an older one
// (say A's Active) arrives after a newer one (B's release naming A as still
// active). Each session's preview follows that session's own order.

const chromeHUDTitle = "Agent 正在后台操作 Chrome"

// chromeHUD is the floating status HUD (computeruse.Manager).
type chromeHUD interface {
	ShowHUD(title, subtitle string)
	HideHUD()
}

// chromeUI is the window state (view.Model), updated on the main thread.
type chromeUI interface {
	SetComputerControlActive(active bool, bundleID string)
	UpdateChromePreview(frame view.ChromeLiveFrame)
}

func chromeFrame(u chromeuse.StatusUpdate) view.ChromeLiveFrame {
	if u.Active {
		return view.ChromeLiveFrame{
			Active:    true,
			SessionID: u.SessionID,
			Title:     u.Title,
			Host:      u.Host,
			Action:    u.Action,
			ViaBridge: u.ViaBridge,
			PNG:       u.PreviewPNG,
		}
	}
	return view.ChromeLiveFrame{Active: false, Released: u.Released, SessionID: u.SessionID}
}

// consumeChromeHUD applies the newest update's snapshot to the HUD. When
// Chrome has nothing running but Computer Use is active, the HUD is Computer
// Use's and is left alone.
func consumeChromeHUD(g *chromeSeqGate, hud chromeHUD, u chromeuse.StatusUpdate, computerActive bool) {
	g.apply(u.Seq, u.SessionID, func(global, _ bool) {
		if !global {
			return
		}
		switch {
		case u.ActiveSession != "":
			hud.ShowHUD(chromeHUDTitle, u.ActiveLabel)
		case !computerActive:
			hud.HideHUD()
		}
	})
}

// consumeChromeUI applies the newest update's snapshot to the titlebar
// control pill and the update to its session's preview (in that session's
// order). Run it on the main thread.
func consumeChromeUI(g *chromeSeqGate, ui chromeUI, u chromeuse.StatusUpdate, computerActive bool) {
	g.apply(u.Seq, u.SessionID, func(global, session bool) {
		if global {
			switch {
			case u.ActiveSession != "":
				ui.SetComputerControlActive(true, "Chrome")
			case !computerActive:
				ui.SetComputerControlActive(false, "")
			}
		}
		if session {
			ui.UpdateChromePreview(chromeFrame(u))
		}
	})
}

// releaseChromePreview drops one session's preview (its tab was canceled);
// the shared indicators follow the manager's own status updates.
func releaseChromePreview(g *chromeSeqGate, ui chromeUI, sessionID string) {
	g.apply(0, sessionID, func(_, session bool) {
		if session {
			ui.UpdateChromePreview(view.ChromeLiveFrame{Active: false, Released: true, SessionID: sessionID})
		}
	})
}

// chromeSeqGate drops Chrome status updates older than ones already applied.
// Updates are produced in order (StatusUpdate.Seq) but their callbacks and
// window updates may run out of order; without the gate a late "idle" could
// hide indicators a newer activity turned on, or a late frame could revive a
// released preview. Global indicators follow the newest update overall, a
// session's preview the newest update of that session. Seq 0 (no ordering
// known) always applies.
type chromeSeqGate struct {
	mu      sync.Mutex
	global  uint64
	session map[string]uint64
}

// apply runs fn under the gate with whether the update may change the global
// indicators and its session's preview.
func (g *chromeSeqGate) apply(seq uint64, sessionID string, fn func(global, session bool)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if seq == 0 {
		fn(true, true)
		return
	}
	global := seq > g.global
	if global {
		g.global = seq
	}
	if g.session == nil {
		g.session = map[string]uint64{}
	}
	session := seq > g.session[sessionID]
	if session {
		g.session[sessionID] = seq
	}
	fn(global, session)
}

// chromeReleasePlan picks, from a Chrome binding snapshot taken before the
// session snapshot, the sessions whose turn is over (not busy, or gone).
// Each is released with its snapshot generation, so a session that started a
// new turn and used Chrome after the snapshot is left alone.
func chromeReleasePlan(bound []chromeuse.SessionBinding, busy map[string]bool) []chromeuse.SessionBinding {
	var out []chromeuse.SessionBinding
	for _, b := range bound {
		if !busy[b.SessionID] {
			out = append(out, b)
		}
	}
	return out
}

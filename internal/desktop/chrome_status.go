package desktop

import (
	"sync"

	"agent-desk/internal/chromeuse"
)

// chromeIdleEffects says which global indicators a non-active Chrome status
// update (a session going idle, released or canceled) may clear. The update
// always clears its own session's live preview; the global HUD and the
// titlebar control / emergency-stop pill are shared, so they stay while
// another session still drives Chrome (stillActive != "") or Computer Use is
// active, and are cleared only when nothing is left running.
type chromeIdleEffects struct {
	hideHUD      bool
	clearControl bool
}

func chromeIdleEffectsFor(stillActive string, computerActive bool) chromeIdleEffects {
	if stillActive != "" || computerActive {
		return chromeIdleEffects{}
	}
	return chromeIdleEffects{hideHUD: true, clearControl: true}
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

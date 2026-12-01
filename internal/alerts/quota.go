package alerts

import (
	"fmt"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
)

const (
	// QuotaThreshold is the share of a window's quota worth a warning.
	QuotaThreshold = 90
	// quotaRearm is how far a window's use must fall before it may warn
	// again without a new period, as after a reset card; a share that
	// hovers at the threshold never does.
	quotaRearm = QuotaThreshold - 20
	// newPeriod is how much later a window must end to count as a new
	// period: the sources of one window round its end differently.
	newPeriod = time.Hour
)

// QuotaAlert is a quota window that crossed the threshold.
type QuotaAlert struct {
	// ID is the same for the same window until it starts over.
	ID       string
	Provider agent.Provider
	Window   quota.Window
}

// QuotaWatcher warns once a window per period: when its use first reaches
// the threshold, and again only in a new period or after it fell well
// under. It is not safe for concurrent use.
type QuotaWatcher struct {
	// primed are the agents whose quota was read once; warned is when the
	// period each window warned in ends, by window.
	primed map[agent.Provider]bool
	warned map[string]time.Time
}

// Look returns the windows that reached the threshold since the last
// look. An agent's first read only remembers, so a window already over it
// at start is no news.
func (w *QuotaWatcher) Look(snaps []quota.Snapshot) []QuotaAlert {
	if w.primed == nil {
		w.primed, w.warned = map[agent.Provider]bool{}, map[string]time.Time{}
	}
	var out []QuotaAlert
	for _, s := range snaps {
		if !s.Available {
			continue
		}
		for _, win := range s.PrimaryWindows() {
			if a, ok := w.lookAt(s.Provider, win); ok && w.primed[s.Provider] {
				out = append(out, a)
			}
		}
		w.primed[s.Provider] = true
	}
	return out
}

// lookAt notes a window's use, and reports whether it is news. A window
// missing from a look keeps what it warned of.
func (w *QuotaWatcher) lookAt(p agent.Provider, win quota.Window) (QuotaAlert, bool) {
	key := fmt.Sprintf("quota/%s/%d/%s", p, win.Kind, win.Label)
	ends, warned := w.warned[key]
	switch {
	case win.UsedPercent < quotaRearm:
		delete(w.warned, key)
		return QuotaAlert{}, false
	case win.UsedPercent < QuotaThreshold:
		return QuotaAlert{}, false
	case warned && !win.ResetsAt.After(ends.Add(newPeriod)):
		return QuotaAlert{}, false
	}
	w.warned[key] = win.ResetsAt
	return QuotaAlert{ID: fmt.Sprintf("%s/%d", key, win.ResetsAt.Unix()), Provider: p, Window: win}, true
}

package desktop

import (
	"sync"

	"github.com/egoist/mygo"
)

const sleepGuardReason = "agent-desk agents working"

// sleepGuard holds a macOS idle-sleep assertion via mygo.Power.KeepAwake while
// at least one agent session is actively working, and releases it as soon as
// all agents finish or the app quits.
//
// KeepAwake and its release run on the main thread and wait for it, and the
// quit callback that calls close runs there too: so neither is ever called
// with mu held. One caller at a time (the applier) makes the assertion match
// what is wanted, outside the lock, and loops until nothing changed meanwhile.
type sleepGuard struct {
	busy func() int
	// keepAwake takes the assertion; tests replace it.
	keepAwake func(reason string) (release func())

	mu       sync.Mutex
	release  func() // the assertion held, nil when none
	want     bool   // whether one should be held
	closed   bool   // the app quits: none is held from now on
	applying bool   // a caller is making the assertion match want
}

func newSleepGuard(busy func() int) *sleepGuard {
	return &sleepGuard{busy: busy, keepAwake: func(reason string) func() {
		return mygo.Power.KeepAwake(reason, false)
	}}
}

func (g *sleepGuard) sync() {
	active := g.busy != nil && g.busy() > 0
	g.mu.Lock()
	g.want = active
	if g.applying {
		// The applier sees the new want before it stops.
		g.mu.Unlock()
		return
	}
	g.applying = true
	g.mu.Unlock()
	g.apply()
}

// apply takes or releases the assertion, outside the lock, until it matches
// want; the caller has set applying.
func (g *sleepGuard) apply() {
	g.mu.Lock()
	for {
		want := g.want && !g.closed
		switch {
		case want && g.release == nil:
			g.mu.Unlock()
			rel := g.keepAwake(sleepGuardReason)
			g.mu.Lock()
			g.release = rel
		case !want && g.release != nil:
			rel := g.release
			g.release = nil
			g.mu.Unlock()
			rel()
			g.mu.Lock()
		default:
			g.applying = false
			g.mu.Unlock()
			return
		}
	}
}

// close releases the assertion and keeps any from being taken later. It
// does not wait for a KeepAwake under way, which may be waiting for the
// main thread close runs on: its applier releases what it gets.
func (g *sleepGuard) close() {
	g.mu.Lock()
	g.closed = true
	if g.applying {
		g.mu.Unlock()
		return
	}
	rel := g.release
	g.release = nil
	g.mu.Unlock()
	if rel != nil {
		rel()
	}
}

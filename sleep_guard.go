package main

import (
	"sync"

	"github.com/egoist/mygo"
)

// sleepGuard holds a macOS idle-sleep assertion via mygo.Power.KeepAwake while
// at least one agent session is actively working, and releases it as soon as
// all agents finish or the app quits.
type sleepGuard struct {
	busy func() int

	mu      sync.Mutex
	release func()
}

func newSleepGuard(busy func() int) *sleepGuard {
	return &sleepGuard{busy: busy}
}

func (g *sleepGuard) sync() {
	active := g.busy != nil && g.busy() > 0
	g.mu.Lock()
	defer g.mu.Unlock()
	if active && g.release == nil {
		g.release = mygo.Power.KeepAwake("agent-desk agents working", false)
	} else if !active && g.release != nil {
		rel := g.release
		g.release = nil
		rel()
	}
}

func (g *sleepGuard) close() {
	g.mu.Lock()
	rel := g.release
	g.release = nil
	g.mu.Unlock()
	if rel != nil {
		rel()
	}
}

package view

import (
	"sync"
	"time"
)

// coalesceDelay is about two frames: a streamed reply's changes are drawn
// together rather than one frame each.
const coalesceDelay = 33 * time.Millisecond

// coalescer turns bursts of change notices into one flush.
type coalescer struct {
	after func(time.Duration, func())
	flush func()

	mu        sync.Mutex
	scheduled bool
}

// poke schedules a flush unless one is already waiting. It may run on any
// goroutine and never blocks.
func (k *coalescer) poke() {
	k.mu.Lock()
	if k.scheduled {
		k.mu.Unlock()
		return
	}
	k.scheduled = true
	k.mu.Unlock()
	k.after(coalesceDelay, func() {
		k.mu.Lock()
		k.scheduled = false
		k.mu.Unlock()
		k.flush()
	})
}

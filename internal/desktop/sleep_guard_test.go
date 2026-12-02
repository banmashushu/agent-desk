package desktop

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakePower stands in for mygo.Power: KeepAwake waits for the "main thread"
// (gate) when gated, as the real one waits for the main thread to run it.
type fakePower struct {
	gate     chan struct{}
	entered  chan struct{}
	acquired atomic.Int32
	released atomic.Int32
}

func (p *fakePower) keepAwake(string) func() {
	if p.entered != nil {
		p.entered <- struct{}{}
	}
	if p.gate != nil {
		<-p.gate
	}
	p.acquired.Add(1)
	var once sync.Once
	return func() { once.Do(func() { p.released.Add(1) }) }
}

func (p *fakePower) held() int32 { return p.acquired.Load() - p.released.Load() }

func TestSleepGuardHoldsWhileBusyAndReleasesWhenIdle(t *testing.T) {
	p := &fakePower{}
	var busy atomic.Int32
	g := newSleepGuard(func() int { return int(busy.Load()) })
	g.keepAwake = p.keepAwake
	g.sync()
	if p.acquired.Load() != 0 {
		t.Fatal("held while idle")
	}
	busy.Store(2)
	g.sync()
	g.sync()
	if p.acquired.Load() != 1 || p.held() != 1 {
		t.Fatalf("acquired %d, held %d", p.acquired.Load(), p.held())
	}
	busy.Store(0)
	g.sync()
	if p.held() != 0 {
		t.Fatalf("held %d after idle", p.held())
	}
	busy.Store(1)
	g.sync()
	g.close()
	if p.held() != 0 {
		t.Fatalf("held %d after close", p.held())
	}
	g.sync()
	if p.held() != 0 || p.acquired.Load() != 2 {
		t.Fatalf("acquired again after close: acquired %d, held %d", p.acquired.Load(), p.held())
	}
}

// close runs on the main thread, which KeepAwake waits for: close must not
// wait for a sync that is inside KeepAwake, and the assertion that sync gets
// afterwards must still be released.
func TestSleepGuardCloseDoesNotWaitForKeepAwake(t *testing.T) {
	p := &fakePower{gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	g := newSleepGuard(func() int { return 1 })
	g.keepAwake = p.keepAwake
	synced := make(chan struct{})
	go func() {
		g.sync()
		close(synced)
	}()
	<-p.entered // sync is inside KeepAwake, waiting for the main thread

	closed := make(chan struct{})
	go func() {
		g.close() // the main thread, quitting
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("close waits for KeepAwake, which waits for the main thread: deadlock")
	}
	close(p.gate) // the main thread is free again
	select {
	case <-synced:
	case <-time.After(2 * time.Second):
		t.Fatal("sync did not finish")
	}
	if p.acquired.Load() != 1 || p.held() != 0 {
		t.Fatalf("an assertion got after close was kept: acquired %d, held %d", p.acquired.Load(), p.held())
	}
}

// Concurrent syncs never hold more than one assertion, and none is left once
// the work is over.
func TestSleepGuardConcurrentSyncsHoldAtMostOne(t *testing.T) {
	p := &fakePower{}
	var busy atomic.Int32
	g := newSleepGuard(func() int { return int(busy.Load()) })
	g.keepAwake = p.keepAwake
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			busy.Store(int32(i % 2))
			g.sync()
			if h := p.held(); h > 1 {
				t.Errorf("held %d at once", h)
			}
		}(i)
	}
	wg.Wait()
	busy.Store(0)
	g.sync()
	if p.held() != 0 {
		t.Fatalf("held %d when idle", p.held())
	}
}

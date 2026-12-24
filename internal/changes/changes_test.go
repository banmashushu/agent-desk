package changes

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
)

type fakeLister struct {
	mu    sync.Mutex
	calls []string
	err   error
	gate  chan struct{}
}

func (f *fakeLister) Changes(ctx context.Context, dir, base string) (gitx.Changes, error) {
	f.mu.Lock()
	f.calls = append(f.calls, dir+"@"+base)
	gate, err := f.gate, f.err
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return gitx.Changes{}, ctx.Err()
		}
	}
	if err != nil {
		return gitx.Changes{}, err
	}
	return gitx.Changes{Files: []gitx.FileChange{{Path: "a.go", Status: "modified", Added: 2}}}, nil
}

func (f *fakeLister) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func waitState(t *testing.T, s *Source, snap agent.Snapshot, want State) Result {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if r := s.Get(snap); r.State == want {
			return r
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("state never became %v", want)
	return Result{}
}

func TestChangesAreReadInTheBackgroundAndKept(t *testing.T) {
	l, clk := &fakeLister{}, &clock{t: time.Unix(1000, 0)}
	s := New(l, clk.now)
	notified := make(chan struct{}, 8)
	s.Subscribe(func() { notified <- struct{}{} })
	snap := agent.Snapshot{ID: "s1", Cwd: "/wt", Base: "abc1234", UpdatedAt: time.Unix(900, 0)}
	if r := s.Get(snap); r.State != Loading {
		t.Fatalf("first look = %+v", r)
	}
	r := waitState(t, s, snap, Ready)
	if len(r.Changes.Files) != 1 || l.calls[0] != "/wt@abc1234" {
		t.Fatalf("result = %+v, calls %v", r, l.calls)
	}
	<-notified
	s.Get(snap)
	if l.count() != 1 {
		t.Fatal("the same session state is not read again")
	}
	// A turn ended: read again, but not more often than the gap allows.
	snap.UpdatedAt = time.Unix(1001, 0)
	s.Get(snap)
	if l.count() != 1 {
		t.Fatal("too soon after the last read")
	}
	clk.add(3 * time.Second)
	s.Get(snap)
	waitFor(t, func() bool { return l.count() == 2 })
	clk.add(3 * time.Second)
	s.Refresh(snap)
	waitFor(t, func() bool { return l.count() == 3 })
}

func TestStatesOfTroubledReads(t *testing.T) {
	l := &fakeLister{err: gitx.ErrNotRepo}
	s := New(l, time.Now)
	snap := agent.Snapshot{ID: "s1", Cwd: "/tmp"}
	waitState(t, s, snap, NotRepo)
	l2 := &fakeLister{err: context.DeadlineExceeded}
	waitState(t, New(l2, time.Now), snap, Failed)
}

func TestOneReadAtATime(t *testing.T) {
	l := &fakeLister{gate: make(chan struct{})}
	s := New(l, time.Now)
	snap := agent.Snapshot{ID: "s1", Cwd: "/wt"}
	s.Get(snap)
	s.Refresh(snap)
	s.Refresh(snap)
	time.Sleep(20 * time.Millisecond)
	if l.count() != 1 {
		t.Fatalf("reads at once = %d", l.count())
	}
	close(l.gate)
	waitState(t, s, snap, Ready)
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition never held")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSourceBoundsCachedEntriesAndForget(t *testing.T) {
	l := &fakeLister{}
	clk := &clock{t: time.Unix(1000, 0)}
	s := New(l, clk.now)
	defer s.Close()

	total := maxCachedEntries + 8
	for i := 0; i < total; i++ {
		snap := agent.Snapshot{
			ID:        fmt.Sprintf("s-%02d", i),
			Cwd:       "/wt",
			UpdatedAt: clk.now(),
		}
		waitState(t, s, snap, Ready)
		clk.add(time.Second)
	}

	s.mu.Lock()
	gotLen := len(s.entries)
	_, hasOldest := s.entries["s-00"]
	_, hasNewest := s.entries[fmt.Sprintf("s-%02d", total-1)]
	s.mu.Unlock()

	if gotLen > maxCachedEntries {
		t.Fatalf("cached entries = %d, want <= %d", gotLen, maxCachedEntries)
	}
	if hasOldest {
		t.Fatal("expected oldest idle entry s-00 to be evicted")
	}
	if !hasNewest {
		t.Fatal("expected newest entry to remain cached")
	}

	newestID := fmt.Sprintf("s-%02d", total-1)
	s.Forget(newestID)
	s.mu.Lock()
	_, stillPresent := s.entries[newestID]
	s.mu.Unlock()
	if stillPresent {
		t.Fatalf("Forget(%q) did not remove cached entry", newestID)
	}
}

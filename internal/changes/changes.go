// Package changes keeps what each session changed in its folder, read with
// git in the background so the interface never waits on it.
package changes

import (
	"context"
	"errors"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/internal/notify"
)

const (
	// minGap is the least time between two reads of one session.
	minGap      = 2 * time.Second
	readTimeout = 30 * time.Second
)

// State is how far a session's changes are known.
type State int

const (
	Unknown State = iota
	Loading
	Ready
	// NotRepo means the session's folder is in no git repository.
	NotRepo
	Failed
)

// Result is a session's changes as far as they are known.
type Result struct {
	State   State
	Changes gitx.Changes
}

// Lister reads a checkout's changes since a commit; see gitx.Git.
type Lister interface {
	Changes(ctx context.Context, dir, base string) (gitx.Changes, error)
}

// Source reads and keeps sessions' changes.
type Source struct {
	list    Lister
	now     func() time.Time
	changes notify.Notifier

	mu      sync.Mutex
	entries map[string]*entry
}

type entry struct {
	res Result
	// stamp is the session state the last read was for; at is when it
	// was read.
	stamp, at time.Time
	fetching  bool
}

// New returns a Source reading with l.
func New(l Lister, now func() time.Time) *Source {
	if now == nil {
		now = time.Now
	}
	return &Source{list: l, now: now, entries: map[string]*entry{}}
}

// Get returns what is known of a session's changes, and starts reading
// them when the session moved on since the last read.
func (s *Source) Get(snap agent.Snapshot) Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entryLocked(snap.ID)
	if e.at.IsZero() || (e.stamp.Before(snap.UpdatedAt) && s.now().Sub(e.at) >= minGap) {
		s.startLocked(e, snap)
	}
	return e.res
}

// Refresh reads a session's changes again, unless a read is under way or
// one just finished.
func (s *Source) Refresh(snap agent.Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entryLocked(snap.ID)
	if e.at.IsZero() || s.now().Sub(e.at) >= minGap {
		s.startLocked(e, snap)
	}
}

// Subscribe calls fn after a read finishes; fn must not block.
func (s *Source) Subscribe(fn func()) (cancel func()) { return s.changes.Subscribe(fn) }

func (s *Source) entryLocked(id string) *entry {
	e, ok := s.entries[id]
	if !ok {
		e = &entry{res: Result{State: Loading}}
		s.entries[id] = e
	}
	return e
}

func (s *Source) startLocked(e *entry, snap agent.Snapshot) {
	if e.fetching {
		return
	}
	e.fetching = true
	e.stamp = snap.UpdatedAt
	if e.at.IsZero() {
		e.at = s.now() // a first read counts from its start
	}
	go s.read(e, snap)
}

func (s *Source) read(e *entry, snap agent.Snapshot) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	ch, err := s.list.Changes(ctx, snap.Cwd, snap.Base)
	res := Result{State: Ready, Changes: ch}
	switch {
	case errors.Is(err, gitx.ErrNotRepo):
		res = Result{State: NotRepo}
	case err != nil:
		res = Result{State: Failed}
	}
	s.mu.Lock()
	e.res, e.fetching, e.at = res, false, s.now()
	s.mu.Unlock()
	s.changes.Notify()
}

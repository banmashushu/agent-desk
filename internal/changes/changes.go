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
	// maxCachedEntries caps how many sessions keep cached diff patches in RAM.
	maxCachedEntries = 24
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
	list Lister
	now  func() time.Time
	// after runs a function after a delay, as time.AfterFunc does.
	after   func(time.Duration, func())
	changes notify.Notifier

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	cond    *sync.Cond
	entries map[string]*entry
	useSeq  uint64
	active  int
	closed  bool

	timersMu sync.Mutex
	timers   map[*time.Timer]struct{}
}

type entry struct {
	res Result
	// stamp is the session state the last read was for; at is when it
	// was read.
	stamp, at time.Time
	fetching  bool
	// owed is a refresh asked for too soon after a read, or during one,
	// to make once the gap is over; waiting is set while its timer runs.
	owed     *agent.Snapshot
	waiting  bool
	lastUsed uint64
}

// New returns a Source reading with l.
func New(l Lister, now func() time.Time) *Source {
	if now == nil {
		now = time.Now
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Source{
		list:    l,
		now:     now,
		ctx:     ctx,
		cancel:  cancel,
		entries: map[string]*entry{},
		timers:  map[*time.Timer]struct{}{},
	}
	s.after = func(d time.Duration, f func()) {
		s.timersMu.Lock()
		var t *time.Timer
		t = time.AfterFunc(d, func() {
			s.timersMu.Lock()
			delete(s.timers, t)
			s.timersMu.Unlock()
			f()
		})
		s.timers[t] = struct{}{}
		s.timersMu.Unlock()
	}
	return s
}

// Close stops all pending debounce timers, cancels any in-flight git reads,
// and waits for all background reader goroutines to exit.
func (s *Source) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	for _, e := range s.entries {
		e.owed = nil
		e.waiting = false
	}
	if s.cond == nil {
		s.cond = sync.NewCond(&s.mu)
	}
	cancel := s.cancel
	s.mu.Unlock()

	s.timersMu.Lock()
	for t := range s.timers {
		t.Stop()
		delete(s.timers, t)
	}
	s.timersMu.Unlock()

	if cancel != nil {
		cancel()
	}

	s.mu.Lock()
	for s.active > 0 {
		s.cond.Wait()
	}
	s.mu.Unlock()
}

// Get returns what is known of a session's changes, and starts reading
// them when the session moved on since the last read.
func (s *Source) Get(snap agent.Snapshot) Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entryLocked(snap.ID)
	if !s.closed && (e.at.IsZero() || (e.stamp.Before(snap.UpdatedAt) && s.now().Sub(e.at) >= minGap)) {
		s.startLocked(e, snap)
	}
	return e.res
}

// Refresh reads a session's changes again: at once, or, while a read is
// under way or one just finished, once the gap after it is over, so the
// last of a burst of saves is read.
func (s *Source) Refresh(snap agent.Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	e := s.entryLocked(snap.ID)
	wait := minGap - s.now().Sub(e.at)
	if e.at.IsZero() || (!e.fetching && wait <= 0) {
		s.startLocked(e, snap)
		return
	}
	e.owed = &snap
	if !e.fetching {
		s.payLaterLocked(e, wait) // a read in flight pays when it ends
	}
}

// payLaterLocked makes the owed read after wait, unless one is due already.
func (s *Source) payLaterLocked(e *entry, wait time.Duration) {
	if s.closed || e.waiting || e.owed == nil {
		return
	}
	e.waiting = true
	s.after(wait, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		e.waiting = false
		if s.closed {
			e.owed = nil
			return
		}
		if owed := e.owed; owed != nil && !e.fetching {
			e.owed = nil
			if s.entries[owed.ID] == e {
				s.startLocked(e, *owed)
			}
		}
	})
}

// Forget drops cached changes for sessionID (for example when a session is
// archived or deleted) so its diff patches can be reclaimed immediately.
func (s *Source) Forget(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.mu.Lock()
	if e, ok := s.entries[sessionID]; ok {
		e.owed = nil
		delete(s.entries, sessionID)
	}
	s.mu.Unlock()
}

// Subscribe calls fn after a read finishes; fn must not block.
func (s *Source) Subscribe(fn func()) (cancel func()) { return s.changes.Subscribe(fn) }

func (s *Source) entryLocked(id string) *entry {
	s.useSeq++
	e, ok := s.entries[id]
	if !ok {
		s.evictLocked(maxCachedEntries - 1)
		e = &entry{res: Result{State: Loading}}
		s.entries[id] = e
	}
	e.lastUsed = s.useSeq
	return e
}

// evictLocked drops the least-recently-used idle entries until at most limit
// entries remain (or no evictable idle entries are left).
func (s *Source) evictLocked(limit int) {
	for len(s.entries) > limit {
		var victimID string
		var victimSeq uint64
		found := false
		for id, e := range s.entries {
			if e.fetching || e.waiting || e.owed != nil {
				continue
			}
			if !found || e.lastUsed < victimSeq {
				victimID = id
				victimSeq = e.lastUsed
				found = true
			}
		}
		if !found {
			return
		}
		delete(s.entries, victimID)
	}
}

func (s *Source) startLocked(e *entry, snap agent.Snapshot) {
	if s.closed || e.fetching {
		return
	}
	e.fetching = true
	e.stamp = snap.UpdatedAt
	if e.at.IsZero() {
		e.at = s.now() // a first read counts from its start
	}
	s.active++
	parentCtx := s.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	go s.read(parentCtx, e, snap)
}

func (s *Source) read(parentCtx context.Context, e *entry, snap agent.Snapshot) {
	defer func() {
		s.mu.Lock()
		s.active--
		if s.active == 0 && s.cond != nil {
			s.cond.Broadcast()
		}
		s.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(parentCtx, readTimeout)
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
	closed := s.closed
	stillTracked := s.entries[snap.ID] == e
	if !closed && stillTracked {
		s.payLaterLocked(e, minGap)
	}
	if !closed && len(s.entries) > maxCachedEntries {
		s.evictLocked(maxCachedEntries)
	}
	s.mu.Unlock()
	if !closed {
		s.changes.Notify()
	}
}

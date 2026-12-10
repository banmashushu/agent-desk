package view

import "sync"

const maxRelayPending = 256

// mainRelay hands work from other goroutines to the window followed now.
// A window can close and another open while slow work runs; work posted
// with the post func captured at its start would go to the closed window,
// which drops it. The relay resolves the window when the work is done,
// and holds what comes while no window follows until the next one does.
type mainRelay struct {
	mu       sync.Mutex
	followed bool // true once any live window has ever followed
	turn     uint64
	post     func(func())
	pending  []func()
}

// follow makes post the window's post func. What waited for a window runs
// through it. The returned func lets go of it, unless another window
// followed since.
func (r *mainRelay) follow(post func(func())) (unfollow func()) {
	r.mu.Lock()
	r.followed = true
	r.turn++
	turn := r.turn
	r.post = post
	pending := r.pending
	r.pending = nil
	r.mu.Unlock()
	for _, f := range pending {
		post(f)
	}
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.turn == turn {
			r.post = nil
		}
	}
}

// isFollowed reports whether a live window has ever attached to this relay.
func (r *mainRelay) isFollowed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.followed
}

// tryRun posts f to the currently attached window if one is open, reporting
// whether it was dispatched. Unlike run, it never queues f behind a closed window.
func (r *mainRelay) tryRun(f func()) bool {
	r.mu.Lock()
	post := r.post
	r.mu.Unlock()
	if post == nil {
		return false
	}
	post(f)
	return true
}

// run posts f to the window followed now, or keeps it for the next one
// (bounded to maxRelayPending, dropping the oldest entry on overflow).
// It reports false when no window ever followed, so the caller falls back
// to its own way.
func (r *mainRelay) run(f func()) bool {
	r.mu.Lock()
	if !r.followed {
		r.mu.Unlock()
		return false
	}
	post := r.post
	if post == nil {
		if len(r.pending) >= maxRelayPending {
			copy(r.pending, r.pending[1:])
			r.pending[len(r.pending)-1] = f
		} else {
			r.pending = append(r.pending, f)
		}
		r.mu.Unlock()
		return true
	}
	r.mu.Unlock()
	post(f)
	return true
}

// toMain runs f on the main thread through the window followed now. Before
// any window follows, as in tests, it falls back to fallback, then to
// running f at once.
func (m *Model) toMain(fallback func(func()), f func()) {
	if m.relay.run(f) {
		return
	}
	if fallback != nil {
		fallback(f)
		return
	}
	f()
}

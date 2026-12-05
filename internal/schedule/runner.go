package schedule

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Dispatcher sends a scheduled prompt to a session. Returning isBusy=true defers
// the entry until the next tick instead of consuming it while the session works.
type Dispatcher func(entry Entry) (isBusy bool, err error)

// Runner polls Store and dispatches due entries in the background.
type Runner struct {
	store    *Store
	dispatch Dispatcher
	interval time.Duration
	now      func() time.Time
	logger   *slog.Logger

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// NewRunner creates a Runner that checks store every interval (default 5s).
func NewRunner(store *Store, dispatch Dispatcher, logger *slog.Logger) *Runner {
	if logger == nil {
		logger = slog.Default()
	}
	return &Runner{
		store:    store,
		dispatch: dispatch,
		interval: 5 * time.Second,
		now:      time.Now,
		logger:   logger,
	}
}

// Start runs the background polling loop until Stop is called.
func (r *Runner) Start(parent context.Context) {
	r.mu.Lock()
	if r.cancel != nil {
		r.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	r.cancel = cancel
	r.done = done
	r.mu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(r.interval)
		defer ticker.Stop()
		r.Tick()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.Tick()
			}
		}
	}()
}

// Stop halts the background polling loop and waits for it to exit.
func (r *Runner) Stop() {
	r.mu.Lock()
	cancel, done := r.cancel, r.done
	r.cancel, r.done = nil, nil
	r.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// Tick checks for due entries and dispatches them once.
func (r *Runner) Tick() {
	if r == nil || r.store == nil || r.dispatch == nil {
		return
	}
	due := r.store.Due(r.now())
	for _, e := range due {
		busy, err := r.dispatch(e)
		if busy {
			continue
		}
		if err != nil {
			r.logger.Warn("dispatching scheduled entry failed", "id", e.ID, "session", e.SessionID, "error", err)
		}
		_ = r.store.Delete(e.ID)
	}
}

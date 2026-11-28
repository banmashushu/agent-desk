package session

import "sync"

// inbox is an actor's unbounded mailbox. Pushing never blocks, so drivers
// can report events from any goroutine, even while holding their own locks.
type inbox struct {
	mu     sync.Mutex
	msgs   []any
	closed bool
	wake   chan struct{}
}

func newInbox() *inbox { return &inbox{wake: make(chan struct{}, 1)} }

// push adds a message and reports whether the inbox still takes them.
func (q *inbox) push(msg any) bool {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false
	}
	q.msgs = append(q.msgs, msg)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return true
}

// drain takes every waiting message, oldest first.
func (q *inbox) drain() []any {
	q.mu.Lock()
	defer q.mu.Unlock()
	msgs := q.msgs
	q.msgs = nil
	return msgs
}

// close stops the inbox from taking messages; waiting ones stay drainable.
func (q *inbox) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
}

// holds reports whether a waiting message satisfies ok.
func (q *inbox) holds(ok func(any) bool) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, msg := range q.msgs {
		if ok(msg) {
			return true
		}
	}
	return false
}

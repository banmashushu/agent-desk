package app

import "sync"

// notifier calls subscribers when something changed. It is safe for
// concurrent use; subscribers run on the goroutine that notifies, outside
// the lock, and must not block.
type notifier struct {
	mu   sync.Mutex
	next int
	subs map[int]func()
}

// subscribe adds fn and returns a function that removes it. Calling the
// returned function more than once is harmless.
func (n *notifier) subscribe(fn func()) (cancel func()) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.subs == nil {
		n.subs = map[int]func(){}
	}
	id := n.next
	n.next++
	n.subs[id] = fn
	var once sync.Once
	return func() {
		once.Do(func() {
			n.mu.Lock()
			defer n.mu.Unlock()
			delete(n.subs, id)
		})
	}
}

// notify calls every subscriber.
func (n *notifier) notify() {
	n.mu.Lock()
	fns := make([]func(), 0, len(n.subs))
	for _, fn := range n.subs {
		fns = append(fns, fn)
	}
	n.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

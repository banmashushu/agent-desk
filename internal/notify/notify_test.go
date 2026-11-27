package notify

import (
	"sync"
	"testing"
)

func TestNotifyCallsEverySubscriberUntilCancelled(t *testing.T) {
	var n Notifier
	a, b := 0, 0
	cancelA := n.Subscribe(func() { a++ })
	n.Subscribe(func() { b++ })

	n.Notify()
	cancelA()
	cancelA()
	n.Notify()

	if a != 1 || b != 2 {
		t.Fatalf("a = %d, b = %d", a, b)
	}
}

func TestSubscriberMayUnsubscribeWhileNotified(t *testing.T) {
	var n Notifier
	var cancel func()
	calls := 0
	cancel = n.Subscribe(func() { calls++; cancel() })
	n.Notify()
	n.Notify()
	if calls != 1 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestConcurrentUse(t *testing.T) {
	var n Notifier
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); n.Subscribe(func() {})() }()
		go func() { defer wg.Done(); n.Notify() }()
	}
	wg.Wait()
}

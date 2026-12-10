package jsonrpc

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

func TestWriteTimeoutUnblocksAndClosesConn(t *testing.T) {
	// Neither end of the pipes is read, so writing to connW blocks until Close.
	connR, peerW := io.Pipe()
	peerR, connW := io.Pipe()
	t.Cleanup(func() {
		_ = peerW.Close()
		_ = peerR.Close()
	})

	c := New(pipePair{connR, connW}, Options{WriteTimeout: 50 * time.Millisecond})
	t.Cleanup(func() { _ = c.Close() })

	start := time.Now()
	err := c.Notify("stalled/notify", map[string]string{"k": "v"})
	elapsed := time.Since(start)
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("Notify err = %v, want wrapping ErrClosed", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Notify took %v, expected fast write timeout", elapsed)
	}
	select {
	case <-c.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Conn.Done() was not closed after write timeout")
	}
	if !errors.Is(c.Err(), ErrClosed) {
		t.Fatalf("Conn.Err() = %v, want wrapping ErrClosed", c.Err())
	}
}

func TestSetWriteTimeoutUnblocksConcurrentCallsUnderRace(t *testing.T) {
	connR, peerW := io.Pipe()
	peerR, connW := io.Pipe()
	t.Cleanup(func() {
		_ = peerW.Close()
		_ = peerR.Close()
	})

	c := New(pipePair{connR, connW}, Options{})
	c.SetWriteTimeout(40 * time.Millisecond)
	t.Cleanup(func() { _ = c.Close() })

	const callers = 4
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- c.Call(context.Background(), "stalled/call", nil, nil)
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("concurrent stalled Calls did not unblock")
	}
	close(errs)
	for err := range errs {
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("Call err = %v, want wrapping ErrClosed", err)
		}
	}
	select {
	case <-c.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Conn.Done() was not closed")
	}
}

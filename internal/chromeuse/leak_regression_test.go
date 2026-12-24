package chromeuse

import (
	"bufio"
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent-desk/internal/config"
)

type trackingConn struct {
	net.Conn
	closes atomic.Int32
}

func (c *trackingConn) Close() error {
	c.closes.Add(1)
	return c.Conn.Close()
}

func TestCDPConnReadLoopClosesUnderlyingConnOnRemoteCloseFrame(t *testing.T) {
	rawClient, server := net.Pipe()
	defer server.Close()
	client := &trackingConn{Conn: rawClient}
	c := &cdpConn{
		conn:    client,
		br:      bufio.NewReader(client),
		pending: map[int64]chan cdpResponse{},
		done:    make(chan struct{}),
	}
	go c.readLoop()

	// Server sends a clean RFC 6455 Close frame (opcode 0x8, unmasked, 0 payload).
	if _, err := server.Write([]byte{0x88, 0x00}); err != nil {
		t.Fatalf("write close frame: %v", err)
	}
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
		t.Fatal("cdpConn.readLoop did not exit on remote close frame")
	}
	if got := client.closes.Load(); got == 0 {
		t.Fatalf("cdpConn.readLoop did not close underlying net.Conn on remote close frame (closes=%d)", got)
	}
}

func TestBridgeConnReadLoopClosesUnderlyingConnAndUnregisters(t *testing.T) {
	rawServerSide, client := net.Pipe()
	defer client.Close()
	tracked := &trackingConn{Conn: rawServerSide}
	pairing := newBridgePairing("")
	srv := &bridgeServer{pairing: pairing}
	bc := &bridgeConn{
		conn:    tracked,
		br:      bufio.NewReader(tracked),
		pending: map[int64]chan bridgeResponse{},
		done:    make(chan struct{}),
	}
	srv.mu.Lock()
	srv.conn = bc
	srv.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		defer srv.unregister(bc)
		bc.readLoop()
	}()

	// Client sends a masked RFC 6455 Close frame (opcode 0x8, MASK=1, len=0, 4-byte mask).
	if _, err := client.Write([]byte{0x88, 0x80, 0x11, 0x22, 0x33, 0x44}); err != nil {
		t.Fatalf("write masked close frame: %v", err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("bridgeConn.readLoop did not exit on remote close frame")
	}
	if got := tracked.closes.Load(); got == 0 {
		t.Fatalf("bridgeConn.readLoop did not close underlying net.Conn (closes=%d)", got)
	}
	srv.mu.Lock()
	active := srv.conn
	srv.mu.Unlock()
	if active != nil {
		t.Fatal("bridgeServer.conn was not cleared after bridgeConn exited")
	}
}

func TestBridgeTargetLocksCleanedUpOnDetachReleaseAndClose(t *testing.T) {
	m := newFixtureManager(t)
	ext := attachFakeExtension(t, m, nil)
	selectTabs(t, m, "s1", "tab-1", "tab-2")

	// After SelectTab returns, ref-counted lock entries for tab-1 and tab-2 are already cleaned up.
	m.bridgeTargetLocksMu.Lock()
	nAfterSelect := len(m.bridgeTargetLocks)
	m.bridgeTargetLocksMu.Unlock()
	if nAfterSelect != 0 {
		t.Fatalf("expected 0 lingering bridgeTargetLocks after SelectTab, got %d", nAfterSelect)
	}

	m.handleBridgeDetach("tab-1", "target_closed")
	m.ReleaseSession("s1")
	_ = waitCalls(t, ext, "detach_tab", 1)

	m.bridgeTargetLocksMu.Lock()
	nAfterRelease := len(m.bridgeTargetLocks)
	m.bridgeTargetLocksMu.Unlock()
	if nAfterRelease != 0 {
		t.Fatalf("expected 0 lingering bridgeTargetLocks after ReleaseSession, got %d", nAfterRelease)
	}

	// Verify Close clears any idle entry as well.
	m.bridgeTargetLocksMu.Lock()
	if m.bridgeTargetLocks == nil {
		m.bridgeTargetLocks = map[string]*bridgeTargetLock{}
	}
	m.bridgeTargetLocks["stale-tab"] = &bridgeTargetLock{}
	m.bridgeTargetLocksMu.Unlock()

	m.Close()
	m.bridgeTargetLocksMu.Lock()
	nAfterClose := len(m.bridgeTargetLocks)
	m.bridgeTargetLocksMu.Unlock()
	if nAfterClose != 0 {
		t.Fatalf("expected 0 lingering bridgeTargetLocks after Close, got %d", nAfterClose)
	}
}

func TestEnsureConnConcurrentCallsShareSingleConn(t *testing.T) {
	mock := startMockCDP(t)
	cfg := config.DefaultBrowserUse()
	cfg.Enabled = true
	cfg.AutoLaunch = false
	cfg.CDPPort = mock.port

	m := &Manager{
		settings:        func() config.BrowserUseSettings { return cfg },
		profileDir:      t.TempDir(),
		activePortPaths: nil,
		sessions:        map[string]*tabState{},
		byCDP:           map[string]*tabState{},
		byBridgeTab:     map[string]*tabState{},
	}
	t.Cleanup(m.Close)

	const callers = 6
	conns := make([]*cdpConn, callers)
	errs := make([]error, callers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			c, _, err := m.ensureConn(context.Background())
			conns[idx] = c
			errs[idx] = err
		}(i)
	}
	close(start)
	wg.Wait()

	var winner *cdpConn
	for i := 0; i < callers; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d ensureConn error: %v", i, errs[i])
		}
		if conns[i] == nil || !conns[i].Alive() {
			t.Fatalf("caller %d got nil or dead conn", i)
		}
		if winner == nil {
			winner = conns[i]
		} else if conns[i] != winner {
			t.Fatalf("caller %d got different cdpConn than winner", i)
		}
	}
}

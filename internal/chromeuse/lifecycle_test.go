package chromeuse

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agent-desk/internal/config"
)

// Pure in-process fixtures: bridge connections run over net.Pipe with a
// synthetic extension; no port, browser, tab or real pairing file is used.

// pairFixture completes a pairing for instanceID and returns its generation
// and secret.
func pairFixture(t *testing.T, p *bridgePairing, instanceID string) (uint64, []byte) {
	t.Helper()
	shown, _, err := p.BeginPairing()
	if err != nil {
		t.Fatal(err)
	}
	code := strings.ReplaceAll(shown, "-", "")
	const ns, nc = "server-nonce-fixture-000000000001", "client-nonce-fixture-000000000001"
	wrapped, _, gen, err := p.completePairingGen(testExtOrigin, instanceID, ns, nc,
		bridgeMAC([]byte(code), "pair-client", testExtOrigin, instanceID, ns, nc))
	if err != nil {
		t.Fatalf("pair %s: %v", instanceID, err)
	}
	return gen, unwrapTestSecret(t, code, wrapped, testExtOrigin, instanceID, ns, nc)
}

// newDrainedConn is a bridgeConn whose peer discards everything (enough for
// registration and Close, which writes a close frame).
func newDrainedConn(t *testing.T, gen uint64) *bridgeConn {
	t.Helper()
	server, client := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, client) }()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	return &bridgeConn{
		conn:    server,
		br:      bufio.NewReader(server),
		pending: map[int64]chan bridgeResponse{},
		done:    make(chan struct{}),
		gen:     gen,
	}
}

func isClosed(c *bridgeConn) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func TestRegisterRefusesGenerationRevokedDuringHandshake(t *testing.T) {
	p := newBridgePairing("")
	gen, _ := pairFixture(t, p, testInstanceID)
	bc := newDrainedConn(t, gen)       // authenticated under gen...
	if err := p.Unpair(); err != nil { // ...then the user unpairs before registration
		t.Fatal(err)
	}
	b := &bridgeServer{pairing: p}
	if b.register(bc) {
		t.Fatalf("a handshake authorized before unpair must not become the peer")
	}
	if b.activeConn() != nil || b.Connected() {
		t.Fatalf("no active connection expected")
	}
}

func TestUnpairInvalidatesRegisteredConnBeforeClose(t *testing.T) {
	p := newBridgePairing("")
	gen, _ := pairFixture(t, p, testInstanceID)
	b := &bridgeServer{pairing: p}
	bc := newDrainedConn(t, gen)
	if !b.register(bc) || b.activeConn() != bc {
		t.Fatalf("authorized connection should register")
	}
	if err := p.Unpair(); err != nil {
		t.Fatal(err)
	}
	// Unusable as soon as the generation changes, even before it is closed.
	if b.activeConn() != nil {
		t.Fatalf("revoked connection must not be returned as active")
	}
	b.revokeStale()
	if !isClosed(bc) {
		t.Fatalf("revokeStale must close the revoked connection")
	}
}

func TestSameInstanceReconnectStaysValid(t *testing.T) {
	p := newBridgePairing("")
	gen, secret := pairFixture(t, p, testInstanceID)
	b := &bridgeServer{pairing: p}
	first := newDrainedConn(t, gen)
	if !b.register(first) {
		t.Fatal("first register")
	}
	const ns, nc = "server-nonce-fixture-000000000002", "client-nonce-fixture-000000000002"
	_, gen2, err := p.verifyAuthGen(testExtOrigin, testInstanceID, ns, nc, bridgeMAC(secret, "client", testExtOrigin, testInstanceID, ns, nc))
	if err != nil || gen2 != gen {
		t.Fatalf("reconnect auth: gen %d vs %d, %v", gen2, gen, err)
	}
	second := newDrainedConn(t, gen2)
	if !b.register(second) || b.activeConn() != second {
		t.Fatalf("ordinary reconnect must become the peer")
	}
	if !isClosed(first) {
		t.Fatalf("replaced connection must be closed")
	}
	b.revokeStale()
	if b.activeConn() != second {
		t.Fatalf("revokeStale must keep a current-generation connection")
	}
}

func TestLateRevokeKeepsNewerPairing(t *testing.T) {
	p := newBridgePairing("")
	b := &bridgeServer{pairing: p}
	genA, _ := pairFixture(t, p, testInstanceID)
	connA := newDrainedConn(t, genA)
	b.register(connA)
	_ = p.Unpair() // user revokes A...
	genB, _ := pairFixture(t, p, testInstance2)
	connB := newDrainedConn(t, genB) // ...and pairs B before A's revoke finished
	if !b.register(connB) {
		t.Fatalf("new pairing must register")
	}
	b.revokeStale() // the first UnpairBridge's revokeStale lands late
	if b.activeConn() != connB {
		t.Fatalf("a late revoke must not drop the newer pairing's connection")
	}
	// Pairing a different instance alone also invalidates the old one.
	staleA := newDrainedConn(t, genA)
	if b.register(staleA) {
		t.Fatalf("connection of a superseded pairing must not register")
	}
}

func TestUnpairAndPairKeepMemoryAndDiskConsistent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pairing.json")
	p := newBridgePairing(path)
	for i := 0; i < 40; i++ {
		shown, _, err := p.BeginPairing()
		if err != nil {
			t.Fatal(err)
		}
		code := strings.ReplaceAll(shown, "-", "")
		const ns, nc = "server-nonce-fixture-000000000003", "client-nonce-fixture-000000000003"
		mac := bridgeMAC([]byte(code), "pair-client", testExtOrigin, testInstanceID, ns, nc)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _ = p.Unpair() }()
		go func() { defer wg.Done(); _, _, _ = p.completePairing(testExtOrigin, testInstanceID, ns, nc, mac) }()
		wg.Wait()

		_, statErr := os.Stat(path)
		onDisk := statErr == nil
		if p.Paired() != onDisk {
			t.Fatalf("iteration %d: memory paired=%v but file present=%v", i, p.Paired(), onDisk)
		}
		if onDisk && !newBridgePairing(path).Paired() {
			t.Fatalf("iteration %d: stored pairing unreadable", i)
		}
	}
}

func TestManagerUnpairRevokesRegisteredBridge(t *testing.T) {
	m := newFixtureManager(t)
	gen, _ := pairFixture(t, m.pairing, testInstanceID)
	bc := newDrainedConn(t, gen)
	if !m.bridge.register(bc) || !m.BridgeConnected() {
		t.Fatal("register")
	}
	if err := m.UnpairBridge(); err != nil {
		t.Fatal(err)
	}
	if m.BridgeConnected() || !isClosed(bc) {
		t.Fatalf("after UnpairBridge returns the old connection must be gone")
	}
}

// newFixtureManager builds a Manager with memory-only pairing and a bridge
// server that has no listener.
func newFixtureManager(t *testing.T) *Manager {
	t.Helper()
	cfg := config.DefaultBrowserUse()
	cfg.Enabled = true
	cfg.AutoLaunch = false
	m := NewManager(func() config.BrowserUseSettings { return cfg }, nil)
	t.Cleanup(m.Close)
	m.mu.Lock()
	old := m.bridge
	m.pairing = newBridgePairing("")
	m.bridge = &bridgeServer{pairing: m.pairing, onEvent: m.handleBridgeEvent, onDetach: m.handleBridgeDetach}
	m.mu.Unlock()
	if old != nil {
		old.Close()
	}
	return m
}

// fakeExtension answers bridge requests over a net.Pipe and records actions.
type fakeExtension struct {
	mu      sync.Mutex
	actions []string
	// calls records "action:tabId" for requests that name a tab.
	calls []string
}

// callsOf returns the tab IDs of recorded calls of one action, in order.
func (f *fakeExtension) callsOf(action string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if a, tab, ok := strings.Cut(c, ":"); ok && a == action {
			out = append(out, tab)
		}
	}
	return out
}

func (f *fakeExtension) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, a := range f.actions {
		if a != "detach_all" { // EmergencyStop's async cleanup, not a session action
			out = append(out, a)
		}
	}
	return out
}

// attachFakeExtension registers a live bridge connection backed by a
// synthetic extension. onAction may run side effects before the reply.
func attachFakeExtension(t *testing.T, m *Manager, onAction func(action string)) *fakeExtension {
	t.Helper()
	var hook func(action, tab string) string
	if onAction != nil {
		hook = func(action, _ string) string {
			onAction(action)
			return ""
		}
	}
	return attachFakeExtensionFn(t, m, hook)
}

// attachFakeExtensionFn is attachFakeExtension whose hook sees the tab and
// may block or fail a request (a non-empty return is sent as the error).
// Requests are answered concurrently, like the real extension, so a blocked
// request does not hold up others.
func attachFakeExtensionFn(t *testing.T, m *Manager, hook func(action, tab string) string) *fakeExtension {
	t.Helper()
	gen, _ := pairFixture(t, m.pairing, testInstanceID)
	server, client := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	bc := &bridgeConn{
		conn:     server,
		br:       bufio.NewReader(server),
		pending:  map[int64]chan bridgeResponse{},
		done:     make(chan struct{}),
		onEvent:  m.handleBridgeEvent,
		onDetach: m.handleBridgeDetach,
		gen:      gen,
	}
	if !m.bridge.register(bc) {
		t.Fatal("register fake extension")
	}
	go bc.readLoop()
	f := &fakeExtension{}
	var writeMu sync.Mutex
	go func() {
		br := bufio.NewReader(client)
		for {
			op, payload, err := readServerFrameForTest(br)
			if err != nil || op == 0x8 {
				return
			}
			var req struct {
				ID     int64  `json:"id"`
				Action string `json:"action"`
				Params struct {
					TabID json.RawMessage `json:"tabId"`
				} `json:"params"`
			}
			if json.Unmarshal(payload, &req) != nil || req.ID == 0 {
				continue
			}
			f.mu.Lock()
			f.actions = append(f.actions, req.Action)
			if tab := strings.Trim(string(req.Params.TabID), `"`); tab != "" && tab != "null" {
				f.calls = append(f.calls, req.Action+":"+tab)
			}
			f.mu.Unlock()
			tab := strings.Trim(string(req.Params.TabID), `"`)
			id, action := req.ID, req.Action
			go func() {
				errMsg := ""
				if hook != nil {
					errMsg = hook(action, tab)
				}
				resp := map[string]any{"id": id}
				if errMsg != "" {
					resp["error"] = errMsg
				} else if action == "list_tabs" {
					resp["result"] = []bridgeTabInfo{{TargetID: "fixture-B", Title: "fixture", URL: "https://example.invalid/b"}}
				} else if action == "cdp_command" {
					resp["result"] = map[string]any{"result": map[string]any{"type": "string", "value": `{"title":"fixture","url":"https://example.invalid/"}`}}
				} else {
					resp["result"] = map[string]any{"ok": true}
				}
				b, _ := json.Marshal(resp)
				writeMu.Lock()
				defer writeMu.Unlock()
				_ = writeClientFrameForTest(client, b)
			}()
		}
	}()
	return f
}

func readServerFrameForTest(br *bufio.Reader) (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := uint64(hdr[1] & 0x7F)
	switch n {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		n = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		n = binary.BigEndian.Uint64(ext[:])
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(br, payload); err != nil {
		return 0, nil, err
	}
	return hdr[0] & 0x0F, payload, nil
}

// writeClientFrameForTest sends an unmasked text frame (the bridge accepts it).
func writeClientFrameForTest(w io.Writer, payload []byte) error {
	hdr := []byte{0x81}
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 0xFFFF:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(append(hdr, 127), ext[:]...)
	}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func addFixtureTabs(m *Manager) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for sid, tab := range map[string]string{"task-A": "fixture-A", "task-B": "fixture-B"} {
		st := &tabState{targetID: tab, viaBridge: true, refs: map[string]int{}}
		m.sessions[sid] = st
		m.byBridgeTab[tab] = st
	}
}

func TestCanceledSessionEveryEntryRefusedBeforeSideEffects(t *testing.T) {
	m := newFixtureManager(t)
	ext := attachFakeExtension(t, m, nil)
	addFixtureTabs(m)
	m.handleBridgeDetach("fixture-A", "canceled_by_user")

	ctx := context.Background()
	calls := map[string]func() error{
		"ListTabs":          func() error { _, err := m.ListTabs(ctx, "task-A"); return err },
		"SelectTab":         func() error { _, err := m.SelectTab(ctx, "task-A", "fixture-Z"); return err },
		"ConsoleAndNetwork": func() error { _, err := m.ConsoleAndNetwork(ctx, "task-A", 10); return err },
		"Snapshot":          func() error { _, err := m.Snapshot(ctx, "task-A"); return err },
		"Screenshot":        func() error { _, _, err := m.Screenshot(ctx, "task-A", false); return err },
		"NewTab":            func() error { _, err := m.NewTab(ctx, "task-A", "https://example.invalid/"); return err },
		"Navigate":          func() error { _, err := m.Navigate(ctx, "task-A", "https://example.invalid/"); return err },
		"Click":             func() error { _, err := m.Click(ctx, "task-A", "e1"); return err },
		"Type":              func() error { _, err := m.Type(ctx, "task-A", "e1", "x", false); return err },
		"PressKey":          func() error { _, err := m.PressKey(ctx, "task-A", "Enter"); return err },
		"Scroll":            func() error { _, err := m.Scroll(ctx, "task-A", 0, 10); return err },
		"EvalJS":            func() error { _, err := m.EvalJS(ctx, "task-A", "1"); return err },
	}
	for name, call := range calls {
		if err := call(); err == nil || !strings.Contains(err.Error(), "canceled") {
			t.Errorf("%s for canceled task-A: want stop error, got %v", name, err)
		}
	}
	if got := ext.seen(); len(got) != 0 {
		t.Fatalf("no bridge action may run for the canceled session, got %v", got)
	}

	// The other session is unaffected.
	tabs, err := m.ListTabs(ctx, "task-B")
	if err != nil || len(tabs) != 1 || !tabs[0].Current {
		t.Fatalf("task-B ListTabs: %v %+v", err, tabs)
	}
	if out, err := m.ConsoleAndNetwork(ctx, "task-B", 10); err != nil || out == "" {
		t.Fatalf("task-B ConsoleAndNetwork: %v", err)
	}

	// The global stop still blocks everyone, including task-B.
	m.EmergencyStop()
	if _, err := m.ListTabs(ctx, "task-B"); err == nil {
		t.Fatalf("global stop must block task-B too")
	}
	if got := ext.seen(); len(got) != 2 || got[0] != "list_tabs" || got[1] != "cdp_command" {
		t.Fatalf("only task-B's list_tabs and ConsoleAndNetwork origin check expected, got %v", got)
	}
}

func TestStopDuringSelectTabDoesNotRegisterOrPreview(t *testing.T) {
	m := newFixtureManager(t)
	var once sync.Once
	ext := attachFakeExtension(t, m, func(action string) {
		if action == "attach_tab" {
			// The user cancels task-A's existing tab while the attach is in flight.
			once.Do(func() { m.handleBridgeDetach("fixture-A", "canceled_by_user") })
		}
	})
	addFixtureTabs(m)
	if _, err := m.SelectTab(context.Background(), "task-A", "fixture-Z"); err == nil {
		t.Fatalf("SelectTab must fail when the session is stopped mid-attach")
	}
	m.mu.Lock()
	_, registered := m.byBridgeTab["fixture-Z"]
	_, hasA := m.sessions["task-A"]
	active := m.active && m.activeSession == "task-A"
	m.mu.Unlock()
	if registered || hasA {
		t.Fatalf("the newly attached tab must not be registered to the stopped session")
	}
	if active {
		t.Fatalf("stopped session must not be shown active")
	}
	// The attach itself succeeded, so it is undone (nobody else holds
	// fixture-Z); nothing else (metadata, preview) may follow.
	if got := ext.seen(); len(got) != 2 || got[0] != "attach_tab" || got[1] != "detach_tab" {
		t.Fatalf("expected attach then its cleanup only, got %v", got)
	}
}

func TestMarkActiveIgnoredForStoppedSession(t *testing.T) {
	m := newFixtureManager(t)
	addFixtureTabs(m)
	m.handleBridgeDetach("fixture-A", "canceled_by_user")
	m.markActive(context.Background(), "task-A", "late", "fixture", "https://example.invalid/a", true, nil)
	if m.IsActive() {
		t.Fatalf("a late markActive must not revive a canceled session")
	}
	m.markActive(context.Background(), "task-B", "read", "fixture", "https://example.invalid/b", true, nil)
	if !m.IsActive() {
		t.Fatalf("task-B must still be able to become active")
	}
}

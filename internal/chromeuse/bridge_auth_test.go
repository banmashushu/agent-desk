package chromeuse

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/config"
)

// Synthetic identities only; no real extension or browser is involved.
const (
	testExtOrigin  = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"
	testExtOrigin2 = "chrome-extension://ponmlkjihgfedcbaponmlkjihgfedcba"
	testInstanceID = "instance-fixture-0001"
	testInstance2  = "instance-fixture-0002"
)

// Golden vectors shared with extensions/chrome-bridge-tests/bridge-auth.test.js
// (computed independently with Python's hmac module).
func TestBridgeMACGoldenVectors(t *testing.T) {
	const ns, nc = "server-nonce-fixture-000000000001", "client-nonce-fixture-000000000001"
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = byte(i)
	}
	if got := bridgeMAC(secret, "client", testExtOrigin, testInstanceID, ns, nc); got != "35f8b552a0f4dfcd08e733fe1c3563df7cdb8cd30dc8ccec4fd23dbe1a953869" {
		t.Fatalf("client mac %s", got)
	}
	if got := bridgeMAC(secret, "server", testExtOrigin, testInstanceID, ns, nc); got != "7d3b9a4033d9dea811daf8837c2dfd78b2994b51ebacf5dc539bf789a41f4965" {
		t.Fatalf("server mac %s", got)
	}
	code := []byte("ABCD2345")
	if got := bridgeMAC(code, "pair-client", testExtOrigin, testInstanceID, ns, nc); got != "b632a88520ffbe6edd5ebadce532ed4dade0e08375ae3b4d9c09a2f81a23b330" {
		t.Fatalf("pair-client mac %s", got)
	}
}

func TestBridgePairingVerifyAndBinding(t *testing.T) {
	p := newBridgePairing("")
	shown, _, err := p.BeginPairing()
	if err != nil {
		t.Fatal(err)
	}
	code := strings.ReplaceAll(shown, "-", "")
	const ns, nc = "server-nonce-fixture-000000000001", "client-nonce-fixture-000000000001"
	mac := bridgeMAC([]byte(code), "pair-client", testExtOrigin, testInstanceID, ns, nc)
	wrapped, smac, err := p.completePairing(testExtOrigin, testInstanceID, ns, nc, mac)
	if err != nil {
		t.Fatalf("completePairing: %v", err)
	}
	if smac != bridgeMAC([]byte(code), "pair-server", testExtOrigin, testInstanceID, ns, nc) {
		t.Fatalf("server pairing proof mismatch")
	}
	secret := unwrapTestSecret(t, code, wrapped, testExtOrigin, testInstanceID, ns, nc)

	// The code is single use.
	if _, _, err := p.completePairing(testExtOrigin, testInstanceID, ns, nc, mac); !errors.Is(err, errBridgeNoPairing) {
		t.Fatalf("code reuse: %v", err)
	}
	// Reconnect proof verifies only for the bound origin and instance.
	const ns2, nc2 = "server-nonce-fixture-000000000002", "client-nonce-fixture-000000000002"
	good := bridgeMAC(secret, "client", testExtOrigin, testInstanceID, ns2, nc2)
	if smac, err := p.verifyAuth(testExtOrigin, testInstanceID, ns2, nc2, good); err != nil || smac != bridgeMAC(secret, "server", testExtOrigin, testInstanceID, ns2, nc2) {
		t.Fatalf("verifyAuth: %v", err)
	}
	if _, err := p.verifyAuth(testExtOrigin2, testInstanceID, ns2, nc2, bridgeMAC(secret, "client", testExtOrigin2, testInstanceID, ns2, nc2)); err == nil {
		t.Fatalf("other extension origin must be refused")
	}
	if _, err := p.verifyAuth(testExtOrigin, testInstance2, ns2, nc2, bridgeMAC(secret, "client", testExtOrigin, testInstance2, ns2, nc2)); err == nil {
		t.Fatalf("other instance must be refused")
	}
	if _, err := p.verifyAuth(testExtOrigin, testInstanceID, ns2, nc2, bridgeMAC(make([]byte, 32), "client", testExtOrigin, testInstanceID, ns2, nc2)); !errors.Is(err, errBridgeBadProof) {
		t.Fatalf("wrong secret: %v", err)
	}
	// A server proof replayed as a client proof must not verify.
	if _, err := p.verifyAuth(testExtOrigin, testInstanceID, ns2, nc2, bridgeMAC(secret, "server", testExtOrigin, testInstanceID, ns2, nc2)); err == nil {
		t.Fatalf("label confusion accepted")
	}
}

func TestBridgePairingAttemptLimitAndExpiry(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	p := newBridgePairing("")
	p.now = func() time.Time { return now }
	if _, _, err := p.BeginPairing(); err != nil {
		t.Fatal(err)
	}
	const ns, nc = "server-nonce-fixture-000000000001", "client-nonce-fixture-000000000001"
	for i := 0; i < bridgePairingAttempts; i++ {
		if _, _, err := p.completePairing(testExtOrigin, testInstanceID, ns, nc, strings.Repeat("00", 32)); !errors.Is(err, errBridgeBadProof) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, _, err := p.completePairing(testExtOrigin, testInstanceID, ns, nc, strings.Repeat("00", 32)); !errors.Is(err, errBridgeNoPairing) {
		t.Fatalf("code must be burned after %d failures: %v", bridgePairingAttempts, err)
	}
	shown, _, _ := p.BeginPairing()
	code := strings.ReplaceAll(shown, "-", "")
	now = now.Add(bridgePairingCodeTTL + time.Second)
	mac := bridgeMAC([]byte(code), "pair-client", testExtOrigin, testInstanceID, ns, nc)
	if _, _, err := p.completePairing(testExtOrigin, testInstanceID, ns, nc, mac); !errors.Is(err, errBridgePairExpired) {
		t.Fatalf("expired code: %v", err)
	}
	if p.Paired() {
		t.Fatalf("no pairing expected")
	}
}

func TestBridgePairingPersistsWithPrivateMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "pairing.json")
	p := newBridgePairing(path)
	shown, _, _ := p.BeginPairing()
	code := strings.ReplaceAll(shown, "-", "")
	const ns, nc = "server-nonce-fixture-000000000001", "client-nonce-fixture-000000000001"
	if _, _, err := p.completePairing(testExtOrigin, testInstanceID, ns, nc, bridgeMAC([]byte(code), "pair-client", testExtOrigin, testInstanceID, ns, nc)); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("pairing file must be private, got %v", fi.Mode().Perm())
	}
	if !newBridgePairing(path).Paired() {
		t.Fatalf("pairing must survive restart")
	}
	if err := p.Unpair(); err != nil {
		t.Fatal(err)
	}
	if newBridgePairing(path).Paired() {
		t.Fatalf("unpair must remove the stored pairing")
	}
}

// TestBridgeKeepsAuthorizedPeerUntilNewPeerAuthenticates covers: wrong
// origin refused, unauthenticated or wrongly authenticated connections never
// replace the paired one, a normal reconnect of the paired instance works,
// and no credential reaches the logs.
func TestBridgeKeepsAuthorizedPeerUntilNewPeerAuthenticates(t *testing.T) {
	var logBuf syncBuffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cfg := config.DefaultBrowserUse()
	cfg.Enabled = true
	cfg.AutoLaunch = false
	mgr := NewManager(func() config.BrowserUseSettings { return cfg }, logger)
	t.Cleanup(mgr.Close)
	mgr.pairing = newBridgePairing("")
	port, err := mgr.StartBridgeOn(0)
	if err != nil {
		t.Fatal(err)
	}

	// Non-extension origins and missing origins are refused before upgrade.
	for _, origin := range []string{"", "https://example.invalid", "chrome-extension://short"} {
		if _, err := dialTestBridge(port, origin); err == nil {
			t.Fatalf("origin %q must be refused", origin)
		}
	}

	code, _, err := mgr.BeginBridgePairing()
	if err != nil {
		t.Fatal(err)
	}
	first, err := pairTestExtension(port, testExtOrigin, testInstanceID, code)
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	defer first.conn.Close()
	go serveMockExtension(first.conn, func(action string, _ json.RawMessage) (any, error) {
		return map[string]any{"from": "first"}, nil
	})
	waitBridge(t, mgr, true)

	// callFrom reports which mock peer answered, or "" if none could.
	callFrom := func() string {
		bc := mgr.activeBridge()
		if bc == nil {
			return ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		raw, err := bc.Call(ctx, "list_tabs", nil)
		if err != nil {
			return ""
		}
		var out struct{ From string }
		_ = json.Unmarshal(raw, &out)
		return out.From
	}
	if got := callFrom(); got != "first" {
		t.Fatalf("expected first peer, got %q", got)
	}

	// 1. A peer that never authenticates does not displace the paired one.
	idle, err := dialTestBridge(port, testExtOrigin)
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	if _, err := readTestEvent(idle, "auth_challenge"); err != nil {
		t.Fatal(err)
	}
	// 2. A peer with the right origin but a forged proof is refused.
	forged, err := dialTestBridge(port, testExtOrigin)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := readTestEvent(forged, "auth_challenge")
	if err != nil {
		t.Fatal(err)
	}
	writeTestJSON(forged, map[string]any{"auth": map[string]any{
		"instanceId": testInstanceID, "clientNonce": "client-nonce-fixture-000000000009",
		"mac": bridgeMAC(make([]byte, 32), "client", testExtOrigin, testInstanceID, ch.Nonce, "client-nonce-fixture-000000000009"),
	}})
	if ev, err := readTestEvent(forged, "auth_failed"); err != nil || ev.Reason != "bad_proof" {
		t.Fatalf("forged proof: %+v %v", ev, err)
	}
	// 3. Another extension origin trying to pair without a code on offer.
	other, err := dialTestBridge(port, testExtOrigin2)
	if err != nil {
		t.Fatal(err)
	}
	ch2, _ := readTestEvent(other, "auth_challenge")
	writeTestJSON(other, map[string]any{"pair": map[string]any{
		"instanceId": testInstance2, "clientNonce": "client-nonce-fixture-000000000010",
		"mac": bridgeMAC([]byte("ABCD2345"), "pair-client", testExtOrigin2, testInstance2, ch2.Nonce, "client-nonce-fixture-000000000010"),
	}})
	if ev, err := readTestEvent(other, "auth_failed"); err != nil || ev.Reason != "no_pairing_in_progress" {
		t.Fatalf("unsolicited pairing: %+v %v", ev, err)
	}
	if got := callFrom(); got != "first" {
		t.Fatalf("unauthenticated peers must not replace the paired one, got %q", got)
	}

	// 4. The paired instance reconnects normally with its stored secret.
	second, err := authTestExtension(port, testExtOrigin, testInstanceID, first.secret)
	if err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	defer second.conn.Close()
	go serveMockExtension(second.conn, func(action string, _ json.RawMessage) (any, error) {
		return map[string]any{"from": "second"}, nil
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && callFrom() != "second" {
		time.Sleep(10 * time.Millisecond)
	}
	if got := callFrom(); got != "second" {
		t.Fatalf("authenticated reconnect should become the peer, got %q", got)
	}

	// 5. Unpair drops the connection and blocks the old secret.
	if err := mgr.UnpairBridge(); err != nil {
		t.Fatal(err)
	}
	waitBridge(t, mgr, false)
	if _, err := authTestExtension(port, testExtOrigin, testInstanceID, first.secret); err == nil {
		t.Fatalf("secret must stop working after unpair")
	}

	logs := logBuf.String()
	for _, secretish := range []string{
		strings.ReplaceAll(code, "-", ""), code,
		base64.RawURLEncoding.EncodeToString(first.secret), hex.EncodeToString(first.secret), ch.Nonce,
	} {
		if strings.Contains(logs, secretish) {
			t.Fatalf("credential material leaked into logs")
		}
	}
}

func waitBridge(t *testing.T, mgr *Manager, want bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for mgr.BridgeConnected() != want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if mgr.BridgeConnected() != want {
		t.Fatalf("BridgeConnected = %v, want %v", !want, want)
	}
}

type testAuthEvent struct {
	Event  string `json:"event"`
	Nonce  string `json:"nonce"`
	V      int    `json:"v"`
	MAC    string `json:"mac"`
	Secret string `json:"secret"`
	Reason string `json:"reason"`
}

func readTestEvent(c *cdpConn, want string) (testAuthEvent, error) {
	_ = c.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	defer func() { _ = c.conn.SetReadDeadline(time.Time{}) }()
	for {
		_, op, data, err := c.readFrame()
		if err != nil {
			return testAuthEvent{}, err
		}
		if op == 0x8 {
			return testAuthEvent{}, io.EOF
		}
		var ev testAuthEvent
		if json.Unmarshal(data, &ev) != nil {
			continue
		}
		if ev.Event == want {
			return ev, nil
		}
		return ev, fmt.Errorf("got event %q, want %q", ev.Event, want)
	}
}

func writeTestJSON(c *cdpConn, v any) {
	b, _ := json.Marshal(v)
	_ = c.writeFrame(0x1, b)
}

func pairTestExtension(port int, origin, instanceID, shownCode string) (*mockExtensionClient, error) {
	c, err := dialTestBridge(port, origin)
	if err != nil {
		return nil, err
	}
	ch, err := readTestEvent(c, "auth_challenge")
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	code := strings.ReplaceAll(strings.ToUpper(shownCode), "-", "")
	nc := randomTestNonce()
	writeTestJSON(c, map[string]any{"pair": map[string]any{
		"instanceId": instanceID, "clientNonce": nc,
		"mac": bridgeMAC([]byte(code), "pair-client", origin, instanceID, ch.Nonce, nc),
	}})
	ev, err := readTestEvent(c, "paired")
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	if !macEqual(bridgeMAC([]byte(code), "pair-server", origin, instanceID, ch.Nonce, nc), ev.MAC) {
		_ = c.Close()
		return nil, errors.New("server pairing proof invalid")
	}
	secret, err := unwrapSecretForTest(code, ev.Secret, origin, instanceID, ch.Nonce, nc)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return &mockExtensionClient{conn: c, instanceID: instanceID, secret: secret}, nil
}

func authTestExtension(port int, origin, instanceID string, secret []byte) (*mockExtensionClient, error) {
	c, err := dialTestBridge(port, origin)
	if err != nil {
		return nil, err
	}
	ch, err := readTestEvent(c, "auth_challenge")
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	nc := randomTestNonce()
	writeTestJSON(c, map[string]any{"auth": map[string]any{
		"instanceId": instanceID, "clientNonce": nc,
		"mac": bridgeMAC(secret, "client", origin, instanceID, ch.Nonce, nc),
	}})
	ev, err := readTestEvent(c, "auth_ok")
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	if !macEqual(bridgeMAC(secret, "server", origin, instanceID, ch.Nonce, nc), ev.MAC) {
		_ = c.Close()
		return nil, errors.New("server proof invalid")
	}
	return &mockExtensionClient{conn: c, instanceID: instanceID, secret: secret}, nil
}

func unwrapTestSecret(t *testing.T, code, wrapped, origin, instanceID, ns, nc string) []byte {
	t.Helper()
	s, err := unwrapSecretForTest(code, wrapped, origin, instanceID, ns, nc)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func unwrapSecretForTest(code, wrapped, origin, instanceID, ns, nc string) ([]byte, error) {
	w, err := base64.RawURLEncoding.DecodeString(wrapped)
	if err != nil || len(w) != bridgeSecretSize {
		return nil, errors.New("bad wrapped secret")
	}
	pad, _ := hex.DecodeString(bridgeMAC([]byte(code), "pair-wrap", origin, instanceID, ns, nc))
	out := make([]byte, len(w))
	for i := range w {
		out[i] = w[i] ^ pad[i]
	}
	return out, nil
}

func randomTestNonce() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// dialTestBridge opens a raw client WebSocket to the bridge with Origin set,
// without starting a read loop.
func dialTestBridge(port int, origin string) (*cdpConn, error) {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	var keyRaw [16]byte
	_, _ = rand.Read(keyRaw[:])
	key := base64.StdEncoding.EncodeToString(keyRaw[:])
	req := fmt.Sprintf("GET /bridge HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n", port, key)
	if origin != "" {
		req += "Origin: " + origin + "\r\n"
	}
	req += "\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReaderSize(conn, 64*1024)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return nil, fmt.Errorf("handshake status %s", resp.Status)
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	if resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		_ = conn.Close()
		return nil, errors.New("accept mismatch")
	}
	_ = conn.SetDeadline(time.Time{})
	return &cdpConn{conn: conn, br: br, pending: map[int64]chan cdpResponse{}, done: make(chan struct{})}, nil
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

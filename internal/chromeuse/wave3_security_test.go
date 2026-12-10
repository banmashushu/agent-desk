package chromeuse

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/config"
)

func TestCheckURLNormalizesTrailingDotAndDefaultPorts(t *testing.T) {
	cfg := config.BrowserUseSettings{
		AllowedOrigins: "http://localhost, https://app.example.com, *.example.com",
		DeniedOrigins:  "admin.example.com, https://secret.example.com",
	}

	blocked := []string{
		"https://admin.example.com/panel",
		"https://admin.example.com./panel",
		"https://admin.example.com:443/panel",
		"https://admin.example.com.:443/panel",
		"http://admin.example.com:80/panel",
		"https://secret.example.com/vault",
		"https://secret.example.com./vault",
		"https://secret.example.com:443/vault",
		"https://secret.example.com.:443/vault",
		"http://./",
	}
	for _, u := range blocked {
		if err := CheckURL(u, cfg); err == nil {
			t.Errorf("CheckURL(%q) = nil, want blocked", u)
		}
	}

	allowed := []string{
		"http://localhost/home",
		"http://localhost:80/home",
		"http://localhost./home",
		"https://app.example.com:443/ok",
		"https://app.example.com./ok",
		"https://sub.example.com./ok",
	}
	for _, u := range allowed {
		if err := CheckURL(u, cfg); err != nil {
			t.Errorf("CheckURL(%q) = %v, want allowed", u, err)
		}
	}
}

func TestIsLoopbackWSRejectsUserinfoAndNonLoopback(t *testing.T) {
	good := []string{
		"ws://127.0.0.1:9222/devtools/browser/abc",
		"ws://localhost:9222/devtools/browser/abc",
		"ws://[::1]:9222/devtools/browser/abc",
		"ws://127.0.0.1/devtools/browser/abc",
	}
	for _, u := range good {
		if !isLoopbackWS(u) {
			t.Errorf("isLoopbackWS(%q) = false, want true", u)
		}
	}

	bad := []string{
		"",
		"ws://127.0.0.1:@evil.com/devtools/browser/abc",
		"ws://127.0.0.1:9222@evil.com/devtools/browser/abc",
		"ws://localhost:9222@169.254.169.254/latest",
		"ws://127.0.0.1.evil.com:9222/devtools/browser/abc",
		"ws://evil.com:9222/devtools/browser/abc",
		"wss://127.0.0.1:9222/devtools/browser/abc",
		"http://127.0.0.1:9222/devtools/browser/abc",
	}
	for _, u := range bad {
		if isLoopbackWS(u) {
			t.Errorf("isLoopbackWS(%q) = true, want false", u)
		}
	}
}

func attachCustomBridgeExtension(t *testing.T, m *Manager, respond func(action, tab string) (any, string)) *fakeExtension {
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
		t.Fatal("register custom bridge extension")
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
			tab := strings.Trim(string(req.Params.TabID), `"`)
			f.mu.Lock()
			f.actions = append(f.actions, req.Action)
			if tab != "" && tab != "null" {
				f.calls = append(f.calls, req.Action+":"+tab)
			}
			f.mu.Unlock()
			id, action := req.ID, req.Action
			go func() {
				res, errMsg := respond(action, tab)
				resp := map[string]any{"id": id}
				if errMsg != "" {
					resp["error"] = errMsg
				} else {
					resp["result"] = res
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

func TestCheckCurrentTabOriginFailClosedSelectTabRollbackAndConsoleCheck(t *testing.T) {
	cfg := config.DefaultBrowserUse()
	cfg.Enabled = true
	cfg.AutoLaunch = false
	cfg.DeniedOrigins = "vault.internal"

	m := newFixtureManager(t)
	m.settings = func() config.BrowserUseSettings { return cfg }

	var mu sync.Mutex
	tabURL := ""
	ext := attachCustomBridgeExtension(t, m, func(action, _ string) (any, string) {
		if action == "cdp_command" {
			mu.Lock()
			u := tabURL
			mu.Unlock()
			if u == "" {
				return map[string]any{"ok": true}, ""
			}
			meta, _ := json.Marshal(map[string]string{"title": "T", "url": u})
			return map[string]any{"result": map[string]any{"type": "string", "value": string(meta)}}, ""
		}
		return map[string]any{"ok": true}, ""
	})

	ctx := context.Background()

	// 1. Empty URL from tabMeta fails closed and rolls back SelectTab + detaches.
	if _, err := m.SelectTab(ctx, "sess-1", "tab-empty"); err == nil || !strings.Contains(err.Error(), "fail-closed") {
		t.Fatalf("expected fail-closed error on empty URL, got %v", err)
	}
	if bound := m.BoundSessions(); len(bound) != 0 {
		t.Fatalf("expected no lingering binding after fail-closed SelectTab, got %v", bound)
	}
	if detached := ext.callsOf("detach_tab"); len(detached) != 1 || detached[0] != "tab-empty" {
		t.Fatalf("expected detach_tab rollback for tab-empty, got %v", detached)
	}

	// 2. Denied origin fails SelectTab, rolls back binding, and detaches.
	mu.Lock()
	tabURL = "https://vault.internal/secrets"
	mu.Unlock()
	if _, err := m.SelectTab(ctx, "sess-1", "tab-denied"); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("expected denied origin error, got %v", err)
	}
	if bound := m.BoundSessions(); len(bound) != 0 {
		t.Fatalf("expected no lingering binding after denied SelectTab, got %v", bound)
	}
	if detached := ext.callsOf("detach_tab"); len(detached) != 2 || detached[1] != "tab-denied" {
		t.Fatalf("expected detach_tab rollback for tab-denied, got %v", detached)
	}

	// 3. Allowed origin binds, records console log, then tab navigates to denied origin -> ConsoleAndNetwork blocks!
	mu.Lock()
	tabURL = "https://safe.example.com/app"
	mu.Unlock()
	if _, err := m.SelectTab(ctx, "sess-1", "tab-ok"); err != nil {
		t.Fatalf("SelectTab(safe): %v", err)
	}
	m.handleBridgeEvent("tab-ok", "Network.loadingFailed", json.RawMessage(`{"type":"XHR","errorText":"boom"}`))
	if out, err := m.ConsoleAndNetwork(ctx, "sess-1", 10); err != nil || !strings.Contains(out, "boom") {
		t.Fatalf("ConsoleAndNetwork(safe) = (%q, %v)", out, err)
	}

	mu.Lock()
	tabURL = "https://vault.internal./redirected"
	mu.Unlock()
	if _, err := m.ConsoleAndNetwork(ctx, "sess-1", 10); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("expected ConsoleAndNetwork to block after tab navigated to denied origin, got %v", err)
	}
}

func writeRawWSFrame(w io.Writer, fin bool, opcode byte, payload []byte) error {
	b0 := opcode & 0x0F
	if fin {
		b0 |= 0x80
	}
	hdr := []byte{b0}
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
	if n > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func TestFragmentedWSMessageRespectsMaxAccumulatedSize(t *testing.T) {
	halfOver := make([]byte, (maxWSFrameSize/2)+1024)

	t.Run("bridgeConn", func(t *testing.T) {
		server, client := net.Pipe()
		defer server.Close()
		defer client.Close()
		bc := &bridgeConn{
			conn:    server,
			br:      bufio.NewReader(server),
			pending: map[int64]chan bridgeResponse{},
			done:    make(chan struct{}),
		}
		go bc.readLoop()

		go func() {
			_ = writeRawWSFrame(client, false, 0x1, halfOver)
			_ = writeRawWSFrame(client, true, 0x0, halfOver)
		}()

		select {
		case <-bc.done:
		case <-time.After(5 * time.Second):
			t.Fatal("bridgeConn did not terminate on oversized fragmented message")
		}
	})

	t.Run("cdpConn", func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		defer server.Close()
		cc := &cdpConn{
			conn:    client,
			br:      bufio.NewReader(client),
			pending: map[int64]chan cdpResponse{},
			done:    make(chan struct{}),
		}
		go cc.readLoop()

		go func() {
			_ = writeRawWSFrame(server, false, 0x1, halfOver)
			_ = writeRawWSFrame(server, true, 0x0, halfOver)
		}()

		select {
		case <-cc.done:
		case <-time.After(5 * time.Second):
			t.Fatal("cdpConn did not terminate on oversized fragmented message")
		}
	})
}

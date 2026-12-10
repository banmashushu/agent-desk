package chromeuse

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/config"
)

func TestExtensionBridgeTakeoverCursorAndNativeCancel(t *testing.T) {
	cfg := config.DefaultBrowserUse()
	cfg.Enabled = true
	cfg.AutoLaunch = false

	mgr := NewManager(func() config.BrowserUseSettings { return cfg }, nil)
	t.Cleanup(mgr.Close)
	mgr.pairing = newBridgePairing("") // memory only: never touch the real pairing file

	port, err := mgr.StartBridgeOn(0)
	if err != nil {
		t.Fatalf("StartBridgeOn: %v", err)
	}

	var mu sync.Mutex
	var cursorShown bool
	var attachedTab string
	var previewBytes int
	var canceledSession string

	mgr.SetOnStatus(func(u StatusUpdate) {
		mu.Lock()
		if len(u.PreviewPNG) > 0 {
			previewBytes = len(u.PreviewPNG)
		}
		mu.Unlock()
	})
	mgr.SetOnUserCancel(func(sid string) {
		mu.Lock()
		canceledSession = sid
		mu.Unlock()
	})

	// A paired mock extension (synthetic origin and instance) connects over loopback WS.
	mockExt := connectMockExtension(t, mgr, port, func(action string, params json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		switch action {
		case "list_tabs":
			return []bridgeTabInfo{
				{TargetID: "tab-kibana-99", Title: "Discover - Elastic", URL: "https://klogs-insight.chowbus.com/app/discover", Active: true},
			}, nil
		case "attach_tab":
			var p struct {
				TabID string `json:"tabId"`
			}
			_ = json.Unmarshal(params, &p)
			attachedTab = p.TabID
			return map[string]any{"ok": true}, nil
		case "show_cursor":
			cursorShown = true
			return map[string]any{"ok": true}, nil
		case "detach_all":
			return map[string]any{"ok": true}, nil
		case "cdp_command":
			var p struct {
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			_ = json.Unmarshal(params, &p)
			switch p.Method {
			case "Runtime.evaluate":
				return map[string]any{"result": map[string]any{
					"type":  "string",
					"value": `{"title":"Discover - Elastic","url":"https://klogs-insight.chowbus.com/app/discover"}`,
				}}, nil
			case "Accessibility.getFullAXTree":
				return map[string]any{"nodes": []axNode{
					{NodeID: "1", Role: &axValue{Value: "RootWebArea"}, Name: &axValue{Value: "Discover"}, ChildIDs: []string{"2"}},
					{NodeID: "2", Role: &axValue{Value: "button"}, Name: &axValue{Value: "Refresh"}, BackendDOMNodeID: 77},
				}}, nil
			case "DOM.getBoxModel":
				return map[string]any{"model": map[string]any{"content": []float64{200, 100, 300, 100, 300, 140, 200, 140}}}, nil
			case "Page.captureScreenshot":
				return map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("live-preview-png"))}, nil
			default:
				return map[string]any{}, nil
			}
		default:
			return map[string]any{}, nil
		}
	})

	// Wait briefly until bridge registers the connection.
	deadline := time.Now().Add(2 * time.Second)
	for !mgr.BridgeConnected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !mgr.BridgeConnected() {
		t.Fatalf("expected bridge connected")
	}

	ctx := context.Background()
	tab, err := mgr.Navigate(ctx, "s-kibana", "https://klogs-insight.chowbus.com/app/discover")
	if err != nil {
		t.Fatalf("Navigate via bridge: %v", err)
	}
	if tab.TargetID != "tab-kibana-99" {
		t.Fatalf("expected takeover of existing tab-kibana-99, got %q", tab.TargetID)
	}

	if _, err := mgr.Snapshot(ctx, "s-kibana"); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if _, err := mgr.Click(ctx, "s-kibana", "e1"); err != nil {
		t.Fatalf("Click: %v", err)
	}

	mu.Lock()
	gotAttached, gotCursor, gotPreview := attachedTab, cursorShown, previewBytes
	mu.Unlock()
	if gotAttached != "tab-kibana-99" {
		t.Fatalf("expected attachedTab tab-kibana-99, got %q", gotAttached)
	}
	if !gotCursor {
		t.Fatalf("expected in-page show_cursor invoked on Click")
	}
	if gotPreview == 0 {
		t.Fatalf("expected live preview PNG emitted via StatusUpdate")
	}

	// Simulate user clicking Chrome's native [取消] debugger bar button.
	mockExt.sendEvent(map[string]any{
		"event":  "user_detached",
		"tabId":  "tab-kibana-99",
		"reason": "canceled_by_user",
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		got := canceledSession
		mu.Unlock()
		if got == "s-kibana" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	gotCanceled := canceledSession
	mu.Unlock()
	if gotCanceled != "s-kibana" {
		t.Fatalf("expected user_detached to invoke onUserCancel(s-kibana), got %q", gotCanceled)
	}
	if _, err := mgr.Click(ctx, "s-kibana", "e1"); err == nil {
		t.Fatalf("expected Click blocked after Chrome native cancel emergency stop")
	}
}

func TestReleaseSessionDetachesTabAndEmitsReleasedStatus(t *testing.T) {
	mgr := NewManager(func() config.BrowserUseSettings {
		return config.BrowserUseSettings{Enabled: true, AllowedOrigins: "http://127.0.0.1:*"}
	}, nil)
	defer mgr.Close()
	mgr.pairing = newBridgePairing("") // memory only: never touch the real pairing file

	port, err := mgr.StartBridgeOn(0)
	if err != nil {
		t.Fatalf("StartBridgeOn: %v", err)
	}
	var (
		mu          sync.Mutex
		detachedTab string
		releasedSID string
	)
	mgr.SetOnStatus(func(u StatusUpdate) {
		if u.Released {
			mu.Lock()
			releasedSID = u.SessionID
			mu.Unlock()
		}
	})
	mockExt := connectMockExtension(t, mgr, port, func(action string, raw json.RawMessage) (any, error) {
		var params map[string]any
		_ = json.Unmarshal(raw, &params)
		switch action {
		case "list_tabs":
			return map[string]any{"tabs": []map[string]any{
				{"tabId": "tab-8766", "title": "Local App", "url": "http://127.0.0.1:8766/"},
			}}, nil
		case "attach_tab":
			return map[string]any{"ok": true}, nil
		case "detach_tab":
			mu.Lock()
			detachedTab, _ = params["tabId"].(string)
			mu.Unlock()
			return map[string]any{"ok": true}, nil
		case "cdp_command":
			method, _ := params["method"].(string)
			switch method {
			case "Runtime.evaluate":
				return map[string]any{"result": map[string]any{
					"type":  "string",
					"value": `{"title":"Local App","url":"http://127.0.0.1:8766/"}`,
				}}, nil
			case "Page.captureScreenshot":
				return map[string]any{"data": "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="}, nil
			default:
				return map[string]any{}, nil
			}
		default:
			return map[string]any{"ok": true}, nil
		}
	})
	_ = mockExt

	deadline := time.Now().Add(2 * time.Second)
	for !mgr.BridgeConnected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := mgr.SelectTab(ctx, "s-local", "tab-8766"); err != nil {
		t.Fatalf("SelectTab: %v", err)
	}
	if bound := mgr.BoundSessions(); len(bound) != 1 || bound[0] != "s-local" {
		t.Fatalf("BoundSessions = %v, want [s-local]", bound)
	}

	mgr.ReleaseSession("s-local")

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		gotTab, gotSID := detachedTab, releasedSID
		mu.Unlock()
		if gotTab == "tab-8766" && gotSID == "s-local" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	gotTab, gotSID := detachedTab, releasedSID
	mu.Unlock()
	if gotTab != "tab-8766" {
		t.Fatalf("expected detach_tab for tab-8766, got %q", gotTab)
	}
	if gotSID != "s-local" {
		t.Fatalf("expected Released StatusUpdate for s-local, got %q", gotSID)
	}
	if bound := mgr.BoundSessions(); len(bound) != 0 {
		t.Fatalf("expected BoundSessions empty after release, got %v", bound)
	}
}

type mockExtensionClient struct {
	conn       *cdpConn
	instanceID string
	secret     []byte
}

func (m *mockExtensionClient) sendEvent(ev any) {
	b, _ := json.Marshal(ev)
	_ = m.conn.writeFrame(0x1, b)
}

// connectMockExtension pairs a synthetic extension instance with mgr through
// the real pairing handshake, then serves bridge requests with handle.
func connectMockExtension(t *testing.T, mgr *Manager, port int, handle func(action string, params json.RawMessage) (any, error)) *mockExtensionClient {
	t.Helper()
	code, _, err := mgr.BeginBridgePairing()
	if err != nil {
		t.Fatalf("BeginBridgePairing: %v", err)
	}
	ext, err := pairTestExtension(port, testExtOrigin, testInstanceID, code)
	if err != nil {
		t.Fatalf("pair mock extension: %v", err)
	}
	t.Cleanup(func() { _ = ext.conn.Close() })
	go serveMockExtension(ext.conn, handle)
	return ext
}

func serveMockExtension(raw *cdpConn, handle func(action string, params json.RawMessage) (any, error)) {
	for {
		_, op, data, err := raw.readFrame()
		if err != nil || op == 0x8 {
			return
		}
		var req struct {
			ID     int64           `json:"id"`
			Action string          `json:"action"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(data, &req) != nil || req.ID == 0 {
			continue
		}
		res, herr := handle(req.Action, req.Params)
		resp := map[string]any{"id": req.ID}
		if herr != nil {
			resp["error"] = herr.Error()
		} else {
			resp["result"] = res
		}
		b, _ := json.Marshal(resp)
		_ = raw.writeFrame(0x1, b)
	}
}

func TestDevToolsActivePortAutoDiscoveryAndTabReuse(t *testing.T) {
	mock := startMockCDP(t)
	mock.mu.Lock()
	mock.currentURL = "https://klogs-insight.chowbus.com/app/discover"
	mock.currentTitle = "Discover - Elastic"
	mock.mu.Unlock()

	tmp := t.TempDir()
	// Put a stale/dead DevToolsActivePort first to ensure liveness probing skips it.
	staleFile := filepath.Join(tmp, "stale")
	if err := os.WriteFile(staleFile, []byte("59999\n/devtools/browser/dead\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	liveFile := filepath.Join(tmp, "DevToolsActivePort")
	if err := os.WriteFile(liveFile, []byte(fmt.Sprintf("%d\n/devtools/browser/mock\n", mock.port)), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultBrowserUse()
	cfg.Enabled = true
	cfg.AutoLaunch = false

	mgr := NewManager(func() config.BrowserUseSettings { return cfg }, nil)
	mgr.activePortPaths = []string{staleFile, liveFile}
	t.Cleanup(mgr.Close)

	ctx := context.Background()
	info, err := mgr.CheckConnection(ctx)
	if err != nil {
		t.Fatalf("CheckConnection via DevToolsActivePort: %v", err)
	}
	if !strings.Contains(info.WebSocketDebuggerURL, "/devtools/browser/mock") {
		t.Fatalf("unexpected wsURL %q", info.WebSocketDebuggerURL)
	}

	tab, err := mgr.Navigate(ctx, "s-native", "https://klogs-insight.chowbus.com/app/discover")
	if err != nil {
		t.Fatalf("Navigate via DevToolsActivePort: %v", err)
	}
	if tab.TargetID != "target-bg-1" {
		t.Fatalf("expected reuse of existing target-bg-1, got %q", tab.TargetID)
	}
	mock.mu.Lock()
	activated := mock.activatedAny
	mock.mu.Unlock()
	if activated {
		t.Fatalf("DevToolsActivePort connection must never call Target.activateTarget")
	}
}

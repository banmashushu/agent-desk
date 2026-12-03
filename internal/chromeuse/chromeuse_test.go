package chromeuse

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"agent-desk/internal/config"
)

func TestCheckURLPolicy(t *testing.T) {
	cfg := config.BrowserUseSettings{
		AllowedOrigins: "http://localhost:3000, *.example.com",
		DeniedOrigins:  "admin.example.com",
	}
	cases := []struct {
		url     string
		wantErr bool
	}{
		{"about:blank", false},
		{"http://localhost:3000/dashboard", false},
		{"https://app.example.com/login", false},
		{"https://admin.example.com/secret", true},
		{"https://other.org", true},
		{"file:///etc/passwd", true},
		{"chrome://settings", true},
		{"javascript:alert(1)", true},
	}
	for _, tc := range cases {
		err := CheckURL(tc.url, cfg)
		if (err != nil) != tc.wantErr {
			t.Errorf("CheckURL(%q): err=%v, wantErr=%v", tc.url, err, tc.wantErr)
		}
	}
}

type mockCDP struct {
	mu                sync.Mutex
	methods           []string
	createBackground  bool
	activatedAny      bool
	currentURL        string
	currentTitle      string
	clickedXY         [][2]float64
	insertedText      string
	server            *httptest.Server
	port              int
}

func startMockCDP(t *testing.T) *mockCDP {
	t.Helper()
	m := &mockCDP{currentURL: "http://localhost:3000", currentTitle: "Demo"}
	mux := http.NewServeMux()
	mux.HandleFunc("/json/version", func(w http.ResponseWriter, r *http.Request) {
		ws := fmt.Sprintf("ws://127.0.0.1:%d/devtools/browser/mock", m.port)
		_ = json.NewEncoder(w).Encode(VersionInfo{Browser: "Chrome/Mock", WebSocketDebuggerURL: ws})
	})
	mux.HandleFunc("/devtools/browser/mock", m.handleWS)
	m.server = httptest.NewServer(mux)
	u, _ := url.Parse(m.server.URL)
	_, portStr, _ := net.SplitHostPort(u.Host)
	m.port, _ = strconv.Atoi(portStr)
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockCDP) handleWS(w http.ResponseWriter, r *http.Request) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()

	key := r.Header.Get("Sec-WebSocket-Key")
	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
	_ = rw.Flush()

	br := bufio.NewReader(rw.Reader)
	for {
		payload, op, err := readServerWSFrame(br)
		if err != nil || op == 0x8 {
			return
		}
		var req struct {
			ID        int64           `json:"id"`
			SessionID string          `json:"sessionId"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
		}
		if json.Unmarshal(payload, &req) != nil {
			continue
		}
		m.mu.Lock()
		m.methods = append(m.methods, req.Method)
		if req.Method == "Target.activateTarget" {
			m.activatedAny = true
		}
		var result any = map[string]any{}
		switch req.Method {
		case "Target.createTarget":
			var p struct {
				URL        string `json:"url"`
				Background bool   `json:"background"`
			}
			_ = json.Unmarshal(req.Params, &p)
			m.createBackground = p.Background
			if p.URL != "" {
				m.currentURL = p.URL
			}
			result = map[string]any{"targetId": "target-bg-1"}
		case "Target.attachToTarget":
			result = map[string]any{"sessionId": "cdp-sess-1"}
		case "Target.getTargets":
			result = map[string]any{"targetInfos": []map[string]any{
				{"targetId": "target-bg-1", "type": "page", "title": m.currentTitle, "url": m.currentURL},
			}}
		case "Page.navigate":
			var p struct{ URL string `json:"url"` }
			_ = json.Unmarshal(req.Params, &p)
			m.currentURL = p.URL
			result = map[string]any{"frameId": "f1"}
		case "Runtime.evaluate":
			var p struct{ Expression string `json:"expression"` }
			_ = json.Unmarshal(req.Params, &p)
			switch {
			case strings.Contains(p.Expression, "readyState"):
				result = map[string]any{"result": map[string]any{"type": "string", "value": "complete"}}
			case strings.Contains(p.Expression, "document.title"):
				meta, _ := json.Marshal(map[string]string{"title": m.currentTitle, "url": m.currentURL})
				result = map[string]any{"result": map[string]any{"type": "string", "value": string(meta)}}
			case strings.Contains(p.Expression, "window.scrollBy"):
				result = map[string]any{"result": map[string]any{"type": "string", "value": `{"x":0,"y":300,"h":1200}`}}
			default:
				result = map[string]any{"result": map[string]any{"type": "number", "value": 1}}
			}
		case "Accessibility.getFullAXTree":
			result = map[string]any{"nodes": []axNode{
				{NodeID: "1", Role: &axValue{Value: "RootWebArea"}, Name: &axValue{Value: "Demo"}, ChildIDs: []string{"2", "3"}},
				{NodeID: "2", Role: &axValue{Value: "button"}, Name: &axValue{Value: "Submit"}, BackendDOMNodeID: 42},
				{NodeID: "3", Role: &axValue{Value: "textbox"}, Name: &axValue{Value: "Search"}, BackendDOMNodeID: 43},
			}}
		case "DOM.getBoxModel":
			result = map[string]any{"model": map[string]any{"content": []float64{10, 20, 110, 20, 110, 60, 10, 60}}}
		case "Input.dispatchMouseEvent":
			var p struct {
				Type string  `json:"type"`
				X    float64 `json:"x"`
				Y    float64 `json:"y"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Type == "mousePressed" {
				m.clickedXY = append(m.clickedXY, [2]float64{p.X, p.Y})
			}
		case "Input.insertText":
			var p struct{ Text string `json:"text"` }
			_ = json.Unmarshal(req.Params, &p)
			m.insertedText = p.Text
		case "Page.captureScreenshot":
			result = map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("fakepng"))}
		}
		m.mu.Unlock()

		respBytes, _ := json.Marshal(map[string]any{"id": req.ID, "result": result})
		_ = writeServerWSFrame(conn, respBytes)
	}
}

func readServerWSFrame(br *bufio.Reader) ([]byte, byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return nil, 0, err
	}
	op := hdr[0] & 0x0F
	masked := hdr[1]&0x80 != 0
	n := uint64(hdr[1] & 0x7F)
	switch n {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return nil, 0, err
		}
		n = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return nil, 0, err
		}
		n = binary.BigEndian.Uint64(ext[:])
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(br, mask[:]); err != nil {
			return nil, 0, err
		}
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(br, buf); err != nil {
		return nil, 0, err
	}
	if masked {
		for i := range buf {
			buf[i] ^= mask[i%4]
		}
	}
	return buf, op, nil
}

func writeServerWSFrame(w io.Writer, payload []byte) error {
	hdr := make([]byte, 0, 10)
	hdr = append(hdr, 0x81)
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 0xFFFF:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, 127)
		hdr = append(hdr, ext[:]...)
	}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func TestManagerBackgroundCDPLoop(t *testing.T) {
	mock := startMockCDP(t)
	cfg := config.BrowserUseSettings{
		Enabled:    true,
		CDPPort:    mock.port,
		AutoLaunch: false,
		Headless:   true,
	}
	mgr := NewManager(func() config.BrowserUseSettings { return cfg }, nil)
	t.Cleanup(mgr.Close)

	ctx := context.Background()
	tab, err := mgr.Navigate(ctx, "sess-a", "http://localhost:3000/app")
	if err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	if tab.TargetID != "target-bg-1" {
		t.Fatalf("unexpected targetID %q", tab.TargetID)
	}

	snap, err := mgr.Snapshot(ctx, "sess-a")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if !strings.Contains(snap.Tree, `[e1] button "Submit"`) || !strings.Contains(snap.Tree, `[e2] textbox "Search"`) {
		t.Fatalf("unexpected AX tree:\n%s", snap.Tree)
	}

	if _, err := mgr.Click(ctx, "sess-a", "e1"); err != nil {
		t.Fatalf("Click: %v", err)
	}
	if _, err := mgr.Type(ctx, "sess-a", "e2", "你好世界", true); err != nil {
		t.Fatalf("Type: %v", err)
	}
	if scrollOut, err := mgr.Scroll(ctx, "sess-a", 0, 300); err != nil || !strings.Contains(scrollOut, `"y":300`) {
		t.Fatalf("Scroll: err=%v out=%q", err, scrollOut)
	}
	pngBytes, _, err := mgr.Screenshot(ctx, "sess-a", false)
	if err != nil || string(pngBytes) != "fakepng" {
		t.Fatalf("Screenshot: err=%v data=%q", err, pngBytes)
	}

	mock.mu.Lock()
	defer mock.mu.Unlock()
	if !mock.createBackground {
		t.Fatalf("expected Target.createTarget with background=true")
	}
	if mock.activatedAny {
		t.Fatalf("Chrome Use must NEVER call Target.activateTarget (focus stealing)")
	}
	if len(mock.clickedXY) != 1 || mock.clickedXY[0][0] != 60 || mock.clickedXY[0][1] != 40 {
		t.Fatalf("expected click center (60,40), got %v", mock.clickedXY)
	}
	if mock.insertedText != "你好世界" {
		t.Fatalf("expected insertedText '你好世界', got %q", mock.insertedText)
	}
}

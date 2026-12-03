// Package chromeuse implements background-first Chrome automation over raw
// Chrome DevTools Protocol (CDP) without stealing OS focus or cursor.
package chromeuse

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/config"
	"agent-desk/internal/mcpserver"
)

const (
	maxLogEntries   = 100
	cdpCallTimeout  = 20 * time.Second
	launchReadyWait = 8 * time.Second
	chromeHUDHold   = 6 * time.Second
)

// StatusUpdate reports live Chrome Use activity for the floating HUD and titlebar.
type StatusUpdate struct {
	Active    bool
	SessionID string
	Action    string
	Host      string
}

type tabState struct {
	targetID     string
	cdpSessionID string
	refs         map[string]int
	logs         []string
}

func (t *tabState) appendLog(entry string) {
	if len(t.logs) >= maxLogEntries {
		copy(t.logs, t.logs[1:])
		t.logs[len(t.logs)-1] = entry
		return
	}
	t.logs = append(t.logs, entry)
}

// Manager implements mcpserver.BrowserController and manages a persistent
// loopback CDP connection plus per-session background tab isolation.
type Manager struct {
	settings   func() config.BrowserUseSettings
	profileDir string
	logger     *slog.Logger

	mu            sync.Mutex
	conn          *cdpConn
	cmd           *exec.Cmd // auto-launched Chrome process, if owned by Manager
	sessions      map[string]*tabState
	byCDP         map[string]*tabState
	onStatus      func(StatusUpdate)
	stopped       bool
	active        bool
	activeSession string
	idleTimer     *time.Timer
}

// NewManager creates a Chrome Use manager reading live settings via settings().
func NewManager(settings func() config.BrowserUseSettings, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{
		settings:   settings,
		profileDir: DefaultProfileDir(),
		logger:     logger,
		sessions:   map[string]*tabState{},
		byCDP:      map[string]*tabState{},
	}
}

// SetOnStatus registers a listener notified whenever an agent actively drives Chrome.
func (m *Manager) SetOnStatus(fn func(StatusUpdate)) {
	m.mu.Lock()
	m.onStatus = fn
	m.mu.Unlock()
}

// EmergencyStop halts further Chrome Use calls until ClearEmergencyStop is called
// and returns the sessionID that was last driving Chrome.
func (m *Manager) EmergencyStop() string {
	m.mu.Lock()
	m.stopped = true
	sid := m.activeSession
	wasActive := m.active
	m.active = false
	m.activeSession = ""
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	cb := m.onStatus
	m.mu.Unlock()
	if wasActive && cb != nil {
		cb(StatusUpdate{Active: false})
	}
	return sid
}

// ClearEmergencyStop resets the Chrome Use emergency stop breaker.
func (m *Manager) ClearEmergencyStop() {
	m.mu.Lock()
	m.stopped = false
	m.mu.Unlock()
}

func (m *Manager) checkNotStopped() error {
	m.mu.Lock()
	stopped := m.stopped
	m.mu.Unlock()
	if stopped {
		return errors.New("chromeuse: halted by user emergency stop; wait for the user's next instruction")
	}
	return nil
}

func (m *Manager) markActive(sessionID, action, rawURL string) {
	host := ""
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		host = u.Host
	}
	m.mu.Lock()
	m.active = true
	m.activeSession = sessionID
	if m.idleTimer != nil {
		m.idleTimer.Stop()
	}
	m.idleTimer = time.AfterFunc(chromeHUDHold, func() {
		m.mu.Lock()
		if !m.active {
			m.mu.Unlock()
			return
		}
		m.active = false
		m.activeSession = ""
		m.idleTimer = nil
		cb := m.onStatus
		m.mu.Unlock()
		if cb != nil {
			cb(StatusUpdate{Active: false})
		}
	})
	cb := m.onStatus
	m.mu.Unlock()
	if cb != nil {
		cb(StatusUpdate{Active: true, SessionID: sessionID, Action: action, Host: host})
	}
}

// CheckConnection probes the configured CDP port without launching Chrome.
func (m *Manager) CheckConnection(ctx context.Context) (VersionInfo, error) {
	cfg := m.settings()
	return Probe(ctx, cfg.EffectiveCDPPort())
}

// OpenVisibleForLogin opens a visible Chrome window using the shared persistent
// profile so the user can sign in once; subsequent background runs reuse cookies.
func (m *Manager) OpenVisibleForLogin() error {
	cfg := m.settings()
	m.mu.Lock()
	if m.conn != nil {
		_ = m.conn.Close()
		m.conn = nil
	}
	if m.cmd != nil && m.cmd.Process != nil {
		_ = m.cmd.Process.Kill()
		_, _ = m.cmd.Process.Wait()
		m.cmd = nil
	}
	m.sessions = map[string]*tabState{}
	m.byCDP = map[string]*tabState{}
	m.mu.Unlock()

	_, err := launchChrome(cfg, m.profileDir, true)
	return err
}

// Close shuts down the CDP connection and any auto-launched headless Chrome.
func (m *Manager) Close() {
	m.mu.Lock()
	conn := m.conn
	cmd := m.cmd
	m.conn = nil
	m.cmd = nil
	m.sessions = map[string]*tabState{}
	m.byCDP = map[string]*tabState{}
	m.mu.Unlock()

	if conn != nil {
		_ = conn.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}
}

func (m *Manager) ensureConn(ctx context.Context) (*cdpConn, config.BrowserUseSettings, error) {
	cfg := m.settings()
	m.mu.Lock()
	if m.conn != nil && m.conn.Alive() {
		conn := m.conn
		m.mu.Unlock()
		return conn, cfg, nil
	}
	m.conn = nil
	m.sessions = map[string]*tabState{}
	m.byCDP = map[string]*tabState{}
	m.mu.Unlock()

	port := cfg.EffectiveCDPPort()
	info, err := Probe(ctx, port)
	if err != nil {
		if !cfg.AutoLaunch {
			return nil, cfg, fmt.Errorf("chromeuse: no Chrome CDP found on 127.0.0.1:%d (enable auto-launch or start Chrome with --remote-debugging-port=%d)", port, port)
		}
		cmd, lerr := launchChrome(cfg, m.profileDir, false)
		if lerr != nil {
			return nil, cfg, lerr
		}
		info, err = waitForCDP(ctx, port, launchReadyWait)
		if err != nil {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			return nil, cfg, err
		}
		m.mu.Lock()
		m.cmd = cmd
		m.mu.Unlock()
	}
	if !isLoopbackWS(info.WebSocketDebuggerURL) {
		return nil, cfg, fmt.Errorf("chromeuse: refusing non-loopback CDP endpoint %q", info.WebSocketDebuggerURL)
	}
	conn, err := dialCDP(ctx, info.WebSocketDebuggerURL, m.handleEvent)
	if err != nil {
		return nil, cfg, err
	}
	m.mu.Lock()
	m.conn = conn
	m.mu.Unlock()
	return conn, cfg, nil
}

func (m *Manager) handleEvent(cdpSessionID, method string, params json.RawMessage) {
	if cdpSessionID == "" {
		return
	}
	m.mu.Lock()
	st := m.byCDP[cdpSessionID]
	if st == nil {
		m.mu.Unlock()
		return
	}
	switch method {
	case "Runtime.consoleAPICalled":
		var ev struct {
			Type string `json:"type"`
			Args []struct {
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
		}
		if json.Unmarshal(params, &ev) == nil {
			parts := make([]string, 0, len(ev.Args))
			for _, a := range ev.Args {
				if a.Description != "" {
					parts = append(parts, a.Description)
				} else if a.Value != nil {
					parts = append(parts, fmt.Sprint(a.Value))
				}
			}
			st.appendLog(fmt.Sprintf("[console.%s] %s", ev.Type, truncateText(strings.Join(parts, " "), 240)))
		}
	case "Log.entryAdded":
		var ev struct {
			Entry struct {
				Level string `json:"level"`
				Text  string `json:"text"`
				URL   string `json:"url"`
			} `json:"entry"`
		}
		if json.Unmarshal(params, &ev) == nil {
			st.appendLog(fmt.Sprintf("[log.%s] %s (%s)", ev.Entry.Level, truncateText(ev.Entry.Text, 200), ev.Entry.URL))
		}
	case "Network.responseReceived":
		var ev struct {
			Response struct {
				URL    string `json:"url"`
				Status int    `json:"status"`
			} `json:"response"`
		}
		if json.Unmarshal(params, &ev) == nil && ev.Response.Status >= 400 {
			st.appendLog(fmt.Sprintf("[net %d] %s", ev.Response.Status, ev.Response.URL))
		}
	case "Network.loadingFailed":
		var ev struct {
			ErrorText string `json:"errorText"`
			Type      string `json:"type"`
		}
		if json.Unmarshal(params, &ev) == nil && ev.ErrorText != "" {
			st.appendLog(fmt.Sprintf("[net failed %s] %s", ev.Type, ev.ErrorText))
		}
	}
	m.mu.Unlock()
}

func (m *Manager) listTargets(ctx context.Context, conn *cdpConn) ([]struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	URL      string `json:"url"`
}, error) {
	raw, err := conn.Call(ctx, "", "Target.getTargets", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
			Title    string `json:"title"`
			URL      string `json:"url"`
		} `json:"targetInfos"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.TargetInfos, nil
}

// ensureTab attaches sessionID to its own background tab without ever calling
// Target.activateTarget so the user's window focus is untouched.
func (m *Manager) ensureTab(ctx context.Context, conn *cdpConn, sessionID string) (*tabState, error) {
	m.mu.Lock()
	st := m.sessions[sessionID]
	m.mu.Unlock()
	if st != nil {
		if _, err := conn.Call(ctx, st.cdpSessionID, "Runtime.evaluate", map[string]any{"expression": "1"}); err == nil {
			return st, nil
		}
	}
	raw, err := conn.Call(ctx, "", "Target.createTarget", map[string]any{
		"url":        "about:blank",
		"background": true,
	})
	if err != nil {
		return nil, fmt.Errorf("chromeuse: create background tab: %w", err)
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.TargetID == "" {
		return nil, errors.New("chromeuse: Target.createTarget returned empty targetId")
	}
	return m.attachTarget(ctx, conn, sessionID, created.TargetID)
}

func (m *Manager) attachTarget(ctx context.Context, conn *cdpConn, sessionID, targetID string) (*tabState, error) {
	raw, err := conn.Call(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": targetID,
		"flatten":  true,
	})
	if err != nil {
		return nil, fmt.Errorf("chromeuse: attach target %s: %w", targetID, err)
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &attached); err != nil || attached.SessionID == "" {
		return nil, errors.New("chromeuse: Target.attachToTarget returned empty sessionId")
	}
	st := &tabState{
		targetID:     targetID,
		cdpSessionID: attached.SessionID,
		refs:         map[string]int{},
	}
	m.mu.Lock()
	if prev := m.sessions[sessionID]; prev != nil {
		delete(m.byCDP, prev.cdpSessionID)
	}
	m.sessions[sessionID] = st
	m.byCDP[st.cdpSessionID] = st
	m.mu.Unlock()

	for _, domain := range []string{"Page.enable", "DOM.enable", "Accessibility.enable", "Runtime.enable", "Log.enable", "Network.enable"} {
		_, _ = conn.Call(ctx, st.cdpSessionID, domain, nil)
	}
	return st, nil
}

func (m *Manager) tabMeta(ctx context.Context, conn *cdpConn, st *tabState) (title, curURL string) {
	raw, err := conn.Call(ctx, st.cdpSessionID, "Runtime.evaluate", map[string]any{
		"expression":    "JSON.stringify({title: document.title || '', url: location.href || ''})",
		"returnByValue": true,
	})
	if err != nil {
		return "", ""
	}
	var resp struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &resp) == nil && resp.Result.Value != "" {
		var meta struct {
			Title string `json:"title"`
			URL   string `json:"url"`
		}
		if json.Unmarshal([]byte(resp.Result.Value), &meta) == nil {
			return meta.Title, meta.URL
		}
	}
	return "", ""
}

func (m *Manager) checkCurrentTabOrigin(ctx context.Context, conn *cdpConn, st *tabState, cfg config.BrowserUseSettings) error {
	_, curURL := m.tabMeta(ctx, conn, st)
	if curURL == "" || curURL == "about:blank" {
		return nil
	}
	return CheckURL(curURL, cfg)
}

func (m *Manager) ListTabs(ctx context.Context, sessionID string) ([]mcpserver.BrowserTab, error) {
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	conn, _, err := m.ensureConn(ctx)
	if err != nil {
		return nil, err
	}
	targets, err := m.listTargets(ctx, conn)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	var currentID string
	if st := m.sessions[sessionID]; st != nil {
		currentID = st.targetID
	}
	m.mu.Unlock()

	tabs := make([]mcpserver.BrowserTab, 0, len(targets))
	for _, t := range targets {
		if t.Type != "page" {
			continue
		}
		tabs = append(tabs, mcpserver.BrowserTab{
			TargetID: t.TargetID,
			Title:    t.Title,
			URL:      t.URL,
			Current:  t.TargetID == currentID,
		})
	}
	return tabs, nil
}

func (m *Manager) NewTab(ctx context.Context, sessionID, rawURL string) (mcpserver.BrowserTab, error) {
	if err := m.checkNotStopped(); err != nil {
		return mcpserver.BrowserTab{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	conn, cfg, err := m.ensureConn(ctx)
	if err != nil {
		return mcpserver.BrowserTab{}, err
	}
	if strings.TrimSpace(rawURL) == "" {
		rawURL = "about:blank"
	}
	if err := CheckURL(rawURL, cfg); err != nil {
		return mcpserver.BrowserTab{}, err
	}
	m.markActive(sessionID, "新建标签页", rawURL)
	raw, err := conn.Call(ctx, "", "Target.createTarget", map[string]any{
		"url":        rawURL,
		"background": true,
	})
	if err != nil {
		return mcpserver.BrowserTab{}, err
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.TargetID == "" {
		return mcpserver.BrowserTab{}, errors.New("chromeuse: failed to create tab")
	}
	st, err := m.attachTarget(ctx, conn, sessionID, created.TargetID)
	if err != nil {
		return mcpserver.BrowserTab{}, err
	}
	waitPageReady(ctx, conn, st.cdpSessionID)
	title, curURL := m.tabMeta(ctx, conn, st)
	if curURL == "" {
		curURL = rawURL
	}
	return mcpserver.BrowserTab{TargetID: st.targetID, Title: title, URL: curURL, Current: true}, nil
}

func (m *Manager) SelectTab(ctx context.Context, sessionID, targetID string) (mcpserver.BrowserTab, error) {
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	conn, cfg, err := m.ensureConn(ctx)
	if err != nil {
		return mcpserver.BrowserTab{}, err
	}
	st, err := m.attachTarget(ctx, conn, sessionID, strings.TrimSpace(targetID))
	if err != nil {
		return mcpserver.BrowserTab{}, err
	}
	if err := m.checkCurrentTabOrigin(ctx, conn, st, cfg); err != nil {
		return mcpserver.BrowserTab{}, err
	}
	title, curURL := m.tabMeta(ctx, conn, st)
	return mcpserver.BrowserTab{TargetID: st.targetID, Title: title, URL: curURL, Current: true}, nil
}

func (m *Manager) Navigate(ctx context.Context, sessionID, rawURL string) (mcpserver.BrowserTab, error) {
	if err := m.checkNotStopped(); err != nil {
		return mcpserver.BrowserTab{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	conn, cfg, err := m.ensureConn(ctx)
	if err != nil {
		return mcpserver.BrowserTab{}, err
	}
	if err := CheckURL(rawURL, cfg); err != nil {
		return mcpserver.BrowserTab{}, err
	}
	m.markActive(sessionID, "打开网页", rawURL)
	st, err := m.ensureTab(ctx, conn, sessionID)
	if err != nil {
		return mcpserver.BrowserTab{}, err
	}
	if _, err := conn.Call(ctx, st.cdpSessionID, "Page.navigate", map[string]any{"url": rawURL}); err != nil {
		return mcpserver.BrowserTab{}, err
	}
	waitPageReady(ctx, conn, st.cdpSessionID)
	title, curURL := m.tabMeta(ctx, conn, st)
	if curURL == "" {
		curURL = rawURL
	}
	return mcpserver.BrowserTab{TargetID: st.targetID, Title: title, URL: curURL, Current: true}, nil
}

func waitPageReady(ctx context.Context, conn *cdpConn, cdpSessionID string) {
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := conn.Call(ctx, cdpSessionID, "Runtime.evaluate", map[string]any{
			"expression":    "document.readyState",
			"returnByValue": true,
		})
		if err == nil {
			var res struct {
				Result struct {
					Value string `json:"value"`
				} `json:"result"`
			}
			if json.Unmarshal(raw, &res) == nil && (res.Result.Value == "complete" || res.Result.Value == "interactive") {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(120 * time.Millisecond):
		}
	}
}

func (m *Manager) Snapshot(ctx context.Context, sessionID string) (mcpserver.BrowserSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	conn, cfg, err := m.ensureConn(ctx)
	if err != nil {
		return mcpserver.BrowserSnapshot{}, err
	}
	st, err := m.ensureTab(ctx, conn, sessionID)
	if err != nil {
		return mcpserver.BrowserSnapshot{}, err
	}
	if err := m.checkCurrentTabOrigin(ctx, conn, st, cfg); err != nil {
		return mcpserver.BrowserSnapshot{}, err
	}
	raw, err := conn.Call(ctx, st.cdpSessionID, "Accessibility.getFullAXTree", nil)
	if err != nil {
		return mcpserver.BrowserSnapshot{}, err
	}
	var out struct {
		Nodes []axNode `json:"nodes"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return mcpserver.BrowserSnapshot{}, err
	}
	tree, refs := buildAXSnapshot(out.Nodes, 250)
	m.mu.Lock()
	st.refs = refs
	m.mu.Unlock()
	title, curURL := m.tabMeta(ctx, conn, st)
	m.markActive(sessionID, "读取页面", curURL)
	return mcpserver.BrowserSnapshot{TargetID: st.targetID, Title: title, URL: curURL, Tree: tree}, nil
}

func (m *Manager) Screenshot(ctx context.Context, sessionID string, fullPage bool) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	conn, cfg, err := m.ensureConn(ctx)
	if err != nil {
		return nil, "", err
	}
	st, err := m.ensureTab(ctx, conn, sessionID)
	if err != nil {
		return nil, "", err
	}
	if err := m.checkCurrentTabOrigin(ctx, conn, st, cfg); err != nil {
		return nil, "", err
	}
	params := map[string]any{"format": "png"}
	if fullPage {
		params["captureBeyondViewport"] = true
	}
	raw, err := conn.Call(ctx, st.cdpSessionID, "Page.captureScreenshot", params)
	if err != nil {
		return nil, "", err
	}
	var out struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, "", err
	}
	pngBytes, err := base64.StdEncoding.DecodeString(out.Data)
	if err != nil {
		return nil, "", err
	}
	title, curURL := m.tabMeta(ctx, conn, st)
	m.markActive(sessionID, "后台截屏", curURL)
	return pngBytes, fmt.Sprintf("Background Chrome screenshot of %q (%s)", title, curURL), nil
}

func (m *Manager) resolveRef(st *tabState, ref string) (int, error) {
	m.mu.Lock()
	id, ok := st.refs[strings.TrimSpace(ref)]
	m.mu.Unlock()
	if !ok || id <= 0 {
		return 0, fmt.Errorf("chromeuse: unknown ref %q (call chrome_snapshot first)", ref)
	}
	return id, nil
}

func (m *Manager) elementCenter(ctx context.Context, conn *cdpConn, st *tabState, backendNodeID int) (float64, float64, error) {
	_, _ = conn.Call(ctx, st.cdpSessionID, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": backendNodeID})
	raw, err := conn.Call(ctx, st.cdpSessionID, "DOM.getBoxModel", map[string]any{"backendNodeId": backendNodeID})
	if err != nil {
		return 0, 0, fmt.Errorf("chromeuse: element box model unavailable: %w", err)
	}
	var out struct {
		Model struct {
			Content []float64 `json:"content"`
		} `json:"model"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Model.Content) < 8 {
		return 0, 0, errors.New("chromeuse: empty box model for element")
	}
	q := out.Model.Content
	cx := (q[0] + q[2] + q[4] + q[6]) / 4
	cy := (q[1] + q[3] + q[5] + q[7]) / 4
	return cx, cy, nil
}

func (m *Manager) Click(ctx context.Context, sessionID, ref string) (string, error) {
	if err := m.checkNotStopped(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	conn, cfg, err := m.ensureConn(ctx)
	if err != nil {
		return "", err
	}
	st, err := m.ensureTab(ctx, conn, sessionID)
	if err != nil {
		return "", err
	}
	if err := m.checkCurrentTabOrigin(ctx, conn, st, cfg); err != nil {
		return "", err
	}
	_, curURL := m.tabMeta(ctx, conn, st)
	m.markActive(sessionID, "点击 "+ref, curURL)
	nodeID, err := m.resolveRef(st, ref)
	if err != nil {
		return "", err
	}
	cx, cy, err := m.elementCenter(ctx, conn, st, nodeID)
	if err != nil {
		return "", err
	}
	for _, ev := range []map[string]any{
		{"type": "mouseMoved", "x": cx, "y": cy},
		{"type": "mousePressed", "x": cx, "y": cy, "button": "left", "clickCount": 1},
		{"type": "mouseReleased", "x": cx, "y": cy, "button": "left", "clickCount": 1},
	} {
		if _, err := conn.Call(ctx, st.cdpSessionID, "Input.dispatchMouseEvent", ev); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("Clicked %s at (%.0f, %.0f) in background tab.", ref, cx, cy), nil
}

func (m *Manager) Type(ctx context.Context, sessionID, ref, text string, submit bool) (string, error) {
	if err := m.checkNotStopped(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	conn, cfg, err := m.ensureConn(ctx)
	if err != nil {
		return "", err
	}
	st, err := m.ensureTab(ctx, conn, sessionID)
	if err != nil {
		return "", err
	}
	if err := m.checkCurrentTabOrigin(ctx, conn, st, cfg); err != nil {
		return "", err
	}
	_, curURL := m.tabMeta(ctx, conn, st)
	m.markActive(sessionID, "输入 "+ref, curURL)
	nodeID, err := m.resolveRef(st, ref)
	if err != nil {
		return "", err
	}
	if _, err := conn.Call(ctx, st.cdpSessionID, "DOM.focus", map[string]any{"backendNodeId": nodeID}); err != nil {
		// Fall back to clicking the box center if DOM.focus is rejected by a wrapper.
		if cx, cy, cerr := m.elementCenter(ctx, conn, st, nodeID); cerr == nil {
			_, _ = conn.Call(ctx, st.cdpSessionID, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": cx, "y": cy, "button": "left", "clickCount": 1})
			_, _ = conn.Call(ctx, st.cdpSessionID, "Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": cx, "y": cy, "button": "left", "clickCount": 1})
		}
	}
	if _, err := conn.Call(ctx, st.cdpSessionID, "Input.insertText", map[string]any{"text": text}); err != nil {
		return "", err
	}
	if submit {
		if err := sendCDPKey(ctx, conn, st.cdpSessionID, "Enter"); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("Typed %d chars into %s in background tab.", len([]rune(text)), ref), nil
}

func (m *Manager) PressKey(ctx context.Context, sessionID, key string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	conn, cfg, err := m.ensureConn(ctx)
	if err != nil {
		return "", err
	}
	st, err := m.ensureTab(ctx, conn, sessionID)
	if err != nil {
		return "", err
	}
	if err := m.checkCurrentTabOrigin(ctx, conn, st, cfg); err != nil {
		return "", err
	}
	if err := sendCDPKey(ctx, conn, st.cdpSessionID, key); err != nil {
		return "", err
	}
	return fmt.Sprintf("Pressed %q in background tab.", key), nil
}

func sendCDPKey(ctx context.Context, conn *cdpConn, cdpSessionID, key string) error {
	code := key
	vk := 0
	text := ""
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "enter", "return":
		key, code, vk, text = "Enter", "Enter", 13, "\r"
	case "escape", "esc":
		key, code, vk = "Escape", "Escape", 27
	case "tab":
		key, code, vk = "Tab", "Tab", 9
	case "backspace":
		key, code, vk = "Backspace", "Backspace", 8
	case "space", " ":
		key, code, vk, text = " ", "Space", 32, " "
	case "arrowup":
		key, code, vk = "ArrowUp", "ArrowUp", 38
	case "arrowdown":
		key, code, vk = "ArrowDown", "ArrowDown", 40
	case "arrowleft":
		key, code, vk = "ArrowLeft", "ArrowLeft", 37
	case "arrowright":
		key, code, vk = "ArrowRight", "ArrowRight", 39
	}
	down := map[string]any{"type": "keyDown", "key": key, "code": code}
	up := map[string]any{"type": "keyUp", "key": key, "code": code}
	if vk != 0 {
		down["windowsVirtualKeyCode"] = vk
		up["windowsVirtualKeyCode"] = vk
	}
	if text != "" {
		down["text"] = text
	}
	if _, err := conn.Call(ctx, cdpSessionID, "Input.dispatchKeyEvent", down); err != nil {
		return err
	}
	_, err := conn.Call(ctx, cdpSessionID, "Input.dispatchKeyEvent", up)
	return err
}

func (m *Manager) Scroll(ctx context.Context, sessionID string, dx, dy float64) (string, error) {
	if err := m.checkNotStopped(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	conn, cfg, err := m.ensureConn(ctx)
	if err != nil {
		return "", err
	}
	st, err := m.ensureTab(ctx, conn, sessionID)
	if err != nil {
		return "", err
	}
	if err := m.checkCurrentTabOrigin(ctx, conn, st, cfg); err != nil {
		return "", err
	}
	_, curURL := m.tabMeta(ctx, conn, st)
	m.markActive(sessionID, "滚动页面", curURL)
	// Use window.scrollBy via Runtime.evaluate rather than Input.dispatchMouseEvent(mouseWheel),
	// which can stall waiting for a compositor frame ack in --headless=new background tabs.
	expr := fmt.Sprintf(`(() => { window.scrollBy({left: %g, top: %g, behavior: "instant"}); return JSON.stringify({x: Math.round(window.scrollX), y: Math.round(window.scrollY), h: document.documentElement.scrollHeight}); })()`, dx, dy)
	raw, err := conn.Call(ctx, st.cdpSessionID, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
	})
	if err != nil {
		return "", err
	}
	var resp struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &resp) == nil && resp.Result.Value != "" {
		return fmt.Sprintf("Scrolled background tab by (%.0f, %.0f) -> %s.", dx, dy, resp.Result.Value), nil
	}
	return fmt.Sprintf("Scrolled background tab by (%.0f, %.0f).", dx, dy), nil
}

func (m *Manager) ConsoleAndNetwork(ctx context.Context, sessionID string, limit int) (string, error) {
	if limit <= 0 {
		limit = 40
	}
	m.mu.Lock()
	st := m.sessions[sessionID]
	var out []string
	if st != nil && len(st.logs) > 0 {
		start := 0
		if len(st.logs) > limit {
			start = len(st.logs) - limit
		}
		out = append(out, st.logs[start:]...)
	}
	m.mu.Unlock()
	if len(out) == 0 {
		return "No console or failed network entries recorded yet for this tab.", nil
	}
	return strings.Join(out, "\n"), nil
}

func (m *Manager) EvalJS(ctx context.Context, sessionID, expression string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	conn, cfg, err := m.ensureConn(ctx)
	if err != nil {
		return "", err
	}
	if !cfg.AllowEvalJS {
		return "", errors.New("chromeuse: JavaScript evaluation is disabled in Settings")
	}
	st, err := m.ensureTab(ctx, conn, sessionID)
	if err != nil {
		return "", err
	}
	if err := m.checkCurrentTabOrigin(ctx, conn, st, cfg); err != nil {
		return "", err
	}
	raw, err := conn.Call(ctx, st.cdpSessionID, "Runtime.evaluate", map[string]any{
		"expression":    expression,
		"awaitPromise":  true,
		"returnByValue": true,
	})
	if err != nil {
		return "", err
	}
	var out struct {
		Result struct {
			Type        string `json:"type"`
			Value       any    `json:"value"`
			Description string `json:"description"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return string(raw), nil
	}
	if out.ExceptionDetails != nil {
		return "", fmt.Errorf("chromeuse: JS exception: %s", out.ExceptionDetails.Text)
	}
	if out.Result.Value != nil {
		b, err := json.Marshal(out.Result.Value)
		if err == nil {
			return string(b), nil
		}
		return fmt.Sprint(out.Result.Value), nil
	}
	if out.Result.Description != "" {
		return out.Result.Description, nil
	}
	return out.Result.Type, nil
}

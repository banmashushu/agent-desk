// Package chromeuse implements background-first Chrome automation over either:
//  1. The Agent Desk Chrome Extension WebSocket bridge (127.0.0.1:19222), which
//     attaches to already-open tabs in the user's main Chrome browser with
//     existing login cookies, Chrome's native debugger infobar, and an in-page
//     glowing virtual cursor; or
//  2. Direct loopback Chrome DevTools Protocol (CDP) / --headless=new fallback.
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
	"sort"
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
	chromeHUDHold   = 8 * time.Second
)

// StatusUpdate reports live Chrome Use activity and optional preview frame for
// the floating HUD, titlebar stop pill, and in-app live preview PiP card.
type StatusUpdate struct {
	Active    bool
	Released  bool
	SessionID string
	// ActiveSession is the session still driving Chrome after this update
	// ("" when none). A non-active update for one session (e.g. its release)
	// must not clear global indicators while ActiveSession is set.
	ActiveSession string
	// ActiveLabel describes ActiveSession's latest visible action ("host ·
	// action"), so any update can restore the shared HUD on its own.
	ActiveLabel string
	// Seq orders updates: a consumer must ignore an update older than one it
	// already applied (callbacks run outside the manager lock).
	Seq        uint64
	Action     string
	Host       string
	Title      string
	URL        string
	ViaBridge  bool
	PreviewPNG []byte
}

type tabState struct {
	targetID     string
	cdpSessionID string // non-empty for raw CDP mode
	viaBridge    bool   // true when driven via Chrome Extension bridge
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

// Manager implements mcpserver.BrowserController.
type Manager struct {
	settings        func() config.BrowserUseSettings
	profileDir      string
	activePortPaths []string
	logger          *slog.Logger

	mu          sync.Mutex
	bridge      *bridgeServer
	pairing     *bridgePairing
	conn        *cdpConn
	cmd         *exec.Cmd       // auto-launched Chrome process, if owned by Manager
	cmdDone     <-chan struct{} // closed once cmd.Wait returns
	sessions    map[string]*tabState
	byCDP       map[string]*tabState
	byBridgeTab map[string]*tabState
	lastTab     *tabState
	// history keeps every binding a session made since its last release
	// (a session can SelectTab several tabs in one turn), so ReleaseSession
	// can detach the ones nobody else still holds.
	history      map[string][]*tabState
	onStatus     func(StatusUpdate)
	onUserCancel func(sessionID string)
	stopped      bool
	// canceledSessions are sessions whose Chrome tab the user canceled from
	// Chrome's debugger bar; only they are blocked until their next turn.
	canceledSessions map[string]bool
	// active / activeSession are derived from activity by
	// recomputeActiveLocked: any session live, and the most recent one.
	active        bool
	activeSession string
	activeLabel   string
	activity      map[string]*sessionActivity
	sessionGen    map[string]uint64
	life          map[string]uint64 // current turn lifetime per session
	// beforeTabSend, when set (tests only), runs before a tab command takes
	// the tab lock: it models the scheduling gap a real call can hit there.
	beforeTabSend func(tabID string)
	seq           uint64
	newTimer      func(time.Duration, func()) stopTimer // nil: time.AfterFunc
	// attachGate orders bridge attaches (shared) against a blanket
	// detach_all (exclusive); bridgeTargetLocks order attach and detach of
	// one tab, so a release decided earlier never undoes a newer binding.
	attachGate          sync.RWMutex
	bridgeTargetLocksMu sync.Mutex
	bridgeTargetLocks   map[string]*bridgeTargetLock
}

// NewManager creates a Chrome Use manager and starts the loopback Chrome
// Extension bridge on DefaultBridgePort (best-effort; falls back to raw CDP).
func NewManager(settings func() config.BrowserUseSettings, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	m := &Manager{
		settings:        settings,
		profileDir:      DefaultProfileDir(),
		activePortPaths: DefaultDevToolsActivePortPaths(),
		logger:          logger,
		sessions:        map[string]*tabState{},
		byCDP:           map[string]*tabState{},
		byBridgeTab:     map[string]*tabState{},
		pairing:         newBridgePairing(DefaultBridgePairingPath()),
	}
	if srv, err := startBridgeServer(DefaultBridgePort, logger, m.pairing, m.handleBridgeEvent, m.handleBridgeDetach); err == nil {
		m.bridge = srv
	} else {
		logger.Debug("chromeuse: extension bridge did not bind default port", "port", DefaultBridgePort, "error", err)
	}
	return m
}

// StartBridgeOn starts (or restarts) the extension bridge on a custom port (0 for ephemeral, used in tests).
func (m *Manager) StartBridgeOn(port int) (int, error) {
	m.mu.Lock()
	pairing := m.pairing
	m.mu.Unlock()
	srv, err := startBridgeServer(port, m.logger, pairing, m.handleBridgeEvent, m.handleBridgeDetach)
	if err != nil {
		return 0, err
	}
	m.mu.Lock()
	old := m.bridge
	m.bridge = srv
	m.mu.Unlock()
	if old != nil {
		old.Close()
	}
	return srv.Port(), nil
}

// BridgeConnected reports whether the Agent Desk Chrome Extension is connected.
func (m *Manager) BridgeConnected() bool {
	m.mu.Lock()
	b := m.bridge
	m.mu.Unlock()
	return b != nil && b.Connected()
}

// BridgePaired reports whether a Chrome extension instance has been paired.
func (m *Manager) BridgePaired() bool {
	m.mu.Lock()
	p := m.pairing
	m.mu.Unlock()
	return p != nil && p.Paired()
}

// BeginBridgePairing offers a one-time code (valid a few minutes) that the
// user enters in the Agent Desk extension popup to authorize that instance.
func (m *Manager) BeginBridgePairing() (string, time.Time, error) {
	m.mu.Lock()
	p := m.pairing
	m.mu.Unlock()
	if p == nil {
		return "", time.Time{}, errors.New("chromeuse: extension bridge unavailable")
	}
	return p.BeginPairing()
}

// UnpairBridge forgets the paired extension and drops its connection. When
// it returns, no connection authorized before the call is (or can become)
// the active peer; a pairing completed after the revoke is kept.
func (m *Manager) UnpairBridge() error {
	m.mu.Lock()
	p := m.pairing
	b := m.bridge
	m.mu.Unlock()
	if p == nil {
		return nil
	}
	err := p.Unpair()
	if b != nil {
		b.revokeStale()
	}
	return err
}

// BridgePort returns the loopback port listening for the Chrome Extension, or 0.
func (m *Manager) BridgePort() int {
	m.mu.Lock()
	b := m.bridge
	m.mu.Unlock()
	if b == nil {
		return 0
	}
	return b.Port()
}

// SetOnStatus registers a listener notified whenever an agent actively drives Chrome.
func (m *Manager) SetOnStatus(fn func(StatusUpdate)) {
	m.mu.Lock()
	m.onStatus = fn
	m.mu.Unlock()
}

// SetOnUserCancel registers a callback invoked when the user clicks Cancel on
// Chrome's native `"Agent Desk" started debugging this browser` infobar.
func (m *Manager) SetOnUserCancel(fn func(sessionID string)) {
	m.mu.Lock()
	m.onUserCancel = fn
	m.mu.Unlock()
}

// EmergencyStop halts further Chrome Use calls, detaches Chrome Extension
// debugger sessions, and returns the sessionID that was last driving Chrome.
func (m *Manager) EmergencyStop() string {
	m.mu.Lock()
	m.stopped = true
	m.life = nil // calls in flight belong to turns that are now over
	sid := m.activeSession
	wasActive := m.active
	for _, a := range m.activity {
		a.stop()
	}
	m.activity = nil
	m.recomputeActiveLocked()
	u := StatusUpdate{Active: false, Released: true, Seq: m.nextSeqLocked()}
	cb := m.onStatus
	b := m.bridge
	m.mu.Unlock()

	if b != nil {
		if bc := b.activeConn(); bc != nil {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_, _ = bc.Call(ctx, "detach_all", nil)
			}()
		}
	}
	if wasActive && cb != nil {
		cb(u)
	}
	return sid
}

// BoundSessions returns the session IDs currently holding a Chrome tab binding
// or showing active Chrome status.
func (m *Manager) BoundSessions() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sessions) == 0 && len(m.history) == 0 && len(m.activity) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(m.sessions)+len(m.history)+1)
	out := make([]string, 0, len(m.sessions)+len(m.history)+1)
	for sid := range m.sessions {
		seen[sid] = struct{}{}
		out = append(out, sid)
	}
	// Sessions whose current binding is gone may still hold earlier ones.
	for sid := range m.history {
		if _, ok := seen[sid]; !ok {
			seen[sid] = struct{}{}
			out = append(out, sid)
		}
	}
	for sid := range m.activity {
		if _, ok := seen[sid]; !ok {
			seen[sid] = struct{}{}
			out = append(out, sid)
		}
	}
	return out
}

// sameBinding reports whether a and b are the same browser-side attachment:
// one extension debugger attachment per tab, or one CDP session.
func sameBinding(a, b *tabState) bool {
	if a == nil || b == nil || a.viaBridge != b.viaBridge {
		return false
	}
	if a.viaBridge {
		return a.targetID == b.targetID
	}
	return a.cdpSessionID != "" && a.cdpSessionID == b.cdpSessionID
}

// recordBindingLocked remembers st as bound by sessionID until its release.
func (m *Manager) recordBindingLocked(sessionID string, st *tabState) {
	m.bumpSessionGenLocked(sessionID)
	if m.history == nil {
		m.history = map[string][]*tabState{}
	}
	owned := m.history[sessionID]
	for i, prev := range owned {
		if sameBinding(prev, st) {
			owned[i] = st
			return
		}
	}
	m.history[sessionID] = append(owned, st)
}

// currentHolderLocked returns another session's current binding of st's
// target, if any.
func (m *Manager) currentHolderLocked(sessionID string, st *tabState) *tabState {
	for sid, other := range m.sessions {
		if sid != sessionID && sameBinding(other, st) {
			return other
		}
	}
	return nil
}

// heldByOtherLocked reports whether another not-yet-released session holds
// st's binding now or bound it earlier in its turn (its own release will
// clean it up).
func (m *Manager) heldByOtherLocked(sessionID string, st *tabState) bool {
	if m.currentHolderLocked(sessionID, st) != nil {
		return true
	}
	for sid, owned := range m.history {
		if sid == sessionID {
			continue
		}
		for _, other := range owned {
			if sameBinding(other, st) {
				return true
			}
		}
	}
	return false
}

// unindexLocked drops st's event index entry, re-pointing it at another
// session's current binding of the same target when one exists.
func (m *Manager) unindexLocked(sessionID string, st *tabState) {
	if st.viaBridge {
		if m.byBridgeTab[st.targetID] != st {
			return
		}
		if other := m.currentHolderLocked(sessionID, st); other != nil {
			m.byBridgeTab[st.targetID] = other
		} else {
			delete(m.byBridgeTab, st.targetID)
		}
		return
	}
	if st.cdpSessionID != "" && m.byCDP[st.cdpSessionID] == st {
		delete(m.byCDP, st.cdpSessionID)
	}
}

// forgetBindingsLocked removes matching bindings from every session's history.
func (m *Manager) forgetBindingsLocked(match func(*tabState) bool) {
	for sid, owned := range m.history {
		kept := owned[:0]
		for _, st := range owned {
			if !match(st) {
				kept = append(kept, st)
			}
		}
		if len(kept) == 0 {
			delete(m.history, sid)
		} else {
			m.history[sid] = kept
		}
	}
}

// ReleaseSession detaches Chrome debugger control and dismisses the live
// preview when a session's turn finishes (Done / Interrupted / Failed / closed).
// Every binding the session made since its last release is detached unless
// another session still holds (or held earlier in its own turn) the same
// target. A repeated or late release is a no-op for bindings already gone or
// now held by someone else. Other sessions keep their control untouched.
func (m *Manager) ReleaseSession(sessionID string) {
	m.release(sessionID, 0, false)
}

// ReleaseSessionIfUnchanged releases sessionID only if it has not bound or
// used Chrome again since gen (from BoundSessionGens): a reconciliation based
// on an older snapshot must not end a new turn of the same session. It
// reports whether the release ran.
func (m *Manager) ReleaseSessionIfUnchanged(sessionID string, gen uint64) bool {
	return m.release(sessionID, gen, true)
}

func (m *Manager) release(sessionID string, gen uint64, checkGen bool) bool {
	if sessionID == "" {
		return false
	}
	m.mu.Lock()
	if checkGen && m.sessionGen[sessionID] != gen {
		m.mu.Unlock()
		return false
	}
	// The turn is over: calls still running for it can no longer register,
	// preview or show activity, even after the next turn starts.
	delete(m.life, sessionID)
	cur := m.sessions[sessionID]
	owned := append([]*tabState(nil), m.history[sessionID]...)
	if cur != nil {
		found := false
		for _, st := range owned {
			if sameBinding(st, cur) {
				found = true
				break
			}
		}
		if !found {
			owned = append(owned, cur)
		}
	}
	_, hadActivity := m.activity[sessionID]
	if len(owned) == 0 && !hadActivity {
		m.mu.Unlock()
		return false
	}
	delete(m.sessions, sessionID)
	delete(m.history, sessionID)
	delete(m.sessionGen, sessionID)
	var bridgeTabs, cdpSessions []string
	for _, st := range owned {
		if m.lastTab == st {
			m.lastTab = nil
		}
		m.unindexLocked(sessionID, st)
		if m.heldByOtherLocked(sessionID, st) {
			continue
		}
		if st.viaBridge {
			bridgeTabs = append(bridgeTabs, st.targetID)
		} else if st.cdpSessionID != "" {
			cdpSessions = append(cdpSessions, st.cdpSessionID)
		}
	}
	m.dropActivityLocked(sessionID)
	u := StatusUpdate{Active: false, Released: true, SessionID: sessionID, ActiveSession: m.activeSession, ActiveLabel: m.activeLabel, Seq: m.nextSeqLocked()}
	cb := m.onStatus
	b := m.bridge
	conn := m.conn
	m.mu.Unlock()

	if len(bridgeTabs) > 0 {
		if b != nil {
			if bc := b.activeConn(); bc != nil {
				go m.detachBridgeTabs(bc, bridgeTabs)
			} else {
				m.deleteBridgeTargetLocks(bridgeTabs...)
			}
		} else {
			m.deleteBridgeTargetLocks(bridgeTabs...)
		}
	}
	if len(cdpSessions) > 0 && conn != nil {
		// CDP sessions are unique per attach: a newer binding of the same
		// target has its own session ID, so detaching these cannot hit it.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			for _, cdpSID := range cdpSessions {
				_, _ = conn.Call(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": cdpSID})
			}
		}()
	}
	if cb != nil {
		cb(u)
	}
	return true
}

// ClearEmergencyStop resets the global Chrome Use emergency stop breaker.
func (m *Manager) ClearEmergencyStop() {
	m.mu.Lock()
	m.stopped = false
	m.mu.Unlock()
}

// ClearSessionStop lets a session whose Chrome tab the user canceled use
// Chrome again (called when the user sends that session a new turn).
func (m *Manager) ClearSessionStop(sessionID string) {
	m.mu.Lock()
	delete(m.canceledSessions, sessionID)
	m.mu.Unlock()
}

// IsActive reports whether a session is currently shown as driving Chrome.
func (m *Manager) IsActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

// checkNotStopped is the single gate for every session-scoped Chrome entry
// point: it refuses while the global emergency stop is set or while this
// session's tab was canceled by the user (until ClearSessionStop).
func (m *Manager) checkNotStopped(sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopErrLocked(sessionID)
}

// startOp checks the stop gate and, atomically with it, counts the call as
// in flight until the returned function runs. The returned context carries
// the session's turn lifetime: side effects that land after the turn was
// released (registering a tab, a preview, the active indicator) are refused.
func (m *Manager) startOp(ctx context.Context, sessionID string) (context.Context, func(), error) {
	m.mu.Lock()
	if err := m.stopErrLocked(sessionID); err != nil {
		m.mu.Unlock()
		return ctx, nil, err
	}
	life := m.lifeLocked(sessionID)
	done := m.beginOpLocked(sessionID)
	m.mu.Unlock()
	return context.WithValue(ctx, opLifeKey{}, opLife{sessionID: sessionID, life: life}), done, nil
}

func (m *Manager) stopErrLocked(sessionID string) error {
	if m.stopped {
		return errors.New("chromeuse: halted by user emergency stop; wait for the user's next instruction")
	}
	if m.canceledSessions[sessionID] {
		return errors.New("chromeuse: the user canceled this session's Chrome tab; wait for the user's next instruction")
	}
	return nil
}

// previewFor captures a live-preview frame only while the session may still
// use Chrome, so a stop that lands mid-call never triggers another capture.
func (m *Manager) previewFor(ctx context.Context, sessionID string, st *tabState) []byte {
	m.mu.Lock()
	err := m.opErrLocked(ctx, sessionID)
	m.mu.Unlock()
	if err != nil {
		return nil
	}
	return m.capturePreviewThumb(ctx, st)
}

// FocusLastTab explicitly activates the most recently controlled Chrome tab.
// Prefer FocusSessionTab for UI that knows which session a preview belongs
// to: the most recent tab may belong to a different session.
func (m *Manager) FocusLastTab(ctx context.Context) error {
	m.mu.Lock()
	st := m.lastTab
	m.mu.Unlock()
	if st == nil || st.targetID == "" {
		return errors.New("chromeuse: no active browser tab to focus")
	}
	return m.focusTab(ctx, st)
}

// FocusSessionTab activates the tab currently bound to sessionID, when the
// user clicks "View in Chrome" on that session's live preview. It never falls
// back to another session's tab: a released, canceled or vanished binding is
// an error. A target shared with other sessions is still this session's own.
// Never called automatically, so background mode stays focus-free.
func (m *Manager) FocusSessionTab(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return errors.New("chromeuse: this preview has no owning session; nothing to focus")
	}
	m.mu.Lock()
	st := m.sessions[sessionID]
	m.mu.Unlock()
	if st == nil || st.targetID == "" {
		return errors.New("chromeuse: this session no longer controls a Chrome tab")
	}
	return m.focusTab(ctx, st)
}

func (m *Manager) focusTab(ctx context.Context, st *tabState) error {
	m.mu.Lock()
	conn := m.conn
	m.mu.Unlock()
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if st.viaBridge {
		if bc := m.activeBridge(); bc != nil {
			_, err := bc.Call(tctx, "focus_tab", map[string]any{"tabId": st.targetID})
			return err
		}
		return errors.New("chromeuse: Chrome extension disconnected")
	}
	if conn == nil || !conn.Alive() {
		return errors.New("chromeuse: CDP connection closed")
	}
	if !m.cdpTargetExists(tctx, conn, st.targetID) {
		return errors.New("chromeuse: this session's Chrome tab is gone")
	}
	_, err := conn.Call(tctx, "", "Target.activateTarget", map[string]any{"targetId": st.targetID})
	return err
}

func (m *Manager) markActive(ctx context.Context, sessionID, action, title, rawURL string, viaBridge bool, preview []byte) {
	if rawURL == "about:blank" {
		preview = nil
	}
	host := ""
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		host = u.Host
	}
	m.mu.Lock()
	if m.opErrLocked(ctx, sessionID) != nil {
		// A stop arrived, or this call belongs to a turn that already ended:
		// never show it active, revive its activity or publish its frame.
		m.mu.Unlock()
		return
	}
	if st := m.sessions[sessionID]; st != nil {
		m.lastTab = st
	}
	a := m.activityLocked(sessionID)
	a.label = activityLabel(host, action)
	a.shown = true
	a.epoch++
	a.lastAt = m.nextSeqLocked()
	m.armHoldLocked(sessionID, a)
	m.recomputeActiveLocked()
	u := StatusUpdate{
		Active:        true,
		SessionID:     sessionID,
		ActiveSession: m.activeSession,
		ActiveLabel:   m.activeLabel,
		Action:        action,
		Host:          host,
		Title:         title,
		URL:           rawURL,
		ViaBridge:     viaBridge,
		PreviewPNG:    preview,
		Seq:           m.nextSeqLocked(),
	}
	cb := m.onStatus
	m.mu.Unlock()
	if cb != nil {
		cb(u)
	}
}

// CheckConnection probes the Chrome Extension bridge, native main Chrome
// DevToolsActivePort, or the configured CDP port without launching Chrome.
func (m *Manager) CheckConnection(ctx context.Context) (VersionInfo, error) {
	if m.BridgeConnected() {
		return VersionInfo{Browser: fmt.Sprintf("Chrome Extension Bridge (127.0.0.1:%d)", m.BridgePort())}, nil
	}
	cfg := m.settings()
	if cfg.CDPPort == 0 || cfg.CDPPort == config.DefaultChromeCDPPort {
		if info, err := ProbeDevToolsActivePort(ctx, m.activePortPaths); err == nil {
			return info, nil
		}
	}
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
	oldCmd, oldDone := m.cmd, m.cmdDone
	m.cmd, m.cmdDone = nil, nil
	m.sessions = map[string]*tabState{}
	m.byCDP = map[string]*tabState{}
	m.history = nil
	m.mu.Unlock()

	stopChromeCmd(oldCmd, oldDone)

	cmd, err := launchChrome(cfg, m.profileDir, true)
	if err == nil && cmd != nil {
		reapChromeCmd(cmd)
	}
	return err
}

// Close shuts down the bridge server, CDP connection, and any auto-launched Chrome.
func (m *Manager) Close() {
	m.mu.Lock()
	b := m.bridge
	conn := m.conn
	cmd, cmdDone := m.cmd, m.cmdDone
	m.bridge = nil
	m.conn = nil
	m.cmd = nil
	m.cmdDone = nil
	m.sessions = map[string]*tabState{}
	m.byCDP = map[string]*tabState{}
	m.byBridgeTab = map[string]*tabState{}
	m.history = nil
	for _, a := range m.activity {
		a.stop()
	}
	m.activity = nil
	m.recomputeActiveLocked()
	m.mu.Unlock()
	m.clearBridgeTargetLocks()

	if b != nil {
		b.Close()
	}
	if conn != nil {
		_ = conn.Close()
	}
	stopChromeCmd(cmd, cmdDone)
}

func reapChromeCmd(cmd *exec.Cmd) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cmd.Wait()
	}()
	return done
}

func stopChromeCmd(cmd *exec.Cmd, done <-chan struct{}) {
	if cmd == nil {
		return
	}
	if done != nil {
		select {
		case <-done:
			return
		default:
		}
	}
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if done != nil {
		<-done
	} else {
		_ = cmd.Wait()
	}
}

func (m *Manager) activeBridge() *bridgeConn {
	m.mu.Lock()
	b := m.bridge
	m.mu.Unlock()
	if b == nil {
		return nil
	}
	return b.activeConn()
}

func (m *Manager) handleBridgeEvent(tabID, method string, params json.RawMessage) {
	if tabID == "" {
		return
	}
	m.mu.Lock()
	st := m.byBridgeTab[tabID]
	if st != nil {
		recordCDPLog(st, method, params)
	}
	m.mu.Unlock()
}

// handleBridgeDetach reacts to Chrome detaching the debugger from one tab.
// When the user canceled it (Chrome's debugger bar), only the sessions that
// own that tab are stopped and interrupted; other sessions keep their tabs.
// The global stop (titlebar / HUD) stays EmergencyStop.
func (m *Manager) handleBridgeDetach(tabID, reason string) {
	userCanceled := reason == "canceled_by_user" || reason == "replaced_with_devtools"
	m.mu.Lock()
	var owners []string
	for sid, st := range m.sessions {
		if st.viaBridge && st.targetID == tabID {
			if m.lastTab == st {
				m.lastTab = nil
			}
			delete(m.sessions, sid)
			owners = append(owners, sid)
		}
	}
	sort.Strings(owners)
	delete(m.byBridgeTab, tabID)
	// Chrome already detached this tab: no session's release should detach it.
	m.forgetBindingsLocked(func(st *tabState) bool { return st.viaBridge && st.targetID == tabID })
	onCancel := m.onUserCancel
	var updates []StatusUpdate
	if userCanceled && len(owners) > 0 {
		if m.canceledSessions == nil {
			m.canceledSessions = map[string]bool{}
		}
		for _, sid := range owners {
			m.canceledSessions[sid] = true
			delete(m.life, sid)
			m.dropActivityLocked(sid)
			// Every owner's preview goes, idle or not, with the sequence of
			// this moment: a newer frame of the same session (the user
			// continued it) is kept by the per-session order.
			updates = append(updates, StatusUpdate{Active: false, Released: true, SessionID: sid, ActiveSession: m.activeSession, ActiveLabel: m.activeLabel, Seq: m.nextSeqLocked()})
		}
	}
	statusCB := m.onStatus
	m.mu.Unlock()
	m.deleteBridgeTargetLocks(tabID)

	if !userCanceled {
		return
	}
	if len(owners) == 0 {
		m.logger.Debug("chromeuse: user canceled a tab no session owns", "tab", tabID)
		return
	}
	if statusCB != nil {
		for _, u := range updates {
			statusCB(u)
		}
	}
	if onCancel != nil {
		for _, sid := range owners {
			onCancel(sid)
		}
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
	for sid, st := range m.sessions {
		if !st.viaBridge {
			delete(m.sessions, sid)
		}
	}
	m.byCDP = map[string]*tabState{}
	// CDP sessions died with the old connection; nothing left to detach.
	m.forgetBindingsLocked(func(st *tabState) bool { return !st.viaBridge })
	m.mu.Unlock()

	port := cfg.EffectiveCDPPort()
	var info VersionInfo
	var err error
	// Priority #2 (after Chrome Extension): native main Chrome DevToolsActivePort
	// (enabled via chrome://inspect/#remote-debugging, zero extension install needed).
	if cfg.CDPPort == 0 || cfg.CDPPort == config.DefaultChromeCDPPort {
		info, err = ProbeDevToolsActivePort(ctx, m.activePortPaths)
	} else {
		err = errors.New("custom CDP port configured")
	}
	if err != nil {
		// Priority #3: explicit loopback CDP port.
		info, err = Probe(ctx, port)
	}
	if err != nil {
		// Priority #4: auto-launch isolated --headless=new Chrome profile.
		if !cfg.AutoLaunch {
			return nil, cfg, fmt.Errorf("chromeuse: no Chrome extension (127.0.0.1:%d), DevToolsActivePort, or CDP on 127.0.0.1:%d", m.BridgePort(), port)
		}
		cmd, lerr := launchChrome(cfg, m.profileDir, false)
		if lerr != nil {
			return nil, cfg, lerr
		}
		cmdDone := reapChromeCmd(cmd)
		info, err = waitForCDP(ctx, port, launchReadyWait)
		if err != nil {
			stopChromeCmd(cmd, cmdDone)
			return nil, cfg, err
		}
		m.mu.Lock()
		oldCmd, oldDone := m.cmd, m.cmdDone
		m.cmd, m.cmdDone = cmd, cmdDone
		m.mu.Unlock()
		stopChromeCmd(oldCmd, oldDone)
	}
	if !isLoopbackWS(info.WebSocketDebuggerURL) {
		return nil, cfg, fmt.Errorf("chromeuse: refusing non-loopback CDP endpoint %q", info.WebSocketDebuggerURL)
	}
	conn, err := dialCDP(ctx, info.WebSocketDebuggerURL, m.handleEvent)
	if err != nil {
		return nil, cfg, err
	}
	m.mu.Lock()
	if m.conn != nil && m.conn.Alive() {
		existing := m.conn
		m.mu.Unlock()
		_ = conn.Close()
		return existing, cfg, nil
	}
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
	if st != nil {
		recordCDPLog(st, method, params)
	}
	m.mu.Unlock()
}

func recordCDPLog(st *tabState, method string, params json.RawMessage) {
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
}

func (m *Manager) callTab(ctx context.Context, st *tabState, method string, params any) (json.RawMessage, error) {
	if st.viaBridge {
		bc := m.activeBridge()
		if bc == nil {
			return nil, errors.New("chromeuse: Chrome extension disconnected")
		}
		wait, err := m.sendTabCommand(ctx, bc, st.targetID, method, params)
		if err != nil {
			return nil, err
		}
		return wait(ctx)
	}
	if err := m.opEnded(ctx); err != nil {
		return nil, err
	}
	m.mu.Lock()
	conn := m.conn
	m.mu.Unlock()
	if conn == nil || !conn.Alive() {
		return nil, errors.New("chromeuse: CDP connection closed")
	}
	return conn.Call(ctx, st.cdpSessionID, method, params)
}

// sendTabCommand checks that the call may still drive the browser and writes
// its cdp_command under the tab's lock, the lock a release's detach_tab and
// a new attach_tab of the tab also take. The extension attaches a tab on
// demand for cdp_command, so the order is verifiable: a command checked and
// written before the detach arrives before it; one that would come after the
// release ended its turn is refused instead of re-attaching the tab. Only
// the write is under the lock: replies, and other tabs, stay concurrent.
func (m *Manager) sendTabCommand(ctx context.Context, bc *bridgeConn, tabID, method string, params any) (func(context.Context) (json.RawMessage, error), error) {
	if hook := m.beforeTabSend; hook != nil {
		hook(tabID)
	}
	unlock := m.lockBridgeTarget(tabID)
	defer unlock()
	if err := m.opEnded(ctx); err != nil {
		return nil, err
	}
	return bc.send("cdp_command", map[string]any{
		"tabId":  tabID,
		"method": method,
		"params": params,
	})
}

func (m *Manager) showInPageCursor(ctx context.Context, st *tabState, x, y float64, label string, ripple bool) {
	if m.opEnded(ctx) != nil {
		return
	}
	if st.viaBridge {
		bc := m.activeBridge()
		if bc == nil {
			return
		}
		_, _ = bc.Call(ctx, "show_cursor", map[string]any{
			"tabId":  st.targetID,
			"x":      x,
			"y":      y,
			"label":  label,
			"ripple": ripple,
		})
		return
	}
	// Over native CDP (e.g. DevToolsActivePort connected to main Chrome), render
	// the exact same non-intrusive Shadow-DOM glowing virtual cursor via Runtime.evaluate.
	lblJSON, _ := json.Marshal(label)
	expr := fmt.Sprintf(`((x,y,label,ripple)=>{const ID="__agent_desk_virtual_cursor_root";let r=document.getElementById(ID);if(!r){r=document.createElement("div");r.id=ID;r.setAttribute("aria-hidden","true");r.style.cssText="position:fixed;inset:0;pointer-events:none;z-index:2147483647;overflow:hidden;";const s=r.attachShadow({mode:"open"});s.innerHTML='<style>.p{position:fixed;top:0;left:0;pointer-events:none;transition:transform 220ms cubic-bezier(.22,1,.36,1),opacity 200ms ease;filter:drop-shadow(0 0 8px rgba(56,189,248,.78)) drop-shadow(0 2px 6px rgba(0,0,0,.35))}.b{position:absolute;left:18px;top:18px;padding:2px 8px;border-radius:999px;background:rgba(15,23,42,.9);color:#f8fafc;font:600 11px/16px -apple-system,sans-serif;white-space:nowrap;border:1px solid rgba(56,189,248,.45)}.c{position:fixed;width:34px;height:34px;margin:-17px 0 0 -17px;border-radius:50%%;border:2px solid rgba(56,189,248,.95);background:rgba(56,189,248,.18);pointer-events:none;animation:r 520ms cubic-bezier(.16,1,.3,1) forwards}@keyframes r{0%%{transform:scale(.25);opacity:.95}100%%{transform:scale(2.1);opacity:0}}</style><div class="p" id="p" style="opacity:0"><svg width="24" height="24" viewBox="0 0 24 24" fill="none"><path d="M4 2L4 19L8.6 14.8L12.1 21.5L14.8 20.1L11.4 13.6L18.2 13.6L4 2Z" fill="#0f172a" stroke="#fff" stroke-width="1.6" stroke-linejoin="round"/></svg><div class="b" id="b" style="display:none"></div></div>';(document.documentElement||document.body).appendChild(r);}const s=r.shadowRoot,p=s.getElementById("p"),b=s.getElementById("b");p.style.opacity="1";p.style.transform="translate3d("+Math.round(x-4)+"px,"+Math.round(y-2)+"px,0)";if(label){b.textContent=label;b.style.display="block";}else{b.style.display="none";}if(ripple){const c=document.createElement("div");c.className="c";c.style.left=Math.round(x)+"px";c.style.top=Math.round(y)+"px";s.appendChild(c);setTimeout(()=>c.remove(),560);}clearTimeout(window.__adCT);window.__adCT=setTimeout(()=>{p.style.opacity="0";},5000);})(%g,%g,%s,%t)`, x, y, string(lblJSON), ripple)
	_, _ = m.callTab(ctx, st, "Runtime.evaluate", map[string]any{"expression": expr})
}

func (m *Manager) attachBridgeTab(ctx context.Context, bc *bridgeConn, sessionID, tabID string) (*tabState, error) {
	st, legacyUndo, err := m.attachBridgeTabOrdered(ctx, bc, sessionID, tabID)
	if legacyUndo {
		// The refused attach could not be undone per tab (old extension):
		// use the same guarded fallback as a release. It runs after the tab
		// lock and the shared attachGate are released, since it takes the
		// gate exclusively, and only when no session holds any bridge tab.
		go m.detachAllIfNoBridgeBinding(bc)
	}
	return st, err
}

// attachBridgeTabOrdered attaches and registers under the tab lock. When a
// stop or the end of the call's turn refuses registration, an attach the
// extension already confirmed is undone (unless someone now holds the tab);
// legacyUndo reports that the extension does not know detach_tab.
func (m *Manager) attachBridgeTabOrdered(ctx context.Context, bc *bridgeConn, sessionID, tabID string) (st *tabState, legacyUndo bool, err error) {
	// Ordered against a pending release's detach of the same tab (and a
	// detach_all fallback): see binding_order.go.
	unlock := m.lockBridgeTarget(tabID)
	defer unlock()
	if _, err := bc.Call(ctx, "attach_tab", map[string]any{"tabId": tabID}); err != nil {
		return nil, false, fmt.Errorf("chromeuse: attach extension tab %s: %w", tabID, err)
	}
	st = &tabState{
		targetID:  tabID,
		viaBridge: true,
		refs:      map[string]int{},
	}
	m.mu.Lock()
	// Re-check at registration: a stop, or the end of this call's turn, that
	// arrived during attach_tab must not leave the tab registered to it.
	if err := m.opErrLocked(ctx, sessionID); err != nil {
		held := m.anyBridgeBindingLocked(func(st *tabState) bool { return st.targetID == tabID })
		m.mu.Unlock()
		if !held {
			// The attach did happen: undo it while still holding the tab
			// lock, so a new owner attaching next is not affected. Errors of
			// unknown outcome (timeout, transport) are left alone.
			dctx, cancel := context.WithTimeout(context.Background(), bridgeDetachTimeout)
			_, derr := bc.Call(dctx, "detach_tab", map[string]any{"tabId": tabID})
			cancel()
			legacyUndo = isUnsupportedBridgeAction(derr)
		}
		return nil, legacyUndo, err
	}
	if prev := m.sessions[sessionID]; prev != nil {
		// The previous binding stays in history (still attached) until this
		// session's release; only its event index moves to a current holder.
		delete(m.sessions, sessionID)
		m.unindexLocked(sessionID, prev)
	}
	m.sessions[sessionID] = st
	m.byBridgeTab[tabID] = st
	m.recordBindingLocked(sessionID, st)
	m.mu.Unlock()
	return st, false, nil
}

func (m *Manager) ensureTab(ctx context.Context, sessionID string) (*tabState, config.BrowserUseSettings, error) {
	cfg := m.settings()
	// Every tool that may open or attach a tab passes here: a session that was
	// stopped (globally or by canceling its tab), or a call whose turn ended,
	// must not get a new tab.
	m.mu.Lock()
	err := m.opErrLocked(ctx, sessionID)
	m.mu.Unlock()
	if err != nil {
		return nil, cfg, err
	}
	// Priority #1: Chrome Extension Bridge connected to user's main Chrome.
	if bc := m.activeBridge(); bc != nil {
		m.mu.Lock()
		st := m.sessions[sessionID]
		m.mu.Unlock()
		if st != nil && st.viaBridge {
			if _, err := m.callTab(ctx, st, "Runtime.evaluate", map[string]any{"expression": "1"}); err == nil {
				return st, cfg, nil
			}
		}
		// A failed liveness check of a call whose turn ended (or that was
		// stopped) must not open a replacement tab.
		if err := m.opEnded(ctx); err != nil {
			return nil, cfg, err
		}
		raw, err := bc.Call(ctx, "new_tab", map[string]any{"url": "about:blank"})
		if err != nil {
			return nil, cfg, err
		}
		var created bridgeTabInfo
		if err := json.Unmarshal(raw, &created); err != nil || created.TargetID == "" {
			return nil, cfg, errors.New("chromeuse: extension new_tab returned empty targetId")
		}
		st, err = m.attachBridgeTab(ctx, bc, sessionID, created.TargetID)
		return st, cfg, err
	}

	// Priority #2: Direct loopback CDP / --headless=new fallback.
	conn, cfg, err := m.ensureConn(ctx)
	if err != nil {
		return nil, cfg, err
	}
	m.mu.Lock()
	st := m.sessions[sessionID]
	m.mu.Unlock()
	if st != nil && !st.viaBridge {
		// Check target liveness at browser level (fast, never blocked by heavy SPA JS)
		// so we never abandon a busy Kibana/React tab for a blank about:blank tab.
		if m.cdpTargetExists(ctx, conn, st.targetID) {
			return st, cfg, nil
		}
	}
	if err := m.opEnded(ctx); err != nil {
		return nil, cfg, err
	}
	raw, err := conn.Call(ctx, "", "Target.createTarget", map[string]any{
		"url":        "about:blank",
		"background": true,
	})
	if err != nil {
		return nil, cfg, fmt.Errorf("chromeuse: create background tab: %w", err)
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.TargetID == "" {
		return nil, cfg, errors.New("chromeuse: Target.createTarget returned empty targetId")
	}
	st, err = m.attachTarget(ctx, conn, sessionID, created.TargetID)
	return st, cfg, err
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
	if err := m.opErrLocked(ctx, sessionID); err != nil {
		m.mu.Unlock()
		dctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		_, _ = conn.Call(dctx, "", "Target.detachFromTarget", map[string]any{"sessionId": attached.SessionID})
		cancel()
		return nil, err
	}
	if prev := m.sessions[sessionID]; prev != nil {
		delete(m.sessions, sessionID)
		m.unindexLocked(sessionID, prev)
	}
	m.sessions[sessionID] = st
	m.byCDP[st.cdpSessionID] = st
	m.recordBindingLocked(sessionID, st)
	m.mu.Unlock()

	// Enable core domains with bounded per-domain timeouts; avoid eager DOM/Accessibility
	// enable on attach so heavy SPA tabs (e.g. Kibana Discover) stay responsive.
	for _, domain := range []string{"Page.enable", "Runtime.enable", "Log.enable", "Network.enable"} {
		dctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		_, _ = conn.Call(dctx, st.cdpSessionID, domain, nil)
		cancel()
	}
	return st, nil
}

func (m *Manager) cdpTargetExists(ctx context.Context, conn *cdpConn, targetID string) bool {
	if targetID == "" {
		return false
	}
	tctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := conn.Call(tctx, "", "Target.getTargets", nil)
	if err != nil {
		return false
	}
	var out struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
		} `json:"targetInfos"`
	}
	if json.Unmarshal(raw, &out) != nil {
		return false
	}
	for _, t := range out.TargetInfos {
		if t.TargetID == targetID {
			return true
		}
	}
	return false
}

func (m *Manager) tabMeta(ctx context.Context, st *tabState) (title, curURL string) {
	raw, err := m.callTab(ctx, st, "Runtime.evaluate", map[string]any{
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

func (m *Manager) checkCurrentTabOrigin(ctx context.Context, st *tabState, cfg config.BrowserUseSettings) error {
	_, curURL := m.tabMeta(ctx, st)
	curURL = strings.TrimSpace(curURL)
	if curURL == "" {
		return errors.New("chromeuse: unable to determine current tab origin (fail-closed)")
	}
	if curURL == "about:blank" {
		return nil
	}
	return CheckURL(curURL, cfg)
}

func (m *Manager) rollbackTabBinding(sessionID string, st, prev *tabState) {
	if st == nil {
		return
	}
	m.mu.Lock()
	if m.sessions[sessionID] == st {
		delete(m.sessions, sessionID)
	}
	if m.lastTab == st {
		m.lastTab = nil
	}
	if owned := m.history[sessionID]; len(owned) > 0 {
		kept := owned[:0]
		for _, item := range owned {
			if !sameBinding(item, st) {
				kept = append(kept, item)
			}
		}
		if len(kept) == 0 {
			delete(m.history, sessionID)
		} else {
			m.history[sessionID] = kept
		}
	}
	m.unindexLocked(sessionID, st)
	// Restore the session's previous binding if it was still owned before this rejected SelectTab.
	if prev != nil && !sameBinding(prev, st) && m.sessions[sessionID] == nil {
		for _, item := range m.history[sessionID] {
			if sameBinding(item, prev) {
				m.sessions[sessionID] = prev
				if prev.viaBridge {
					m.byBridgeTab[prev.targetID] = prev
				} else if prev.cdpSessionID != "" {
					m.byCDP[prev.cdpSessionID] = prev
				}
				break
			}
		}
	}
	held := m.heldByOtherLocked(sessionID, st)
	b := m.bridge
	conn := m.conn
	m.mu.Unlock()

	if held {
		return
	}
	if st.viaBridge {
		if b != nil {
			if bc := b.activeConn(); bc != nil {
				m.detachBridgeTabs(bc, []string{st.targetID})
			}
		}
		return
	}
	if st.cdpSessionID != "" && conn != nil {
		dctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = conn.Call(dctx, "", "Target.detachFromTarget", map[string]any{"sessionId": st.cdpSessionID})
	}
}

func (m *Manager) capturePreviewThumb(ctx context.Context, st *tabState) []byte {
	tctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := m.callTab(tctx, st, "Page.captureScreenshot", map[string]any{"format": "png"})
	if err != nil {
		return nil
	}
	var out struct {
		Data string `json:"data"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Data == "" {
		return nil
	}
	b, err := base64.StdEncoding.DecodeString(out.Data)
	if err != nil {
		return nil
	}
	return b
}

func (m *Manager) ListTabs(ctx context.Context, sessionID string) ([]mcpserver.BrowserTab, error) {
	ctx, opDone, stopErr := m.startOp(ctx, sessionID)
	if stopErr != nil {
		return nil, stopErr
	}
	defer opDone()
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()

	m.mu.Lock()
	var currentID string
	if st := m.sessions[sessionID]; st != nil {
		currentID = st.targetID
	}
	m.mu.Unlock()

	if bc := m.activeBridge(); bc != nil {
		raw, err := bc.Call(ctx, "list_tabs", nil)
		if err != nil {
			return nil, err
		}
		var list []bridgeTabInfo
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
		tabs := make([]mcpserver.BrowserTab, 0, len(list))
		for _, t := range list {
			tabs = append(tabs, mcpserver.BrowserTab{
				TargetID: t.TargetID,
				Title:    t.Title,
				URL:      t.URL,
				Current:  t.TargetID == currentID,
			})
		}
		return tabs, nil
	}

	conn, _, err := m.ensureConn(ctx)
	if err != nil {
		return nil, err
	}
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
	tabs := make([]mcpserver.BrowserTab, 0, len(out.TargetInfos))
	for _, t := range out.TargetInfos {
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
	ctx, opDone, stopErr := m.startOp(ctx, sessionID)
	if stopErr != nil {
		return mcpserver.BrowserTab{}, stopErr
	}
	defer opDone()
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	cfg := m.settings()
	if strings.TrimSpace(rawURL) == "" {
		rawURL = "about:blank"
	}
	if err := CheckURL(rawURL, cfg); err != nil {
		return mcpserver.BrowserTab{}, err
	}

	var st *tabState
	var err error
	if bc := m.activeBridge(); bc != nil {
		raw, cerr := bc.Call(ctx, "new_tab", map[string]any{"url": rawURL})
		if cerr != nil {
			return mcpserver.BrowserTab{}, cerr
		}
		var created bridgeTabInfo
		if err := json.Unmarshal(raw, &created); err != nil || created.TargetID == "" {
			return mcpserver.BrowserTab{}, errors.New("chromeuse: extension failed to create tab")
		}
		st, err = m.attachBridgeTab(ctx, bc, sessionID, created.TargetID)
		if err != nil {
			return mcpserver.BrowserTab{}, err
		}
	} else {
		conn, _, cerr := m.ensureConn(ctx)
		if cerr != nil {
			return mcpserver.BrowserTab{}, cerr
		}
		raw, cerr := conn.Call(ctx, "", "Target.createTarget", map[string]any{
			"url":        rawURL,
			"background": true,
		})
		if cerr != nil {
			return mcpserver.BrowserTab{}, cerr
		}
		var created struct {
			TargetID string `json:"targetId"`
		}
		if err := json.Unmarshal(raw, &created); err != nil || created.TargetID == "" {
			return mcpserver.BrowserTab{}, errors.New("chromeuse: failed to create tab")
		}
		st, err = m.attachTarget(ctx, conn, sessionID, created.TargetID)
		if err != nil {
			return mcpserver.BrowserTab{}, err
		}
	}
	m.waitPageReady(ctx, st)
	title, curURL := m.tabMeta(ctx, st)
	if curURL == "" {
		curURL = rawURL
	}
	m.markActive(ctx, sessionID, "新建标签页", title, curURL, st.viaBridge, m.previewFor(ctx, sessionID, st))
	return mcpserver.BrowserTab{TargetID: st.targetID, Title: title, URL: curURL, Current: true}, nil
}

func (m *Manager) SelectTab(ctx context.Context, sessionID, targetID string) (mcpserver.BrowserTab, error) {
	ctx, opDone, stopErr := m.startOp(ctx, sessionID)
	if stopErr != nil {
		return mcpserver.BrowserTab{}, stopErr
	}
	defer opDone()
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	cfg := m.settings()
	tid := strings.TrimSpace(targetID)

	m.mu.Lock()
	prev := m.sessions[sessionID]
	m.mu.Unlock()

	var st *tabState
	var err error
	if bc := m.activeBridge(); bc != nil {
		st, err = m.attachBridgeTab(ctx, bc, sessionID, tid)
		if err != nil {
			return mcpserver.BrowserTab{}, err
		}
	} else {
		conn, _, cerr := m.ensureConn(ctx)
		if cerr != nil {
			return mcpserver.BrowserTab{}, cerr
		}
		st, err = m.attachTarget(ctx, conn, sessionID, tid)
		if err != nil {
			return mcpserver.BrowserTab{}, err
		}
	}
	if err := m.checkCurrentTabOrigin(ctx, st, cfg); err != nil {
		m.rollbackTabBinding(sessionID, st, prev)
		return mcpserver.BrowserTab{}, err
	}
	title, curURL := m.tabMeta(ctx, st)
	m.markActive(ctx, sessionID, "接管标签页", title, curURL, st.viaBridge, m.previewFor(ctx, sessionID, st))
	return mcpserver.BrowserTab{TargetID: st.targetID, Title: title, URL: curURL, Current: true}, nil
}

func (m *Manager) Navigate(ctx context.Context, sessionID, rawURL string) (mcpserver.BrowserTab, error) {
	ctx, opDone, stopErr := m.startOp(ctx, sessionID)
	if stopErr != nil {
		return mcpserver.BrowserTab{}, stopErr
	}
	defer opDone()
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	cfg := m.settings()
	if err := CheckURL(rawURL, cfg); err != nil {
		return mcpserver.BrowserTab{}, err
	}

	// When the Chrome Extension is connected, prefer attaching to an already-open
	// matching tab in the user's main Chrome so existing SSO/Okta state is preserved.
	if bc := m.activeBridge(); bc != nil {
		if matched, exact := m.findMatchingBridgeTab(ctx, bc, rawURL); matched != "" {
			st, err := m.attachBridgeTab(ctx, bc, sessionID, matched)
			if err != nil {
				return mcpserver.BrowserTab{}, err
			}
			if !exact {
				if _, err := m.callTab(ctx, st, "Page.navigate", map[string]any{"url": rawURL}); err != nil {
					return mcpserver.BrowserTab{}, err
				}
				m.waitPageReady(ctx, st)
			}
			title, curURL := m.tabMeta(ctx, st)
			if curURL == "" {
				curURL = rawURL
			}
			m.markActive(ctx, sessionID, "接管已打开网页", title, curURL, true, m.previewFor(ctx, sessionID, st))
			return mcpserver.BrowserTab{TargetID: st.targetID, Title: title, URL: curURL, Current: true}, nil
		}
	} else if conn, _, cerr := m.ensureConn(ctx); cerr == nil {
		// Over native CDP (e.g. DevToolsActivePort), also reuse an already-open matching
		// tab in the user's main Chrome rather than creating a duplicate tab.
		if matched, exact := m.findMatchingCDPTarget(ctx, conn, rawURL); matched != "" {
			st, err := m.attachTarget(ctx, conn, sessionID, matched)
			if err != nil {
				return mcpserver.BrowserTab{}, err
			}
			if !exact {
				if _, err := m.callTab(ctx, st, "Page.navigate", map[string]any{"url": rawURL}); err != nil {
					return mcpserver.BrowserTab{}, err
				}
				m.waitPageReady(ctx, st)
			}
			title, curURL := m.tabMeta(ctx, st)
			if curURL == "" {
				curURL = rawURL
			}
			m.markActive(ctx, sessionID, "接管已打开网页", title, curURL, false, m.previewFor(ctx, sessionID, st))
			return mcpserver.BrowserTab{TargetID: st.targetID, Title: title, URL: curURL, Current: true}, nil
		}
	}

	st, _, err := m.ensureTab(ctx, sessionID)
	if err != nil {
		return mcpserver.BrowserTab{}, err
	}
	m.markActive(ctx, sessionID, "打开网页", "", rawURL, st.viaBridge, nil)
	if _, err := m.callTab(ctx, st, "Page.navigate", map[string]any{"url": rawURL}); err != nil {
		return mcpserver.BrowserTab{}, err
	}
	m.waitPageReady(ctx, st)
	title, curURL := m.tabMeta(ctx, st)
	if curURL == "" {
		curURL = rawURL
	}
	m.markActive(ctx, sessionID, "打开网页", title, curURL, st.viaBridge, m.previewFor(ctx, sessionID, st))
	return mcpserver.BrowserTab{TargetID: st.targetID, Title: title, URL: curURL, Current: true}, nil
}

func (m *Manager) findMatchingBridgeTab(ctx context.Context, bc *bridgeConn, targetURL string) (tabID string, exact bool) {
	want, err := url.Parse(targetURL)
	if err != nil || want.Host == "" {
		return "", false
	}
	raw, err := bc.Call(ctx, "list_tabs", nil)
	if err != nil {
		return "", false
	}
	var tabs []bridgeTabInfo
	if json.Unmarshal(raw, &tabs) != nil {
		return "", false
	}
	var hostMatch string
	for _, t := range tabs {
		if t.URL == targetURL {
			return t.TargetID, true
		}
		if u, err := url.Parse(t.URL); err == nil && strings.EqualFold(u.Host, want.Host) {
			if strings.HasPrefix(u.Path, want.Path) && hostMatch == "" {
				hostMatch = t.TargetID
			}
		}
	}
	return hostMatch, false
}

func (m *Manager) findMatchingCDPTarget(ctx context.Context, conn *cdpConn, targetURL string) (targetID string, exact bool) {
	want, err := url.Parse(targetURL)
	if err != nil || want.Host == "" {
		return "", false
	}
	raw, err := conn.Call(ctx, "", "Target.getTargets", nil)
	if err != nil {
		return "", false
	}
	var out struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
			URL      string `json:"url"`
		} `json:"targetInfos"`
	}
	if json.Unmarshal(raw, &out) != nil {
		return "", false
	}
	var hostMatch string
	for _, t := range out.TargetInfos {
		if t.Type != "page" {
			continue
		}
		if t.URL == targetURL {
			return t.TargetID, true
		}
		if u, err := url.Parse(t.URL); err == nil && strings.EqualFold(u.Host, want.Host) {
			if strings.HasPrefix(u.Path, want.Path) && hostMatch == "" {
				hostMatch = t.TargetID
			}
		}
	}
	return hostMatch, false
}

func (m *Manager) waitPageReady(ctx context.Context, st *tabState) {
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := m.callTab(ctx, st, "Runtime.evaluate", map[string]any{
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
	ctx, opDone, stopErr := m.startOp(ctx, sessionID)
	if stopErr != nil {
		return mcpserver.BrowserSnapshot{}, stopErr
	}
	defer opDone()
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	st, cfg, err := m.ensureTab(ctx, sessionID)
	if err != nil {
		return mcpserver.BrowserSnapshot{}, err
	}
	if err := m.checkCurrentTabOrigin(ctx, st, cfg); err != nil {
		return mcpserver.BrowserSnapshot{}, err
	}
	raw, err := m.callTab(ctx, st, "Accessibility.getFullAXTree", nil)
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
	title, curURL := m.tabMeta(ctx, st)
	m.markActive(ctx, sessionID, "读取页面", title, curURL, st.viaBridge, nil)
	return mcpserver.BrowserSnapshot{TargetID: st.targetID, Title: title, URL: curURL, Tree: tree}, nil
}

func (m *Manager) Screenshot(ctx context.Context, sessionID string, fullPage bool) ([]byte, string, error) {
	ctx, opDone, stopErr := m.startOp(ctx, sessionID)
	if stopErr != nil {
		return nil, "", stopErr
	}
	defer opDone()
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	st, cfg, err := m.ensureTab(ctx, sessionID)
	if err != nil {
		return nil, "", err
	}
	if err := m.checkCurrentTabOrigin(ctx, st, cfg); err != nil {
		return nil, "", err
	}
	params := map[string]any{"format": "png"}
	if fullPage {
		params["captureBeyondViewport"] = true
	}
	raw, err := m.callTab(ctx, st, "Page.captureScreenshot", params)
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
	title, curURL := m.tabMeta(ctx, st)
	m.markActive(ctx, sessionID, "后台截屏", title, curURL, st.viaBridge, pngBytes)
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

func (m *Manager) elementCenter(ctx context.Context, st *tabState, backendNodeID int) (float64, float64, error) {
	_, _ = m.callTab(ctx, st, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": backendNodeID})
	raw, err := m.callTab(ctx, st, "DOM.getBoxModel", map[string]any{"backendNodeId": backendNodeID})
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
	ctx, opDone, stopErr := m.startOp(ctx, sessionID)
	if stopErr != nil {
		return "", stopErr
	}
	defer opDone()
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	st, cfg, err := m.ensureTab(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if err := m.checkCurrentTabOrigin(ctx, st, cfg); err != nil {
		return "", err
	}
	nodeID, err := m.resolveRef(st, ref)
	if err != nil {
		return "", err
	}
	cx, cy, err := m.elementCenter(ctx, st, nodeID)
	if err != nil {
		return "", err
	}
	m.showInPageCursor(ctx, st, cx, cy, "点击 "+ref, true)
	for _, ev := range []map[string]any{
		{"type": "mouseMoved", "x": cx, "y": cy},
		{"type": "mousePressed", "x": cx, "y": cy, "button": "left", "clickCount": 1},
		{"type": "mouseReleased", "x": cx, "y": cy, "button": "left", "clickCount": 1},
	} {
		if _, err := m.callTab(ctx, st, "Input.dispatchMouseEvent", ev); err != nil {
			return "", err
		}
	}
	title, curURL := m.tabMeta(ctx, st)
	m.markActive(ctx, sessionID, "点击 "+ref, title, curURL, st.viaBridge, m.previewFor(ctx, sessionID, st))
	return fmt.Sprintf("Clicked %s at (%.0f, %.0f) in background tab.", ref, cx, cy), nil
}

func (m *Manager) Type(ctx context.Context, sessionID, ref, text string, submit bool) (string, error) {
	ctx, opDone, stopErr := m.startOp(ctx, sessionID)
	if stopErr != nil {
		return "", stopErr
	}
	defer opDone()
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	st, cfg, err := m.ensureTab(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if err := m.checkCurrentTabOrigin(ctx, st, cfg); err != nil {
		return "", err
	}
	nodeID, err := m.resolveRef(st, ref)
	if err != nil {
		return "", err
	}
	if cx, cy, cerr := m.elementCenter(ctx, st, nodeID); cerr == nil {
		m.showInPageCursor(ctx, st, cx, cy, "输入 "+ref, true)
	}
	if _, err := m.callTab(ctx, st, "DOM.focus", map[string]any{"backendNodeId": nodeID}); err != nil {
		if cx, cy, cerr := m.elementCenter(ctx, st, nodeID); cerr == nil {
			_, _ = m.callTab(ctx, st, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": cx, "y": cy, "button": "left", "clickCount": 1})
			_, _ = m.callTab(ctx, st, "Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": cx, "y": cy, "button": "left", "clickCount": 1})
		}
	}
	if _, err := m.callTab(ctx, st, "Input.insertText", map[string]any{"text": text}); err != nil {
		return "", err
	}
	if submit {
		if err := m.sendCDPKey(ctx, st, "Enter"); err != nil {
			return "", err
		}
	}
	title, curURL := m.tabMeta(ctx, st)
	m.markActive(ctx, sessionID, "输入 "+ref, title, curURL, st.viaBridge, m.previewFor(ctx, sessionID, st))
	return fmt.Sprintf("Typed %d chars into %s in background tab.", len([]rune(text)), ref), nil
}

func (m *Manager) PressKey(ctx context.Context, sessionID, key string) (string, error) {
	ctx, opDone, stopErr := m.startOp(ctx, sessionID)
	if stopErr != nil {
		return "", stopErr
	}
	defer opDone()
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	st, cfg, err := m.ensureTab(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if err := m.checkCurrentTabOrigin(ctx, st, cfg); err != nil {
		return "", err
	}
	if err := m.sendCDPKey(ctx, st, key); err != nil {
		return "", err
	}
	title, curURL := m.tabMeta(ctx, st)
	m.markActive(ctx, sessionID, "按键 "+key, title, curURL, st.viaBridge, m.previewFor(ctx, sessionID, st))
	return fmt.Sprintf("Pressed %q in background tab.", key), nil
}

func (m *Manager) sendCDPKey(ctx context.Context, st *tabState, key string) error {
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
	if _, err := m.callTab(ctx, st, "Input.dispatchKeyEvent", down); err != nil {
		return err
	}
	_, err := m.callTab(ctx, st, "Input.dispatchKeyEvent", up)
	return err
}

func (m *Manager) Scroll(ctx context.Context, sessionID string, dx, dy float64) (string, error) {
	ctx, opDone, stopErr := m.startOp(ctx, sessionID)
	if stopErr != nil {
		return "", stopErr
	}
	defer opDone()
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	st, cfg, err := m.ensureTab(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if err := m.checkCurrentTabOrigin(ctx, st, cfg); err != nil {
		return "", err
	}
	expr := fmt.Sprintf(`(() => { window.scrollBy({left: %g, top: %g, behavior: "instant"}); return JSON.stringify({x: Math.round(window.scrollX), y: Math.round(window.scrollY), h: document.documentElement.scrollHeight}); })()`, dx, dy)
	raw, err := m.callTab(ctx, st, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
	})
	if err != nil {
		return "", err
	}
	title, curURL := m.tabMeta(ctx, st)
	m.markActive(ctx, sessionID, "滚动页面", title, curURL, st.viaBridge, m.previewFor(ctx, sessionID, st))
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
	ctx, opDone, stopErr := m.startOp(ctx, sessionID)
	if stopErr != nil {
		return "", stopErr
	}
	defer opDone()
	if limit <= 0 {
		limit = 40
	}
	m.mu.Lock()
	st := m.sessions[sessionID]
	m.mu.Unlock()
	if st == nil {
		return "No console or failed network entries recorded yet for this tab.", nil
	}
	tctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	if err := m.checkCurrentTabOrigin(tctx, st, m.settings()); err != nil {
		return "", err
	}
	m.mu.Lock()
	var out []string
	if len(st.logs) > 0 {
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
	ctx, opDone, stopErr := m.startOp(ctx, sessionID)
	if stopErr != nil {
		return "", stopErr
	}
	defer opDone()
	ctx, cancel := context.WithTimeout(ctx, cdpCallTimeout)
	defer cancel()
	st, cfg, err := m.ensureTab(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if !cfg.AllowEvalJS {
		return "", errors.New("chromeuse: JavaScript evaluation is disabled in Settings")
	}
	if err := m.checkCurrentTabOrigin(ctx, st, cfg); err != nil {
		return "", err
	}
	raw, err := m.callTab(ctx, st, "Runtime.evaluate", map[string]any{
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

// Package remote provides an opt-in, bearer-token-protected local/LAN mobile
// web companion and webhook bridge so users can monitor all engines (Claude,
// Codex, Antigravity, ZCode, OpenCode, etc.), approve pending tool requests,
// and send follow-up instructions from their phone or chat client.
package remote

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

// Backend is the session interface driven by the remote bridge (implemented by *app.Desk).
type Backend interface {
	Sessions() []agent.Snapshot
	Respond(sessionID, approvalID string, decision agent.Decision) error
	Send(sessionID, text string) error
	Interrupt(sessionID string) error
	Subscribe(fn func()) (cancel func())
}

// Bridge manages the lifecycle of the remote approval HTTP server and webhook dispatcher.
type Bridge struct {
	backend Backend
	logger  *slog.Logger

	mu       sync.Mutex
	cfg      config.RemoteSettings
	srv      *http.Server
	addr     string
	unsub    func()
	seenAsk  map[string]bool
	lastStat map[string]agent.Status
}

// NewBridge creates a stopped Bridge ready to Apply configuration.
func NewBridge(backend Backend, logger *slog.Logger) *Bridge {
	if logger == nil {
		logger = slog.Default()
	}
	return &Bridge{
		backend:  backend,
		logger:   logger,
		seenAsk:  map[string]bool{},
		lastStat: map[string]agent.Status{},
	}
}

// Apply starts, restarts, or stops the remote bridge to match cfg.
func (b *Bridge) Apply(cfg config.RemoteSettings) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !cfg.Enabled {
		b.stopLocked()
		b.cfg = cfg
		return nil
	}
	if strings.TrimSpace(cfg.Token) == "" {
		cfg.EnsureToken()
	}
	needRestart := b.srv == nil || b.cfg.Port != cfg.Port || b.cfg.BindLAN != cfg.BindLAN
	b.cfg = cfg
	if !needRestart {
		return nil
	}
	b.stopLocked()

	bindAddr := fmt.Sprintf("%s:%d", cfg.BindHost(), cfg.EffectivePort())
	ln, err := net.Listen("tcp", bindAddr)
	if err != nil {
		return fmt.Errorf("remote: listen %s: %w", bindAddr, err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", b.handleUI)
	mux.HandleFunc("/api/sessions", b.requireAuth(b.handleSessions))
	mux.HandleFunc("/api/approve", b.requireAuth(b.handleApprove))
	mux.HandleFunc("/api/send", b.requireAuth(b.handleSend))
	mux.HandleFunc("/api/interrupt", b.requireAuth(b.handleInterrupt))

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	b.srv = srv
	b.addr = ln.Addr().String()
	if b.backend != nil {
		b.seedStateLocked()
		b.unsub = b.backend.Subscribe(b.onBackendChange)
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			b.logger.Warn("remote approval bridge stopped", "error", err)
		}
	}()
	b.logger.Info("remote approval bridge started", "addr", b.addr, "lan", cfg.BindLAN)
	return nil
}

// Close shuts down the HTTP server and unsubscribes from backend events.
func (b *Bridge) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopLocked()
}

// Status reports whether the bridge is running and returns its reachable URL.
func (b *Bridge) Status() (running bool, url string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.srv == nil || b.addr == "" {
		return false, ""
	}
	host := "127.0.0.1"
	if b.cfg.BindLAN {
		if ip := localLANIP(); ip != "" {
			host = ip
		}
	}
	_, port, _ := net.SplitHostPort(b.addr)
	return true, fmt.Sprintf("http://%s:%s/?token=%s", host, port, b.cfg.Token)
}

func (b *Bridge) stopLocked() {
	if b.unsub != nil {
		b.unsub()
		b.unsub = nil
	}
	if b.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_ = b.srv.Shutdown(ctx)
		cancel()
		b.srv = nil
	}
	b.addr = ""
}

func (b *Bridge) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		expected := b.cfg.Token
		b.mu.Unlock()

		got := strings.TrimSpace(r.Header.Get("X-Agent-Desk-Token"))
		if got == "" {
			if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
				got = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
			}
		}
		if expected == "" || len(got) != len(expected) || subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

type apiApproval struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Detail  string `json:"detail"`
	CanSess bool   `json:"canSession"`
}

type apiSession struct {
	ID        string        `json:"id"`
	Title     string        `json:"title"`
	Provider  string        `json:"provider"`
	Status    string        `json:"status"`
	Branch    string        `json:"branch,omitempty"`
	Cwd       string        `json:"cwd,omitempty"`
	LastReply string        `json:"lastReply,omitempty"`
	Approvals []apiApproval `json:"approvals,omitempty"`
}

func (b *Bridge) handleSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var out []apiSession
	if b.backend != nil {
		for _, s := range b.backend.Sessions() {
			item := apiSession{
				ID:        s.ID,
				Title:     s.Title,
				Provider:  agent.ProviderDisplayName(s.Provider),
				Status:    statusText(s.Status),
				Branch:    s.Branch,
				Cwd:       s.Cwd,
				LastReply: lastReplySnippet(s, 360),
			}
			for _, ap := range s.Approvals {
				if ap.Kind == agent.ApprovalQuestion || ap.Partial {
					continue
				}
				title := ap.Title
				if title == "" {
					title = "Approval Request"
				}
				item.Approvals = append(item.Approvals, apiApproval{
					ID:      ap.ID,
					Title:   title,
					Detail:  ap.Detail,
					CanSess: ap.Offers(agent.AllowForSession),
				})
			}
			out = append(out, item)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"sessions": out})
}

func (b *Bridge) handleApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SessionID  string `json:"sessionId"`
		ApprovalID string `json:"approvalId"`
		Decision   string `json:"decision"` // "allow", "allow_session", "deny"
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	var dec agent.Decision
	switch strings.ToLower(strings.TrimSpace(req.Decision)) {
	case "allow":
		dec = agent.Allow
	case "allow_session", "session":
		dec = agent.AllowForSession
	case "deny":
		dec = agent.Deny
	default:
		http.Error(w, "invalid decision", http.StatusBadRequest)
		return
	}
	if b.backend == nil {
		http.Error(w, "backend unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := b.backend.Respond(req.SessionID, req.ApprovalID, dec); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func (b *Bridge) handleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SessionID string `json:"sessionId"`
		Text      string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.SessionID) == "" || strings.TrimSpace(req.Text) == "" {
		http.Error(w, "sessionId and text are required", http.StatusBadRequest)
		return
	}
	if b.backend == nil {
		http.Error(w, "backend unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := b.backend.Send(req.SessionID, req.Text); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func (b *Bridge) handleInterrupt(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if b.backend == nil {
		http.Error(w, "backend unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := b.backend.Interrupt(req.SessionID); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func (b *Bridge) handleUI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(mobileUIHTML))
}

func statusText(st agent.Status) string {
	switch st {
	case agent.StatusWorking:
		return "working"
	case agent.StatusWaiting:
		return "waiting"
	case agent.StatusDone:
		return "done"
	case agent.StatusFailed:
		return "failed"
	case agent.StatusInterrupted:
		return "interrupted"
	default:
		return "idle"
	}
}

func lastReplySnippet(s agent.Snapshot, maxRunes int) string {
	if s.Live != nil && strings.TrimSpace(s.Live.Text) != "" {
		return trimRunes(strings.TrimSpace(s.Live.Text), maxRunes)
	}
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Items[i].Kind == agent.ItemAgent && strings.TrimSpace(s.Items[i].Text) != "" {
			return trimRunes(strings.TrimSpace(s.Items[i].Text), maxRunes)
		}
	}
	return ""
}

func trimRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func localLANIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil || ipNet.IP.IsLoopback() {
				continue
			}
			if ip4 := ipNet.IP.To4(); ip4 != nil {
				return ip4.String()
			}
		}
	}
	return ""
}

// Package remote provides an opt-in, bearer-token-protected local/LAN mobile
// web companion and webhook bridge so users can take over any session across
// all engines (Claude, Codex, Antigravity, ZCode, OpenCode, etc.), inspect full
// transcripts & diffs, answer approvals/questions, launch new worktree tasks,
// and send follow-up instructions from their phone or browser.
package remote

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/internal/config"
)

const (
	maxMobileToolText  = 6000
	maxMobilePatchSize = 48 * 1024
)

// Backend is the core session interface driven by the remote bridge (implemented by *app.Desk).
type Backend interface {
	Sessions() []agent.Snapshot
	Respond(sessionID, approvalID string, decision agent.Decision) error
	Send(sessionID, text string) error
	Interrupt(sessionID string) error
	Subscribe(fn func()) (cancel func())
}

// SessionCreator is optionally implemented by Backend (e.g. *app.Desk) to
// support launching new sessions directly from the mobile companion.
type SessionCreator interface {
	Providers() []agent.Provider
	NewSession(req app.NewSessionRequest) (string, error)
	Rename(sessionID, title string) error
}

// SessionController is optionally implemented by Backend to answer structured
// questions and toggle Plan mode / permissions remotely.
type SessionController interface {
	Answer(sessionID, approvalID string, answers map[string][]string) error
	SetPlanMode(sessionID string, on bool) error
	SetPermission(sessionID string, p agent.Permission) error
}

// ChangeInspector is optionally implemented by Backend to expose live git
// file changes & diff patches for a session.
type ChangeInspector interface {
	Changes(s agent.Snapshot) changes.Result
	RefreshChanges(s agent.Snapshot)
}

// WorkflowGate describes a paused human-gate node inside a running workflow
// awaiting remote approval.
type WorkflowGate struct {
	RunID        string `json:"runId"`
	RunTitle     string `json:"runTitle"`
	WorkflowName string `json:"workflowName,omitempty"`
	NodeID       string `json:"nodeId"`
	NodeTitle    string `json:"nodeTitle"`
	Summary      string `json:"summary,omitempty"`
	StartedAt    int64  `json:"startedAt,omitempty"`
}

// WorkflowGateBackend exposes pending workflow human gates and lets the remote
// companion approve them without tying internal/remote to internal/workflow.
type WorkflowGateBackend interface {
	PendingWorkflowGates() []WorkflowGate
	ApproveWorkflowGate(runID, nodeID, note string) error
}

// Bridge manages the lifecycle of the remote task-takeover HTTP server and webhook dispatcher.
type Bridge struct {
	backend Backend
	logger  *slog.Logger

	mu          sync.Mutex
	cfg         config.RemoteSettings
	settings    *config.Store
	envs        *config.Environments
	workflows   WorkflowGateBackend
	srv         *http.Server
	addr        string
	unsub       func()
	seenAsk     map[string]bool
	lastStat    map[string]agent.Status
	channelJobs map[string]channelReplyJob
	channelLog  []ChannelMessage
	seenEvents  map[string]time.Time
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

// AttachStores provides settings (for default permissions & worktree pref) and
// saved project environments (for the mobile New Task workspace picker).
func (b *Bridge) AttachStores(settings *config.Store, envs *config.Environments) {
	b.mu.Lock()
	b.settings = settings
	b.envs = envs
	b.mu.Unlock()
}

// AttachWorkflows connects a workflow engine adapter so the remote companion
// can surface paused human gates and approve them from mobile/web.
func (b *Bridge) AttachWorkflows(wf WorkflowGateBackend) {
	b.mu.Lock()
	b.workflows = wf
	b.mu.Unlock()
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
	mux.HandleFunc("/api/meta", b.requireAuth(b.handleMeta))
	mux.HandleFunc("/api/sessions", b.requireAuth(b.handleSessions))
	mux.HandleFunc("/api/session", b.requireAuth(b.handleSessionDetail))
	mux.HandleFunc("/api/session/new", b.requireAuth(b.handleNewSession))
	mux.HandleFunc("/api/approve", b.requireAuth(b.handleApprove))
	mux.HandleFunc("/api/workflow/approve-gate", b.requireAuth(b.handleApproveWorkflowGate))
	mux.HandleFunc("/api/answer", b.requireAuth(b.handleAnswer))
	mux.HandleFunc("/api/mode", b.requireAuth(b.handleMode))
	mux.HandleFunc("/api/send", b.requireAuth(b.handleSend))
	mux.HandleFunc("/api/interrupt", b.requireAuth(b.handleInterrupt))
	b.registerChannelRoutes(mux)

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
	b.logger.Info("remote bridge started", "addr", b.addr, "lan", cfg.BindLAN)
	return nil
}

// Close shuts down the HTTP server and unsubscribes from backend events.
func (b *Bridge) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopLocked()
}

// Status reports whether the bridge is running and returns its primary reachable URL.
func (b *Bridge) Status() (running bool, url string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.statusLocked()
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

type apiProvider struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type apiWorkspace struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type apiQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type apiQuestion struct {
	ID          string              `json:"id"`
	Header      string              `json:"header,omitempty"`
	Text        string              `json:"text"`
	MultiSelect bool                `json:"multiSelect,omitempty"`
	AllowOther  bool                `json:"allowOther,omitempty"`
	Secret      bool                `json:"secret,omitempty"`
	Options     []apiQuestionOption `json:"options,omitempty"`
}

type apiApproval struct {
	ID        string        `json:"id"`
	Kind      string        `json:"kind"` // "approval" or "question"
	Title     string        `json:"title"`
	Detail    string        `json:"detail,omitempty"`
	CanSess   bool          `json:"canSession,omitempty"`
	Questions []apiQuestion `json:"questions,omitempty"`
}

type apiSession struct {
	ID         string        `json:"id"`
	Title      string        `json:"title"`
	ProviderID string        `json:"providerId"`
	Provider   string        `json:"provider"`
	Model      string        `json:"model,omitempty"`
	Status     string        `json:"status"`
	PlanMode   bool          `json:"planMode,omitempty"`
	Permission string        `json:"permission,omitempty"`
	Branch     string        `json:"branch,omitempty"`
	Cwd        string        `json:"cwd,omitempty"`
	UpdatedAt  int64         `json:"updatedAt,omitempty"`
	LastReply  string        `json:"lastReply,omitempty"`
	Approvals  []apiApproval `json:"approvals,omitempty"`
}

type apiItem struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"` // "user", "agent", "tool", "thinking", "note"
	Title  string   `json:"title,omitempty"`
	Text   string   `json:"text,omitempty"`
	Failed bool     `json:"failed,omitempty"`
	Files  []string `json:"files,omitempty"`
}

type apiStep struct {
	Title  string `json:"title"`
	Status string `json:"status"`
}

type apiFileChange struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary,omitempty"`
}

type apiChanges struct {
	State     string          `json:"state"`
	Branch    string          `json:"branch,omitempty"`
	Files     []apiFileChange `json:"files,omitempty"`
	Patch     string          `json:"patch,omitempty"`
	Truncated bool            `json:"truncated,omitempty"`
}

func (b *Bridge) handleMeta(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var providers []apiProvider
	canCreate := false
	if creator, ok := b.backend.(SessionCreator); ok {
		canCreate = true
		for _, p := range creator.Providers() {
			providers = append(providers, apiProvider{
				ID:   string(p),
				Name: agent.ProviderDisplayName(p),
			})
		}
	}

	seenPaths := map[string]bool{}
	var workspaces []apiWorkspace
	addWS := func(name, p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		if seenPaths[clean] {
			return
		}
		seenPaths[clean] = true
		if name == "" {
			name = filepath.Base(clean)
		}
		workspaces = append(workspaces, apiWorkspace{Name: name, Path: clean})
	}

	b.mu.Lock()
	envs := b.envs
	settings := b.settings
	b.mu.Unlock()

	if envs != nil {
		for _, env := range envs.List() {
			addWS(env.Name, env.Path)
		}
	}
	if b.backend != nil {
		snaps := b.backend.Sessions()
		sort.Slice(snaps, func(i, j int) bool {
			return snaps[i].UpdatedAt.After(snaps[j].UpdatedAt)
		})
		for _, s := range snaps {
			dir := s.Repo
			if dir == "" {
				dir = s.Cwd
			}
			addWS("", dir)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && len(workspaces) == 0 {
		addWS("~", home)
	}

	defaultWT := true
	if settings != nil {
		defaultWT = settings.Get().Worktree
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"canCreate":       canCreate,
		"providers":       providers,
		"workspaces":      workspaces,
		"defaultWorktree": defaultWT,
	})
}

func (b *Bridge) handleSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var out []apiSession
	if b.backend != nil {
		snaps := b.backend.Sessions()
		sort.Slice(snaps, func(i, j int) bool {
			return snaps[i].UpdatedAt.After(snaps[j].UpdatedAt)
		})
		for _, s := range snaps {
			// Skip internal workflow worker sessions unless they actively need approval.
			if strings.TrimSpace(s.WorkflowRunID) != "" && len(s.Approvals) == 0 {
				continue
			}
			out = append(out, toAPISession(s))
		}
	}
	b.mu.Lock()
	wf := b.workflows
	b.mu.Unlock()
	var gates []WorkflowGate
	if wf != nil {
		gates = wf.PendingWorkflowGates()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"sessions":      out,
		"workflowGates": gates,
	})
}

func (b *Bridge) handleSessionDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}
	if b.backend == nil {
		http.Error(w, "backend unavailable", http.StatusServiceUnavailable)
		return
	}
	var found *agent.Snapshot
	for _, s := range b.backend.Sessions() {
		if s.ID == id {
			cp := s
			found = &cp
			break
		}
	}
	if found == nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	items := make([]apiItem, 0, len(found.Items))
	for _, it := range found.Items {
		items = append(items, toAPIItem(it))
	}
	var live *apiItem
	if found.Live != nil {
		li := toAPIItem(*found.Live)
		live = &li
	}
	steps := make([]apiStep, 0, len(found.Steps))
	for _, st := range found.Steps {
		steps = append(steps, apiStep{Title: st.Title, Status: string(st.Status)})
	}

	var ch apiChanges
	if inspector, ok := b.backend.(ChangeInspector); ok {
		if r.URL.Query().Get("refreshChanges") == "1" {
			inspector.RefreshChanges(*found)
		}
		res := inspector.Changes(*found)
		ch = toAPIChanges(res)
	}

	_, canControl := b.backend.(SessionController)
	perms := make([]string, 0, 4)
	for _, p := range agent.Permissions(found.Provider) {
		perms = append(perms, string(p))
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"session":     toAPISession(*found),
		"items":       items,
		"live":        live,
		"steps":       steps,
		"changes":     ch,
		"canControl":  canControl,
		"permissions": perms,
	})
}

func (b *Bridge) handleNewSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	creator, ok := b.backend.(SessionCreator)
	if !ok {
		http.Error(w, "session creation unsupported", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Provider string `json:"provider"`
		Cwd      string `json:"cwd"`
		Prompt   string `json:"prompt"`
		Worktree bool   `json:"worktree"`
		PlanMode bool   `json:"planMode"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	cwd := strings.TrimSpace(req.Cwd)
	if cwd == "" {
		http.Error(w, "cwd is required", http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(cwd, "~/") || cwd == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			if cwd == "~" {
				cwd = home
			} else {
				cwd = filepath.Join(home, cwd[2:])
			}
		}
	}
	cwd = filepath.Clean(cwd)
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		http.Error(w, "directory does not exist: "+cwd, http.StatusBadRequest)
		return
	}

	prov := agent.Provider(strings.TrimSpace(req.Provider))
	if !prov.Valid() {
		if ps := creator.Providers(); len(ps) > 0 {
			prov = ps[0]
		} else {
			prov = agent.Claude
		}
	}

	b.mu.Lock()
	settings := b.settings
	envs := b.envs
	b.mu.Unlock()

	perm := agent.DefaultPermission(prov)
	if settings != nil {
		perm = config.NewSessionPermission(settings.Get(), envs, prov, cwd)
	}
	if req.PlanMode {
		perm = agent.FitPermission(prov, agent.PermissionPlan)
	}
	var envVars []string
	if envs != nil {
		for _, env := range envs.List() {
			if filepath.Clean(env.Path) == cwd {
				envVars = env.EnvList()
				break
			}
		}
	}

	sid, err := creator.NewSession(app.NewSessionRequest{
		Provider:   prov,
		Cwd:        cwd,
		Worktree:   req.Worktree,
		Permission: perm,
		Env:        envVars,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.PlanMode {
		if ctrl, ok := b.backend.(SessionController); ok {
			_ = ctrl.SetPlanMode(sid, true)
		}
	}
	if prompt := strings.TrimSpace(req.Prompt); prompt != "" {
		if err := b.backend.Send(sid, prompt); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "sessionId": sid})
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

func (b *Bridge) handleApproveWorkflowGate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	b.mu.Lock()
	wf := b.workflows
	b.mu.Unlock()
	if wf == nil {
		http.Error(w, "workflow engine unavailable", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		RunID  string `json:"runId"`
		NodeID string `json:"nodeId"`
		Note   string `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	req.RunID = strings.TrimSpace(req.RunID)
	req.NodeID = strings.TrimSpace(req.NodeID)
	if req.RunID == "" || req.NodeID == "" {
		http.Error(w, "runId and nodeId are required", http.StatusBadRequest)
		return
	}
	if err := wf.ApproveWorkflowGate(req.RunID, req.NodeID, strings.TrimSpace(req.Note)); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func (b *Bridge) handleAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctrl, ok := b.backend.(SessionController)
	if !ok {
		http.Error(w, "answering questions unsupported", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		SessionID  string              `json:"sessionId"`
		ApprovalID string              `json:"approvalId"`
		Answers    map[string][]string `json:"answers"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if err := ctrl.Answer(req.SessionID, req.ApprovalID, req.Answers); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func (b *Bridge) handleMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctrl, ok := b.backend.(SessionController)
	if !ok {
		http.Error(w, "mode control unsupported", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		SessionID  string `json:"sessionId"`
		PlanMode   *bool  `json:"planMode,omitempty"`
		Permission string `json:"permission,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if req.PlanMode != nil {
		if err := ctrl.SetPlanMode(req.SessionID, *req.PlanMode); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if p := strings.TrimSpace(req.Permission); p != "" {
		if err := ctrl.SetPermission(req.SessionID, agent.Permission(p)); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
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

func generateCSPNonce() (string, error) {
	var buf [18]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf[:]), nil
}

func (b *Bridge) handleUI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	nonce, err := generateCSPNonce()
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; script-src 'nonce-"+nonce+"'; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
	_, _ = w.Write([]byte(renderMobileUI(nonce)))
}

func toAPISession(s agent.Snapshot) apiSession {
	item := apiSession{
		ID:         s.ID,
		Title:      s.Title,
		ProviderID: string(s.Provider),
		Provider:   agent.ProviderDisplayName(s.Provider),
		Model:      s.Model,
		Status:     statusText(s.Status),
		PlanMode:   s.PlanMode,
		Permission: string(s.Permission),
		Branch:     s.Branch,
		Cwd:        s.Cwd,
		UpdatedAt:  s.UpdatedAt.UnixMilli(),
		LastReply:  lastReplySnippet(s, 260),
	}
	for _, ap := range s.Approvals {
		if ap.Partial {
			continue
		}
		if ap.Kind == agent.ApprovalQuestion && len(ap.Questions) > 0 {
			qs := make([]apiQuestion, 0, len(ap.Questions))
			for _, q := range ap.Questions {
				opts := make([]apiQuestionOption, 0, len(q.Options))
				for _, o := range q.Options {
					opts = append(opts, apiQuestionOption{Label: o.Label, Description: o.Description})
				}
				qs = append(qs, apiQuestion{
					ID:          q.ID,
					Header:      q.Header,
					Text:        q.Text,
					MultiSelect: q.MultiSelect,
					AllowOther:  q.AllowOther,
					Secret:      q.Secret,
					Options:     opts,
				})
			}
			item.Approvals = append(item.Approvals, apiApproval{
				ID:        ap.ID,
				Kind:      "question",
				Title:     ap.Title,
				Detail:    ap.Detail,
				Questions: qs,
			})
			continue
		}
		title := ap.Title
		if title == "" {
			title = "Approval Request"
		}
		item.Approvals = append(item.Approvals, apiApproval{
			ID:      ap.ID,
			Kind:    "approval",
			Title:   title,
			Detail:  ap.Detail,
			CanSess: ap.Offers(agent.AllowForSession),
		})
	}
	return item
}

func toAPIItem(it agent.Item) apiItem {
	var kind string
	text := it.Text
	switch it.Kind {
	case agent.ItemUser:
		kind = "user"
	case agent.ItemAgent:
		kind = "agent"
	case agent.ItemTool:
		kind = "tool"
		text = trimRunes(text, maxMobileToolText)
	case agent.ItemThinking:
		kind = "thinking"
		text = trimRunes(text, maxMobileToolText)
	default:
		kind = "note"
	}
	return apiItem{
		ID:     it.ID,
		Kind:   kind,
		Title:  it.Title,
		Text:   text,
		Failed: it.Failed,
		Files:  it.Files,
	}
}

func toAPIChanges(res changes.Result) apiChanges {
	var state string
	switch res.State {
	case changes.Ready:
		state = "ready"
	case changes.NotRepo:
		state = "not_repo"
	case changes.Failed:
		state = "failed"
	default:
		state = "loading"
	}
	files := make([]apiFileChange, 0, len(res.Changes.Files))
	for _, f := range res.Changes.Files {
		files = append(files, apiFileChange{
			Path:    f.Path,
			Status:  f.Status,
			Added:   f.Added,
			Deleted: f.Deleted,
			Binary:  f.Binary,
		})
	}
	patch := res.Changes.Patch
	truncated := res.Changes.Truncated
	if len(patch) > maxMobilePatchSize {
		patch = patch[:maxMobilePatchSize] + "\n… (patch truncated for mobile preview)"
		truncated = true
	}
	return apiChanges{
		State:     state,
		Branch:    res.Changes.Branch,
		Files:     files,
		Patch:     patch,
		Truncated: truncated,
	}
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

// localLANIP returns the preferred non-loopback IPv4 address for LAN/Tailscale
// access (preferring private RFC1918 LAN addresses like 192.168.x.x / 10.x.x.x
// first, then Tailscale 100.64.0.0/10 CGNAT addresses).
func localLANIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var tailscaleIP, fallbackIP string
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
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLinkLocalUnicast() {
				continue
			}
			// RFC1918 private LAN (192.168.x.x, 10.x.x.x, 172.16-31.x.x)
			if ip4[0] == 192 && ip4[1] == 168 || ip4[0] == 10 || (ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31) {
				return ip4.String()
			}
			// Tailscale CGNAT (100.64.0.0/10)
			if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
				if tailscaleIP == "" {
					tailscaleIP = ip4.String()
				}
				continue
			}
			if fallbackIP == "" {
				fallbackIP = ip4.String()
			}
		}
	}
	if tailscaleIP != "" {
		return tailscaleIP
	}
	return fallbackIP
}

package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
)

type fakeBackend struct {
	mu       sync.Mutex
	sessions []agent.Snapshot
	approved []string
	answered []string
	sent     []string
	created  []app.NewSessionRequest
	planSet  map[string]bool
	subs     []func()
}

func (f *fakeBackend) Providers() []agent.Provider {
	return []agent.Provider{agent.Claude, agent.Codex, "zcode"}
}
func (f *fakeBackend) Sessions() []agent.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agent.Snapshot(nil), f.sessions...)
}
func (f *fakeBackend) NewSession(req app.NewSessionRequest) (string, error) {
	f.mu.Lock()
	f.created = append(f.created, req)
	id := "new-s1"
	f.sessions = append(f.sessions, agent.Snapshot{
		ID:       id,
		Title:    "Remote Task",
		Provider: req.Provider,
		Cwd:      req.Cwd,
		Status:   agent.StatusIdle,
	})
	f.mu.Unlock()
	return id, nil
}
func (f *fakeBackend) Rename(string, string) error { return nil }
func (f *fakeBackend) Respond(sid, aid string, d agent.Decision) error {
	f.mu.Lock()
	f.approved = append(f.approved, sid+":"+aid+":"+string(d))
	f.mu.Unlock()
	return nil
}
func (f *fakeBackend) Answer(sid, aid string, answers map[string][]string) error {
	f.mu.Lock()
	f.answered = append(f.answered, sid+":"+aid+":"+strings.Join(answers["q1"], ","))
	f.mu.Unlock()
	return nil
}
func (f *fakeBackend) SetPlanMode(sid string, on bool) error {
	f.mu.Lock()
	if f.planSet == nil {
		f.planSet = map[string]bool{}
	}
	f.planSet[sid] = on
	f.mu.Unlock()
	return nil
}
func (f *fakeBackend) SetPermission(string, agent.Permission) error { return nil }
func (f *fakeBackend) Changes(agent.Snapshot) changes.Result {
	return changes.Result{
		State: changes.Ready,
		Changes: gitx.Changes{
			Branch: "feat/mobile",
			Files:  []gitx.FileChange{{Path: "main.go", Status: "modified", Added: 5, Deleted: 1}},
			Patch:  "diff --git a/main.go b/main.go\n+hello\n",
		},
	}
}
func (f *fakeBackend) RefreshChanges(agent.Snapshot) {}
func (f *fakeBackend) Send(sid, text string) error {
	f.mu.Lock()
	f.sent = append(f.sent, sid+":"+text)
	f.mu.Unlock()
	return nil
}
func (f *fakeBackend) Interrupt(string) error { return nil }
func (f *fakeBackend) Subscribe(fn func()) func() {
	f.mu.Lock()
	f.subs = append(f.subs, fn)
	f.mu.Unlock()
	return func() {}
}

func TestBridgeFullTakeoverCreateAnswerAndWebhook(t *testing.T) {
	var webhookBody string
	var whMu sync.Mutex
	whSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r.Body)
		whMu.Lock()
		webhookBody = buf.String()
		whMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer whSrv.Close()

	workDir := t.TempDir()
	fb := &fakeBackend{
		sessions: []agent.Snapshot{
			{
				ID:       "s1",
				Title:    "Fix Auth",
				Provider: "zcode",
				Cwd:      workDir,
				Status:   agent.StatusWaiting,
				Items: []agent.Item{
					{ID: "u1", Kind: agent.ItemUser, Text: "Fix login bug"},
					{ID: "a1", Kind: agent.ItemAgent, Text: "Found the issue in auth.go"},
				},
				Approvals: []agent.Approval{
					{ID: "ap1", Title: "go test ./...", Detail: "Run unit tests", Options: []agent.Decision{agent.Allow, agent.AllowForSession, agent.Deny}},
					{ID: "ap2", Kind: agent.ApprovalQuestion, Title: "Choose strategy", Questions: []agent.Question{{ID: "q1", Text: "Use JWT?", Options: []agent.QuestionOption{{Label: "Yes"}}}}},
				},
			},
		},
	}

	b := NewBridge(fb, nil)
	defer b.Close()

	cfg := config.RemoteSettings{
		Enabled:    true,
		Port:       19457,
		Token:      "test-secret-token-1234",
		WebhookURL: whSrv.URL,
		NotifyAsk:  true,
	}
	if err := b.Apply(cfg); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	running, fullURL := b.Status()
	if !running || !strings.Contains(fullURL, "test-secret-token-1234") {
		t.Fatalf("Status = (%v, %q)", running, fullURL)
	}
	baseURL := strings.Split(fullURL, "/?")[0]
	doReq := func(method, path, body string) *http.Response {
		t.Helper()
		var reader *strings.Reader
		if body != "" {
			reader = strings.NewReader(body)
		} else {
			reader = strings.NewReader("")
		}
		req, _ := http.NewRequest(method, baseURL+path, reader)
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	// Unauthorized request rejected.
	resp, err := http.Get(baseURL + "/api/sessions")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}

	// GET /api/meta returns available engines and workspace paths.
	resp = doReq(http.MethodGet, "/api/meta", "")
	var meta struct {
		CanCreate  bool           `json:"canCreate"`
		Providers  []apiProvider  `json:"providers"`
		Workspaces []apiWorkspace `json:"workspaces"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&meta)
	_ = resp.Body.Close()
	if !meta.CanCreate || len(meta.Providers) != 3 || len(meta.Workspaces) == 0 {
		t.Fatalf("unexpected /api/meta: %+v", meta)
	}

	// GET /api/session?id=s1 returns full transcript, approvals, questions, and changes.
	resp = doReq(http.MethodGet, "/api/session?id=s1", "")
	var detail struct {
		Session apiSession `json:"session"`
		Items   []apiItem  `json:"items"`
		Changes apiChanges `json:"changes"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&detail)
	_ = resp.Body.Close()
	if len(detail.Items) != 2 || len(detail.Session.Approvals) != 2 || len(detail.Changes.Files) != 1 {
		t.Fatalf("unexpected /api/session detail: %+v", detail)
	}

	// POST /api/approve works.
	resp = doReq(http.MethodPost, "/api/approve", `{"sessionId":"s1","approvalId":"ap1","decision":"allow"}`)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(fb.approved) != 1 {
		t.Fatalf("approve failed: status=%d approved=%v", resp.StatusCode, fb.approved)
	}

	// POST /api/answer answers structured questions.
	resp = doReq(http.MethodPost, "/api/answer", `{"sessionId":"s1","approvalId":"ap2","answers":{"q1":["Yes"]}}`)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(fb.answered) != 1 || !strings.Contains(fb.answered[0], "Yes") {
		t.Fatalf("answer failed: status=%d answered=%v", resp.StatusCode, fb.answered)
	}

	// POST /api/mode toggles Plan mode.
	resp = doReq(http.MethodPost, "/api/mode", `{"sessionId":"s1","planMode":true}`)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !fb.planSet["s1"] {
		t.Fatalf("mode toggle failed: status=%d planSet=%v", resp.StatusCode, fb.planSet)
	}

	// POST /api/session/new creates a worktree session and sends initial prompt.
	newBody, _ := json.Marshal(map[string]any{
		"provider": "zcode",
		"cwd":      workDir,
		"prompt":   "Refactor cache layer",
		"worktree": true,
		"planMode": true,
	})
	resp = doReq(http.MethodPost, "/api/session/new", string(newBody))
	var createdRes struct {
		OK        bool   `json:"ok"`
		SessionID string `json:"sessionId"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&createdRes)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !createdRes.OK || createdRes.SessionID != "new-s1" {
		t.Fatalf("new session failed: status=%d res=%+v", resp.StatusCode, createdRes)
	}
	if len(fb.created) != 1 || !fb.created[0].Worktree || fb.created[0].Provider != "zcode" {
		t.Fatalf("unexpected created req: %+v", fb.created)
	}
	if len(fb.sent) != 1 || !strings.Contains(fb.sent[0], "Refactor cache layer") {
		t.Fatalf("initial prompt not sent: %v", fb.sent)
	}

	// Webhook delivery still works.
	if err := SendWebhook(context.Background(), whSrv.URL, "hello from agent desk"); err != nil {
		t.Fatalf("SendWebhook: %v", err)
	}
	whMu.Lock()
	gotWH := webhookBody
	whMu.Unlock()
	if !strings.Contains(gotWH, "hello from agent desk") {
		t.Fatalf("webhook body = %q", gotWH)
	}
}

type fakeWorkflowGates struct {
	mu       sync.Mutex
	gates    []WorkflowGate
	approved []string
}

func (f *fakeWorkflowGates) PendingWorkflowGates() []WorkflowGate {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]WorkflowGate(nil), f.gates...)
}

func (f *fakeWorkflowGates) ApproveWorkflowGate(runID, nodeID, note string) error {
	f.mu.Lock()
	f.approved = append(f.approved, runID+":"+nodeID+":"+note)
	f.mu.Unlock()
	return nil
}

func TestBridgeWorkflowGatesAndWorkerFiltering(t *testing.T) {
	fb := &fakeBackend{
		sessions: []agent.Snapshot{
			{ID: "direct-1", Title: "Direct Chat", Provider: agent.Claude, Status: agent.StatusDone},
			{ID: "wf-idle", Title: "[WF] Step 1", WorkflowRunID: "run-1", Provider: agent.Codex, Status: agent.StatusWorking},
			{
				ID: "wf-need-ap", Title: "[WF] Step 2", WorkflowRunID: "run-1", Provider: agent.Codex, Status: agent.StatusWaiting,
				Approvals: []agent.Approval{{ID: "ap-wf", Title: "Run deploy"}},
			},
		},
	}
	wf := &fakeWorkflowGates{
		gates: []WorkflowGate{
			{RunID: "run-1", RunTitle: "Release v1.0", NodeID: "gate-1", NodeTitle: "Deploy Approval", Summary: "Ready for prod"},
		},
	}

	b := NewBridge(fb, nil)
	b.AttachWorkflows(wf)
	b.cfg = config.RemoteSettings{
		Enabled: true,
		Token:   "wf-gate-secret-token",
	}

	// GET /api/sessions returns pending workflow gates and hides idle workflow workers.
	req := httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	req.Header.Set("Authorization", "Bearer "+b.cfg.Token)
	rec := httptest.NewRecorder()
	b.requireAuth(b.handleSessions)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/sessions status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var sessResp struct {
		Sessions      []apiSession   `json:"sessions"`
		WorkflowGates []WorkflowGate `json:"workflowGates"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&sessResp); err != nil {
		t.Fatalf("decode /api/sessions: %v", err)
	}

	if len(sessResp.Sessions) != 2 {
		t.Fatalf("expected 2 sessions (direct-1 + wf-need-ap, excluding wf-idle), got %+v", sessResp.Sessions)
	}
	for _, s := range sessResp.Sessions {
		if s.ID == "wf-idle" {
			t.Fatal("idle workflow worker wf-idle should be filtered out of mobile /api/sessions")
		}
	}
	if len(sessResp.WorkflowGates) != 1 || sessResp.WorkflowGates[0].NodeID != "gate-1" {
		t.Fatalf("workflowGates = %+v, want gate-1", sessResp.WorkflowGates)
	}

	// Unauthenticated approve-gate must fail with 401.
	badReq := httptest.NewRequest(http.MethodPost, "/api/workflow/approve-gate", strings.NewReader(`{"runId":"run-1","nodeId":"gate-1"}`))
	badRec := httptest.NewRecorder()
	b.requireAuth(b.handleApproveWorkflowGate)(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", badRec.Code)
	}

	// Authenticated approve-gate forwards runId, nodeId, and note.
	okReq := httptest.NewRequest(http.MethodPost, "/api/workflow/approve-gate", strings.NewReader(`{"runId":"run-1","nodeId":"gate-1","note":"Ship it"}`))
	okReq.Header.Set("Authorization", "Bearer "+b.cfg.Token)
	okRec := httptest.NewRecorder()
	b.requireAuth(b.handleApproveWorkflowGate)(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("auth status = %d, want 200 (body=%s)", okRec.Code, okRec.Body.String())
	}
	if len(wf.approved) != 1 || wf.approved[0] != "run-1:gate-1:Ship it" {
		t.Fatalf("approved gates = %v, want [run-1:gate-1:Ship it]", wf.approved)
	}
}

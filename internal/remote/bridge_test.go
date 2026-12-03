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
	"agent-desk/internal/config"
)

type fakeBackend struct {
	mu       sync.Mutex
	sessions []agent.Snapshot
	approved []string
	sent     []string
	subs     []func()
}

func (f *fakeBackend) Sessions() []agent.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agent.Snapshot(nil), f.sessions...)
}
func (f *fakeBackend) Respond(sid, aid string, d agent.Decision) error {
	f.mu.Lock()
	f.approved = append(f.approved, sid+":"+aid+":"+string(d))
	f.mu.Unlock()
	return nil
}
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

func TestBridgeAuthApproveSendAndWebhook(t *testing.T) {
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

	fb := &fakeBackend{
		sessions: []agent.Snapshot{
			{
				ID:       "s1",
				Title:    "Fix Auth",
				Provider: "zcode",
				Status:   agent.StatusWaiting,
				Approvals: []agent.Approval{
					{ID: "ap1", Title: "go test ./...", Detail: "Run unit tests", Options: []agent.Decision{agent.Allow, agent.AllowForSession, agent.Deny}},
				},
			},
		},
	}

	b := NewBridge(fb, nil)
	defer b.Close()

	cfg := config.RemoteSettings{
		Enabled:    true,
		Port:       0, // ephemeral test port? EffectivePort defaults 0 -> 19333; pick high test port
		Token:      "test-secret-token-1234",
		WebhookURL: whSrv.URL,
		NotifyAsk:  true,
	}
	// Use a dedicated test port so we never collide with a running app instance.
	cfg.Port = 19457
	if err := b.Apply(cfg); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	running, fullURL := b.Status()
	if !running || !strings.Contains(fullURL, "test-secret-token-1234") {
		t.Fatalf("Status = (%v, %q)", running, fullURL)
	}
	baseURL := strings.Split(fullURL, "/?")[0]

	// Unauthorized request rejected.
	resp, err := http.Get(baseURL + "/api/sessions")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}

	// Authorized GET /api/sessions returns ZCode session & pending approval.
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/sessions", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Sessions []apiSession `json:"sessions"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&payload)
	_ = resp.Body.Close()
	if len(payload.Sessions) != 1 || len(payload.Sessions[0].Approvals) != 1 {
		t.Fatalf("unexpected sessions payload: %+v", payload)
	}

	// Authorized POST /api/approve works.
	apReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/approve",
		strings.NewReader(`{"sessionId":"s1","approvalId":"ap1","decision":"allow"}`))
	apReq.Header.Set("Authorization", "Bearer "+cfg.Token)
	resp, err = http.DefaultClient.Do(apReq)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("approve = (%v, %v)", resp, err)
	}
	_ = resp.Body.Close()
	if len(fb.approved) != 1 {
		t.Fatalf("expected 1 approval recorded, got %v", fb.approved)
	}

	// Test webhook delivery & Feishu/DingTalk payload formatting.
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

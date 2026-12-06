package remote

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
)

type fakeChannelBackend struct {
	sessions []agent.Snapshot
	sent     []string
}

func (f *fakeChannelBackend) Sessions() []agent.Snapshot                       { return f.sessions }
func (f *fakeChannelBackend) Respond(string, string, agent.Decision) error     { return nil }
func (f *fakeChannelBackend) Interrupt(string) error                           { return nil }
func (f *fakeChannelBackend) Subscribe(func()) func()                          { return func() {} }
func (f *fakeChannelBackend) Providers() []agent.Provider                      { return []agent.Provider{agent.Claude} }
func (f *fakeChannelBackend) Rename(string, string) error                      { return nil }
func (f *fakeChannelBackend) NewSession(req app.NewSessionRequest) (string, error) {
	id := "im-sess-1"
	f.sessions = append(f.sessions, agent.Snapshot{ID: id, Provider: req.Provider, Permission: req.Permission, Status: agent.StatusWorking})
	return id, nil
}
func (f *fakeChannelBackend) Send(id, text string) error {
	f.sent = append(f.sent, id+":"+text)
	return nil
}

func TestBidirectionalIMChannelsFeishuSlackDingTalk(t *testing.T) {
	webhookCh := make(chan string, 1)
	replySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(r.Body)
		select {
		case webhookCh <- buf.String():
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer replySrv.Close()

	fb := &fakeChannelBackend{}
	b := NewBridge(fb, nil)
	b.cfg = config.RemoteSettings{Token: "secret-tok", WebhookURL: replySrv.URL}

	// 1. Feishu URL verification challenge.
	req := httptest.NewRequest(http.MethodPost, "/api/channels/feishu", strings.NewReader(`{"type":"url_verification","challenge":"ch-123"}`))
	rec := httptest.NewRecorder()
	b.handleFeishuChannel(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ch-123") {
		t.Fatalf("feishu challenge = %d %s", rec.Code, rec.Body.String())
	}

	// 2. DingTalk inbound @bot message -> creates read-only session & sends reply back to sessionWebhook on completion.
	payload := `{"senderNick":"Alice","sessionWebhook":"` + replySrv.URL + `","token":"secret-tok","text":{"content":"Why did order sync retry twice?"}}`
	req2 := httptest.NewRequest(http.MethodPost, "/api/channels/dingtalk", strings.NewReader(payload))
	rec2 := httptest.NewRecorder()
	b.handleDingTalkChannel(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("dingtalk status = %d body=%s", rec2.Code, rec2.Body.String())
	}
	if len(fb.sent) != 1 || !strings.Contains(fb.sent[0], "Why did order sync retry twice?") {
		t.Fatalf("backend sent = %v", fb.sent)
	}
	if fb.sessions[0].Permission != agent.PermissionPlan {
		t.Fatalf("expected read-only Plan session for inbound IM query, got %q", fb.sessions[0].Permission)
	}

	// 3. Simulate session completion and verify outbound reply hits sessionWebhook.
	fb.sessions[0].Status = agent.StatusDone
	fb.sessions[0].Items = []agent.Item{{Kind: agent.ItemAgent, Text: "Root cause: missing idempotency key on retry."}}
	b.checkChannelReplies(fb.sessions)

	select {
	case got := <-webhookCh:
		if !strings.Contains(got, "missing idempotency key") {
			t.Fatalf("expected outbound IM reply webhook to contain agent answer, got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for outbound IM reply webhook")
	}
}

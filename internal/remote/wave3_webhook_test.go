package remote

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWebhookNotificationOmitsSecretToken(t *testing.T) {
	const secret = "super-secret-remote-token-987654"
	fb := &fakeBackend{
		sessions: []agent.Snapshot{
			{
				ID:       "s1",
				Title:    "Deploy",
				Provider: agent.Claude,
				Status:   agent.StatusWaiting,
				Approvals: []agent.Approval{
					{ID: "ap1", Title: "Run tests", Detail: "go test ./..."},
				},
			},
		},
	}

	b := NewBridge(fb, nil)
	b.mu.Lock()
	b.cfg = config.RemoteSettings{
		Enabled:    true,
		Token:      secret,
		WebhookURL: "https://open.feishu.cn/open-apis/bot/v2/hook/test-hook",
		NotifyAsk:  true,
	}
	b.srv = &http.Server{}
	b.addr = "127.0.0.1:19457"
	statusRunning, statusURL := b.statusLocked()
	webhookBase := b.baseURLForWebhookLocked()
	b.mu.Unlock()

	if !statusRunning || !strings.Contains(statusURL, "?token="+secret) {
		t.Fatalf("local Status() should keep token for UI/QR, got (%v, %q)", statusRunning, statusURL)
	}
	if webhookBase != "http://127.0.0.1:19457/" || strings.Contains(webhookBase, secret) {
		t.Fatalf("baseURLForWebhookLocked() = %q, must omit secret token", webhookBase)
	}

	// Intercept outbound webhook POST without opening a loopback socket.
	bodyCh := make(chan string, 1)
	origTransport := http.DefaultClient.Transport
	http.DefaultClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		bodyCh <- string(raw)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
			Header:     make(http.Header),
		}, nil
	})
	t.Cleanup(func() { http.DefaultClient.Transport = origTransport })

	b.onBackendChange()

	select {
	case payload := <-bodyCh:
		if strings.Contains(payload, secret) || strings.Contains(payload, "?token=") {
			t.Fatalf("outbound webhook payload leaked secret token: %s", payload)
		}
		if !strings.Contains(payload, "http://127.0.0.1:19457/") {
			t.Fatalf("expected base URL in webhook payload, got %s", payload)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for outbound webhook delivery")
	}
}

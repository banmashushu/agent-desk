package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"agent-desk/internal/agent"
)

const webhookTimeout = 8 * time.Second

func (b *Bridge) seedStateLocked() {
	if b.backend == nil {
		return
	}
	for _, s := range b.backend.Sessions() {
		b.lastStat[s.ID] = s.Status
		for _, ap := range s.Approvals {
			b.seenAsk[s.ID+":"+ap.ID] = true
		}
	}
}

func (b *Bridge) onBackendChange() {
	if b.backend == nil {
		return
	}
	sessions := b.backend.Sessions()
	b.checkChannelReplies(sessions)
	var alerts []string

	b.mu.Lock()
	webhookURL := strings.TrimSpace(b.cfg.WebhookURL)
	notifyAsk := b.cfg.NotifyAsk
	notifyDone := b.cfg.NotifyDone
	bridgeURL := b.baseURLForWebhookLocked()

	if webhookURL != "" {
		for _, s := range sessions {
			name := s.Title
			if name == "" {
				name = s.ID
			}
			prov := agent.ProviderDisplayName(s.Provider)
			if notifyAsk {
				for _, ap := range s.Approvals {
					key := s.ID + ":" + ap.ID
					if b.seenAsk[key] {
						continue
					}
					b.seenAsk[key] = true
					msg := fmt.Sprintf("[Agent Desk] Approval needed (%s · %s)\nAction: %s", prov, name, ap.Title)
					if ap.Detail != "" {
						msg += "\n" + ap.Detail
					}
					if bridgeURL != "" {
						msg += "\nApprove remotely: " + bridgeURL
					}
					alerts = append(alerts, msg)
				}
			}
			prev := b.lastStat[s.ID]
			b.lastStat[s.ID] = s.Status
			if notifyDone && prev == agent.StatusWorking && (s.Status == agent.StatusDone || s.Status == agent.StatusFailed) {
				msg := fmt.Sprintf("[Agent Desk] %s finished (%s): %s", prov, statusText(s.Status), name)
				if snippet := lastReplySnippet(s, 200); snippet != "" {
					msg += "\n" + snippet
				}
				alerts = append(alerts, msg)
			}
		}
	}
	b.mu.Unlock()

	for _, text := range alerts {
		go func(msg string) {
			ctx, cancel := context.WithTimeout(context.Background(), webhookTimeout)
			defer cancel()
			if err := SendWebhook(ctx, webhookURL, msg); err != nil {
				b.logger.Warn("remote webhook alert failed", "error", err)
			}
		}(text)
	}
}

func (b *Bridge) statusLocked() (bool, string) {
	base := b.baseURLForWebhookLocked()
	if base == "" {
		return false, ""
	}
	return true, fmt.Sprintf("%s?token=%s", base, b.cfg.Token)
}

// baseURLForWebhookLocked returns the bridge's base URL without any secret
// query token so outbound Feishu/DingTalk/Slack/Discord notifications never
// leak the bearer token into chat logs or third-party webhooks.
func (b *Bridge) baseURLForWebhookLocked() string {
	if b.srv == nil || b.addr == "" {
		return ""
	}
	host := "127.0.0.1"
	if b.cfg.BindLAN {
		if ip := localLANIP(); ip != "" {
			host = ip
		}
	}
	idx := strings.LastIndex(b.addr, ":")
	port := ""
	if idx >= 0 {
		port = b.addr[idx+1:]
	}
	return fmt.Sprintf("http://%s:%s/", host, port)
}

// SendWebhook posts text to a Slack, Feishu/Lark, DingTalk, Discord, or generic
// JSON webhook URL.
func SendWebhook(ctx context.Context, webhookURL, text string) error {
	webhookURL = strings.TrimSpace(webhookURL)
	if webhookURL == "" {
		return errors.New("webhook URL is empty")
	}
	if !strings.HasPrefix(webhookURL, "https://") && !strings.HasPrefix(webhookURL, "http://") {
		return errors.New("webhook URL must start with http:// or https://")
	}
	payload := buildWebhookPayload(webhookURL, text)
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func buildWebhookPayload(webhookURL, text string) any {
	low := strings.ToLower(webhookURL)
	switch {
	case strings.Contains(low, "feishu.cn") || strings.Contains(low, "larksuite.com"):
		return map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": text},
		}
	case strings.Contains(low, "dingtalk.com"):
		return map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": text},
		}
	case strings.Contains(low, "discord.com/api/webhooks") || strings.Contains(low, "discordapp.com/api/webhooks"):
		return map[string]string{"content": text}
	default:
		// Compatible with Slack Incoming Webhooks and generic JSON receivers.
		return map[string]string{"text": text}
	}
}

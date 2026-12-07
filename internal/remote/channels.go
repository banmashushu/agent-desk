package remote

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
)

const (
	channelReplayWindow = 5 * time.Minute
	channelEventTTL     = 10 * time.Minute
	maxChannelReplyRune = 1500
)

// channelReplyJob tracks a pending IM bot request waiting for its Agent Desk
// session to finish so the final answer can be posted back to Feishu/DingTalk/Slack.
type channelReplyJob struct {
	Platform     string // "feishu", "dingtalk", "slack"
	Sender       string
	ReplyWebhook string
	Prompt       string
	CreatedAt    time.Time
}

// ChannelMessage records recent bidirectional IM bot activity for inspection.
type ChannelMessage struct {
	Platform  string    `json:"platform"`
	Sender    string    `json:"sender"`
	Prompt    string    `json:"prompt"`
	SessionID string    `json:"sessionId"`
	Replied   bool      `json:"replied"`
	Timestamp time.Time `json:"timestamp"`
}

var (
	feishuMentionRe = regexp.MustCompile(`@_user_\d+\s*`)
	slackMentionRe  = regexp.MustCompile(`<@[A-Z0-9]+>\s*`)
)

func (b *Bridge) registerChannelRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/channels/feishu", b.handleFeishuChannel)
	mux.HandleFunc("/api/channels/dingtalk", b.handleDingTalkChannel)
	mux.HandleFunc("/api/channels/slack", b.handleSlackChannel)
}

func (b *Bridge) channelAuthConfig() (secret string, allowed []string) {
	b.mu.Lock()
	secret = strings.TrimSpace(b.cfg.ChannelSecret)
	allowed = append([]string(nil), b.cfg.AllowedSenders...)
	b.mu.Unlock()
	return secret, allowed
}

func constantTimeEqual(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func withinReplayWindow(tsSec int64, now time.Time) bool {
	if tsSec <= 0 {
		return false
	}
	diff := now.Sub(time.Unix(tsSec, 0))
	if diff < 0 {
		diff = -diff
	}
	return diff <= channelReplayWindow
}

// verifySlackRequest enforces Slack v0 HMAC-SHA256 signature & replay window.
func verifySlackRequest(r *http.Request, raw []byte, secret string, now time.Time) bool {
	if secret == "" {
		return false
	}
	tsStr := strings.TrimSpace(r.Header.Get("X-Slack-Request-Timestamp"))
	sig := strings.TrimSpace(r.Header.Get("X-Slack-Signature"))
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil || !withinReplayWindow(ts, now) {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + tsStr + ":"))
	mac.Write(raw)
	want := "v0=" + hex.EncodeToString(mac.Sum(nil))
	return constantTimeEqual(sig, want)
}

// verifyDingTalkRequest enforces DingTalk HMAC-SHA256 timestamp+secret signature & replay window.
func verifyDingTalkRequest(r *http.Request, secret string, now time.Time) bool {
	if secret == "" {
		return false
	}
	tsStr := strings.TrimSpace(r.Header.Get("timestamp"))
	if tsStr == "" {
		tsStr = strings.TrimSpace(r.URL.Query().Get("timestamp"))
	}
	sign := strings.TrimSpace(r.Header.Get("sign"))
	if sign == "" {
		sign = strings.TrimSpace(r.URL.Query().Get("sign"))
	}
	tsMs, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil || !withinReplayWindow(tsMs/1000, now) {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(tsStr + "\n" + secret))
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return constantTimeEqual(sign, want)
}

// verifyFeishuRequest enforces Feishu X-Lark-Signature (SHA256(ts+nonce+secret+body))
// with replay window, or constant-time verification token match when signing headers
// are absent.
func verifyFeishuRequest(r *http.Request, raw []byte, secret, bodyTok, headerTok string, now time.Time) bool {
	if secret == "" {
		return false
	}
	sig := strings.TrimSpace(r.Header.Get("X-Lark-Signature"))
	tsStr := strings.TrimSpace(r.Header.Get("X-Lark-Request-Timestamp"))
	nonce := strings.TrimSpace(r.Header.Get("X-Lark-Request-Nonce"))
	if sig != "" || tsStr != "" {
		ts, err := strconv.ParseInt(tsStr, 10, 64)
		if err != nil || !withinReplayWindow(ts, now) {
			return false
		}
		h := sha256.New()
		h.Write([]byte(tsStr))
		h.Write([]byte(nonce))
		h.Write([]byte(secret))
		h.Write(raw)
		want := hex.EncodeToString(h.Sum(nil))
		return constantTimeEqual(sig, want)
	}
	return constantTimeEqual(strings.TrimSpace(bodyTok), secret) || constantTimeEqual(strings.TrimSpace(headerTok), secret)
}

func isAllowedSender(sender string, allowed []string) bool {
	sender = strings.TrimSpace(sender)
	if sender == "" || len(allowed) == 0 {
		return false
	}
	for _, a := range allowed {
		if constantTimeEqual(sender, strings.TrimSpace(a)) {
			return true
		}
	}
	return false
}

// validateDingTalkWebhook restricts DingTalk reply webhooks strictly to HTTPS
// hosts under dingtalk.com, preventing SSRF against internal or arbitrary hosts.
func validateDingTalkWebhook(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || net.ParseIP(host) != nil {
		return false
	}
	return host == "oapi.dingtalk.com" || strings.HasSuffix(host, ".dingtalk.com")
}

func (b *Bridge) markChannelEventSeen(eventID string, now time.Time) bool {
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.seenEvents == nil {
		b.seenEvents = map[string]time.Time{}
	}
	for id, ts := range b.seenEvents {
		if now.Sub(ts) > channelEventTTL {
			delete(b.seenEvents, id)
		}
	}
	if _, exists := b.seenEvents[eventID]; exists {
		return true
	}
	b.seenEvents[eventID] = now
	return false
}

func (b *Bridge) handleFeishuChannel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 512*1024))
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}
	var env struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
		Token     string `json:"token"`
		Header    struct {
			EventID string `json:"event_id"`
			Token   string `json:"token"`
		} `json:"header"`
		Event struct {
			Sender struct {
				SenderType string `json:"sender_type"`
				SenderID   struct {
					OpenID string `json:"open_id"`
				} `json:"sender_id"`
			} `json:"sender"`
			Message struct {
				MessageID string `json:"message_id"`
				Content   string `json:"content"`
			} `json:"message"`
		} `json:"event"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	secret, allowed := b.channelAuthConfig()
	now := time.Now()
	if !verifyFeishuRequest(r, raw, secret, env.Token, env.Header.Token, now) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if env.Type == "url_verification" && env.Challenge != "" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"challenge": env.Challenge})
		return
	}
	if strings.EqualFold(env.Event.Sender.SenderType, "app") || strings.EqualFold(env.Event.Sender.SenderType, "bot") {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ignored": "bot"})
		return
	}
	evID := env.Header.EventID
	if evID == "" {
		evID = env.Event.Message.MessageID
	}
	if b.markChannelEventSeen("feishu:"+evID, now) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ignored": "duplicate"})
		return
	}
	sender := env.Event.Sender.SenderID.OpenID
	if !isAllowedSender(sender, allowed) {
		http.Error(w, "forbidden sender", http.StatusForbidden)
		return
	}
	text := env.Event.Message.Content
	var inner struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(text), &inner) == nil && inner.Text != "" {
		text = inner.Text
	}
	prompt := strings.TrimSpace(feishuMentionRe.ReplaceAllString(text, ""))
	b.dispatchChannelPrompt(w, "feishu", sender, prompt, "")
}

func (b *Bridge) handleDingTalkChannel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 512*1024))
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}
	secret, allowed := b.channelAuthConfig()
	now := time.Now()
	if !verifyDingTalkRequest(r, secret, now) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var env struct {
		MsgID          string `json:"msgId"`
		SenderID       string `json:"senderId"`
		SenderNick     string `json:"senderNick"`
		SessionWebhook string `json:"sessionWebhook"`
		Text           struct {
			Content string `json:"content"`
		} `json:"text"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if b.markChannelEventSeen("dingtalk:"+env.MsgID, now) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ignored": "duplicate"})
		return
	}
	sender := strings.TrimSpace(env.SenderID)
	if sender == "" {
		sender = strings.TrimSpace(env.SenderNick)
	}
	if !isAllowedSender(sender, allowed) && !isAllowedSender(env.SenderNick, allowed) {
		http.Error(w, "forbidden sender", http.StatusForbidden)
		return
	}
	replyWebhook := ""
	if strings.TrimSpace(env.SessionWebhook) != "" {
		if !validateDingTalkWebhook(env.SessionWebhook) {
			http.Error(w, "invalid dingtalk webhook host", http.StatusBadRequest)
			return
		}
		replyWebhook = strings.TrimSpace(env.SessionWebhook)
	}
	prompt := strings.TrimSpace(env.Text.Content)
	b.dispatchChannelPrompt(w, "dingtalk", sender, prompt, replyWebhook)
}

func (b *Bridge) handleSlackChannel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 512*1024))
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}
	secret, allowed := b.channelAuthConfig()
	now := time.Now()
	if !verifySlackRequest(r, raw, secret, now) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var env struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
		EventID   string `json:"event_id"`
		Event     struct {
			User    string `json:"user"`
			BotID   string `json:"bot_id"`
			Subtype string `json:"subtype"`
			Text    string `json:"text"`
		} `json:"event"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if env.Type == "url_verification" && env.Challenge != "" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"challenge": env.Challenge})
		return
	}
	if env.Event.BotID != "" || env.Event.Subtype == "bot_message" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ignored": "bot"})
		return
	}
	if b.markChannelEventSeen("slack:"+env.EventID, now) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ignored": "duplicate"})
		return
	}
	if !isAllowedSender(env.Event.User, allowed) {
		http.Error(w, "forbidden sender", http.StatusForbidden)
		return
	}
	prompt := strings.TrimSpace(slackMentionRe.ReplaceAllString(env.Event.Text, ""))
	b.dispatchChannelPrompt(w, "slack", env.Event.User, prompt, "")
}

func (b *Bridge) dispatchChannelPrompt(w http.ResponseWriter, platform, sender, prompt, replyWebhook string) {
	if prompt == "" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ignored": "empty prompt"})
		return
	}
	creator, ok := b.backend.(SessionCreator)
	if !ok {
		http.Error(w, "session creation unavailable", http.StatusServiceUnavailable)
		return
	}
	// Strictly require a read-only PermissionPlan-capable provider.
	var prov agent.Provider
	var perm agent.Permission
	for _, p := range creator.Providers() {
		if strict, ok := agent.SupportedWithin(p, agent.Freedom(p, agent.PermissionPlan)); ok {
			prov, perm = p, strict
			break
		}
	}
	if prov == "" {
		http.Error(w, "no read-only agent provider available", http.StatusServiceUnavailable)
		return
	}

	cwd := ""
	b.mu.Lock()
	envs := b.envs
	fallbackWebhook := b.cfg.WebhookURL
	b.mu.Unlock()
	if envs != nil {
		if all := envs.List(); len(all) > 0 {
			cwd = all[0].Path
		}
	}
	if cwd == "" {
		if sessions := b.backend.Sessions(); len(sessions) > 0 && sessions[0].Cwd != "" {
			cwd = sessions[0].Cwd
		}
	}
	id, err := creator.NewSession(app.NewSessionRequest{
		Provider:   prov,
		Cwd:        cwd,
		Permission: perm,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if sender == "" {
		sender = platform
	}
	_ = creator.Rename(id, fmt.Sprintf("[%s] %s", strings.ToUpper(platform), truncateRunes(prompt, 36)))
	if err := b.backend.Send(id, fmt.Sprintf("[Inbound %s message from %s — READ-ONLY Q&A]\n\n%s", platform, sender, prompt)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	targetWebhook := strings.TrimSpace(replyWebhook)
	if targetWebhook == "" {
		targetWebhook = strings.TrimSpace(fallbackWebhook)
	}
	b.mu.Lock()
	if b.channelJobs == nil {
		b.channelJobs = map[string]channelReplyJob{}
	}
	b.channelJobs[id] = channelReplyJob{
		Platform:     platform,
		Sender:       sender,
		ReplyWebhook: targetWebhook,
		Prompt:       prompt,
		CreatedAt:    time.Now(),
	}
	b.channelLog = append(b.channelLog, ChannelMessage{
		Platform:  platform,
		Sender:    sender,
		Prompt:    prompt,
		SessionID: id,
		Timestamp: time.Now(),
	})
	if len(b.channelLog) > 50 {
		b.channelLog = b.channelLog[len(b.channelLog)-50:]
	}
	b.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":        true,
		"sessionId": id,
		"platform":  platform,
	})
}

func (b *Bridge) checkChannelReplies(sessions []agent.Snapshot) {
	b.mu.Lock()
	if len(b.channelJobs) == 0 {
		b.mu.Unlock()
		return
	}
	type sendJob struct {
		sessionID string
		job       channelReplyJob
		reply     string
	}
	var ready []sendJob
	for _, s := range sessions {
		job, ok := b.channelJobs[s.ID]
		if !ok || s.AtWork() {
			continue
		}
		if s.Status != agent.StatusDone && s.Status != agent.StatusFailed {
			continue
		}
		reply := ""
		for i := len(s.Items) - 1; i >= 0; i-- {
			if s.Items[i].Kind == agent.ItemAgent && strings.TrimSpace(s.Items[i].Text) != "" {
				reply = strings.TrimSpace(s.Items[i].Text)
				break
			}
		}
		if reply == "" {
			continue
		}
		delete(b.channelJobs, s.ID)
		for i := range b.channelLog {
			if b.channelLog[i].SessionID == s.ID {
				b.channelLog[i].Replied = true
			}
		}
		ready = append(ready, sendJob{sessionID: s.ID, job: job, reply: reply})
	}
	b.mu.Unlock()

	for _, r := range ready {
		if r.job.ReplyWebhook == "" {
			continue
		}
		title := fmt.Sprintf("Agent Desk · %s reply", strings.ToUpper(r.job.Platform))
		body := truncateRunes(r.reply, maxChannelReplyRune)
		msg := fmt.Sprintf("[%s] %s", title, body)
		go func(webhook, text string) {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			_ = SendWebhook(ctx, webhook, text)
		}(r.job.ReplyWebhook, msg)
	}
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
)

// ChannelReply records a pending IM bot request waiting for its Agent Desk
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
			Token string `json:"token"`
		} `json:"header"`
		Event struct {
			Sender struct {
				SenderID struct {
					OpenID string `json:"open_id"`
				} `json:"sender_id"`
			} `json:"sender"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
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
	if !b.verifyChannelToken(r, env.Token, env.Header.Token) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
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
	b.dispatchChannelPrompt(w, "feishu", env.Event.Sender.SenderID.OpenID, prompt, "")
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
	var env struct {
		SenderNick     string `json:"senderNick"`
		SessionWebhook string `json:"sessionWebhook"`
		Token          string `json:"token"`
		Text           struct {
			Content string `json:"content"`
		} `json:"text"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if !b.verifyChannelToken(r, env.Token, "") {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	prompt := strings.TrimSpace(env.Text.Content)
	b.dispatchChannelPrompt(w, "dingtalk", env.SenderNick, prompt, env.SessionWebhook)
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
	var env struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
		Token     string `json:"token"`
		Event     struct {
			User string `json:"user"`
			Text string `json:"text"`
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
	if !b.verifyChannelToken(r, env.Token, "") {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	prompt := strings.TrimSpace(slackMentionRe.ReplaceAllString(env.Event.Text, ""))
	b.dispatchChannelPrompt(w, "slack", env.Event.User, prompt, "")
}

func (b *Bridge) verifyChannelToken(r *http.Request, bodyTok, headerTok string) bool {
	b.mu.Lock()
	expected := b.cfg.Token
	b.mu.Unlock()
	if expected == "" {
		return false
	}
	candidates := []string{
		strings.TrimSpace(r.Header.Get("X-Agent-Desk-Token")),
		strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")),
		strings.TrimSpace(r.URL.Query().Get("token")),
		strings.TrimSpace(bodyTok),
		strings.TrimSpace(headerTok),
	}
	for _, c := range candidates {
		if c != "" && c == expected {
			return true
		}
	}
	return false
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
	prov := agent.Claude
	if ps := creator.Providers(); len(ps) > 0 {
		prov = ps[0]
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
	perm := agent.PermissionPlan
	if !agent.Supports(prov, perm) {
		perm = agent.PermissionAsk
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
	_ = creator.Rename(id, fmt.Sprintf("[%s] %s", strings.ToUpper(platform), truncateLine(prompt, 36)))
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
		body := r.reply
		if len(body) > 1500 {
			body = body[:1500] + "…"
		}
		msg := fmt.Sprintf("[%s] %s", title, body)
		go func(webhook, text string) {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			_ = SendWebhook(ctx, webhook, text)
		}(r.job.ReplyWebhook, msg)
	}
}

func truncateLine(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

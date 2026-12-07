package desktop

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/proc"
	"agent-desk/internal/session"
)

const (
	autoTitleTimeout        = 15 * time.Second
	autoTitleMaxConcurrency = 2
	autoTitleMaxRunes       = 28
	autoTitleInputCapRunes  = 600
)

type autoTitleSessions interface {
	Sessions() []agent.Snapshot
	Rename(sessionID, title string) error
}

// autoTitler asynchronously summarizes Turn 1 of new root user sessions into a
// crisp, sidebar-friendly topic title using a lightweight headless CLI call.
// It never overwrites manual user renames or pre-named subagent/task sessions.
type autoTitler struct {
	ctx       context.Context
	sessions  autoTitleSessions
	tools     func() config.Tools
	env       []string
	logger    *slog.Logger
	summarize func(ctx context.Context, userPrompt, agentReply string) (string, error)

	sem   chan struct{}
	mu    sync.Mutex
	tried map[string]bool
}

func newAutoTitler(ctx context.Context, sessions autoTitleSessions, tools func() config.Tools, env []string, logger *slog.Logger) *autoTitler {
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		logger = slog.Default()
	}
	t := &autoTitler{
		ctx:      ctx,
		sessions: sessions,
		tools:    tools,
		env:      env,
		logger:   logger,
		sem:      make(chan struct{}, autoTitleMaxConcurrency),
		tried:    map[string]bool{},
	}
	t.summarize = t.defaultSummarize
	return t
}

// maybeRetitle inspects a completed turn snapshot and, on Turn 1 of a root
// session whose title is still its raw initial prompt title, launches a
// non-blocking background AI summarization pass.
func (t *autoTitler) maybeRetitle(snap agent.Snapshot) {
	if t == nil || t.sessions == nil || t.summarize == nil {
		return
	}
	if snap.ID == "" || snap.ParentID != "" || snap.Status != agent.StatusDone {
		return
	}

	firstUser, firstReply, userTurns := extractFirstTurnTexts(snap.Items)
	// Only auto-title right after the first completed turn.
	if userTurns != 1 || firstUser == "" || firstReply == "" {
		return
	}

	// Only retitle if the session still holds its automatic initial title (never
	// overwrite a user rename, Task Board title, Handoff title, or Squad title).
	initialTitle := snap.Title
	if initialTitle != "" && initialTitle != session.InitialTitle(firstUser) && initialTitle != legacyInitialTitle(firstUser) {
		return
	}

	t.mu.Lock()
	if t.tried[snap.ID] {
		t.mu.Unlock()
		return
	}
	t.tried[snap.ID] = true
	t.mu.Unlock()

	sessionID := snap.ID
	go t.run(sessionID, initialTitle, firstUser, firstReply)
}

func (t *autoTitler) run(sessionID, initialTitle, firstUser, firstReply string) {
	select {
	case t.sem <- struct{}{}:
		defer func() { <-t.sem }()
	case <-t.ctx.Done():
		return
	}

	ctx, cancel := context.WithTimeout(t.ctx, autoTitleTimeout)
	defer cancel()

	raw, err := t.summarize(ctx, firstUser, firstReply)
	if err != nil {
		t.logger.Debug("auto-title skipped", "session", sessionID, "error", err)
		return
	}
	nextTitle := cleanAITitle(raw)
	if nextTitle == "" || nextTitle == initialTitle {
		return
	}

	// Verify the user did not manually rename the session while AI was running.
	if !t.stillHasTitle(sessionID, initialTitle) {
		return
	}
	if err := t.sessions.Rename(sessionID, nextTitle); err != nil {
		t.logger.Debug("auto-title rename failed", "session", sessionID, "error", err)
	}
}

func (t *autoTitler) stillHasTitle(sessionID, want string) bool {
	for _, s := range t.sessions.Sessions() {
		if s.ID == sessionID {
			return s.Title == want
		}
	}
	return false
}

func extractFirstTurnTexts(items []agent.Item) (firstUser, firstReply string, userTurns int) {
	for _, it := range items {
		switch it.Kind {
		case agent.ItemUser:
			userTurns++
			if firstUser == "" {
				firstUser = strings.TrimSpace(it.Text)
			}
		case agent.ItemAgent:
			if userTurns == 1 && firstReply == "" {
				firstReply = strings.TrimSpace(it.Text)
			}
		}
	}
	return firstUser, firstReply, userTurns
}

func legacyInitialTitle(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return line
}

func buildAutoTitlePrompt(userPrompt, agentReply string) string {
	u := smartTruncate(userPrompt, autoTitleInputCapRunes)
	a := smartTruncate(agentReply, autoTitleInputCapRunes)
	return fmt.Sprintf(
		"Summarize the conversation below into ONE ultra-concise sidebar title.\n"+
			"Rules:\n"+
			"- Match the user's primary language (6-14 Chinese characters for Chinese, or 3-6 words for English).\n"+
			"- Keep important ticket/issue IDs (e.g. POS-60536) if present, but NEVER include URLs, domains, quotes, markdown, or trailing punctuation.\n"+
			"- Output ONLY the title text on a single line.\n\n"+
			"User:\n%s\n\nAssistant:\n%s",
		u, a,
	)
}

func (t *autoTitler) defaultSummarize(ctx context.Context, userPrompt, agentReply string) (string, error) {
	if t.tools == nil {
		return "", fmt.Errorf("no CLI tools configured")
	}
	tools := t.tools()
	prompt := buildAutoTitlePrompt(userPrompt, agentReply)

	if bin := strings.TrimSpace(tools.Claude); bin != "" {
		out, err := proc.Output(ctx, proc.Spec{
			Path: bin,
			Args: []string{"-p", "--no-session-persistence", "--model", "haiku", "--output-format", "text", "--permission-mode", "plan", prompt},
			Env:  t.env,
		})
		if err == nil && strings.TrimSpace(string(out)) != "" {
			return string(out), nil
		}
		// Fallback to Claude default model if haiku alias is unavailable on a custom relay.
		out, err = proc.Output(ctx, proc.Spec{
			Path: bin,
			Args: []string{"-p", "--no-session-persistence", "--output-format", "text", "--permission-mode", "plan", prompt},
			Env:  t.env,
		})
		if err == nil && strings.TrimSpace(string(out)) != "" {
			return string(out), nil
		}
	}

	if bin := strings.TrimSpace(tools.Codex); bin != "" {
		out, err := proc.Output(ctx, proc.Spec{
			Path: bin,
			Args: []string{"exec", "--skip-git-repo-check", "-c", `model_reasoning_effort="low"`, prompt},
			Env:  t.env,
		})
		if err == nil && strings.TrimSpace(string(out)) != "" {
			return string(out), nil
		}
	}

	return "", fmt.Errorf("no lightweight CLI available for auto-title")
}

// cleanAITitle extracts a crisp single-line sidebar title from raw model output
// and rejects unusable values (empty, raw URLs, error dumps).
func cleanAITitle(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	var line string
	for _, ln := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(ln)
		if s == "" || strings.HasPrefix(s, "```") {
			continue
		}
		line = s
		break
	}
	if line == "" {
		return ""
	}
	// Strip common leading prefixes models occasionally emit.
	for _, prefix := range []string{"标题：", "标题:", "Title:", "title:", "主题：", "主题:"} {
		if strings.HasPrefix(line, prefix) {
			line = strings.TrimSpace(strings.TrimPrefix(line, prefix))
		}
	}
	line = strings.TrimLeft(line, "#*-•> ")
	line = strings.ReplaceAll(line, "**", "")
	line = strings.ReplaceAll(line, "`", "")
	line = strings.Trim(line, `"'“”‘’《》【】「」[]`)
	line = strings.TrimRight(line, "。！!？?；;.,:：")
	line = strings.Join(strings.Fields(strings.TrimSpace(line)), " ")
	if line == "" {
		return ""
	}
	low := strings.ToLower(line)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") ||
		strings.Contains(low, "error:") || strings.HasPrefix(low, "sorry") {
		return ""
	}
	r := []rune(line)
	if len(r) < 2 {
		return ""
	}
	if len(r) > autoTitleMaxRunes {
		line = smartTruncate(line, autoTitleMaxRunes)
	}
	return line
}

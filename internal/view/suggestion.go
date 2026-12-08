package view

import (
	"context"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"unicode"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
)

// SuggestionCache persists generated follow-up suggestions across app restarts
// so reopening a completed session shows its suggestion immediately.
type SuggestionCache interface {
	Get(sessionID string) (turnKey, text string, dismissed bool, ok bool)
	Set(sessionID, turnKey, text string, dismissed bool)
}

// SetSuggestionCache attaches an optional persistent suggestion cache.
func (m *Model) SetSuggestionCache(c SuggestionCache) {
	m.sugCache = c
}

type sugState struct {
	turnKey   string
	text      string
	loading   bool
	dismissed bool
	// tried is set once a predictor ran for turnKey. Each frame asks for the
	// suggestion, so a failed or empty prediction waits for the next turn
	// instead of launching the CLI again on every redraw.
	tried  bool
	cancel context.CancelFunc
}

func suggestionTurnKey(s agent.Snapshot) string {
	lastUserIdx := -1
	lastUserID := ""
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Items[i].Kind == agent.ItemUser {
			lastUserIdx = i
			lastUserID = s.Items[i].ID
			break
		}
	}
	for i := len(s.Items) - 1; i > lastUserIdx; i-- {
		it := s.Items[i]
		switch it.Kind {
		case agent.ItemAgent:
			if strings.TrimSpace(it.Text) == "" {
				continue
			}
			return fmt.Sprintf("%d:%d:%s:%d:agent:%s:%d", s.Status, lastUserIdx, lastUserID, i, it.ID, len(it.Text))
		case agent.ItemTool:
			return fmt.Sprintf("%d:%d:%s:%d:tool:%s:%s:%t", s.Status, lastUserIdx, lastUserID, i, it.ID, it.Title, it.Failed)
		case agent.ItemNote:
			if it.Code == agent.NoteAgentError || it.Code == agent.NoteSendFailed || it.Code == agent.NoteSendRateLimited {
				return fmt.Sprintf("%d:%d:%s:%d:note:%s:%s", s.Status, lastUserIdx, lastUserID, i, it.ID, it.Code)
			}
		}
	}
	if cleanSuggestion(s.Suggestion) != "" {
		return fmt.Sprintf("%d:%d:%s:native", s.Status, lastUserIdx, lastUserID)
	}
	return ""
}

func (m *Model) sugOf(sessionID string) *sugState {
	if m.suggestions == nil {
		m.suggestions = map[string]*sugState{}
	}
	st, ok := m.suggestions[sessionID]
	if !ok {
		st = &sugState{}
		m.suggestions[sessionID] = st
	}
	return st
}

// activeSuggestion returns the ghost-text follow-up prompt to display inside
// s's empty composer, or "" when busy, dismissed, or unavailable. When s has no
// native Suggestion yet, it kicks off one background AI prediction for the
// completed turn.
func (m *Model) activeSuggestion(s agent.Snapshot) string {
	if s.AtWork() {
		return ""
	}
	tk := suggestionTurnKey(s)
	if tk == "" {
		return ""
	}
	st := m.sugOf(s.ID)
	if st.turnKey != tk {
		if st.cancel != nil {
			st.cancel()
			st.cancel = nil
		}
		st.turnKey = tk
		st.text = ""
		st.loading = false
		st.dismissed = false
		st.tried = false
		if m.sugCache != nil {
			if cachedTK, cachedText, cachedDismissed, ok := m.sugCache.Get(s.ID); ok && cachedTK == tk {
				st.text = cleanSuggestion(cachedText)
				st.dismissed = cachedDismissed
				if st.text != "" || st.dismissed {
					st.tried = true
				}
			}
		}
	}
	if st.dismissed {
		return ""
	}
	if native := cleanSuggestion(s.Suggestion); native != "" {
		if st.text != native {
			st.text = native
			if m.sugCache != nil {
				m.sugCache.Set(s.ID, tk, native, false)
			}
		}
		return native
	}
	if st.text != "" {
		return st.text
	}
	if !st.loading && !st.tried {
		m.startSuggestion(s, st, tk)
	}
	if st.text == "" && !st.loading && st.tried {
		if fb := localFallbackSuggestion(s, m.core.Changes(s)); fb != "" {
			st.text = fb
		}
	}
	return st.text
}

func (m *Model) dismissSuggestion(s agent.Snapshot) {
	tk := suggestionTurnKey(s)
	if tk == "" {
		return
	}
	st := m.sugOf(s.ID)
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	st.turnKey = tk
	st.dismissed = true
	st.loading = false
	if m.sugCache != nil {
		m.sugCache.Set(s.ID, tk, "", true)
	}
}

func (m *Model) startSuggestion(s agent.Snapshot, st *sugState, tk string) {
	ch := m.core.Changes(s)
	predict := m.predictorFor(s)
	if predict == nil {
		// Local only: nothing leaves the machine, and it may improve once
		// the session's changes have loaded, so it is cheap to ask again.
		st.text = localFallbackSuggestion(s, ch)
		return
	}
	prompt := buildSuggestionPrompt(s, ch)
	if prompt == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	st.cancel = cancel
	st.loading = true
	st.tried = true
	env := m.predictorEnv(s)

	finish := func(raw string, err error) {
		if st.turnKey != tk || st.dismissed {
			return
		}
		st.loading = false
		st.cancel = nil
		if err != nil {
			slog.Debug("prompt suggestion failed", "session", s.ID, "error", err)
			if st.text == "" {
				st.text = localFallbackSuggestion(s, m.core.Changes(s))
			}
			return
		}
		if cleaned := cleanSuggestion(raw); cleaned != "" {
			st.text = cleaned
			if m.sugCache != nil {
				m.sugCache.Set(s.ID, tk, cleaned, false)
			}
		} else if st.text == "" {
			st.text = localFallbackSuggestion(s, m.core.Changes(s))
		}
	}

	if m.post == nil {
		raw, err := predict(ctx, prompt, env)
		finish(raw, err)
		return
	}
	post := m.post
	m.background(func() {
		raw, err := predict(ctx, prompt, env)
		post(func() { finish(raw, err) })
	})
}

func buildSuggestionPrompt(s agent.Snapshot, ch changes.Result) string {
	var turns []string
	succeededTools := map[string]bool{}
	for i := len(s.Items) - 1; i >= 0 && len(turns) < 4; i-- {
		it := s.Items[i]
		switch it.Kind {
		case agent.ItemUser:
			if t := strings.TrimSpace(it.Text); t != "" {
				turns = append(turns, "User: "+truncateRunes(t, 400))
			}
		case agent.ItemAgent:
			t := strings.TrimSpace(it.Text)
			if len(it.Questions) > 0 {
				var qParts []string
				for _, q := range it.Questions {
					if q.Text == "" {
						continue
					}
					line := q.Text
					if len(q.Options) > 0 {
						labels := make([]string, 0, len(q.Options))
						for _, opt := range q.Options {
							labels = append(labels, opt.Label)
						}
						line += " [" + strings.Join(labels, " / ") + "]"
					}
					qParts = append(qParts, line)
				}
				if len(qParts) > 0 {
					if t != "" {
						t += "\n"
					}
					t += "Questions: " + strings.Join(qParts, "; ")
				}
			}
			if t != "" {
				turns = append(turns, "Assistant: "+truncateRunes(t, 800))
			}
		case agent.ItemTool:
			title := strings.TrimSpace(it.Title)
			if title == "" {
				continue
			}
			if !it.Failed {
				succeededTools[title] = true
				continue
			}
			// Completed turns recovered from transient tool errors; do not
			// highlight those resolved probes to the predictor.
			if s.Status != agent.StatusDone && !succeededTools[title] {
				turns = append(turns, "Failed tool: "+truncateRunes(title, 160))
			}
		}
	}
	if len(turns) == 0 {
		return ""
	}
	// Reverse to chronological order.
	for i, j := 0, len(turns)-1; i < j; i, j = i+1, j-1 {
		turns[i], turns[j] = turns[j], turns[i]
	}

	var b strings.Builder
	b.WriteString("You predict the user's single most likely next message in a coding assistant chat.\n")
	b.WriteString("Rules:\n")
	b.WriteString("- Do NOT run any tools, shell commands, or file reads; answer directly from the conversation below.\n")
	b.WriteString("- Match the exact language of the user's messages (Chinese if Chinese, English if English).\n")
	b.WriteString("- Output ONLY the predicted prompt text: 1 natural, specific, actionable sentence referencing concrete files/modules/issues just discussed.\n")
	b.WriteString("- No quotes, no bullet points, no markdown, no preamble, max 70 words.\n\n")
	b.WriteString("Recent conversation:\n")
	b.WriteString(strings.Join(turns, "\n\n"))
	if ch.State == changes.Ready && len(ch.Changes.Files) > 0 {
		b.WriteString("\n\nModified files in workspace: ")
		limit := min(len(ch.Changes.Files), 8)
		names := make([]string, limit)
		for i := range limit {
			names[i] = ch.Changes.Files[i].Path
		}
		b.WriteString(strings.Join(names, ", "))
	}
	for _, step := range s.Steps {
		if step.Status == agent.StepPending || step.Status == agent.StepInProgress {
			b.WriteString("\nNext pending step: " + step.Title)
			break
		}
	}
	b.WriteString("\n\nPredicted next user message:")
	return b.String()
}

// localFallbackSuggestion builds a sensible context-aware suggestion without
// network calls (used when the session's provider has no predictor, or the
// prediction fails).
func localFallbackSuggestion(s agent.Snapshot, ch changes.Result) string {
	zh := prefersChinese(s)
	// 1. Unresolved failed tool call -> only offer to diagnose & fix when the
	// turn itself ended in failure. Independent passing tools in the same
	// failed turn do not resolve an earlier failure of a different tool, while
	// transient tool errors in a completed turn are ignored.
	if s.Status == agent.StatusFailed {
		succeeded := map[string]bool{}
		for i := len(s.Items) - 1; i >= 0; i-- {
			it := s.Items[i]
			if it.Kind == agent.ItemUser {
				break
			}
			if it.Kind == agent.ItemTool {
				title := strings.TrimSpace(it.Title)
				if title == "" {
					continue
				}
				if !it.Failed {
					succeeded[title] = true
					continue
				}
				if !succeeded[title] {
					if zh {
						return fmt.Sprintf("排查并修复刚才失败的操作：%s", truncateRunes(title, 40))
					}
					return fmt.Sprintf("Investigate and fix the failed step: %s", truncateRunes(title, 48))
				}
			}
		}
	}
	// 2. Pending checklist step -> continue to next step.
	for _, st := range s.Steps {
		if st.Status == agent.StepPending && strings.TrimSpace(st.Title) != "" {
			if zh {
				return fmt.Sprintf("继续完成下一步：%s", truncateRunes(st.Title, 45))
			}
			return fmt.Sprintf("Continue with the next step: %s", truncateRunes(st.Title, 55))
		}
	}
	// 3. Uncommitted changed files -> review & run tests.
	if ch.State == changes.Ready && len(ch.Changes.Files) > 0 {
		first := path.Base(ch.Changes.Files[0].Path)
		if zh {
			if len(ch.Changes.Files) == 1 {
				return fmt.Sprintf("检查一下 %s 的改动有没有边界问题，并跑一遍相关测试。", first)
			}
			return fmt.Sprintf("再 review 一下这 %d 个改动文件（重点看 %s），确认没有遗漏并跑全量测试。", len(ch.Changes.Files), first)
		}
		if len(ch.Changes.Files) == 1 {
			return fmt.Sprintf("Review the changes in %s for edge cases and run the tests.", first)
		}
		return fmt.Sprintf("Review all %d modified files (especially %s) and run the test suite.", len(ch.Changes.Files), first)
	}
	return ""
}

func prefersChinese(s agent.Snapshot) bool {
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Items[i].Kind == agent.ItemUser || s.Items[i].Kind == agent.ItemAgent {
			for _, r := range s.Items[i].Text {
				if unicode.Is(unicode.Han, r) {
					return true
				}
			}
			if strings.TrimSpace(s.Items[i].Text) != "" {
				return false
			}
		}
	}
	return false
}

func cleanSuggestion(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Keep only the first non-empty line so the ghost text stays crisp.
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			s = line
			break
		}
	}
	s = strings.Trim(s, "\"'`「」“”")
	s = strings.TrimLeft(s, "-*•> ")
	s = strings.TrimSpace(s)
	return truncateRunes(s, 140)
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(r[:maxRunes])) + "…"
}

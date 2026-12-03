package view

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestGhostTextSuggestionTabAcceptAndEscDismiss(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusDone
	sessions[0].Suggestion = "再 review 一下最新代码，重点看 Workflow 编译和检查点恢复。"
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)

	// Ghost text is active and rendered in full in the suggestion bar.
	if got := m.activeSuggestion(sessions[0]); got != sessions[0].Suggestion {
		t.Fatalf("activeSuggestion = %q, want %q", got, sessions[0].Suggestion)
	}
	if !tt.HasText(sessions[0].Suggestion) || !tt.HasText(locales.ComposerTabAccept()) {
		t.Fatalf("suggestion bar missing full text or Tab badge; texts=%q", tt.Texts())
	}
	// Clicking the suggestion bar directly accepts it into the draft.
	if err := tt.Click(sessions[0].Suggestion); err != nil {
		t.Fatalf("click suggestion bar: %v", err)
	}
	tt.Frame()
	if got := *m.draft(sessions[0].ID); got != sessions[0].Suggestion {
		t.Fatalf("draft after click = %q, want %q", got, sessions[0].Suggestion)
	}
	*m.draft(sessions[0].ID) = ""
	tt.Frame()

	// Focus composer and press Tab -> fills draft with ghost suggestion.
	if err := tt.Click(locales.ComposerPlaceholder()); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if got := *m.draft(sessions[0].ID); got != sessions[0].Suggestion {
		t.Fatalf("draft after Tab = %q, want %q", got, sessions[0].Suggestion)
	}

	// Clear draft and press Escape -> dismisses suggestion for this turn.
	*m.draft(sessions[0].ID) = ""
	tt.Frame()
	if err := tt.Click(locales.ComposerPlaceholder()); err != nil {
		t.Fatalf("re-focus composer: %v", err)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if got := m.activeSuggestion(sessions[0]); got != "" {
		t.Fatalf("expected Esc to dismiss ghost suggestion, still got %q", got)
	}
}

func TestGhostTextBackgroundAISuggesterAndFallback(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusDone
	sessions[0].Items = []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "帮我修一下 Antigravity 权限"},
		{ID: "a1", Kind: agent.ItemAgent, Text: "已经修好了权限映射，并补了单测。"},
	}
	core.replace(sessions)
	core.changes = map[string]changes.Result{
		sessions[0].ID: {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{{Path: "internal/antigravity/session.go"}},
			},
		},
	}

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }

	var seenPrompt string
	m.SetPredictors(map[agent.Provider]Predictor{
		sessions[0].Provider: func(_ context.Context, prompt string, _ []string) (string, error) {
			seenPrompt = prompt
			return "「帮我把 Antigravity 权限改动跑一遍全量测试并提交」", nil
		},
	})
	tt := newTester(t, m)

	if !strings.Contains(seenPrompt, "internal/antigravity/session.go") {
		t.Fatalf("expected suggester prompt to include modified file, got:\n%s", seenPrompt)
	}
	got := m.activeSuggestion(sessions[0])
	if got != "帮我把 Antigravity 权限改动跑一遍全量测试并提交" {
		t.Fatalf("cleaned AI suggestion = %q", got)
	}
	// Pressing Tab inside the focused composer accepts the ghost suggestion.
	if err := tt.Click(locales.ComposerPlaceholder()); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if *m.draft(sessions[0].ID) != got {
		t.Fatalf("draft = %q, want %q", *m.draft(sessions[0].ID), got)
	}

	// Verify local contextual fallback when no AI suggester is configured.
	m2 := NewModel(core)
	fb := m2.activeSuggestion(sessions[0])
	if !strings.Contains(fb, "session.go") {
		t.Fatalf("expected Chinese contextual fallback mentioning session.go, got %q", fb)
	}
}

func TestLocalFallbackIgnoresTransientToolErrorsInCompletedTurn(t *testing.T) {
	done := agent.Snapshot{
		ID:     "s1",
		Status: agent.StatusDone,
		Items: []agent.Item{
			{ID: "u1", Kind: agent.ItemUser, Text: "帮我修一下测试"},
			{ID: "t1", Kind: agent.ItemTool, Title: "File GolandProjects/agent-desk/internal/view/archived.go", Failed: true},
			{ID: "t2", Kind: agent.ItemTool, Title: "go test ./...", Failed: false},
			{ID: "a1", Kind: agent.ItemAgent, Text: "全部修好并通过测试了。"},
		},
	}
	if got := localFallbackSuggestion(done, changes.Result{}); got != "" {
		t.Fatalf("completed turn should not suggest fixing transient tool error, got %q", got)
	}

	failed := agent.Snapshot{
		ID:     "s2",
		Status: agent.StatusFailed,
		Items: []agent.Item{
			{ID: "u1", Kind: agent.ItemUser, Text: "跑一下构建"},
			{ID: "t1", Kind: agent.ItemTool, Title: "go build ./...", Failed: true},
		},
	}
	if got := localFallbackSuggestion(failed, changes.Result{}); !strings.Contains(got, "go build") {
		t.Fatalf("failed turn should still suggest fixing last failed tool, got %q", got)
	}
}

type memSuggestionCache struct {
	entries map[string]struct {
		tk        string
		text      string
		dismissed bool
	}
}

func (c *memSuggestionCache) Get(sessionID string) (string, string, bool, bool) {
	e, ok := c.entries[sessionID]
	return e.tk, e.text, e.dismissed, ok
}

func (c *memSuggestionCache) Set(sessionID, turnKey, text string, dismissed bool) {
	if c.entries == nil {
		c.entries = map[string]struct {
			tk        string
			text      string
			dismissed bool
		}{}
	}
	c.entries[sessionID] = struct {
		tk        string
		text      string
		dismissed bool
	}{tk: turnKey, text: text, dismissed: dismissed}
}

func TestSuggestionPersistsAcrossRestartAndRemembersDismissal(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusDone
	sessions[0].Items = []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "帮我查一下 CI 报错"},
		{ID: "a1", Kind: agent.ItemAgent, Text: "已经定位到 Windows PTY 换行符问题。"},
	}
	core.replace(sessions)

	cache := &memSuggestionCache{}
	calls := 0

	// First run: predictor generates a suggestion and persists it into cache.
	m1 := NewModel(core)
	m1.background = func(f func()) { f() }
	m1.post = func(f func()) { f() }
	m1.SetSuggestionCache(cache)
	m1.SetPredictors(map[agent.Provider]Predictor{
		sessions[0].Provider: func(_ context.Context, _ string, _ []string) (string, error) {
			calls++
			return "把修复提交并推到远端看看 CI", nil
		},
	})
	tt1 := newTester(t, m1)
	if !tt1.HasText("把修复提交并推到远端看看 CI") || calls != 1 {
		t.Fatalf("first run failed: calls=%d texts=%q", calls, tt1.Texts())
	}

	// Simulated app restart: new Model with same cache shows suggestion immediately
	// without re-invoking the predictor CLI.
	m2 := NewModel(core)
	m2.background = func(f func()) { f() }
	m2.post = func(f func()) { f() }
	m2.SetSuggestionCache(cache)
	m2.SetPredictors(map[agent.Provider]Predictor{
		sessions[0].Provider: func(_ context.Context, _ string, _ []string) (string, error) {
			calls++
			return "should not run again", nil
		},
	})
	tt2 := newTester(t, m2)
	if !tt2.HasText("把修复提交并推到远端看看 CI") {
		t.Fatalf("restarted model lost persisted suggestion; texts=%q", tt2.Texts())
	}
	if calls != 1 {
		t.Fatalf("expected 0 extra predictor calls after restart, got total=%d", calls)
	}

	// Dismissing persists dismissal across another restart for the same turn.
	m2.dismissSuggestion(sessions[0])
	m3 := NewModel(core)
	m3.SetSuggestionCache(cache)
	if got := m3.activeSuggestion(sessions[0]); got != "" {
		t.Fatalf("dismissed suggestion reappeared after restart: %q", got)
	}
}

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

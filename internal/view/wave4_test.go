package view

import (
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestWave4DraftCommitMessageConventionalCommits(t *testing.T) {
	msg1 := draftCommitMessage([]gitx.FileChange{
		{Path: "internal/tasks/store.go", Status: "added", Untracked: true},
	})
	if !strings.HasPrefix(msg1, "feat(tasks): add store.go") {
		t.Fatalf("feat msg = %q", msg1)
	}

	msg2 := draftCommitMessage([]gitx.FileChange{
		{Path: "internal/daemon/proxy_test.go", Status: "modified"},
	})
	if !strings.HasPrefix(msg2, "test(daemon):") {
		t.Fatalf("test msg = %q", msg2)
	}

	msg3 := draftCommitMessage([]gitx.FileChange{
		{Path: "README.md", Status: "modified"},
	})
	if !strings.HasPrefix(msg3, "docs:") {
		t.Fatalf("docs msg = %q", msg3)
	}
}

func TestWave4ReplyTranslationAndInlineAnnotations(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Items = []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "Propose a caching plan"},
		{ID: "a1", Kind: agent.ItemAgent, Text: "Use an in-memory LRU cache with a 5 minute TTL."},
	}
	core.replace(sessions)

	m := NewModel(core)
	m.translateText = func(text, lang string) (string, error) {
		return "使用 5 分钟 TTL 的内存 LRU 缓存。（" + lang + "）", nil
	}
	tt := newTester(t, m)

	// 1. One-click translation renders translated card.
	if err := tt.Click(locales.ReplyTranslate() + " a1"); err != nil {
		t.Fatalf("click Translate: %v", err)
	}
	tt.Frame()
	if !tt.HasText("使用 5 分钟 TTL 的内存 LRU 缓存。（中文）") {
		t.Fatalf("translated text missing: %q", strings.Join(tt.Texts(), " | "))
	}

	// 2. Close translation, then open inline plan/reply annotation and flush into composer.
	if err := tt.Click(locales.ReplyTranslate() + " a1"); err != nil {
		t.Fatalf("close Translate: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.ReplyAnnotate() + " a1"); err != nil {
		t.Fatalf("click Annotate: %v", err)
	}
	tt.Frame()
	key := rowKey("s-claude", "a1")
	m.replyAnnotateDraft[key] = "Make the TTL configurable via env var"
	tt.Frame()
	tt.Frame()
	if err := tt.Click(locales.ReplyAnnotateAdd()); err != nil {
		t.Fatalf("click Add note: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.ReplyAnnotationsCount("1")) {
		t.Fatalf("annotations strip missing: %q", strings.Join(tt.Texts(), " | "))
	}
	if err := tt.Click(locales.ReplyAnnotationsSend()); err != nil {
		t.Fatalf("click Send annotations: %v", err)
	}
	tt.Frame()
	got := *m.draft("s-claude")
	if !strings.Contains(got, "Make the TTL configurable via env var") {
		t.Fatalf("composer draft missing flushed annotation: %q", got)
	}
}

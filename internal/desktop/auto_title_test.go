package desktop

import (
	"context"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/session"
)

type fakeTitleSessions struct {
	mu      sync.Mutex
	snaps   []agent.Snapshot
	renamed chan string
}

func (f *fakeTitleSessions) Sessions() []agent.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]agent.Snapshot, len(f.snaps))
	copy(out, f.snaps)
	return out
}

func (f *fakeTitleSessions) Rename(sessionID, title string) error {
	f.mu.Lock()
	for i := range f.snaps {
		if f.snaps[i].ID == sessionID {
			f.snaps[i].Title = title
		}
	}
	f.mu.Unlock()
	select {
	case f.renamed <- title:
	default:
	}
	return nil
}

func TestAutoTitlerSummarizesFirstTurnURLSession(t *testing.T) {
	rawPrompt := "https://chowbus.atlassian.net/browse/POS-60536"
	initTitle := session.InitialTitle(rawPrompt)
	fs := &fakeTitleSessions{
		snaps: []agent.Snapshot{{
			ID:     "s1",
			Title:  initTitle,
			Status: agent.StatusDone,
			Items: []agent.Item{
				{Kind: agent.ItemUser, Text: rawPrompt},
				{Kind: agent.ItemAgent, Text: "已查到 POS-60536 是因为 7shifts 小费同步接口返回 403。"},
			},
		}},
		renamed: make(chan string, 2),
	}

	titler := newAutoTitler(context.Background(), fs, nil, nil, nil)
	calls := 0
	var mu sync.Mutex
	titler.summarize = func(_ context.Context, userPrompt, agentReply string) (string, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return "「POS-60536 小费同步 403 排查」", nil
	}

	titler.maybeRetitle(fs.Sessions()[0])
	select {
	case got := <-fs.renamed:
		if got != "「POS-60536 小费同步 403 排查」" && got != "POS-60536 小费同步 403 排查" {
			t.Fatalf("unexpected renamed title: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for auto-title rename")
	}

	// Second call for the same session must be a no-op (one-shot).
	titler.maybeRetitle(fs.Sessions()[0])
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if calls != 1 {
		t.Fatalf("summarize calls = %d, want 1", calls)
	}
	mu.Unlock()
}

func TestAutoTitlerRespectsManualRenameAndSkipsChildren(t *testing.T) {
	rawPrompt := "https://gendo.chowbus.com/#/workorder/12345"
	initTitle := session.InitialTitle(rawPrompt)
	fs := &fakeTitleSessions{
		snaps: []agent.Snapshot{
			{
				ID:     "s-manual",
				Title:  initTitle,
				Status: agent.StatusDone,
				Items: []agent.Item{
					{Kind: agent.ItemUser, Text: rawPrompt},
					{Kind: agent.ItemAgent, Text: "查到工单 12345 的配置问题。"},
				},
			},
			{
				ID:       "s-child",
				ParentID: "s-manual",
				Title:    initTitle,
				Status:   agent.StatusDone,
				Items: []agent.Item{
					{Kind: agent.ItemUser, Text: rawPrompt},
					{Kind: agent.ItemAgent, Text: "done"},
				},
			},
		},
		renamed: make(chan string, 2),
	}

	titler := newAutoTitler(context.Background(), fs, nil, nil, nil)
	doneCh := make(chan struct{})
	titler.summarize = func(_ context.Context, _, _ string) (string, error) {
		// Simulate user manually renaming while AI is in flight.
		fs.mu.Lock()
		fs.snaps[0].Title = "我的自定义标题"
		fs.mu.Unlock()
		close(doneCh)
		return "AI 新标题", nil
	}

	titler.maybeRetitle(fs.Sessions()[1]) // child -> skipped
	titler.maybeRetitle(fs.Sessions()[0]) // root -> manual rename wins
	<-doneCh
	time.Sleep(50 * time.Millisecond)

	if got := fs.Sessions()[0].Title; got != "我的自定义标题" {
		t.Fatalf("manual rename was overwritten: got %q", got)
	}
}

func TestCleanAITitleSanitization(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"标题：**POS-60536 小费失败排查**。", "POS-60536 小费失败排查"},
		{`"Fix Settings Scroll Clipping"`, "Fix Settings Scroll Clipping"},
		{"https://chowbus.atlassian.net/browse/POS-60536", ""},
		{"```text\n排查 Harbor 同步异常\n```", "排查 Harbor 同步异常"},
		{"a", ""},
	}
	for _, tc := range cases {
		if got := cleanAITitle(tc.raw); got != tc.want {
			t.Errorf("cleanAITitle(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

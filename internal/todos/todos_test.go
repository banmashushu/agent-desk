package todos

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestStoreSaveReloadAndCounts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "todos.json")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.Local)
	dueToday := time.Date(2026, 12, 16, 18, 0, 0, 0, time.Local)
	dueTomorrow := time.Date(2026, 12, 17, 18, 0, 0, 0, time.Local)

	saved1, err := st.Save(Item{
		Title:    "修复支付回调超时重试",
		Category: CategoryDev,
		Priority: PriorityHigh,
		DueAt:    &dueToday,
		Checklist: []SubTask{
			{Title: "定位重试退避参数"},
			{Title: "补齐幂等单测", Done: true},
		},
	})
	if err != nil {
		t.Fatalf("Save item 1: %v", err)
	}
	if saved1.ID == "" || saved1.Status != StatusTodo {
		t.Fatalf("unexpected saved1: %+v", saved1)
	}
	doneSteps, totalSteps := saved1.ChecklistProgress()
	if doneSteps != 1 || totalSteps != 2 {
		t.Fatalf("ChecklistProgress = %d/%d, want 1/2", doneSteps, totalSteps)
	}

	_, err = st.Save(Item{
		Title:    "下周架构评审准备",
		Category: CategoryMeeting,
		Priority: PriorityLow,
		DueAt:    &dueTomorrow,
	})
	if err != nil {
		t.Fatalf("Save item 2: %v", err)
	}

	added, skipped, err := st.IngestDrafts([]Item{
		{
			Title:    "跟进 #backend 线上连接池告警",
			Category: "ops",
			Priority: "urgent",
			Source: Source{
				Platform:    PlatformSlack,
				Connector:   "claude.ai Slack",
				ChannelName: "#backend",
				SenderName:  "alice",
				MessageTS:   "1734314400.001200",
				Permalink:   "https://acme.slack.com/archives/C123/p1734314400001200",
				RawSnippet:  "线上 RDS 连接数打到 85%，麻烦今天看下配置",
			},
		},
	})
	if err != nil || added != 1 || skipped != 0 {
		t.Fatalf("IngestDrafts = (%d, %d, %v), want (1, 0, nil)", added, skipped, err)
	}

	c := st.Counts(now)
	if c.Inbox != 1 || c.Today != 1 || c.Active != 2 || c.Done != 0 {
		t.Fatalf("Counts = %+v, want Inbox=1 Today=1 Active=2 Done=0", c)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	if got := len(reopened.List()); got != 3 {
		t.Fatalf("Reopened items = %d, want 3", got)
	}
}

func TestIngestDedupAndIgnoreMemory(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "todos.json"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	draft := Item{
		Title: "Review PR #418",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C01DEV",
			ChannelName: "#dev",
			SenderName:  "bob",
			MessageTS:   "1734300000.123456",
		},
	}

	added, skipped, err := st.IngestDrafts([]Item{draft, draft})
	if err != nil || added != 1 || skipped != 1 {
		t.Fatalf("first IngestDrafts = (%d, %d, %v), want (1, 1, nil)", added, skipped, err)
	}

	items := st.List()
	if len(items) != 1 || !items[0].IsInbox() {
		t.Fatalf("expected 1 inbox draft, got %+v", items)
	}

	// Ignoring the draft removes it and prevents future pulls from re-adding it.
	if err := st.Ignore(items[0].ID); err != nil {
		t.Fatalf("Ignore: %v", err)
	}
	if len(st.List()) != 0 {
		t.Fatalf("expected empty list after Ignore")
	}

	added, skipped, err = st.IngestDrafts([]Item{draft})
	if err != nil || added != 0 || skipped != 1 {
		t.Fatalf("second IngestDrafts after Ignore = (%d, %d, %v), want (0, 1, nil)", added, skipped, err)
	}
}

func TestCorruptStoreRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "todos.json")
	corrupt := "{not valid json"
	if err := os.WriteFile(path, []byte(corrupt), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	st, err := Open(path)
	if err == nil {
		t.Fatalf("expected Open error on corrupt JSON")
	}
	if st.ReadErr() == nil {
		t.Fatalf("expected ReadErr to be recorded")
	}
	if _, err := st.Save(Item{Title: "should fail"}); !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("Save on corrupt store = %v, want ErrCorruptStore", err)
	}

	raw, _ := os.ReadFile(path)
	if string(raw) != corrupt {
		t.Fatalf("corrupt file was overwritten: got %q", string(raw))
	}
}

func TestLinkSessionTaskAndPromptFormatting(t *testing.T) {
	st := NewMemoryStore()
	added, _, err := st.IngestDrafts([]Item{
		{
			Title:    "排查登录态偶发失效",
			Notes:    "移动端在切后台 10 分钟后刷新报 401",
			Category: CategoryDev,
			Provider: agent.Claude,
			Checklist: []SubTask{
				{Title: "检查 refresh token 轮换并发锁"},
			},
			Source: Source{
				Platform:    PlatformSlack,
				ChannelName: "#mobile-bugs",
				SenderName:  "carol",
				MessageTS:   "1734320000.000100",
				Permalink:   "https://acme.slack.com/archives/C99/p1734320000000100",
				RawSnippet:  "@me 麻烦帮忙看下 iOS 端切后台 10 分钟回来偶发 401 登出",
			},
		},
	})
	if err != nil || added != 1 {
		t.Fatalf("IngestDrafts: added=%d err=%v", added, err)
	}
	item := st.List()[0]
	prompt := item.BuildAgentPrompt()
	for _, want := range []string{"排查登录态偶发失效", "检查 refresh token", "#mobile-bugs", "@carol", "https://acme.slack.com"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("BuildAgentPrompt() missing %q:\n%s", want, prompt)
		}
	}

	linked, err := st.LinkSession(item.ID, "sess-42")
	if err != nil {
		t.Fatalf("LinkSession: %v", err)
	}
	if linked.Status != StatusDoing || linked.LinkedSessionID != "sess-42" {
		t.Fatalf("unexpected linked item: %+v", linked)
	}

	if reset, err := st.SetStatus(item.ID, StatusTodo); err != nil || reset.Status != StatusTodo {
		t.Fatalf("SetStatus(StatusTodo): item=%+v err=%v", reset, err)
	}
	unlinked, err := st.UnlinkSession(item.ID)
	if err != nil {
		t.Fatalf("UnlinkSession: %v", err)
	}
	if unlinked.LinkedSessionID != "" || unlinked.Status != StatusTodo {
		t.Fatalf("expected unlinked item to stay StatusTodo, got %+v", unlinked)
	}

	linked, err = st.LinkTask(item.ID, "task-99")
	if err != nil || linked.LinkedTaskID != "task-99" {
		t.Fatalf("LinkTask: item=%+v err=%v", linked, err)
	}
}

func TestSlackConfigChannelList(t *testing.T) {
	cfg := SlackSyncConfig{
		Channels: "backend, #oncall\n #Backend ; @alice , C01234567",
	}
	got := cfg.ChannelList()
	want := []string{"#backend", "#oncall", "@alice", "C01234567"}
	if len(got) != len(want) {
		t.Fatalf("ChannelList() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ChannelList()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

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
		Channels: "backend, #oncall\n #Backend ; @alice , C01234567, D09876543, Design",
	}
	if !cfg.EffectiveDirectMessages() || !cfg.EffectiveSelfMessages() {
		t.Fatalf("expected personal DMs and self-messages enabled by default")
	}
	got := cfg.ChannelList()
	want := []string{"#backend", "#oncall", "@alice", "C01234567", "D09876543", "#Design"}
	if len(got) != len(want) {
		t.Fatalf("ChannelList() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ChannelList()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestBatchOperationsWorkflowLinkageAndDueReminders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "todos.json")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	now := time.Date(2026, 12, 17, 15, 0, 0, 0, time.Local)
	dueSoon := now.Add(10 * time.Minute)
	dueLater := now.Add(3 * time.Hour)

	a, err := st.Save(Item{
		Title:    "核对结算报表",
		Status:   StatusTodo,
		Category: CategoryOps,
		Priority: PriorityLow,
		DueAt:    &dueSoon,
		Source: Source{
			Platform:    PlatformSlack,
			ChannelName: "#finance",
			SenderName:  "bob",
			MessageTS:   "1734400001.0001",
		},
	})
	if err != nil {
		t.Fatalf("Save a: %v", err)
	}
	b, err := st.Save(Item{
		Title:    "重构缓存失效策略",
		Status:   StatusTodo,
		Category: CategoryDev,
		Priority: PriorityMedium,
		DueAt:    &dueLater,
	})
	if err != nil {
		t.Fatalf("Save b: %v", err)
	}

	// 1. Workflow linkage advances StatusTodo -> StatusDoing and unlinks cleanly.
	wfLinked, err := st.LinkWorkflowRun(b.ID, "wf-run-7")
	if err != nil || wfLinked.LinkedWorkflowRunID != "wf-run-7" || wfLinked.Status != StatusDoing {
		t.Fatalf("LinkWorkflowRun: item=%+v err=%v", wfLinked, err)
	}
	wfUnlinked, err := st.UnlinkWorkflowRun(b.ID)
	if err != nil || wfUnlinked.LinkedWorkflowRunID != "" {
		t.Fatalf("UnlinkWorkflowRun: item=%+v err=%v", wfUnlinked, err)
	}

	// 2. Due reminder claims only due-soon/overdue active items once, persists across
	// reload, and re-arms if DueAt is rescheduled.
	claimed := st.ClaimDueReminders(now, 15*time.Minute)
	if len(claimed) != 1 || claimed[0].ID != a.ID {
		t.Fatalf("first ClaimDueReminders = %+v, want only %s", claimed, a.ID)
	}
	if again := st.ClaimDueReminders(now.Add(time.Minute), 15*time.Minute); len(again) != 0 {
		t.Fatalf("expected no duplicate reminder before reschedule, got %+v", again)
	}
	reloaded, err := Open(path)
	if err != nil {
		t.Fatalf("reload Open: %v", err)
	}
	if afterReload := reloaded.ClaimDueReminders(now.Add(2*time.Minute), 15*time.Minute); len(afterReload) != 0 {
		t.Fatalf("expected persisted LastNotifiedDueUnix to suppress duplicate after reload, got %+v", afterReload)
	}
	// Rescheduling DueAt re-arms notification.
	rescheduled := now.Add(5 * time.Minute)
	aLatest, _ := reloaded.ByID(a.ID)
	aLatest.DueAt = &rescheduled
	if _, err := reloaded.Save(aLatest); err != nil {
		t.Fatalf("Save rescheduled: %v", err)
	}
	if rearmed := reloaded.ClaimDueReminders(now, 15*time.Minute); len(rearmed) != 1 || rearmed[0].ID != a.ID {
		t.Fatalf("expected rescheduled DueAt to re-arm reminder, got %+v", rearmed)
	}

	// 3. Batch priority, pin-today, status, and delete (with Slack fingerprint memory).
	ids := []string{a.ID, b.ID}
	if n, err := reloaded.BatchSetPriority(ids, PriorityHigh); err != nil || n != 2 {
		t.Fatalf("BatchSetPriority = (%d, %v)", n, err)
	}
	if n, err := reloaded.BatchSetPinnedToday(ids, true); err != nil || n != 2 {
		t.Fatalf("BatchSetPinnedToday = (%d, %v)", n, err)
	}
	if n, err := reloaded.BatchSetStatus(ids, StatusDone); err != nil || n != 2 {
		t.Fatalf("BatchSetStatus = (%d, %v)", n, err)
	}
	aDone, _ := reloaded.ByID(a.ID)
	reply := BuildReplyDraftFallback(aDone, "已修复分页并完成对账验证")
	if !strings.Contains(reply, "@bob") || !strings.Contains(reply, "已修复分页") {
		t.Fatalf("unexpected BuildReplyDraftFallback: %q", reply)
	}

	if n, err := reloaded.BatchDelete([]string{a.ID}); err != nil || n != 1 {
		t.Fatalf("BatchDelete = (%d, %v)", n, err)
	}
	// Re-ingesting the deleted Slack item must be skipped via remembered fingerprint.
	added, skipped, err := reloaded.IngestDrafts([]Item{{
		Title:  "核对结算报表",
		Source: a.Source,
	}})
	if err != nil || added != 0 || skipped != 1 {
		t.Fatalf("IngestDrafts after BatchDelete = (added=%d, skipped=%d, err=%v)", added, skipped, err)
	}
}

func TestParseInputWithLinkAndAgentPromptLinkInclusion(t *testing.T) {
	jiraOnly := ParseInputWithLink("https://chowbus.atlassian.net/browse/POS-60536", "")
	if !jiraOnly.HasLink || jiraOnly.Platform != PlatformJira || jiraOnly.RefLabel != "POS-60536" || !jiraOnly.IsPlaceholderTitle {
		t.Fatalf("unexpected jiraOnly parse: %+v", jiraOnly)
	}

	jiraWithHint := ParseInputWithLink("https://chowbus.atlassian.net/browse/POS-60536 排查小费同步失败", "")
	if !jiraWithHint.HasLink || jiraWithHint.RemainingText != "排查小费同步失败" || jiraWithHint.IsPlaceholderTitle {
		t.Fatalf("unexpected jiraWithHint parse: %+v", jiraWithHint)
	}

	ghPR := ParseInputWithLink("https://github.com/banmashushu/agent-desk/pull/6", "")
	if !ghPR.HasLink || ghPR.Platform != PlatformGitHub || ghPR.RefLabel != "banmashushu/agent-desk#6" || ghPR.SuggestedCategory != CategoryReview {
		t.Fatalf("unexpected ghPR parse: %+v", ghPR)
	}

	linear := ParseInputWithLink("", "https://linear.app/acme/issue/ENG-88/fix-auth-timeout")
	if !linear.HasLink || linear.Platform != PlatformLinear || linear.RefLabel != "ENG-88" {
		t.Fatalf("unexpected linear parse: %+v", linear)
	}

	it := Item{
		Title: "POS-60536",
		Notes: "重点检查重试幂等性",
		Source: Source{
			Platform:    PlatformJira,
			ChannelName: "POS-60536",
			Permalink:   "https://chowbus.atlassian.net/browse/POS-60536",
		},
	}
	prompt := it.BuildAgentPrompt()
	for _, want := range []string{"https://chowbus.atlassian.net/browse/POS-60536", "POS-60536", "重点检查重试幂等性", "MCP connectors"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("BuildAgentPrompt() missing %q:\n%s", want, prompt)
		}
	}
}

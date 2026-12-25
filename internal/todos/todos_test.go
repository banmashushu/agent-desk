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

func TestSlackExistingThreadNewMentionIngestAndWatermark(t *testing.T) {
	st := NewMemoryStore()

	// 1. Day 1: Thread root message synced and marked Done.
	rootDraft := Item{
		Title: "排查账单导出分页问题",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C01DEV",
			ChannelName: "#dev",
			SenderName:  "alice",
			MessageTS:   "1734300000.000100",
			Permalink:   "https://acme.slack.com/archives/C01DEV/p1734300000000100",
			RawSnippet:  "@me 账单导出第 2 页有重复",
		},
	}
	added, skipped, err := st.IngestDrafts([]Item{rootDraft})
	if err != nil || added != 1 || skipped != 0 {
		t.Fatalf("root IngestDrafts = (%d, %d, %v), want (1, 0, nil)", added, skipped, err)
	}
	rootID := st.List()[0].ID
	if _, err := st.Approve(rootID, true); err != nil {
		t.Fatalf("Approve root: %v", err)
	}
	if _, err := st.SetStatus(rootID, StatusDone); err != nil {
		t.Fatalf("SetStatus Done: %v", err)
	}

	// Re-pulling the same root message (even with ThreadTS filled in) must be skipped.
	sameAsRoot := rootDraft
	sameAsRoot.Source.ThreadTS = "1734300000.000100"
	if added, skipped, err = st.IngestDrafts([]Item{sameAsRoot}); err != nil || added != 0 || skipped != 1 {
		t.Fatalf("re-pull root = (%d, %d, %v), want (0, 1, nil)", added, skipped, err)
	}

	// 2. Day 2: Teammate @mentions me AGAIN inside that existing thread with a new reply ts.
	// Must be ingested as a brand-new Inbox draft (NOT swallowed by ThreadTS collision!).
	reply1 := Item{
		Title: "跟进账单导出 CSV 金额列缺失",
		Notes: "同一 Thread 新回复：CSV 格式下金额列为空",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C01DEV",
			ChannelName: "#dev",
			SenderName:  "bob",
			MessageTS:   "1734410500.002300",
			ThreadTS:    "1734300000.000100",
			Permalink:   "https://acme.slack.com/archives/C01DEV/p1734410500002300?thread_ts=1734300000.000100&cid=C01DEV",
			RawSnippet:  "@me 刚验证了下，CSV 格式导出金额列还是空的，再帮忙看下",
		},
	}
	if added, skipped, err = st.IngestDrafts([]Item{reply1}); err != nil || added != 1 || skipped != 0 {
		t.Fatalf("new reply in existing thread = (%d, %d, %v), want (1, 0, nil)", added, skipped, err)
	}
	if c := st.Counts(time.Now()); c.Inbox != 1 || c.Done != 1 {
		t.Fatalf("Counts after thread reply = %+v, want Inbox=1 Done=1", c)
	}

	// 3. Before user triages reply1, another newer @mention arrives in the same thread,
	// AND simulate LLM mistakenly copying parent thread_ts into MessageTS while permalink has the newer reply ts!
	reply2BadMsgTS := Item{
		Title: "修复账单导出 CSV 金额列与表头时区",
		Notes: "补充：表头时区也需要改为商户本地时区",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelName: "#dev",
			SenderName:  "carol",
			MessageTS:   "1734300000.000100", // Buggy LLM put root thread_ts here
			ThreadTS:    "1734300000.000100",
			Permalink:   "https://acme.slack.com/archives/C01DEV/p1734450000009900?thread_ts=1734300000.000100&cid=C01DEV",
			RawSnippet:  "@me 顺便把 CSV 表头时区也改成商户本地时区吧",
		},
	}
	if added, skipped, err = st.IngestDrafts([]Item{reply2BadMsgTS}); err != nil || added != 1 || skipped != 0 {
		t.Fatalf("newer reply upgrading untriaged Inbox draft = (%d, %d, %v), want (1, 0, nil)", added, skipped, err)
	}
	// Must upgrade the single untriaged Inbox card in place rather than stacking 2 Inbox cards.
	if c := st.Counts(time.Now()); c.Inbox != 1 {
		t.Fatalf("Inbox count after in-place thread draft upgrade = %d, want 1", c.Inbox)
	}
	top := st.List()[0]
	if top.Title != "修复账单导出 CSV 金额列与表头时区" || top.Source.MessageTS != "1734450000.009900" || top.Source.ChannelID != "C01DEV" {
		t.Fatalf("expected upgraded Inbox draft with repaired MessageTS & ChannelID, got %+v", top)
	}

	// 4. User ignores that Inbox draft -> re-pulling 1734450000.009900 (or older 1734410500.002300) is skipped,
	// while a brand-new @mention later (1734490000.001100) STILL syncs into Inbox!
	if err := st.Ignore(top.ID); err != nil {
		t.Fatalf("Ignore: %v", err)
	}
	if added, skipped, err = st.IngestDrafts([]Item{reply1, reply2BadMsgTS}); err != nil || added != 0 || skipped != 2 {
		t.Fatalf("re-pulling at/before ignored thread watermark = (%d, %d, %v), want (0, 2, nil)", added, skipped, err)
	}

	reply3 := Item{
		Title: "紧急回滚导出灰度开关",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C01DEV",
			ChannelName: "#dev",
			SenderName:  "oncall",
			MessageTS:   "1734490000.001100",
			ThreadTS:    "1734300000.000100",
			RawSnippet:  "@me 线上告警了，先帮忙把灰度开关切回旧版",
		},
	}
	if added, skipped, err = st.IngestDrafts([]Item{reply3}); err != nil || added != 1 || skipped != 0 {
		t.Fatalf("brand-new @mention after ignored thread watermark = (%d, %d, %v), want (1, 0, nil)", added, skipped, err)
	}
}

func TestSlackChannelDisplayAndMergeItemsPreservesContextAndPreventsResync(t *testing.T) {
	st := NewMemoryStore()

	dueTomorrow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.Local)
	dueLater := time.Date(2026, 12, 20, 18, 0, 0, 0, time.Local)

	added, _, err := st.IngestDrafts([]Item{
		{
			Title:    "修复小费同步偶发超时",
			Notes:    "切后台唤醒后重试未刷新 token",
			Category: CategoryGeneral,
			Priority: PriorityMedium,
			DueAt:    &dueLater,
			Checklist: []SubTask{
				{Title: "检查 token 并发刷新锁"},
			},
			Source: Source{
				Platform:    PlatformSlack,
				ChannelID:   "C01POS",
				ChannelName: "pos-release",
				SenderName:  "alice",
				MessageTS:   "1734500100.000100",
				Permalink:   "https://acme.slack.com/archives/C01POS/p1734500100000100",
				RawSnippet:  "@me 小费同步偶发超时，帮忙看下",
			},
		},
		{
			Title:    "补充小费重试次数埋点",
			Notes:    "需要上报 retry_count 到监控",
			Category: CategoryDev,
			Priority: PriorityHigh,
			DueAt:    &dueTomorrow,
			Source: Source{
				Platform:    PlatformSlack,
				ChannelID:   "C01POS",
				ChannelName: "#pos-release",
				SenderName:  "bob",
				MessageTS:   "1734500200.000200",
				Permalink:   "https://acme.slack.com/archives/C01POS/p1734500200000200",
				RawSnippet:  "@me 顺便加个 retry_count 指标方便排查",
			},
		},
		{
			Title:    "回放昨日失败小费流水",
			Category: CategoryOps,
			Priority: PriorityLow,
			Source: Source{
				Platform:    PlatformSlack,
				ChannelID:   "C01POS",
				ChannelName: "#pos-release",
				SenderName:  "carol",
				MessageTS:   "1734500300.000300",
				Permalink:   "https://acme.slack.com/archives/C01POS/p1734500300000300",
				RawSnippet:  "@me 修完后麻烦回放一下昨天的失败流水",
			},
		},
	})
	if err != nil || added != 3 {
		t.Fatalf("IngestDrafts = (%d, %v), want 3", added, err)
	}

	items := st.List()
	k0, lbl0, ok0 := SlackChannelDisplay(items[0].Source)
	k1, lbl1, ok1 := SlackChannelDisplay(items[1].Source)
	if !ok0 || !ok1 || k0 != k1 || lbl0 != "#pos-release" || lbl1 != "#pos-release" {
		t.Fatalf("expected normalized Slack channel bucket #pos-release, got (%q,%q,%v) vs (%q,%q,%v)", k0, lbl0, ok0, k1, lbl1, ok1)
	}

	// Merge all 3 #pos-release drafts into one consolidated Todo item.
	merged, err := st.MergeItems([]string{items[0].ID, items[1].ID, items[2].ID})
	if err != nil {
		t.Fatalf("MergeItems: %v", err)
	}
	if len(st.List()) != 1 {
		t.Fatalf("expected 1 consolidated item in store after MergeItems, got %d", len(st.List()))
	}
	if !strings.HasPrefix(merged.Title, "[#pos-release]") || !strings.Contains(merged.Title, "(+2)") {
		t.Fatalf("expected [#pos-release] (+2) merged title, got %q", merged.Title)
	}
	if merged.Priority != PriorityHigh || merged.Category != CategoryDev {
		t.Fatalf("expected upgraded High priority and Dev category, got prio=%s cat=%s", merged.Priority, merged.Category)
	}
	if merged.DueAt == nil || !merged.DueAt.Equal(dueTomorrow) {
		t.Fatalf("expected earliest DueAt preserved (%v), got %v", dueTomorrow, merged.DueAt)
	}
	if len(merged.Checklist) != 4 {
		t.Fatalf("expected 4 deduplicated checklist subtasks (3 item titles + 1 existing subtask), got %+v", merged.Checklist)
	}
	prompt := merged.BuildAgentPrompt()
	for _, want := range []string{
		"修复小费同步偶发超时",
		"补充小费重试次数埋点",
		"回放昨日失败小费流水",
		"检查 token 并发刷新锁",
		"p1734500100000100",
		"p1734500200000200",
		"p1734500300000300",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("merged BuildAgentPrompt() missing %q:\n%s", want, prompt)
		}
	}

	// Re-syncing the original 3 Slack messages must NOT resurrect the merged-away items!
	reAdded, reSkipped, err := st.IngestDrafts([]Item{
		{Title: items[0].Title, Source: items[0].Source},
		{Title: items[1].Title, Source: items[1].Source},
		{Title: items[2].Title, Source: items[2].Source},
	})
	if err != nil || reAdded != 0 || reSkipped != 3 {
		t.Fatalf("re-ingesting merged Slack messages = (added=%d, skipped=%d, err=%v), want (0, 3, nil)", reAdded, reSkipped, err)
	}
}

func TestExtractIssueKeysAndFalsePositiveFiltering(t *testing.T) {
	cases := []struct {
		name string
		item Item
		want []string
	}{
		{
			name: "Jira URL and Chinese adjacent text",
			item: Item{
				Title: "排查POS-60536小费同步失败",
				Notes: "参考 https://chowbus.atlassian.net/browse/POS-60536",
			},
			want: []string{"issue:POS-60536"},
		},
		{
			name: "Lowercase Jira key and selectedIssue query param",
			item: Item{
				Title: "帮忙看下 pos-60536 这个问题",
				Notes: "https://acme.atlassian.net/jira/software/projects/PAY/boards/7?selectedIssue=PAY-908",
			},
			want: []string{"issue:PAY-908", "issue:POS-60536"},
		},
		{
			name: "Explicit prefixed short Jira key and GitHub PR",
			item: Item{
				Title: "Review banmashushu/agent-desk#42",
				Notes: "jira eng-12 和 https://github.com/banmashushu/agent-desk/pull/42",
			},
			want: []string{"gh:banmashushu/agent-desk#42", "issue:ENG-12"},
		},
		{
			name: "Linear issue URL",
			item: Item{
				Source: Source{Permalink: "https://linear.app/acme/issue/ENG-88/fix-auth-timeout"},
			},
			want: []string{"issue:ENG-88"},
		},
		{
			name: "Tech tokens, dates, and env names are ignored",
			item: Item{
				Title: "2026-12-22 部署 staging-01 排查 HTTP-502 和 UTF-8 / SHA-256 / TLS-1 / JDK-21",
				Notes: "检查 CVE-2026, Q1-2026, V2-1, todo-1734500100000, sess-42, S3-1",
			},
			want: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractIssueKeys(tc.item)
			if len(got) != len(tc.want) {
				t.Fatalf("ExtractIssueKeys() = %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("ExtractIssueKeys()[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestIngestDedupSameJiraTicketAcrossChannelsDMsAndStatuses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "todos.json")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	dueEarly := time.Date(2026, 12, 22, 16, 0, 0, 0, time.Local)
	dueLate := time.Date(2026, 12, 23, 18, 0, 0, 0, time.Local)

	// 1. Single Slack sync batch returns TWO different messages (channel #qa-bugs + DM @alice)
	// referencing the SAME Jira ticket POS-60536 -> must consolidate into 1 Inbox todo.
	msgChannel := Item{
		Title:    "排查小费同步偶发失败",
		Notes:    "QA 提单：结账后小费同步失败",
		Category: CategoryGeneral,
		Priority: PriorityMedium,
		DueAt:    &dueLate,
		Checklist: []SubTask{
			{Title: "复现小费同步失败日志"},
		},
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C01QA",
			ChannelName: "#qa-bugs",
			SenderName:  "alice",
			MessageTS:   "1734700100.000100",
			Permalink:   "https://acme.slack.com/archives/C01QA/p1734700100000100",
			RawSnippet:  "@me 提了个 bug https://chowbus.atlassian.net/browse/POS-60536 结账小费同步失败",
		},
	}
	msgDM := Item{
		Title:    "POS-60536: 修复结账小费同步失败",
		Notes:    "客户催得紧，今天下午优先看下",
		Category: CategoryDev,
		Priority: PriorityHigh,
		DueAt:    &dueEarly,
		Checklist: []SubTask{
			{Title: "复现小费同步失败日志"},
			{Title: "检查重试幂等锁"},
		},
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "D01ALICE",
			ChannelName: "@alice",
			SenderName:  "alice",
			MessageTS:   "1734700200.000200",
			Permalink:   "https://acme.slack.com/archives/D01ALICE/p1734700200000200",
			RawSnippet:  "刚刚提的 pos-60536 麻烦今天优先看下",
		},
	}

	added, skipped, err := st.IngestDrafts([]Item{msgChannel, msgDM})
	if err != nil || added != 1 || skipped != 1 {
		t.Fatalf("same-batch Jira dedup = (%d, %d, %v), want (1, 1, nil)", added, skipped, err)
	}
	items := st.List()
	if len(items) != 1 {
		t.Fatalf("expected 1 consolidated Inbox item, got %d: %+v", len(items), items)
	}
	consolidated := items[0]
	if !strings.Contains(consolidated.Title, "POS-60536") {
		t.Fatalf("expected promoted title with POS-60536, got %q", consolidated.Title)
	}
	if consolidated.Priority != PriorityHigh || consolidated.Category != CategoryDev {
		t.Fatalf("expected upgraded High/Dev, got %s/%s", consolidated.Priority, consolidated.Category)
	}
	if consolidated.DueAt == nil || !consolidated.DueAt.Equal(dueEarly) {
		t.Fatalf("expected earliest DueAt (%v), got %v", dueEarly, consolidated.DueAt)
	}
	if len(consolidated.Checklist) != 2 {
		t.Fatalf("expected 2 deduplicated checklist items, got %+v", consolidated.Checklist)
	}
	for _, want := range []string{"客户催得紧", "p1734700200000200"} {
		if !strings.Contains(consolidated.Notes, want) {
			t.Fatalf("expected merged notes to contain %q:\n%s", want, consolidated.Notes)
		}
	}

	// 2. Subsequent sync pulls a 3rd message in #pos-release mentioning POS-60536 while still in Inbox ->
	// enriches existing Inbox item in place without adding a 2nd card.
	msgThirdChannel := Item{
		Title: "跟进 POS-60536 进展",
		Notes: "PM 询问修复 ETA",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C02POS",
			ChannelName: "#pos-release",
			SenderName:  "bob",
			MessageTS:   "1734700300.000300",
			Permalink:   "https://acme.slack.com/archives/C02POS/p1734700300000300",
			RawSnippet:  "@me POS-60536 今天能合入发版吗？",
		},
	}
	if added, skipped, err = st.IngestDrafts([]Item{msgThirdChannel}); err != nil || added != 0 || skipped != 1 {
		t.Fatalf("second-sync Inbox Jira dedup = (%d, %d, %v), want (0, 1, nil)", added, skipped, err)
	}
	if len(st.List()) != 1 {
		t.Fatalf("expected still 1 Inbox item, got %d", len(st.List()))
	}
	if !strings.Contains(st.List()[0].Notes, "p1734700300000300") {
		t.Fatalf("expected 3rd channel permalink appended to Inbox notes:\n%s", st.List()[0].Notes)
	}

	// 3. Approve to active Todo -> another Slack message mentioning POS-60536 must NOT create a 2nd todo.
	if _, err := st.Approve(consolidated.ID, false); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	msgAfterApprove := Item{
		Title: "处理 POS-60536 小费问题",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C03DEV",
			ChannelName: "#dev",
			SenderName:  "me",
			MessageTS:   "1734700400.000400",
			RawSnippet:  "好的 POS-60536 我正在看",
		},
	}
	if added, skipped, err = st.IngestDrafts([]Item{msgAfterApprove}); err != nil || added != 0 || skipped != 1 {
		t.Fatalf("active-Todo Jira dedup = (%d, %d, %v), want (0, 1, nil)", added, skipped, err)
	}
	if len(st.List()) != 1 {
		t.Fatalf("expected 1 active item, got %d", len(st.List()))
	}

	// 4. Mark Done -> an older concurrent Slack echo (before UpdatedAt) is skipped,
	// whereas a genuinely newer message sent AFTER completion reopens it in Inbox.
	doneItem, err := st.SetStatus(consolidated.ID, StatusDone)
	if err != nil {
		t.Fatalf("SetStatus Done: %v", err)
	}
	olderEcho := Item{
		Title: "POS-60536: 转发小费同步 bug",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C04OPS",
			ChannelName: "#ops",
			SenderName:  "carol",
			MessageTS:   "1734700500.000500",
			MessageAt:   doneItem.UpdatedAt.Add(-10 * time.Minute),
			RawSnippet:  "同步一下 POS-60536",
		},
	}
	if added, skipped, err = st.IngestDrafts([]Item{olderEcho}); err != nil || added != 0 || skipped != 1 {
		t.Fatalf("older echo after Done = (%d, %d, %v), want (0, 1, nil)", added, skipped, err)
	}
	reopenMsg := Item{
		Title: "POS-60536 线上复现需重新排查",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C01QA",
			ChannelName: "#qa-bugs",
			SenderName:  "alice",
			MessageTS:   "1999999999.000100",
			MessageAt:   doneItem.UpdatedAt.Add(2 * time.Hour),
			RawSnippet:  "@me POS-60536 刚刚线上又复现了",
		},
	}
	if added, skipped, err = st.IngestDrafts([]Item{reopenMsg}); err != nil || added != 1 || skipped != 0 {
		t.Fatalf("post-Done reopen = (%d, %d, %v), want (1, 0, nil)", added, skipped, err)
	}

	// 5. Ignoring the reopened draft remembers POS-60536 so concurrent older echoes stay suppressed across reload.
	reopenedID := st.List()[0].ID
	if err := st.Ignore(reopenedID); err != nil {
		t.Fatalf("Ignore reopened: %v", err)
	}
	reloaded, err := Open(path)
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	anotherEcho := Item{
		Title: "再看下 POS-60536",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "D02BOB",
			ChannelName: "@bob",
			SenderName:  "bob",
			MessageTS:   "1734700600.000600",
			MessageAt:   time.Now().Add(-5 * time.Minute),
			RawSnippet:  "POS-60536 有结果了吗",
		},
	}
	if added, skipped, err = reloaded.IngestDrafts([]Item{anotherEcho}); err != nil || added != 0 || skipped != 1 {
		t.Fatalf("echo after Ignore+reload = (%d, %d, %v), want (0, 1, nil)", added, skipped, err)
	}

	// 6. Different Jira ticket (POS-60537) with nearly identical title MUST NOT be merged!
	siblingTicketA := Item{
		Title: "POS-60538: 修复结账页优惠券金额计算异常",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C01QA",
			ChannelName: "#qa-bugs",
			SenderName:  "alice",
			MessageTS:   "1734701100.000100",
			RawSnippet:  "提了个 iOS bug POS-60538 结账页优惠券金额计算异常",
		},
	}
	siblingTicketB := Item{
		Title: "POS-60539: 修复结账页优惠券金额计算异常",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C01QA",
			ChannelName: "#qa-bugs",
			SenderName:  "alice",
			MessageTS:   "1734701200.000200",
			RawSnippet:  "提了个 Android bug POS-60539 结账页优惠券金额计算异常",
		},
	}
	if added, skipped, err = reloaded.IngestDrafts([]Item{siblingTicketA, siblingTicketB}); err != nil || added != 2 || skipped != 0 {
		t.Fatalf("distinct Jira keys with similar titles = (%d, %d, %v), want (2, 0, nil)", added, skipped, err)
	}
}

func TestIngestDedupManualJiraTodoAndSimilarMessagesWithoutJiraKey(t *testing.T) {
	st := NewMemoryStore()

	// 1. User manually pasted a Jira link into Todos earlier.
	if _, err := st.Save(Item{
		Title:    "POS-70001: 修复扫码点餐库存扣减异常",
		Status:   StatusTodo,
		Category: CategoryDev,
		Source: Source{
			Platform:    PlatformJira,
			ChannelName: "POS-70001",
			Permalink:   "https://chowbus.atlassian.net/browse/POS-70001",
		},
	}); err != nil {
		t.Fatalf("Save manual Jira todo: %v", err)
	}
	// Slack sync later picks up a message mentioning POS-70001 -> skipped.
	added, skipped, err := st.IngestDrafts([]Item{{
		Title: "排查扫码点餐库存扣减问题",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C01QA",
			ChannelName: "#qa-bugs",
			SenderName:  "alice",
			MessageTS:   "1734800100.000100",
			RawSnippet:  "@me 帮忙看下 POS-70001 库存扣减不对",
		},
	}})
	if err != nil || added != 0 || skipped != 1 {
		t.Fatalf("Slack draft matching manual Jira todo = (%d, %d, %v), want (0, 1, nil)", added, skipped, err)
	}

	// 2. Similar cross-posted bug messages WITHOUT any Jira number (Chinese) -> deduplicated into 1!
	cnBugA := Item{
		Title: "排查结账页切换小费比例后总价计算异常",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C01QA",
			ChannelName: "#qa-bugs",
			SenderName:  "alice",
			MessageTS:   "1734800200.000100",
			Permalink:   "https://acme.slack.com/archives/C01QA/p1734800200000100",
			RawSnippet:  "@me 结账页切换小费比例后总价计算异常，帮忙看下",
		},
	}
	cnBugB := Item{
		Title: "修复结账页切换小费比例总价计算异常",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "D01ALICE",
			ChannelName: "@alice",
			SenderName:  "alice",
			MessageTS:   "1734800250.000200",
			Permalink:   "https://acme.slack.com/archives/D01ALICE/p1734800250000200",
			RawSnippet:  "结账页切换小费比例后总价计算异常，麻烦优先看下",
		},
	}
	if added, skipped, err = st.IngestDrafts([]Item{cnBugA, cnBugB}); err != nil || added != 1 || skipped != 1 {
		t.Fatalf("similar CN bug messages without Jira = (%d, %d, %v), want (1, 1, nil)", added, skipped, err)
	}

	// 3. Similar cross-posted bug messages WITHOUT any Jira number (English) -> deduplicated into 1!
	enBugA := Item{
		Title: "Fix payment webhook 502 timeout on checkout",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C01BE",
			ChannelName: "#backend",
			SenderName:  "bob",
			MessageTS:   "1734800300.000100",
			RawSnippet:  "Payment webhook 502 timeout on checkout during peak traffic",
		},
	}
	enBugB := Item{
		Title: "Investigate payment webhook 502 timeout",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "D01BOB",
			ChannelName: "@bob",
			SenderName:  "bob",
			MessageTS:   "1734800350.000200",
			RawSnippet:  "Can you look into the payment webhook 502 timeout on checkout?",
		},
	}
	if added, skipped, err = st.IngestDrafts([]Item{enBugA, enBugB}); err != nil || added != 1 || skipped != 1 {
		t.Fatalf("similar EN bug messages without Jira = (%d, %d, %v), want (1, 1, nil)", added, skipped, err)
	}
}

func TestIgnoreSuppressesMissingChannelIDPreSyncThreadRepliesAndSimilarMessages(t *testing.T) {
	st := NewMemoryStore()
	tSync := time.Unix(1735000200, 0)
	if err := st.RecordSlackSync(tSync, "claude.ai Slack"); err != nil {
		t.Fatalf("RecordSlackSync: %v", err)
	}

	// Sync 1 extracted a DM/thread item anchored on parent ts=1735000100.
	saved, err := st.Save(Item{
		Title:  "确认周五团建聚餐人数与忌口",
		Status: StatusTodo,
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C01GEN",
			ChannelName: "#general",
			SenderName:  "alice",
			MessageTS:   "1735000100.000100",
			ThreadTS:    "1735000100.000100",
			RawSnippet:  "@me 帮忙确认下周五团建聚餐人数与忌口",
		},
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := st.Ignore(saved.ID); err != nil {
		t.Fatalf("Ignore: %v", err)
	}

	// IgnoredSyncHints must expose the dismissed item + watermark for prompt injection.
	hints := st.IgnoredSyncHints(time.Now().Add(-time.Hour), 10)
	if len(hints) == 0 || !strings.HasPrefix(hints[0], "[IGNORED] ") || !strings.Contains(hints[0], "团建聚餐人数") {
		t.Fatalf("expected [IGNORED] sync hint, got %v", hints)
	}

	// 1) LLM omits ChannelID on next sync (only ChannelName) -> still skipped!
	noChID := Item{
		Title: "确认周五团建聚餐人数与忌口",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelName: "#general",
			SenderName:  "alice",
			MessageTS:   "1735000100.000100",
		},
	}
	// 2) LLM anchors on an existing pre-sync reply (ts=1735000150 <= tSync=1735000200) in the same thread -> skipped by synced watermark!
	preSyncReply := Item{
		Title: "补充团建餐厅地址",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "C01GEN",
			ChannelName: "#general",
			SenderName:  "bob",
			MessageTS:   "1735000150.000200",
			ThreadTS:    "1735000100.000100",
			RawSnippet:  "餐厅定在科技园那边",
		},
	}
	// 3) Cross-posted / adjacent DM burst message before IgnoredAt without shared thread_ts -> skipped by ignored topic similarity!
	adjacentDM := Item{
		Title: "核对周五团建聚餐人数与忌口",
		Source: Source{
			Platform:    PlatformSlack,
			ChannelID:   "D01ALICE",
			ChannelName: "@Alice Wang",
			SenderName:  "alice",
			MessageTS:   "1735000180.000300",
			RawSnippet:  "麻烦帮忙确认下周五团建聚餐人数与忌口",
		},
	}

	fresh, skipped := st.FilterIgnoredOrSeenDrafts([]Item{noChID, preSyncReply, adjacentDM})
	if len(fresh) != 0 || skipped != 3 {
		t.Fatalf("FilterIgnoredOrSeenDrafts = (fresh=%d, skipped=%d), want (0, 3); fresh=%+v", len(fresh), skipped, fresh)
	}
	if added, skip2, ierr := st.IngestDrafts([]Item{noChID, preSyncReply, adjacentDM}); ierr != nil || added != 0 || skip2 != 3 {
		t.Fatalf("IngestDrafts = (%d, %d, %v), want (0, 3, nil)", added, skip2, ierr)
	}
}

package view

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/internal/tasks"
	"agent-desk/internal/todos"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

func TestTodosPageSlackSyncTriageAndAgentBoardLinkage(t *testing.T) {
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "s1", Title: "Main Repo", Cwd: "/src/agent-desk", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: time.Now()},
	})

	todoSt, err := todos.Open(filepath.Join(t.TempDir(), "todos.json"))
	if err != nil {
		t.Fatalf("todos.Open: %v", err)
	}
	taskSt, err := tasks.Open(filepath.Join(t.TempDir(), "tasks.json"))
	if err != nil {
		t.Fatalf("tasks.Open: %v", err)
	}

	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.SetTasksStore(taskSt)

	syncCalls := 0
	m.SetTodoSlackSyncer(
		func(_ context.Context, cfg todos.SlackSyncConfig, _ []string, onProgress func(string)) (todos.SyncResult, error) {
			syncCalls++
			if onProgress != nil {
				onProgress("slack_search_public_and_private")
			}
			return todos.SyncResult{
				Connector: "claude.ai Slack",
				SyncedAt:  time.Date(2026, 12, 16, 15, 30, 0, 0, time.Local),
				Channels:  []string{"#backend", "#release"},
				Items: []todos.Item{
					{
						Title:    "修复账单导出分页重复问题",
						Notes:    "线上客户反馈第 2 页有重复订单记录",
						Category: todos.CategoryDev,
						Priority: todos.PriorityHigh,
						Checklist: []todos.SubTask{
							{Title: "为游标查询补充唯一 ID 排序"},
						},
						Source: todos.Source{
							Platform:    todos.PlatformSlack,
							Connector:   "claude.ai Slack",
							ChannelName: "#backend",
							SenderName:  "alice",
							MessageTS:   "1734330000.001000",
							Permalink:   "https://acme.slack.com/archives/C01/p1734330000001000",
							RawSnippet:  "@me 客户导出账单第 2 页出现了重复行，麻烦今天修复下",
						},
					},
					{
						Title:    "确认周五团建聚餐人数",
						Category: todos.CategoryComm,
						Priority: todos.PriorityLow,
						Source: todos.Source{
							Platform:    todos.PlatformSlack,
							Connector:   "claude.ai Slack",
							ChannelName: "#general",
							SenderName:  "hr",
							MessageTS:   "1734330100.002000",
							RawSnippet:  "大家周五聚餐报个名",
						},
					},
				},
			}, nil
		},
		func(_ context.Context, _ string) ([]string, string, error) {
			return []string{"#backend", "#release", "#oncall"}, "claude.ai Slack", nil
		},
	)

	tt := ui.NewTester(m.Root, 1280, 2200)

	// Click "Todos" / "待办事项" in the left workspace navigation bar.
	if err := tt.Click(locales.TodosNavTitle()); err != nil {
		t.Fatalf("Click Todos nav pill: %v", err)
	}
	if !m.todos.open {
		t.Fatalf("expected todos page to open")
	}

	// Trigger Sync Slack via button click.
	if err := tt.Click(locales.TodosSyncSlack()); err != nil {
		t.Fatalf("Click Sync Slack: %v", err)
	}
	if syncCalls != 1 {
		t.Fatalf("syncCalls = %d, want 1", syncCalls)
	}
	if m.todoSidebarBadge() != 2 {
		t.Fatalf("todoSidebarBadge() = %d, want 2 inbox drafts", m.todoSidebarBadge())
	}
	if !tt.HasText("修复账单导出分页重复问题") || !tt.HasText("确认周五团建聚餐人数") {
		t.Fatalf("expected synced Slack drafts in UI, got texts: %v", tt.Texts())
	}

	// Dismiss the second draft and accept the first draft for Today.
	items := todoSt.List()
	var devID, commID string
	for _, it := range items {
		if strings.Contains(it.Title, "账单导出") {
			devID = it.ID
		} else {
			commID = it.ID
		}
	}
	if err := todoSt.Ignore(commID); err != nil {
		t.Fatalf("Ignore: %v", err)
	}
	if _, err := todoSt.Approve(devID, true); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	// Re-syncing Slack must NOT re-add either the accepted item or the dismissed item.
	m.TriggerSlackTodoSync(false)
	if got := len(todoSt.List()); got != 1 {
		t.Fatalf("after second sync len(items) = %d, want 1", got)
	}

	// Switch to Today tab and render detail inspector.
	m.todos.tab = todosTabToday
	m.ensureTodoSelection()
	tt.Advance(50 * time.Millisecond)

	if !tt.HasText("修复账单导出分页重复问题") {
		t.Fatalf("expected accepted item on Today tab")
	}

	// Dispatch the Slack-sourced todo to an AI Agent session.
	m.dispatchTodoToAgent(devID)
	updated, ok := todoSt.ByID(devID)
	if !ok || updated.LinkedSessionID == "" || updated.Status != todos.StatusDoing {
		t.Fatalf("expected linked session & doing status, got %+v", updated)
	}
	if len(core.sent) == 0 || !strings.Contains(core.sent[len(core.sent)-1].text, "#backend") {
		t.Fatalf("expected dispatched session prompt to include Slack context, got %+v", core.sent)
	}

	// Promote the same todo to the AI Engineering Task Board.
	m.promoteTodoToTaskBoard(devID)
	updated, _ = todoSt.ByID(devID)
	if updated.LinkedTaskID == "" {
		t.Fatalf("expected LinkedTaskID to be set")
	}
	boardTask, ok := taskSt.ByID(updated.LinkedTaskID)
	if !ok || boardTask.Title != "修复账单导出分页重复问题" {
		t.Fatalf("unexpected board task: %+v ok=%v", boardTask, ok)
	}
}

func TestTodosModalsAndSlackAuthGuidance(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.SetTodosStore(todos.NewMemoryStore())
	m.SetTodoSlackSyncer(
		func(_ context.Context, _ todos.SlackSyncConfig, _ []string, _ func(string)) (todos.SyncResult, error) {
			return todos.SyncResult{}, todos.ErrSlackMCPNotConfigured
		},
		nil,
	)
	m.SetTodoPasteExtractor(func(_ context.Context, rawText string) ([]todos.Item, error) {
		return []todos.Item{
			{
				Title:    "整理发版 Checklist",
				Category: todos.CategoryOps,
				Priority: todos.PriorityMedium,
				Source: todos.Source{
					Platform:   todos.PlatformPaste,
					RawSnippet: rawText,
				},
			},
		}, nil
	})

	m.OpenTodos()
	tt := ui.NewTester(m.Root, 1280, 2200)

	// Missing Slack MCP surfaces actionable guidance banner with button to Connectors & MCP.
	if err := tt.Click(locales.TodosSyncSlack()); err != nil {
		t.Fatalf("Click Sync Slack: %v", err)
	}
	if !tt.HasText(locales.TodosOpenMCPHub()) {
		t.Fatalf("expected Slack MCP guidance banner in %v", tt.Texts())
	}

	// Open Paste modal & extract a todo draft.
	m.todos.pasteText = "王五: 今晚发版前整理一份发版 Checklist"
	if err := tt.Click(locales.TodosPasteOpen()); err != nil {
		t.Fatalf("Click Extract from Chat: %v", err)
	}
	if err := tt.Click(locales.TodosPasteExtractBtn()); err != nil {
		t.Fatalf("Click Extract with AI: %v", err)
	}
	if m.todos.pasteOpen {
		t.Fatalf("expected paste modal to close after extraction")
	}
	if !tt.HasText("整理发版 Checklist") {
		t.Fatalf("expected paste-extracted draft in Inbox, got %v", tt.Texts())
	}

	// Open Slack settings modal: verify App/Bot messages are excluded by default and can be toggled & saved.
	if m.todoStore().SlackConfig().IncludeAppMessages {
		t.Fatalf("expected IncludeAppMessages disabled by default")
	}
	if err := tt.Click(locales.TodosSyncSettings()); err != nil {
		t.Fatalf("Click Slack Settings: %v", err)
	}
	if !tt.HasText(locales.TodosSlackModalTitle()) || !tt.HasText(locales.TodosSlackPullApps()) {
		t.Fatalf("expected Slack settings modal title and App toggle in %v", tt.Texts())
	}
	if err := tt.Click(locales.TodosSlackPullApps()); err != nil {
		t.Fatalf("Click IncludeAppMessages checkbox: %v", err)
	}
	if err := tt.Click(locales.TodosSlackSaveSettings()); err != nil {
		t.Fatalf("Click Save Settings: %v", err)
	}
	if !m.todoStore().SlackConfig().IncludeAppMessages {
		t.Fatalf("expected IncludeAppMessages=true persisted after saving Slack settings")
	}
}

func TestClaudeCloudSlackConnectorShowsOnColdStartInMCPModalAndTodos(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.SetTodosStore(todos.NewMemoryStore())
	m.SetMCPAuthStatusLoader(func(_ context.Context, provider agent.Provider) (map[string]MCPAuthInfo, error) {
		if provider != agent.Claude {
			return nil, nil
		}
		return map[string]MCPAuthInfo{
			"claude.ai slack": {
				Status:      MCPAuthConnected,
				Detail:      "✔ Connected",
				DisplayName: "claude.ai Slack",
				IsCloud:     true,
			},
			"slack": {
				Status:      MCPAuthConnected,
				Detail:      "✔ Connected",
				DisplayName: "claude.ai Slack",
				IsCloud:     false,
			},
			"claude.ai notion": {
				Status:      MCPAuthNeedsAuth,
				Detail:      "! Needs authentication",
				DisplayName: "claude.ai Notion",
				IsCloud:     true,
			},
		}, nil
	})

	// 1. Opening Todos on cold start (no running Claude session yet) probes and
	// displays the connected "claude.ai Slack" badge right in the header.
	m.OpenTodos()
	tt := ui.NewTester(m.Root, 1280, 2200)
	if !tt.HasText("claude.ai Slack · " + locales.ConnectorsConnected()) {
		t.Fatalf("expected claude.ai Slack connected badge in Todos header, got %v", tt.Texts())
	}

	// 2. Opening Connectors & MCP -> Cloud Connectors also lists claude.ai Slack
	// immediately on the default Connected filter without running a Claude session.
	m.OpenMCPManager()
	tt.Frame()
	if !tt.HasText("claude.ai Slack") {
		t.Fatalf("expected claude.ai Slack in Cloud Connectors tab, got %v", tt.Texts())
	}
}

func TestTodosLinkedSessionFinishedDoesNotLockOrMislabelTodoStatus(t *testing.T) {
	core := newFakeCore()
	now := time.Now()
	core.replace([]agent.Snapshot{
		{ID: "s1", Title: "Main Repo", Cwd: "/src/agent-desk", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now},
	})

	todoSt := todos.NewMemoryStore()
	saved, err := todoSt.Save(todos.Item{
		Title:      "修复订单导出超时",
		Status:     todos.StatusTodo,
		Category:   todos.CategoryDev,
		Priority:   todos.PriorityHigh,
		ProjectDir: "/src/agent-desk",
		Provider:   agent.Claude,
	})
	if err != nil {
		t.Fatalf("todoSt.Save: %v", err)
	}

	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.OpenTodos()
	m.todos.tab = todosTabActive
	m.ensureTodoSelection()

	tt := ui.NewTester(m.Root, 1280, 2200)

	// 1. Dispatch todo to Claude session -> status becomes StatusDoing.
	if err := tt.Click(locales.TodosStartWithAgent()); err != nil {
		t.Fatalf("Click Dispatch to Agent: %v", err)
	}
	linked, ok := todoSt.ByID(saved.ID)
	if !ok || linked.LinkedSessionID == "" || linked.Status != todos.StatusDoing {
		t.Fatalf("expected linked session in StatusDoing, got %+v", linked)
	}

	// 2. Linked Claude session finishes its turn (agent.StatusDone).
	sessions := core.Sessions()
	for i := range sessions {
		if sessions[i].ID == linked.LinkedSessionID {
			sessions[i].Status = agent.StatusDone
		}
	}
	core.replace(sessions)
	m.Refresh()
	tt.Frame()

	// The linked session chip must clearly say "{Provider} · Replied" rather than
	// rendering an ambiguous raw "Done"/"已完成" badge on an uncompleted todo.
	wantReplied := locales.TodosLinkedSessionReplied(providerName(agent.Claude))
	if !tt.HasText(wantReplied) {
		t.Fatalf("expected %q chip on todo linked to finished session, got %v", wantReplied, tt.Texts())
	}

	// 3. Clicking status pills in the detail inspector persists immediately without
	// requiring a separate Save click, and re-selecting the row does not revert it.
	if err := tt.Click(locales.TodosFieldStatus() + ": " + locales.TodosStatusTodo()); err != nil {
		t.Fatalf("Click Status To Do pill: %v", err)
	}
	afterTodo, _ := todoSt.ByID(saved.ID)
	if afterTodo.Status != todos.StatusTodo {
		t.Fatalf("expected immediate status persistence to StatusTodo, got %q", afterTodo.Status)
	}
	if err := tt.Click("Todo: 修复订单导出超时"); err != nil {
		t.Fatalf("Click todo row: %v", err)
	}
	if m.todos.editDraft.Status != todos.StatusTodo {
		t.Fatalf("re-selecting row reverted editDraft.Status to %q", m.todos.editDraft.Status)
	}

	// 4. Clicking Status Done pill immediately completes the todo and moves it to Completed tab.
	if err := tt.Click(locales.TodosFieldStatus() + ": " + locales.TodosStatusDone()); err != nil {
		t.Fatalf("Click Status Done pill: %v", err)
	}
	afterDone, _ := todoSt.ByID(saved.ID)
	if afterDone.Status != todos.StatusDone {
		t.Fatalf("expected immediate status persistence to StatusDone, got %q", afterDone.Status)
	}

	// 5. Switch to Completed tab and reopen back to To Do via the status pill even
	// while the linked conversation remains in agent.StatusDone.
	if err := tt.Click(locales.TodosTabDone("1")); err != nil {
		t.Fatalf("Click Completed tab: %v", err)
	}
	if err := tt.Click(locales.TodosFieldStatus() + ": " + locales.TodosStatusTodo()); err != nil {
		t.Fatalf("Click Status To Do pill from Completed tab: %v", err)
	}
	reopened, _ := todoSt.ByID(saved.ID)
	if reopened.Status != todos.StatusTodo {
		t.Fatalf("expected reopened status StatusTodo, got %q", reopened.Status)
	}

	// 6. Switch back to Active tab, unlink the session, and verify Dispatch button returns.
	if err := tt.Click(locales.TodosTabAll("1")); err != nil {
		t.Fatalf("Click Active tab: %v", err)
	}
	if err := tt.Click(locales.TodosUnlinkSession()); err != nil {
		t.Fatalf("Click Unlink Session: %v", err)
	}
	unlinked, _ := todoSt.ByID(saved.ID)
	if unlinked.LinkedSessionID != "" || unlinked.Status != todos.StatusTodo {
		t.Fatalf("expected unlinked todo in StatusTodo, got %+v", unlinked)
	}
	if !tt.HasText(locales.TodosStartWithAgent()) {
		t.Fatalf("expected Dispatch to Agent button after unlinking session, got %v", tt.Texts())
	}
}

func TestTodosChatToTodoAgentPreviewFollowUpAndReplyDraft(t *testing.T) {
	core := newFakeCore()
	now := time.Now()
	core.replace([]agent.Snapshot{
		{
			ID:       "sess-chat-1",
			Title:    "Checkout Export Optimization",
			Cwd:      "/src/agent-desk",
			Branch:   "feat/export-cursor",
			Worktree: "/wt/export-cursor",
			Provider: agent.Claude,
			Status:   agent.StatusDone,
			Steps: []agent.Step{
				{Title: "Add cursor index", Status: agent.StepDone},
				{Title: "Verify pagination tests", Status: agent.StepDone},
			},
			Items: []agent.Item{
				{ID: "u1", Kind: agent.ItemUser, Text: "排查账单导出第 2 页重复记录"},
				{ID: "a1", Kind: agent.ItemAgent, Text: "## 修复账单导出游标排序\n已补充唯一主键二级排序并通过分页回归测试。"},
			},
			UpdatedAt: now,
		},
	})

	todoSt := todos.NewMemoryStore()
	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.SetTodoReplyDrafter(func(_ context.Context, it todos.Item, summary string) (string, error) {
		return "@alice 「" + it.Title + "」已就绪：" + summary, nil
	})
	m.Select("sess-chat-1")

	tt := ui.NewTester(m.Root, 1280, 2200)

	// 1. Click "Add to Todos" action icon directly on the Agent reply in chat.
	if err := tt.Click(locales.TodosAddFromChat() + " a1"); err != nil {
		t.Fatalf("Click Add to Todos on agent reply: %v", err)
	}
	list := todoSt.List()
	if len(list) != 1 {
		t.Fatalf("len(todos) = %d, want 1", len(list))
	}
	created := list[0]
	if created.Title != "修复账单导出游标排序" || created.Source.Platform != todos.PlatformChat || created.LinkedSessionID != "sess-chat-1" {
		t.Fatalf("unexpected chat-created todo: %+v", created)
	}

	// 2. Open todo directly via OpenTodoByID (same path as desktop due-reminder click).
	m.OpenTodoByID(created.ID)
	tt.Frame()
	if !m.todos.open || m.todos.selectedID != created.ID {
		t.Fatalf("expected OpenTodoByID to select %s", created.ID)
	}
	if !tt.HasText("feat/export-cursor") || !tt.HasText("Worktree") {
		t.Fatalf("expected Git branch and Worktree chips in Todo inspector, got %v", tt.Texts())
	}
	if !tt.HasText(locales.TodosSessionSummaryLabel()) {
		t.Fatalf("expected Latest Agent Output preview in Todo inspector, got %v", tt.Texts())
	}

	// 3. Send an inline quick follow-up to the linked session from inside Todos.
	m.todos.followUpText = "顺便补一条空结果集的单测"
	tt.Frame()
	if err := tt.Click(locales.TodosFollowUpSend()); err != nil {
		t.Fatalf("Click FollowUp Send: %v", err)
	}
	if len(core.sent) == 0 || core.sent[len(core.sent)-1].sessionID != "sess-chat-1" || !strings.Contains(core.sent[len(core.sent)-1].text, "空结果集") {
		t.Fatalf("expected inline follow-up sent to sess-chat-1, got %+v", core.sent)
	}

	// 4. Generate AI communication reply draft incorporating the linked Agent summary.
	if err := tt.Click(locales.TodosDraftReplyBtn()); err != nil {
		t.Fatalf("Click Draft Reply: %v", err)
	}
	if !strings.Contains(m.todos.replyDraftText, "修复账单导出游标排序") || !strings.Contains(m.todos.replyDraftText, "唯一主键二级排序") {
		t.Fatalf("unexpected drafted reply text: %q", m.todos.replyDraftText)
	}
	if err := tt.Click(locales.TodosCopyReplyBtn()); err != nil {
		t.Fatalf("Click Copy Reply: %v", err)
	}
}

func TestTodosSortingGroupingBatchAndQuickDuePresets(t *testing.T) {
	core := newFakeCore()
	todoSt := todos.NewMemoryStore()
	_, _ = todoSt.Save(todos.Item{
		Title:      "低优文档整理",
		Status:     todos.StatusTodo,
		Category:   todos.CategoryGeneral,
		Priority:   todos.PriorityLow,
		ProjectDir: "/src/docs",
	})
	highItem, _ := todoSt.Save(todos.Item{
		Title:      "高优支付告警修复",
		Status:     todos.StatusTodo,
		Category:   todos.CategoryDev,
		Priority:   todos.PriorityHigh,
		ProjectDir: "/src/pay",
	})

	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.OpenTodos()
	m.todos.tab = todosTabActive
	m.selectTodoItem(highItem)

	tt := ui.NewTester(m.Root, 1280, 2200)

	// 1. Quick due-date preset sets and persists DueAt immediately, and Clear removes it.
	if err := tt.Click(locales.TodosDueTomorrowPreset()); err != nil {
		t.Fatalf("Click Tomorrow preset: %v", err)
	}
	withDue, _ := todoSt.ByID(highItem.ID)
	if withDue.DueAt == nil || withDue.DueAt.IsZero() {
		t.Fatalf("expected DueAt persisted by quick preset")
	}
	if err := tt.Click(locales.TodosDueClearPreset()); err != nil {
		t.Fatalf("Click Clear due preset: %v", err)
	}
	clearedDue, _ := todoSt.ByID(highItem.ID)
	if clearedDue.DueAt != nil {
		t.Fatalf("expected DueAt cleared, got %v", clearedDue.DueAt)
	}

	// 2. Cycle Sort and Group modes and verify group section headers render.
	if err := tt.Click(locales.TodosSortDefault()); err != nil {
		t.Fatalf("Click Sort cycle: %v", err)
	}
	if m.todos.sortMode != todoSortPriority {
		t.Fatalf("sortMode = %v, want todoSortPriority", m.todos.sortMode)
	}
	if err := tt.Click(locales.TodosGroupNone()); err != nil {
		t.Fatalf("Click Group cycle: %v", err)
	}
	if m.todos.groupMode != todoGroupPriority {
		t.Fatalf("groupMode = %v, want todoGroupPriority", m.todos.groupMode)
	}

	// 3. Batch mode: Select All -> Batch Complete moves all visible todos to Done.
	if err := tt.Click(locales.TodosBatchMode()); err != nil {
		t.Fatalf("Click Batch mode: %v", err)
	}
	if err := tt.Click(locales.TodosBatchSelectAll()); err != nil {
		t.Fatalf("Click Select All: %v", err)
	}
	if err := tt.Click(locales.TodosBatchComplete()); err != nil {
		t.Fatalf("Click Batch Complete: %v", err)
	}
	if counts := todoSt.Counts(time.Now()); counts.Done != 2 || counts.Active != 0 {
		t.Fatalf("after Batch Complete counts = %+v, want Done=2 Active=0", counts)
	}
}

func TestTodosWorkflowAndSquadDispatchWithLiveStageProgress(t *testing.T) {
	core := newFakeCore()
	now := time.Now()
	core.replace([]agent.Snapshot{
		{ID: "s1", Title: "Main", Cwd: "/src/agent-desk", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now},
	})

	wfDir := t.TempDir()
	wfStore, err := config.OpenWorkflows(filepath.Join(wfDir, "workflows.json"))
	if err != nil {
		t.Fatalf("OpenWorkflows: %v", err)
	}
	graph, err := wfStore.Save(config.WorkflowGraph{
		ID:   "wf-pcr",
		Name: "Plan-Code-Review",
		Nodes: []config.WorkflowNode{
			{ID: "n1", Kind: config.NodeAgent, Title: "Plan", Provider: string(agent.Claude)},
			{ID: "n2", Kind: config.NodeAgent, Title: "Implement", Provider: string(agent.Claude)},
			{ID: "n3", Kind: config.NodeAgent, Title: "Review", Provider: string(agent.Codex)},
		},
		Edges: []config.WorkflowEdge{
			{From: "n1", To: "n2"},
			{From: "n2", To: "n3"},
		},
	})
	if err != nil {
		t.Fatalf("wfStore.Save: %v", err)
	}

	cfgStore, err := config.Open(filepath.Join(wfDir, "settings.json"))
	if err != nil {
		t.Fatalf("config.Open: %v", err)
	}

	profStore := config.NewMemoryProfilesStore()
	leadProf, err := profStore.SaveProfile(config.AgentProfile{
		Name:         "Tech Lead",
		Provider:     agent.Claude,
		Permission:   agent.PermissionAuto,
		Instructions: "Coordinate implementation and review.",
	})
	if err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}
	squad, err := profStore.SaveSquad(config.Squad{
		Name:             "Core Backend Squad",
		Directive:        "Deliver clean, well-tested backend changes.",
		LeadProfileID:    leadProf.ID,
		MemberProfileIDs: []string{leadProf.ID},
		Worktree:         true,
	})
	if err != nil {
		t.Fatalf("SaveSquad: %v", err)
	}

	var startedWF wfengine.RunRequest
	m := NewModel(core)
	m.SetProfilesStore(profStore)
	m.UseSettings(Settings{
		Store:     cfgStore,
		Locale:    func() string { return "en" },
		Workflows: wfStore,
		WorkflowsRun: WorkflowsHook{
			Start: func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
				startedWF = req
				return wfengine.RunRecord{
					ID:           "wf-run-todo-1",
					WorkflowID:   req.Graph.ID,
					WorkflowName: req.Graph.Name,
					Graph:        graph,
					Title:        req.Title,
					Cwd:          req.Cwd,
					Status:       wfengine.RunRunning,
					Nodes: map[string]*wfengine.NodeState{
						"n1": {NodeID: "n1", Status: wfengine.NodeDone, Output: "Plan approved"},
						"n2": {NodeID: "n2", Status: wfengine.NodeRunning},
					},
					StartedAt: now,
				}, nil
			},
		},
	})

	todoSt := todos.NewMemoryStore()
	item, err := todoSt.Save(todos.Item{
		Title:      "实现接口限流中间件",
		Notes:      "支持按租户配置令牌桶速率",
		Status:     todos.StatusTodo,
		Category:   todos.CategoryDev,
		Priority:   todos.PriorityHigh,
		ProjectDir: "/src/agent-desk",
		Provider:   agent.Claude,
	})
	if err != nil {
		t.Fatalf("todoSt.Save: %v", err)
	}
	m.SetTodosStore(todoSt)
	m.OpenTodos()
	m.todos.tab = todosTabActive
	m.selectTodoItem(item)

	tt := ui.NewTester(m.Root, 1280, 2200)

	// 1. Switch to Multi-Stage Workflow mode and run Plan-Code-Review workflow.
	if err := tt.Click(locales.TodosExecModeWorkflow()); err != nil {
		t.Fatalf("Click Workflow mode: %v", err)
	}
	if err := tt.Click("Plan-Code-Review"); err != nil {
		t.Fatalf("Select workflow template: %v", err)
	}
	if err := tt.Click(locales.TodosStartWithWorkflow()); err != nil {
		t.Fatalf("Click Run Workflow: %v", err)
	}
	if startedWF.Trigger != "todos" || !strings.Contains(startedWF.Task, "令牌桶") {
		t.Fatalf("unexpected started workflow request: %+v", startedWF)
	}
	wfItem, _ := todoSt.ByID(item.ID)
	if wfItem.LinkedWorkflowRunID != "wf-run-todo-1" || wfItem.Status != todos.StatusDoing {
		t.Fatalf("expected LinkedWorkflowRunID & StatusDoing, got %+v", wfItem)
	}
	wantStageChip := "Plan-Code-Review · " + locales.TodosWorkflowStages("1", "3")
	if !tt.HasText(wantStageChip) || !tt.HasText("1. Plan") || !tt.HasText("2. Implement") {
		t.Fatalf("expected live workflow stage progress in UI, got %v", tt.Texts())
	}

	// 2. Switch to Agent Squad mode and dispatch to Core Backend Squad.
	if err := tt.Click(locales.TodosExecModeSquad()); err != nil {
		t.Fatalf("Click Agent Squad mode: %v", err)
	}
	if err := tt.Click(squad.Name); err != nil {
		t.Fatalf("Select squad: %v", err)
	}
	if err := tt.Click(locales.TodosStartWithSquad()); err != nil {
		t.Fatalf("Click Dispatch to Squad: %v", err)
	}
	sqItem, _ := todoSt.ByID(item.ID)
	if sqItem.LinkedSessionID == "" {
		t.Fatalf("expected Squad lead session linked to todo, got %+v", sqItem)
	}
	if len(core.sent) == 0 || !strings.Contains(core.sent[len(core.sent)-1].text, "Core Backend Squad") {
		t.Fatalf("expected Squad directive in launched prompt, got %+v", core.sent)
	}

	// 3. Roundtable Discussion shortcut opens Discussion pre-populated with todo topic.
	m.todos.execMode = todoExecSquad
	tt.Frame()
	if err := tt.Click(locales.TodosStartDiscussion()); err != nil {
		t.Fatalf("Click Roundtable Discussion: %v", err)
	}
	if !m.discussion.open || !strings.Contains(m.discussion.topic, "实现接口限流中间件") {
		t.Fatalf("expected Discussion page open with todo topic, got open=%v topic=%q", m.discussion.open, m.discussion.topic)
	}
}

func TestTodosLinkCreationAutoResolveAndAIFirstDispatch(t *testing.T) {
	core := newFakeCore()
	now := time.Now()
	core.replace([]agent.Snapshot{
		{ID: "s1", Title: "Main Repo", Cwd: "/src/agent-desk", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now},
	})

	todoSt := todos.NewMemoryStore()
	m := NewModel(core)
	m.SetTodosStore(todoSt)

	var openedURL string
	m.openExternal = func(u string) error {
		openedURL = u
		return nil
	}
	m.SetTodoLinkResolver(func(_ context.Context, rawURL string, userHint string) (todos.Item, error) {
		return todos.Item{
			Title:    "POS-60536: 修复小费同步偶发失败",
			Notes:    "Jira 描述：iOS 端切后台 10 分钟后上报小费偶发失败",
			Category: todos.CategoryDev,
			Priority: todos.PriorityHigh,
			Checklist: []todos.SubTask{
				{Title: "检查 token 刷新锁"},
				{Title: "补充幂等重试单测"},
			},
			Source: todos.Source{
				Platform:    todos.PlatformJira,
				Connector:   "claude.ai Atlassian",
				ChannelName: "POS-60536",
				Permalink:   rawURL,
				RawSnippet:  "POS-60536 小费同步偶发失败",
			},
		}, nil
	})

	m.OpenTodos()
	m.todos.tab = todosTabActive

	// Paste a Jira URL into the composer -> live link recognition badge appears.
	m.todos.quickAddTitle = "https://chowbus.atlassian.net/browse/POS-60536"
	tt := ui.NewTester(m.Root, 1280, 2200)

	wantDetect := locales.TodosLinkDetectedBadge("Jira · POS-60536")
	if !tt.HasText(wantDetect) {
		t.Fatalf("expected live link detected badge %q in %v", wantDetect, tt.Texts())
	}

	// Expand Link & Details drawer, add AI instructions, and click "Add & Run AI".
	if err := tt.Click(locales.TodosComposerExpand()); err != nil {
		t.Fatalf("Click Link & Details: %v", err)
	}
	m.todos.quickAddNotes = "重点检查并发刷新锁与重试幂等性"
	tt.Frame()

	if err := tt.Click(locales.TodosAddAndRunBtn()); err != nil {
		t.Fatalf("Click Add & Run AI: %v", err)
	}

	items := todoSt.List()
	if len(items) != 1 {
		t.Fatalf("len(items) = %d, want 1", len(items))
	}
	created := items[0]
	if created.Title != "POS-60536: 修复小费同步偶发失败" {
		t.Fatalf("expected auto-resolved Jira title, got %q", created.Title)
	}
	if created.LinkedSessionID == "" || created.Status != todos.StatusDoing {
		t.Fatalf("expected Add & Run AI to immediately link session in StatusDoing, got %+v", created)
	}
	if len(created.Checklist) != 2 || !strings.Contains(created.Notes, "重点检查并发刷新锁") || !strings.Contains(created.Notes, "Jira 描述") {
		t.Fatalf("expected merged notes and resolved checklist, got %+v", created)
	}
	if len(core.sent) == 0 || !strings.Contains(core.sent[len(core.sent)-1].text, "https://chowbus.atlassian.net/browse/POS-60536") {
		t.Fatalf("expected dispatched AI prompt to include Jira URL, got %+v", core.sent)
	}

	// Click Open Link in the inspector to open the external Jira ticket URL.
	if err := tt.Click(locales.TodosOpenLink()); err != nil {
		t.Fatalf("Click Open Link: %v", err)
	}
	if openedURL != "https://chowbus.atlassian.net/browse/POS-60536" {
		t.Fatalf("openedURL = %q, want Jira URL", openedURL)
	}

	// Create a second todo via "Add Only" and dispatch it in 1 click from the row's "Run AI" button.
	second, err := todoSt.Save(todos.Item{
		Title:      "补充导出超时监控指标",
		Status:     todos.StatusTodo,
		Category:   todos.CategoryOps,
		ProjectDir: "/src/agent-desk",
		Provider:   agent.Claude,
	})
	if err != nil {
		t.Fatalf("Save second todo: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.TodosRowRunAI() + ": " + second.Title); err != nil {
		t.Fatalf("Click row Run AI button: %v", err)
	}
	secondAfter, _ := todoSt.ByID(second.ID)
	if secondAfter.LinkedSessionID == "" || secondAfter.Status != todos.StatusDoing {
		t.Fatalf("expected 1-click row Run AI to start session, got %+v", secondAfter)
	}
}

func TestTodosDispatchFallsBackCleanlyOutsideGitRepo(t *testing.T) {
	core := newFakeCore()
	core.notRepo = true // Simulate non-Git working directory returning app.ErrNotRepo on Worktree=true.

	nonGitDir := t.TempDir()
	todoSt := todos.NewMemoryStore()
	m := NewModel(core)
	m.home = nonGitDir
	m.SetTodosStore(todoSt)

	// Wire workflow & squad stores whose templates request Worktree=true by default.
	wfStore, err := config.OpenWorkflows(filepath.Join(t.TempDir(), "workflows.json"))
	if err != nil {
		t.Fatalf("OpenWorkflows: %v", err)
	}
	wfGraph, err := wfStore.Save(config.WorkflowGraph{
		Name:     "Non-Git Research Flow",
		Worktree: true,
		Nodes: []config.WorkflowNode{
			{ID: "n1", Kind: config.NodeAgent, Title: "Analyze", Provider: string(agent.Claude), Worktree: true, Prompt: "{{task}}"},
		},
	})
	if err != nil {
		t.Fatalf("wfStore.Save: %v", err)
	}

	profStore := config.NewMemoryProfilesStore()
	leadProf, err := profStore.SaveProfile(config.AgentProfile{
		Name:       "Research Lead",
		Provider:   agent.Claude,
		Permission: agent.PermissionAuto,
	})
	if err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}
	squad, err := profStore.SaveSquad(config.Squad{
		Name:             "General Ops Squad",
		LeadProfileID:    leadProf.ID,
		MemberProfileIDs: []string{leadProf.ID},
		Worktree:         true,
	})
	if err != nil {
		t.Fatalf("SaveSquad: %v", err)
	}
	m.SetProfilesStore(profStore)

	cfgStore, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatalf("config.Open: %v", err)
	}
	wfCalls := 0
	var lastWFReq wfengine.RunRequest
	m.UseSettings(Settings{
		Store:     cfgStore,
		Locale:    func() string { return "en" },
		Workflows: wfStore,
		WorkflowsRun: WorkflowsHook{
			Start: func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
				wfCalls++
				lastWFReq = req
				if req.Worktree || req.Graph.Worktree {
					return wfengine.RunRecord{}, fmt.Errorf("workflow: create worktree: %w", app.ErrNotRepo)
				}
				return wfengine.RunRecord{
					ID:           "wf-non-git-1",
					WorkflowID:   req.Graph.ID,
					WorkflowName: req.Graph.Name,
					Graph:        req.Graph,
					Title:        req.Title,
					Cwd:          req.Cwd,
					Status:       wfengine.RunRunning,
				}, nil
			},
		},
	})

	// 1. Newly created todos from the composer default to Worktree=false and fall back to m.home when no repo session exists.
	m.OpenTodos()
	m.todos.tab = todosTabActive
	m.todos.quickAddTitle = "整理季度汇报材料"
	tt := ui.NewTester(m.Root, 1280, 2200)
	if err := tt.Click(locales.TodosAddOnlyBtn()); err != nil {
		t.Fatalf("Click Add Only: %v", err)
	}
	createdList := todoSt.List()
	if len(createdList) != 1 {
		t.Fatalf("len(createdList) = %d, want 1", len(createdList))
	}
	if createdList[0].Worktree {
		t.Fatalf("expected new todo Worktree default to false, got true")
	}
	if createdList[0].ProjectDir != nonGitDir {
		t.Fatalf("expected ProjectDir fallback to m.home (%q), got %q", nonGitDir, createdList[0].ProjectDir)
	}

	// 2. Existing persisted todo with Worktree=true in a non-Git folder falls back to Worktree=false automatically.
	legacy, err := todoSt.Save(todos.Item{
		Title:      "跟进非仓库文档修订",
		Status:     todos.StatusTodo,
		Category:   todos.CategoryGeneral,
		ProjectDir: nonGitDir,
		Provider:   agent.Claude,
		Worktree:   true,
	})
	if err != nil {
		t.Fatalf("Save legacy todo: %v", err)
	}
	m.selectTodoItem(legacy)
	tt.Frame()

	if err := tt.Click(locales.TodosStartWithAgent()); err != nil {
		t.Fatalf("Click Start with Agent: %v", err)
	}
	afterAgent, _ := todoSt.ByID(legacy.ID)
	if afterAgent.LinkedSessionID == "" || afterAgent.Status != todos.StatusDoing {
		t.Fatalf("expected non-Git agent dispatch to succeed via fallback, got %+v", afterAgent)
	}
	if afterAgent.Worktree {
		t.Fatalf("expected persisted todo Worktree flag cleared after non-Git fallback, got true")
	}
	if tt.HasText(app.ErrNotRepo.Error()) {
		t.Fatalf("did not expect gitx: not a git repository toast in UI, got %v", tt.Texts())
	}

	// 3. Workflow dispatch with Worktree=true also falls back cleanly in a non-Git directory.
	wfTodo, err := todoSt.Save(todos.Item{
		Title:      "执行非仓库调研工作流",
		Status:     todos.StatusTodo,
		ProjectDir: nonGitDir,
		WorkflowID: wfGraph.ID,
		Worktree:   true,
	})
	if err != nil {
		t.Fatalf("Save wfTodo: %v", err)
	}
	m.dispatchTodoToWorkflow(wfTodo.ID)
	afterWF, _ := todoSt.ByID(wfTodo.ID)
	if wfCalls != 2 || lastWFReq.Worktree || lastWFReq.Graph.Worktree || lastWFReq.Graph.Nodes[0].Worktree {
		t.Fatalf("expected workflow retry without worktrees (calls=%d, req.WT=%v, graph.WT=%v), got %+v",
			wfCalls, lastWFReq.Worktree, lastWFReq.Graph.Worktree, lastWFReq)
	}
	if afterWF.LinkedWorkflowRunID != "wf-non-git-1" || afterWF.Worktree {
		t.Fatalf("expected linked workflow run and cleared Worktree, got %+v", afterWF)
	}

	// 4. Squad dispatch (where Squad template has Worktree=true) also falls back cleanly in a non-Git directory.
	sqTodo, err := todoSt.Save(todos.Item{
		Title:      "协作整理事故复盘纪要",
		Status:     todos.StatusTodo,
		ProjectDir: nonGitDir,
		SquadID:    squad.ID,
		Worktree:   true,
	})
	if err != nil {
		t.Fatalf("Save sqTodo: %v", err)
	}
	m.dispatchTodoToSquad(sqTodo.ID)
	afterSq, _ := todoSt.ByID(sqTodo.ID)
	if afterSq.LinkedSessionID == "" || afterSq.Worktree {
		t.Fatalf("expected Squad dispatch fallback to succeed and clear Worktree, got %+v", afterSq)
	}
}

func TestTodosSlackChannelGroupingFilterAndMultiEntryMerge(t *testing.T) {
	core := newFakeCore()
	now := time.Now()
	core.replace([]agent.Snapshot{
		{ID: "s1", Title: "POS Repo", Cwd: "/src/pos-app", Provider: agent.Claude, Status: agent.StatusDone, UpdatedAt: now},
	})

	todoSt := todos.NewMemoryStore()
	if _, err := todoSt.Save(todos.Item{
		Title:      "手动补充压测报告",
		Status:     todos.StatusTodo,
		Category:   todos.CategoryOps,
		ProjectDir: "/src/pos-app",
	}); err != nil {
		t.Fatalf("Save manual todo: %v", err)
	}

	added, _, err := todoSt.IngestDrafts([]todos.Item{
		{
			Title:    "修复小费同步超时",
			Category: todos.CategoryDev,
			Priority: todos.PriorityHigh,
			Source: todos.Source{
				Platform:    todos.PlatformSlack,
				ChannelID:   "C01POS",
				ChannelName: "#pos-release",
				SenderName:  "alice",
				MessageTS:   "1734510100.000100",
				Permalink:   "https://acme.slack.com/archives/C01POS/p1734510100000100",
				RawSnippet:  "@me 小费同步超时，帮忙看下",
			},
		},
		{
			Title:    "增加小费重试监控埋点",
			Category: todos.CategoryDev,
			Priority: todos.PriorityMedium,
			Source: todos.Source{
				Platform:    todos.PlatformSlack,
				ChannelID:   "C01POS",
				ChannelName: "pos-release",
				SenderName:  "bob",
				MessageTS:   "1734510200.000200",
				Permalink:   "https://acme.slack.com/archives/C01POS/p1734510200000200",
				RawSnippet:  "@me 顺便加个重试埋点",
			},
		},
		{
			Title:    "回放昨日失败小费订单",
			Category: todos.CategoryOps,
			Priority: todos.PriorityLow,
			Source: todos.Source{
				Platform:    todos.PlatformSlack,
				ChannelID:   "C01POS",
				ChannelName: "#pos-release",
				SenderName:  "carol",
				MessageTS:   "1734510300.000300",
				Permalink:   "https://acme.slack.com/archives/C01POS/p1734510300000300",
				RawSnippet:  "@me 修完后回放一下失败订单",
			},
		},
		{
			Title:    "确认网关灰度放量比例",
			Category: todos.CategoryComm,
			Source: todos.Source{
				Platform:    todos.PlatformSlack,
				ChannelID:   "D01ALICE",
				ChannelName: "@alice",
				SenderName:  "alice",
				MessageTS:   "1734510400.000400",
				RawSnippet:  "下午网关灰度先放 20% 可以吗？",
			},
		},
		{
			Title:    "核对网关回滚开关配置",
			Category: todos.CategoryOps,
			Source: todos.Source{
				Platform:    todos.PlatformSlack,
				ChannelID:   "D01ALICE",
				ChannelName: "@alice",
				SenderName:  "alice",
				MessageTS:   "1734510500.000500",
				RawSnippet:  "另外帮忙核对下回滚开关环境变量",
			},
		},
	})
	if err != nil || added != 5 {
		t.Fatalf("IngestDrafts = (%d, %v), want 5", added, err)
	}

	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.OpenTodos()
	tt := ui.NewTester(m.Root, 1280, 2200)

	// 1. Opening Todos with Slack Inbox items auto-enables Channel grouping and renders Channel Filter Pills.
	if m.todos.groupMode != todoGroupChannel {
		t.Fatalf("expected auto todoGroupChannel on Slack Inbox open, got %v", m.todos.groupMode)
	}
	if !tt.HasText("#pos-release (3)") || !tt.HasText("@alice (2)") {
		t.Fatalf("expected Slack channel filter pills #pos-release (3) and @alice (2), got %v", tt.Texts())
	}

	// 2. Click "#pos-release (3)" pill to filter exclusively to #pos-release, then click "All Sources" to show all.
	if err := tt.Click("#pos-release (3)"); err != nil {
		t.Fatalf("Click #pos-release (3) filter pill: %v", err)
	}
	if tt.HasText("确认网关灰度放量比例") {
		t.Fatalf("expected @alice items hidden while filtering #pos-release")
	}
	if err := tt.Click(locales.TodosChannelAll()); err != nil {
		t.Fatalf("Click All Sources pill: %v", err)
	}
	if !tt.HasText("确认网关灰度放量比例") {
		t.Fatalf("expected @alice items visible again after clearing channel filter")
	}

	// 3. Click "Merge & Run AI" right on the #pos-release channel group header ->
	// consolidates all 3 #pos-release drafts into 1 Doing todo and launches 1 combined Agent session!
	if err := tt.Click(locales.TodosMergeAndRunBtn() + ": #pos-release"); err != nil {
		t.Fatalf("Click #pos-release group Merge & Run AI: %v", err)
	}
	if len(core.sent) == 0 {
		t.Fatalf("expected AI Agent session launched for merged #pos-release todo")
	}
	lastPrompt := core.sent[len(core.sent)-1].text
	for _, want := range []string{"修复小费同步超时", "增加小费重试监控埋点", "回放昨日失败小费订单"} {
		if !strings.Contains(lastPrompt, want) {
			t.Fatalf("expected combined Agent prompt to contain %q, got:\n%s", want, lastPrompt)
		}
	}

	// 4. Switch back to Inbox and click "Accept (2)" on the @alice group header.
	m.todos.tab = todosTabInbox
	m.ensureTodoSelection()
	tt.Frame()
	if err := tt.Click(locales.TodosApproveGroupBtn("2") + ": @alice"); err != nil {
		t.Fatalf("Click @alice group Accept (2): %v", err)
	}
	if c := todoSt.Counts(now); c.Inbox != 0 {
		t.Fatalf("expected 0 Inbox items after approving @alice group, got %+v", c)
	}

	// 5. Switch to Active tab, select one @alice todo, and merge its sibling via the
	// right-hand Detail Inspector's "More in @alice (1)" card!
	m.todos.tab = todosTabActive
	var aliceFirst, aliceSecond todos.Item
	for _, it := range todoSt.List() {
		if _, lbl, ok := todos.SlackChannelDisplay(it.Source); ok && lbl == "@alice" {
			if aliceFirst.ID == "" {
				aliceFirst = it
			} else {
				aliceSecond = it
			}
		}
	}
	if aliceFirst.ID == "" || aliceSecond.ID == "" {
		t.Fatalf("expected 2 active @alice items before inspector merge")
	}
	m.selectTodoItem(aliceFirst)
	tt.Frame()

	wantCardTitle := locales.TodosSameChannelCardTitle("@alice", "1")
	if !tt.HasText(wantCardTitle) {
		t.Fatalf("expected same-channel inspector card %q in %v", wantCardTitle, tt.Texts())
	}
	if err := tt.Click(locales.TodosMergeIntoCurrent() + ": " + aliceSecond.Title); err != nil {
		t.Fatalf("Click inspector Merge In: %v", err)
	}
	// Now there should be 3 active items total: 1 merged #pos-release, 1 merged @alice, 1 manual item.
	if c := todoSt.Counts(now); c.Active != 3 {
		t.Fatalf("expected 3 active items after @alice merge, got %+v", c)
	}

	// 6. Batch mode multi-select merge: select all 3 active items and merge into 1 consolidated item.
	if err := tt.Click(locales.TodosBatchMode()); err != nil {
		t.Fatalf("Click Batch mode: %v", err)
	}
	if err := tt.Click(locales.TodosBatchSelectAll()); err != nil {
		t.Fatalf("Click Select All: %v", err)
	}
	if err := tt.Click(locales.TodosMergeBtn("3")); err != nil {
		t.Fatalf("Click Batch Merge (3): %v", err)
	}
	if c := todoSt.Counts(now); c.Active != 1 {
		t.Fatalf("expected 1 consolidated active item after Batch Merge (3), got %+v", c)
	}
}

func TestSlackTodoSyncPassesTicketKeysAndDeduplicatesSameJiraDrafts(t *testing.T) {
	core := newFakeCore()
	todoSt := todos.NewMemoryStore()

	// Seed an existing active todo whose Jira key is only in Notes/Permalink (not Title).
	if _, err := todoSt.Save(todos.Item{
		Title:    "排查结账小费同步异常",
		Notes:    "关联工单 https://chowbus.atlassian.net/browse/POS-60536",
		Status:   todos.StatusTodo,
		Category: todos.CategoryDev,
	}); err != nil {
		t.Fatalf("Save seeded todo: %v", err)
	}

	var capturedHints []string
	m := NewModel(core)
	m.SetTodosStore(todoSt)
	m.SetTodoSlackSyncer(func(_ context.Context, _ todos.SlackSyncConfig, existingTitles []string, _ func(string)) (todos.SyncResult, error) {
		capturedHints = append([]string(nil), existingTitles...)
		return todos.SyncResult{
			Connector: "claude.ai Slack",
			SyncedAt:  time.Now(),
			Items: []todos.Item{
				// Echo of already-tracked POS-60536 -> must be skipped.
				{
					Title: "跟进 POS-60536 小费同步问题",
					Source: todos.Source{
						Platform:    todos.PlatformSlack,
						ChannelID:   "C01QA",
						ChannelName: "#qa-bugs",
						SenderName:  "alice",
						MessageTS:   "1734900100.000100",
						RawSnippet:  "@me POS-60536 帮忙看下",
					},
				},
				// Brand-new bug POS-60999 synced from TWO different Slack sources -> must merge into 1 Inbox item.
				{
					Title: "排查订单打印乱码问题",
					Source: todos.Source{
						Platform:    todos.PlatformSlack,
						ChannelID:   "C01QA",
						ChannelName: "#qa-bugs",
						SenderName:  "alice",
						MessageTS:   "1734900200.000100",
						Permalink:   "https://acme.slack.com/archives/C01QA/p1734900200000100",
						RawSnippet:  "提了个 bug https://chowbus.atlassian.net/browse/POS-60999 订单打印乱码",
					},
				},
				{
					Title:    "POS-60999: 修复订单打印乱码",
					Priority: todos.PriorityHigh,
					Source: todos.Source{
						Platform:    todos.PlatformSlack,
						ChannelID:   "D01ALICE",
						ChannelName: "@alice",
						SenderName:  "alice",
						MessageTS:   "1734900250.000200",
						Permalink:   "https://acme.slack.com/archives/D01ALICE/p1734900250000200",
						RawSnippet:  "刚刚提的 POS-60999 麻烦优先排查",
					},
				},
			},
		}, nil
	}, nil)

	m.TriggerSlackTodoSync(false)

	if len(capturedHints) == 0 || !strings.Contains(capturedHints[0], "POS-60536") {
		t.Fatalf("expected existingTitles hint to surface POS-60536 from Notes, got %v", capturedHints)
	}
	c := todoSt.Counts(time.Now())
	if c.Inbox != 1 || c.Active != 1 {
		t.Fatalf("Counts after deduplicated sync = %+v, want Inbox=1 Active=1", c)
	}
	var inboxItem todos.Item
	for _, it := range todoSt.List() {
		if it.IsInbox() {
			inboxItem = it
		}
	}
	if !strings.Contains(inboxItem.Title, "POS-60999") || inboxItem.Priority != todos.PriorityHigh {
		t.Fatalf("unexpected consolidated Inbox item: %+v", inboxItem)
	}
}

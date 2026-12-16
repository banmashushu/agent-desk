package view

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/tasks"
	"agent-desk/internal/todos"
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

	tt := newTester(t, m)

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
	tt := newTester(t, m)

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

	// Open Slack settings modal and render extra frames.
	if err := tt.Click(locales.TodosSyncSettings()); err != nil {
		t.Fatalf("Click Slack Settings: %v", err)
	}
	if !tt.HasText(locales.TodosSlackModalTitle()) {
		t.Fatalf("expected Slack settings modal title in %v", tt.Texts())
	}
	if err := tt.Click(locales.TodosSlackSaveSettings()); err != nil {
		t.Fatalf("Click Save Settings: %v", err)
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
	tt := newTester(t, m)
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

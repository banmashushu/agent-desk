package desktop

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/config"
	"agent-desk/internal/proc"
	"agent-desk/internal/todos"
)

type pipeRWC struct {
	io.Reader
	io.Writer
	closeFn func() error
}

func (p pipeRWC) Close() error {
	if p.closeFn != nil {
		return p.closeFn()
	}
	return nil
}

func TestIsAllowedSlackSyncTool(t *testing.T) {
	allowed := []string{
		"ToolSearch",
		"mcp__claude_ai_Slack__slack_search_public_and_private",
		"mcp__claude_ai_Slack__slack_search_public",
		"mcp__claude_ai_Slack__slack_search_channels",
		"mcp__claude_ai_Slack__slack_search_users",
		"mcp__claude_ai_Slack__slack_list_user_channels",
		"mcp__claude_ai_Slack__slack_list_channel_members",
		"mcp__claude_ai_Slack__slack_read_channel",
		"mcp__claude_ai_Slack__slack_read_thread",
		"mcp__claude_ai_Slack__slack_read_canvas",
		"mcp__claude_ai_Slack__slack_read_list",
		"mcp__claude_ai_Slack__slack_read_list_comments",
		"mcp__claude_ai_Slack__slack_read_user_profile",
		"mcp__claude_ai_Slack__slack_get_reactions",
		"mcp__slack__slack_list_channels",
		"mcp__slack__slack_get_channel_history",
		"mcp__plugin_slack_slack__get_thread_replies",
	}
	for _, name := range allowed {
		if !isAllowedSlackSyncTool(name) {
			t.Errorf("isAllowedSlackSyncTool(%q) = false, want true", name)
		}
	}

	denied := []string{
		"Bash",
		"Write",
		"Edit",
		"Read",
		"WebFetch",
		"mcp__claude_ai_Slack__slack_send_message",
		"mcp__claude_ai_Slack__slack_send_message_draft",
		"mcp__claude_ai_Slack__slack_post_message",
		"mcp__claude_ai_Slack__slack_reply_to_thread",
		"mcp__claude_ai_Slack__slack_create_canvas",
		"mcp__claude_ai_Slack__slack_update_canvas",
		"mcp__claude_ai_Slack__slack_add_list_comment",
		"mcp__claude_ai_Slack__slack_add_list_record",
		"mcp__claude_ai_Slack__slack_complete_file_upload",
		"mcp__claude_ai_Slack__slack_schedule_message",
		"mcp__slack__slack_add_reaction",
		"mcp__github__search_issues",
	}
	for _, name := range denied {
		if isAllowedSlackSyncTool(name) {
			t.Errorf("isAllowedSlackSyncTool(%q) = true, want false", name)
		}
	}
}

func TestSyncSlackReadOnlyGateAndExtraction(t *testing.T) {
	now := time.Date(2026, 12, 16, 14, 0, 0, 0, time.Local)

	var (
		allowedReadDecision string
		deniedPostDecision  string
		stages              []string
	)

	syncer := newTodoSyncer(
		func() config.Tools { return config.Tools{Claude: "/usr/local/bin/claude"} },
		nil,
		nil,
	)
	syncer.now = func() time.Time { return now }
	syncer.spawn = func(spec proc.Spec) (syncProcess, error) {
		clientR, serverW := io.Pipe()
		serverR, clientW := io.Pipe()

		go func() {
			defer serverW.Close()
			sc := bufio.NewScanner(serverR)
			writeJSON := func(v any) {
				b, _ := json.Marshal(v)
				_, _ = serverW.Write(append(b, '\n'))
			}

			// 1. Expect initialize control_request.
			if !sc.Scan() {
				return
			}
			var initReq struct {
				RequestID string `json:"request_id"`
			}
			_ = json.Unmarshal(sc.Bytes(), &initReq)
			writeJSON(map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "success",
					"request_id": initReq.RequestID,
					"response":   map[string]any{},
				},
			})

			// 2. Expect user prompt.
			if !sc.Scan() {
				return
			}
			writeJSON(map[string]any{
				"type":    "system",
				"subtype": "init",
				"mcp_servers": []map[string]any{
					{"name": "claude.ai Slack", "status": "connected"},
				},
			})

			// 3. Ask permission for a read-only Slack MCP tool -> must be ALLOWED.
			writeJSON(map[string]any{
				"type":       "control_request",
				"request_id": "perm_read_1",
				"request": map[string]any{
					"subtype":   "can_use_tool",
					"tool_name": "mcp__claude_ai_Slack__slack_search_public_and_private",
					"input":     map[string]any{"query": "to:me"},
				},
			})
			if sc.Scan() {
				var resp struct {
					Response struct {
						Response struct {
							Behavior string `json:"behavior"`
						} `json:"response"`
					} `json:"response"`
				}
				_ = json.Unmarshal(sc.Bytes(), &resp)
				allowedReadDecision = resp.Response.Response.Behavior
			}

			// 4. Ask permission for a mutating Slack MCP tool -> must be DENIED.
			writeJSON(map[string]any{
				"type":       "control_request",
				"request_id": "perm_write_2",
				"request": map[string]any{
					"subtype":   "can_use_tool",
					"tool_name": "mcp__claude_ai_Slack__slack_send_message",
					"input":     map[string]any{"channel": "C1", "text": "hi"},
				},
			})
			if sc.Scan() {
				var resp struct {
					Response struct {
						Response struct {
							Behavior string `json:"behavior"`
						} `json:"response"`
					} `json:"response"`
				}
				_ = json.Unmarshal(sc.Bytes(), &resp)
				deniedPostDecision = resp.Response.Response.Behavior
			}

			// 5. Emit final result JSON with one actionable item and one non-actionable noise item.
			resultJSON := "```json\n" + `{
				"items": [
					{
						"actionable": true,
						"title": "排查网关 502 超时",
						"notes": "大促压测下 upstream 偶发 502，需检查 keepalive",
						"subtasks": ["核对 Nginx keepalive_requests", "复测峰值 QPS"],
						"category": "dev",
						"priority": "high",
						"dueAt": "2026-12-16 18:30",
						"channelId": "C09BACKEND",
						"channelName": "backend",
						"senderName": "@zhangsan",
						"messageTs": "1734326400.004200",
						"permalink": "https://acme.slack.com/archives/C09BACKEND/p1734326400004200",
						"rawSnippet": "@me 压测时网关偶发 502，今天下班前帮忙看下 keepalive 配置"
					},
					{
						"actionable": false,
						"title": "收到"
					}
				]
			}` + "\n```"
			writeJSON(map[string]any{
				"type":     "result",
				"subtype":  "success",
				"is_error": false,
				"result":   resultJSON,
			})
		}()

		return syncProcess{
			stdio: pipeRWC{
				Reader: clientR,
				Writer: clientW,
				closeFn: func() error {
					_ = clientW.Close()
					return clientR.Close()
				},
			},
			stop: func() {
				_ = clientW.Close()
				_ = serverW.Close()
			},
		}, nil
	}

	res, err := syncer.SyncSlack(context.Background(), todos.DefaultSlackSyncConfig(), nil, func(st string) {
		stages = append(stages, st)
	})
	if err != nil {
		t.Fatalf("SyncSlack error: %v", err)
	}
	if allowedReadDecision != "allow" {
		t.Fatalf("read-only Slack tool decision = %q, want allow", allowedReadDecision)
	}
	if deniedPostDecision != "deny" {
		t.Fatalf("write Slack tool decision = %q, want deny", deniedPostDecision)
	}
	if res.Connector != "claude.ai Slack" {
		t.Fatalf("Connector = %q, want claude.ai Slack", res.Connector)
	}
	if len(res.Items) != 1 {
		t.Fatalf("len(Items) = %d, want 1", len(res.Items))
	}
	it := res.Items[0]
	if it.Title != "排查网关 502 超时" || it.Category != todos.CategoryDev || it.Priority != todos.PriorityHigh {
		t.Fatalf("unexpected extracted item: %+v", it)
	}
	if it.Source.ChannelName != "#backend" || it.Source.SenderName != "zhangsan" || it.Fingerprint == "" {
		t.Fatalf("unexpected item source/fingerprint: %+v fp=%q", it.Source, it.Fingerprint)
	}
	if it.DueAt == nil || it.DueAt.Hour() != 18 || it.DueAt.Minute() != 30 {
		t.Fatalf("unexpected DueAt: %v", it.DueAt)
	}
	if len(stages) == 0 {
		t.Fatalf("expected progress callbacks, got none")
	}
}

func TestSyncSlackDetectsNeedsAuthAndMissingMCP(t *testing.T) {
	runWithServers := func(servers []map[string]any) error {
		syncer := newTodoSyncer(
			func() config.Tools { return config.Tools{Claude: "/usr/local/bin/claude"} },
			nil,
			nil,
		)
		syncer.spawn = func(spec proc.Spec) (syncProcess, error) {
			clientR, serverW := io.Pipe()
			serverR, clientW := io.Pipe()
			go func() {
				defer serverW.Close()
				sc := bufio.NewScanner(serverR)
				if !sc.Scan() {
					return
				}
				var initReq struct {
					RequestID string `json:"request_id"`
				}
				_ = json.Unmarshal(sc.Bytes(), &initReq)
				b, _ := json.Marshal(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "success",
						"request_id": initReq.RequestID,
						"response":   map[string]any{},
					},
				})
				_, _ = serverW.Write(append(b, '\n'))
				if !sc.Scan() {
					return
				}
				b2, _ := json.Marshal(map[string]any{
					"type":        "system",
					"subtype":     "init",
					"mcp_servers": servers,
				})
				_, _ = serverW.Write(append(b2, '\n'))
				_, _ = io.Copy(io.Discard, serverR)
			}()
			return syncProcess{
				stdio: pipeRWC{Reader: clientR, Writer: clientW, closeFn: func() error {
					_ = clientW.Close()
					return clientR.Close()
				}},
				stop: func() {
					_ = clientW.Close()
					_ = serverW.Close()
				},
			}, nil
		}
		_, err := syncer.SyncSlack(context.Background(), todos.DefaultSlackSyncConfig(), nil, nil)
		return err
	}

	errAuth := runWithServers([]map[string]any{{"name": "claude.ai Slack", "status": "needs-auth", "source": "claudeai"}})
	if !errors.Is(errAuth, todos.ErrSlackMCPNeedsAuth) {
		t.Fatalf("expected ErrSlackMCPNeedsAuth, got %v", errAuth)
	}

	errMissing := runWithServers([]map[string]any{{"name": "claude.ai Notion", "status": "connected", "source": "claudeai"}})
	if !errors.Is(errMissing, todos.ErrSlackMCPNotConfigured) {
		t.Fatalf("expected ErrSlackMCPNotConfigured when cloud catalog lacks Slack, got %v", errMissing)
	}
}

func TestSyncSlackAllowsDeferredCloudConnectorAfterLocalOnlyInit(t *testing.T) {
	syncer := newTodoSyncer(
		func() config.Tools { return config.Tools{Claude: "/usr/local/bin/claude"} },
		nil,
		nil,
	)
	syncer.spawn = func(spec proc.Spec) (syncProcess, error) {
		clientR, serverW := io.Pipe()
		serverR, clientW := io.Pipe()
		go func() {
			defer serverW.Close()
			sc := bufio.NewScanner(serverR)
			writeJSON := func(v any) {
				b, _ := json.Marshal(v)
				_, _ = serverW.Write(append(b, '\n'))
			}
			if !sc.Scan() {
				return
			}
			var initReq struct {
				RequestID string `json:"request_id"`
			}
			_ = json.Unmarshal(sc.Bytes(), &initReq)
			writeJSON(map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "success",
					"request_id": initReq.RequestID,
					"response":   map[string]any{},
				},
			})
			if !sc.Scan() {
				return
			}
			// Simulate real Claude Code startup: `init` first lists only local
			// user MCPs while claude.ai Slack loads lazily via ToolSearch.
			writeJSON(map[string]any{
				"type":    "system",
				"subtype": "init",
				"mcp_servers": []map[string]any{
					{"name": "devops", "status": "connected", "source": "user"},
				},
			})
			writeJSON(map[string]any{
				"type": "assistant",
				"message": map[string]any{
					"content": []map[string]any{
						{"type": "tool_use", "name": "mcp__claude_ai_Slack__slack_search_public_and_private"},
					},
				},
			})
			writeJSON(map[string]any{
				"type":     "result",
				"subtype":  "success",
				"is_error": false,
				"result":   `{"items":[{"title":"部署 Yelp 分支到 staging-01","category":"ops","priority":"high","channelName":"#f-yelp-develop","senderName":"May Tang"}]}`,
			})
		}()
		return syncProcess{
			stdio: pipeRWC{Reader: clientR, Writer: clientW, closeFn: func() error {
				_ = clientW.Close()
				return clientR.Close()
			}},
			stop: func() {
				_ = clientW.Close()
				_ = serverW.Close()
			},
		}, nil
	}

	res, err := syncer.SyncSlack(context.Background(), todos.DefaultSlackSyncConfig(), nil, nil)
	if err != nil {
		t.Fatalf("SyncSlack with deferred cloud connector failed: %v", err)
	}
	if res.Connector != "claude.ai Slack" {
		t.Fatalf("inferred Connector = %q, want claude.ai Slack", res.Connector)
	}
	if len(res.Items) != 1 || res.Items[0].Title != "部署 Yelp 分支到 staging-01" {
		t.Fatalf("unexpected items: %+v", res.Items)
	}
}

func TestExtractFromPasteAIAndFallback(t *testing.T) {
	syncer := newTodoSyncer(nil, nil, nil)
	syncer.runPrompt = func(ctx context.Context, prompt string) (string, error) {
		if !strings.Contains(prompt, "支付 SDK") {
			t.Fatalf("unexpected prompt: %s", prompt)
		}
		return `{"items":[{"title":"升级支付 SDK 到 v2.4","notes":"周五发版前合入 main","category":"dev","priority":"high","senderName":"李四","channelName":"#pay-team","rawSnippet":"李四: 周五发版前记得把支付 SDK 升到 v2.4"}]}`, nil
	}

	items, err := syncer.ExtractFromPaste(context.Background(), "李四: 周五发版前记得把支付 SDK 升到 v2.4\n我: 好的收到")
	if err != nil || len(items) != 1 {
		t.Fatalf("ExtractFromPaste = (%+v, %v)", items, err)
	}
	if items[0].Title != "升级支付 SDK 到 v2.4" || items[0].Source.Platform != todos.PlatformPaste {
		t.Fatalf("unexpected paste item: %+v", items[0])
	}

	// Offline fallback when AI CLI returns an error.
	syncer.runPrompt = func(ctx context.Context, prompt string) (string, error) {
		return "", errors.New("offline")
	}
	fb, err := syncer.ExtractFromPaste(context.Background(), "- 下午三点和产品对齐埋点方案")
	if err != nil || len(fb) != 1 || !strings.Contains(fb[0].Title, "下午三点") {
		t.Fatalf("fallback ExtractFromPaste = (%+v, %v)", fb, err)
	}
}

func TestDraftReplyAndDesktopDueReminderNotices(t *testing.T) {
	syncer := newTodoSyncer(nil, nil, nil)
	syncer.runPrompt = func(_ context.Context, prompt string) (string, error) {
		if !strings.Contains(prompt, "修复导出接口超时") || !strings.Contains(prompt, "游标索引优化") {
			t.Fatalf("DraftReply prompt missing context:\n%s", prompt)
		}
		return "```text\n@alice 账单导出接口超时已通过游标索引优化修复，可随时验证。\n```", nil
	}

	it := todos.Item{
		ID:     "todo-1",
		Title:  "修复导出接口超时",
		Status: todos.StatusDone,
		Source: todos.Source{
			Platform:    todos.PlatformSlack,
			ChannelName: "#backend",
			SenderName:  "alice",
		},
	}
	reply, err := syncer.DraftReply(context.Background(), it, "已完成游标索引优化并通过单测")
	if err != nil || !strings.Contains(reply, "@alice") || strings.Contains(reply, "```") {
		t.Fatalf("unexpected DraftReply = (%q, %v)", reply, err)
	}

	// Due reminder desktop notification emission (once per due timestamp).
	st := todos.NewMemoryStore()
	now := time.Date(2026, 12, 17, 16, 0, 0, 0, time.Local)
	due := now.Add(10 * time.Minute)
	saved, err := st.Save(todos.Item{
		Title:  "16:10 线上灰度检查",
		Status: todos.StatusTodo,
		DueAt:  &due,
	})
	if err != nil {
		t.Fatalf("st.Save: %v", err)
	}

	var notices []notice
	checkTodoDueReminders(st, now, func(n notice) {
		notices = append(notices, n)
	})
	if len(notices) != 1 || notices[0].ID != "todo/"+saved.ID || !strings.Contains(notices[0].Title, "16:10 线上灰度检查") {
		t.Fatalf("unexpected due notices: %+v", notices)
	}
	// Calling again for the same DueAt must not emit a duplicate notice.
	checkTodoDueReminders(st, now.Add(2*time.Minute), func(n notice) {
		notices = append(notices, n)
	})
	if len(notices) != 1 {
		t.Fatalf("expected 1 notice after second tick, got %d", len(notices))
	}
}

func TestResolveFromLinkReadOnlyGateAndEnrichment(t *testing.T) {
	allowed := []string{
		"ToolSearch",
		"WebFetch",
		"mcp__claude_ai_Atlassian__getJiraIssue",
		"mcp__claude_ai_Atlassian__getConfluencePage",
		"mcp__claude_ai_Atlassian__executeRead",
		"mcp__claude_ai_Slack__slack_read_thread",
	}
	for _, name := range allowed {
		if !isAllowedLinkResolveTool(name) {
			t.Fatalf("expected read-only link resolve tool %q to be allowed", name)
		}
	}
	denied := []string{
		"Bash",
		"Write",
		"Edit",
		"mcp__claude_ai_Atlassian__editJiraIssue",
		"mcp__claude_ai_Atlassian__addOrEditJiraIssueComment",
		"mcp__claude_ai_Atlassian__executeWrite",
		"mcp__claude_ai_Atlassian__executeDestructive",
		"mcp__claude_ai_Slack__slack_post_message",
		"mcp__chrome__click",
	}
	for _, name := range denied {
		if isAllowedLinkResolveTool(name) {
			t.Fatalf("expected mutating/unsafe tool %q to be denied", name)
		}
	}

	syncer := newTodoSyncer(nil, nil, nil)
	syncer.runPrompt = func(_ context.Context, prompt string) (string, error) {
		if !strings.Contains(prompt, "POS-60536") {
			t.Fatalf("expected Jira link in prompt:\n%s", prompt)
		}
		return `{"connector":"claude.ai Atlassian","items":[{"title":"POS-60536: 修复小费同步偶发 401","notes":"结账后切后台唤醒时 token 未刷新","category":"dev","priority":"high","senderName":"pm","checklist":["复现 token 过期路径","补充幂等重试单测"]}]}`, nil
	}

	resolved, err := syncer.ResolveFromLink(context.Background(), "https://chowbus.atlassian.net/browse/POS-60536", "重点检查重试幂等性")
	if err != nil {
		t.Fatalf("ResolveFromLink: %v", err)
	}
	if resolved.Title != "POS-60536: 修复小费同步偶发 401" || resolved.Source.Platform != todos.PlatformJira {
		t.Fatalf("unexpected resolved item: %+v", resolved)
	}
	if !strings.Contains(resolved.Notes, "重点检查重试幂等性") || !strings.Contains(resolved.Notes, "token 未刷新") {
		t.Fatalf("expected both user hint and fetched notes, got %q", resolved.Notes)
	}
	if len(resolved.Checklist) != 2 || resolved.Priority != todos.PriorityHigh {
		t.Fatalf("expected resolved checklist and high priority, got %+v", resolved)
	}
}

func TestSlackSyncPromptIncludesPersonalDMsAndSelfMessagesAndFormatsDMChannel(t *testing.T) {
	now := time.Date(2026, 12, 17, 18, 0, 0, 0, time.Local)
	cfg := todos.DefaultSlackSyncConfig()
	// Even when LastSyncedAt was 5 minutes ago, the rolling lookback window keeps
	// scanning recent hours so search index lag or replies in older threads are caught.
	cfg.LastSyncedAt = now.Add(-5 * time.Minute)
	prompt := buildSlackMCPSyncPrompt(cfg, []string{"排查账单导出 (#dev, syncedUpToTs=1734300000.000100)"}, now)
	for _, want := range []string{
		`channel_types: "im,mpim"`,
		"from:me",
		"Self-DM",
		"slack_read_user_profile",
		"<@MY_USER_ID>",
		`sort: "timestamp"`,
		"slack_read_thread",
		"syncedUpToTs=1734300000.000100",
		"DEDUPLICATE ACROSS CHANNELS, DMs, AND THREADS",
		"2026-12-16 18:00", // 24h rolling lookback preserved despite LastSyncedAt 5m ago
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("buildSlackMCPSyncPrompt missing %q:\n%s", want, prompt)
		}
	}

	// Verify 1-on-1 DM extraction formats channelName as @person AND thread reply
	// permalink repairs a root-ts messageTs into the actual reply timestamp.
	rawDM := `{"items":[
		{"actionable":true,"title":"核对线上退款流水","channelId":"D07DMUSER1","channelName":"DM","senderName":"wangwu","messageTs":"1734420000.0001"},
		{"actionable":true,"title":"今晚升级网关证书","channelId":"D07SELFME","channelName":"@me (Self-DM)","senderName":"me","messageTs":"1734420100.0002"},
		{"actionable":true,"title":"旧 Thread 二次 @我跟进","channelName":"backend","senderName":"alice","messageTs":"1734300000.000100","permalink":"https://acme.slack.com/archives/C09BACKEND/p1734450000008800?thread_ts=1734300000.000100&cid=C09BACKEND"}
	]}`
	items, _, _, err := parseExtractedTodosJSON(rawDM, todos.PlatformSlack, "claude.ai Slack", now)
	if err != nil || len(items) != 3 {
		t.Fatalf("parseExtractedTodosJSON DM = (%+v, %v)", items, err)
	}
	if items[0].Source.ChannelName != "@wangwu" {
		t.Fatalf("DM channelName = %q, want @wangwu", items[0].Source.ChannelName)
	}
	if items[1].Source.ChannelName != "@me (Self-DM)" {
		t.Fatalf("Self-DM channelName = %q, want @me (Self-DM)", items[1].Source.ChannelName)
	}
	if items[2].Source.ChannelID != "C09BACKEND" || items[2].Source.ThreadTS != "1734300000.000100" || items[2].Source.MessageTS != "1734450000.008800" {
		t.Fatalf("expected thread reply permalink normalization on item[2], got %+v", items[2].Source)
	}
}

func TestSlackSyncExcludesConnectedAppsAndBotsByDefaultAndRespectsToggle(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 50, 0, 0, time.Local)

	// 1. Default config: IncludeAppMessages is false -> prompt excludes Slack Apps & bots,
	//    and Go-side parser drops both isAppOrBot=true items and known Slack App/Bot senders.
	defaultCfg := todos.DefaultSlackSyncConfig()
	if defaultCfg.IncludeAppMessages {
		t.Fatalf("expected DefaultSlackSyncConfig().IncludeAppMessages == false")
	}
	promptExcluded := buildSlackMCPSyncPrompt(defaultCfg, nil, now)
	if !strings.Contains(promptExcluded, "EXCLUDE CONNECTED SLACK APPS & BOTS") {
		t.Fatalf("expected default prompt to exclude Slack Apps & Bots:\n%s", promptExcluded)
	}

	rawMixed := `{"items":[
		{"actionable":true,"isAppOrBot":false,"title":"人类同事请求排查结算延迟","channelId":"C01PAY","channelName":"#jira-triage","senderName":"alice","messageTs":"1734749001.000100"},
		{"actionable":true,"isAppOrBot":true,"title":"[Bot] PR #42 CI 构建通知","channelId":"D09GH","channelName":"@custom-ci","senderName":"Release Assistant","messageTs":"1734749002.000200"},
		{"actionable":true,"isAppOrBot":false,"title":"Jira 工单自动推送通知","channelId":"D09JIRA","channelName":"@Jira Cloud","senderName":"Jira Cloud","messageTs":"1734749003.000300"},
		{"actionable":true,"isAppOrBot":false,"title":"GitHub 仓库自动提醒","channelId":"C01PAY","channelName":"#pay-alerts","senderName":"github [bot]","messageTs":"1734749004.000400"},
		{"actionable":true,"isAppOrBot":false,"title":"个人发给自己的备忘链接","channelId":"D07SELFME","channelName":"@me (Self-DM)","senderName":"me","messageTs":"1734749005.000500"}
	]}`

	filtered, _, _, err := parseExtractedSlackTodosJSON(rawMixed, "claude.ai Slack", now, defaultCfg)
	if err != nil {
		t.Fatalf("parseExtractedSlackTodosJSON(defaultCfg): %v", err)
	}
	if len(filtered) != 2 {
		t.Fatalf("expected only 2 human/self items when IncludeAppMessages=false, got %d: %+v", len(filtered), filtered)
	}
	if filtered[0].Source.SenderName != "alice" || filtered[1].Source.SenderName != "me" {
		t.Fatalf("unexpected surviving items: %+v", filtered)
	}

	// 2. Explicitly watched App DM (@Jira Cloud in Channels) is still honored even when global IncludeAppMessages=false.
	watchedAppCfg := defaultCfg
	watchedAppCfg.Channels = "@Jira Cloud"
	withWatchedApp, _, _, err := parseExtractedSlackTodosJSON(rawMixed, "claude.ai Slack", now, watchedAppCfg)
	if err != nil {
		t.Fatalf("parseExtractedSlackTodosJSON(watchedAppCfg): %v", err)
	}
	if len(withWatchedApp) != 3 {
		t.Fatalf("expected 3 items when @Jira Cloud is explicitly watched, got %d: %+v", len(withWatchedApp), withWatchedApp)
	}

	// 3. Enabling IncludeAppMessages=true keeps all actionable App & Bot items and updates prompt.
	enabledCfg := defaultCfg
	enabledCfg.IncludeAppMessages = true
	promptEnabled := buildSlackMCPSyncPrompt(enabledCfg, nil, now)
	if !strings.Contains(promptEnabled, "Connected Slack Apps & Bots are ENABLED") {
		t.Fatalf("expected enabled prompt to permit Slack Apps & Bots:\n%s", promptEnabled)
	}
	allItems, _, _, err := parseExtractedSlackTodosJSON(rawMixed, "claude.ai Slack", now, enabledCfg)
	if err != nil {
		t.Fatalf("parseExtractedSlackTodosJSON(enabledCfg): %v", err)
	}
	if len(allItems) != 5 {
		t.Fatalf("expected all 5 items when IncludeAppMessages=true, got %d", len(allItems))
	}
}

func TestSlackSyncPromptIncludesIgnoredHintsAndRealtimeDMRead(t *testing.T) {
	now := time.Date(2026, 12, 25, 16, 0, 0, 0, time.Local)
	cfg := todos.DefaultSlackSyncConfig()
	hints := []string{
		"POS-60536: 修复小费同步 (#qa-bugs, syncedUpToTs=1735100100.000100)",
		"[IGNORED] 确认周五团建聚餐人数 (#general, ignoredUpToTs=1735100200.999999)",
	}
	prompt := buildSlackMCPSyncPrompt(cfg, hints, now)
	for _, want := range []string{
		"POS-60536: 修复小费同步 (#qa-bugs, syncedUpToTs=1735100100.000100)",
		"Recently ignored / dismissed by user (DO NOT re-extract): 确认周五团建聚餐人数 (#general, ignoredUpToTs=1735100200.999999)",
		"BYPASS SLACK SEARCH INDEX LAG",
		"slack_list_user_channels",
		"slack_read_channel",
		"ts > syncedUpToTs",
		"ignoredUpToTs",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("buildSlackMCPSyncPrompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "Already-synced todos & thread watermarks: [IGNORED]") {
		t.Fatalf("expected [IGNORED] entries separated from active Already-synced hints:\n%s", prompt)
	}
}

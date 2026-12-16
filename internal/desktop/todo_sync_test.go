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

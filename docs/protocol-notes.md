# 协议探针结论（M0，2026-11-27）

录制环境：codex-cli 0.172.0、Claude Code 2.1.332、公司账号。
原始收发记录（已打码）在 `internal/codex/testdata/fixtures/` 和 `internal/claude/testdata/fixtures/`，
Codex 的 JSON schema 在 `internal/codex/testdata/schema/`（用 `codex app-server generate-json-schema --experimental` 生成）。

## Codex app-server

| 场景 | 结论 | fixture |
|---|---|---|
| 初始化 | 自定义 `clientInfo` + `capabilities.experimentalApi` 可用；公司账号不受"开源应用"限制（我们不发起登录） | `initialize.jsonl` |
| 命令审批 | `approvalPolicy: untrusted` 下执行命令会发 `item/commandExecution/requestApproval`（服务端请求，id 从 0 开始）；回 `{"decision":"accept"}` 后有 `serverRequest/resolved` | `command_approval_accept.jsonl` |
| 文件改动审批 | 只读沙箱里模型会直接放弃，不发请求；`untrusted` + `workspace-write` 下会发 `item/fileChange/requestApproval`；回 `decline` 后 item 状态为 `declined`，文件没有创建 | `file_change_approval_decline.jsonl` |
| 中断 | `turn/interrupt {threadId, turnId}` → `turn/completed` 的 `turn.status = "interrupted"` | `interrupt.jsonl` |
| 插话 | `turn/steer {threadId, expectedTurnId, input}` 返回 `{turnId}`，模型按新指令收尾 | `steer.jsonl` |
| 每个 thread 独立的 MCP | 同一进程里两个 thread 分别带 `config.mcp_servers.probe_a` / `probe_b`，各自只启动自己的那个 → 可以给每个会话发独立 token | `per_thread_mcp.jsonl` |
| 恢复 | 新进程 `thread/resume` 后能接着对话；`excludeTurns: false` 会收到 deprecation 提示 → **改用 `excludeTurns: true`，再用 `thread/turns/list`、`thread/items/list` 分页** | `resume.jsonl` |
| worktree 里提交 | `workspace-write` 沙箱挡住了写 worktree 的 `index.lock`（在主仓库的 `.git/worktrees/<名字>/` 下），Codex 会申请提权，批准后能提交 → **M5 要把主仓库 `.git` 下对应目录加进 `sandboxPolicy.writableRoots`** | `worktree_commit.jsonl` |
| 额度 | `account/rateLimits/read` 返回每周窗口和重置卡；每轮结束有稀疏的 `account/rateLimits/updated` | 多个文件 |

其他注意：
- 用户自己 `~/.codex/config.toml` 里的 MCP 服务器会在**每个 thread** 启动一遍（atlassian、context7 等），有启动开销和失败通知 `mcpServer/startupStatus/updated`，界面别把这些当错误弹出来。
- 用户的 PostToolUse hook 会触发 `hook/started`、`hook/completed` 通知。
- 还会收到 `remoteControl/status/changed`、`turn/moderationMetadata`、`thread/readState/changed`、`thread/goal/cleared` 等，驱动里忽略未知通知即可。

## Claude Code 无头模式

启动参数：`claude -p --input-format stream-json --output-format stream-json --verbose --include-partial-messages --permission-prompt-tool stdio --permission-mode manual`（不加 `--bare`，环境变量去掉 `ANTHROPIC_API_KEY`、`ANTHROPIC_AUTH_TOKEN`）。

| 场景 | 结论 | fixture |
|---|---|---|
| 初始化 | 先发 `control_request {subtype:"initialize"}`，回 `control_response` 里有账号信息（订阅类型等）、可用命令、agents 等 | `initialize.jsonl` |
| 只读命令 | `echo` 这类只读命令**不会**发审批请求，直接执行 | `tool_approval_allow.jsonl` |
| 写文件审批 | `Write` 会发 `control_request {subtype:"can_use_tool", tool_name, input, tool_use_id, permission_suggestions, display_name, description}`；回 `behavior:"deny"` 后文件没有创建，模型会说明被拒绝 | `tool_approval_deny.jsonl` |
| 中断 | `control_request {subtype:"interrupt"}` → `control_response success`，这一轮以 `result/error_during_execution` 结束 | `interrupt.jsonl` |
| 中途写入新消息 | 新消息**不会被丢弃**：当前这一轮提前收尾（输出被截断），然后作为新的一轮处理，产生两个 `result` → 编排投递给忙碌的 Claude 父会话时**先排队、等 result 再投**，避免截断父会话的输出 | `mid_turn_message.jsonl` |
| 恢复 | `--resume=<session_id>` 新进程能记得之前的对话，但 stdout **不会重放历史** → 界面历史必须以我们自己的日志为准 | `resume.jsonl` |
| 额度 | 流里有 `rate_limit_event.rate_limit_info.unifiedWindows.{five_hour, seven_day}.{utilization, resetsAt}`（公司 Team 订阅可读到） | `tool_approval_allow.jsonl` |

其他注意：
- 用户装的插件（oh-my-claudecode 等）会让流里多出 `system/task_summary`、`system/post_turn_summary`、`system/commands_changed` 等事件，驱动忽略未知 subtype 即可。
- `result.total_cost_usd` 是按 API 价折算的估算，订阅不按这个计费，界面不要当成实际花费。

## 推迟到后面验证
- Claude 通过 `--mcp-config` 连带 header 的 HTTP MCP：等 M4 有了自己的 MCP 服务再测。

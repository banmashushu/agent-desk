# agent-desk

Native macOS desktop workbench built with Go and [MyGo](https://github.com/egoist/mygo) for running **Claude Code**, **Codex CLI**, and **Antigravity CLI (`agy`)** side by side — with multi-agent MCP orchestration, isolated Git worktrees, persistent Project Environments, and live quota monitoring.

## Features

- **Multi-Agent Side by Side**: Run Claude Code (`stream-json`), Codex (`app-server`), and Antigravity (`agy acp --stdio`) in one native window with collapsible thinking blocks, interactive approval & question cards, clipboard image/file paste, `@` workspace file mentions, and `$`/`/` skill autocomplete.
- **Multi-Agent Orchestration & Workflows**: Local per-session MCP server (`create_agent`, `list_agents`, `send_agent_prompt`) lets agents delegate subtasks to each other in isolated Git worktrees. Built-in workflows include Plan→Build, Build→Review, 2-way/3-way comparisons, parallel task splitting, and custom user templates.
- **Persistent Project Environments**: Pin project folders in the sidebar with custom display names, default agent/model/permission, worktree toggle, post-worktree setup scripts, and per-project environment variables (`~/.agent-desk/environments.json`).
- **Git Review & Actions**: Live changed-file panel, 980px two-pane Diff review modal, single-file revert/discard, one-click Commit & AI Commit, and AI-assisted merge conflict resolution for child worktrees.
- **Session Lifecycle**: Visible follow-up message queue (Edit/Cancel), Session Fork (`/fork`), `/compact` + context window `%` meter, live MCP server status panel, external terminal session import (Codex, Claude, Antigravity), idle Claude process eviction, and archive/restore/permanent delete.
- **Quota Monitoring**: Live Codex rate-limit & reset-credit tracking plus Claude usage window tracking, with macOS background notifications.
- **Remote Bridge & Bidirectional IM Channels**: Opt-in local/LAN control bridge with QR pairing, webhook alerts, and hardened Feishu / DingTalk / Slack inbound bot channels (`remote.channelSecret` & `remote.allowedSenders`). See [docs/remote-channels.md](docs/remote-channels.md) for configuration and security details.

## Prerequisites

- macOS (Apple Silicon / Intel) with Go 1.27+
- At least one supported CLI installed and authenticated:
  - `claude` (Claude Code CLI)
  - `codex` (OpenAI Codex CLI)
  - `agy` (Google Antigravity CLI)
- `git` (for worktrees, diff review, revert, commit, and merge)

## Development & Build

```bash
# Regenerate locale accessors after editing locales/*.json
go tool mygo generate

# Run static analysis (required before commits)
go tool mygo vet .

# Run in development mode
go tool mygo run .

# Build signed macOS .app bundle
go tool mygo build -skip-dmg
# Output: build/darwin-arm64/agent-desk.app
```

## Testing

```bash
# Fast headless unit tests (including UI tests via mygo ui.Tester)
CGO_ENABLED=0 go test ./...

# Race detector on core packages
go test -race ./internal/agent ./internal/antigravity ./internal/claude ./internal/codex ./internal/config ./internal/gitx ./internal/session ./internal/store ./internal/app ./internal/view

# Optional live integration tests against installed CLIs
AGENT_DESK_LIVE=1 go test -v -run 'TestLive' .
```

## Architecture

- `internal/agent` — Provider-neutral session, event, approval, permission, skill, and usage types
- `internal/claude` — Claude Code CLI `stream-json` driver & external session scanner
- `internal/codex` — Codex `app-server` JSON-RPC client, driver, and rate-limit observer
- `internal/antigravity` — Antigravity `agy acp --stdio` ACP v1 client & driver
- `internal/session` — Actor-based session manager, transcript persistence, queue, fork, import, and idle eviction
- `internal/orchestrator` & `internal/mcpserver` — Multi-agent delegation, budgets, and per-session MCP server
- `internal/gitx` & `internal/changes` — Hardened Git worktrees, diffs, merges, single-file revert, and commits
- `internal/config` & `internal/store` — Atomic JSON stores for settings, templates, project environments, profiles/squads, multi-account pools, sessions, and ledgers
- `internal/remote` & `internal/daemon` — Opt-in Remote Bridge, hardened Feishu/DingTalk/Slack IM channels ([docs/remote-channels.md](docs/remote-channels.md)), and independent Agent Host Daemon
- `internal/view` — Native MyGo + `lobe-mygo` UI

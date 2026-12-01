# Changelog

## v0.2.0 (2026-12-01)

### Highlights
- **Local Multi-Engine Dot Companion**: Pinned personal assistant at the top of the sidebar supporting Codex, Claude, and Antigravity, custom name/avatar (including Codex pet avatar import), persona instructions, and automatic Automations briefing delivery.
- **Unified Skills Hub & Full Claude `.agents/skills` Support**: Auto-inject `.agents/skills` and `.agent/skills` into Claude Code via `--append-system-prompt` + `--add-dir`, rewrite `/skill` & `$skill` invocations seamlessly, and browse/edit/create/sync skills from the Skills Hub modal.
- **Live Claude Subagent & Background Task Inspector**: Click any row in Background Tasks to view the subagent's full task prompt, live tool calls, thinking, `SubagentHandback` final report, and shell logs with 1.5s auto-refresh.
- **Token Output Speed (`tok/s`)**: Real-time streaming and per-reply throughput badges (`≈110 tok/s`) with full persistence across restarts and single-chunk/Antigravity fallback measurement, plus an Analytics speed KPI, per-engine comparison, and session speed breakdown table.
- **Code Review & Multi-Agent Ergonomics**:
  - Child task merge preview (changed file list & line counts) + 1-click archive individual or all completed sub-agents
  - Changes panel Cross-Engine Review delegation + Diff modal Hunk-level reverse apply (`Revert hunk`)
  - Queued message "Send Now" (atomic interrupt & dispatch preserving remaining queue)
  - Quote reply, edit-resend with attachments, `Ctrl+Tab` previous session toggle, and `⇧⌘Y` / `⇧⌘N` global approval shortcuts
  - Embedded `WKWebView` preview on demand (`⌘+Click` external browser), Codex-style large-paste collapse & image lightbox, unified Thinking & Execution cards, and 1-click self-hosted rebuild Relaunch pill
  - Version & Build Info display in sidebar footer and Settings → About & Diagnostics

# Changelog

## v0.4.2 (2026-12-02)

### Highlights
- **Orthogonal Plan Mode (`规划模式`) + `替我审批` (`auto`) Across All 3 Engines**:
  - Separated read-only **Plan Mode** (`PlanMode`) from approval permissions (`每步询问` / `自动编辑` / `替我审批`) so you can plan without losing `替我审批`.
  - **Codex (`app-server` v2)**: Native `collaborationMode: "plan"` + `sandboxPolicy: "readOnly"` now runs simultaneously alongside `approvalsReviewer: "auto_review"`, cleanly switching back to `collaborationMode: "default"` on exit.
  - **Claude Code & Antigravity**: Wire mode stays strictly read-only (`plan`) while Plan Mode is active, preserving your underlying `替我审批` (`auto`) selection and restoring it automatically on exit (including when approving Claude's `ExitPlanMode`).
- **Upgraded `/plan` Slash Command & Composer Indicators**:
  - Enabled `/plan` for **Codex** as well as Claude and Antigravity.
  - `/plan` now gives immediate toast feedback and displays a visible dismissible **`规划模式 ×`** pill above the composer; `/plan <task>` (and `/auto <task>`, `/edit <task>`, `/ask <task>`) switches mode and immediately forwards `<task>` (with attachments/pastes intact) instead of discarding it; `/plan off` exits cleanly.
  - The composer settings button now displays your active approval permission right beside Model & Effort (e.g. `Opus 5.5 high · 替我审批`).
- **Built-In Artifact / Plan Document Preview & Inline Cards**:
  - Allowlisted read-only Markdown preview for agent artifact directories (`~/.gemini/antigravity-cli/brain/` and `~/.claude/plans/`).
  - Clicking `file://` links to plan/walkthrough artifacts opens a built-in rendered Markdown modal with external open and one-click **Approve & proceed** (`批准并继续`), and tool calls writing plan artifacts render directly as inline document cards in the transcript.
- **Git Delegation, Update Checker & Cross-Platform Reliability**:
  - Integrated verified fixes for isolated child Git delegation/push/review hand-offs, global search jump/restore races, semver update checks & GitHub tag paging, and cross-platform CI tests.


## v0.4.1 (2026-12-02)

### Highlights
- **Claude & Codex Live Task Progress (`任务进度`) Fixes**:
  - Added full support for Claude's `mcp__ccd_turn__update_plan` (and `update_plan` variants) across both live streaming and history sync, handling `items`, `advance`, `done`, and `start` updates, automatically backfilling missing steps for imported sessions on startup, and hiding redundant plan tool rows.
  - Fixed Codex notification routing to accept `conversationId` and `thread_id` alongside `threadId` so legacy `codex/event/plan_update` events are never dropped, and added live checklist extraction for completed `plan` items.
- **Windows Atomic Storage & CI Compatibility**:
  - Skipped directory `fsync` (`FlushFileBuffers` on directory handles) in `internal/store` on Windows where it failed with `Access is denied`, and updated executable program detection in `internal/config` to match Windows extensions (`.exe`, `.cmd`, `.bat`, `.com`).

## v0.4.0 (2026-12-02)

### Highlights
- **macOS + Linux + Windows Cross-Platform Support & 3-OS Release CI**:
  - Full platform abstractions across process groups, single-instance locking, safe file reads, external terminals/IDEs, pure-Go WebP sprite decoding, and interactive PTY terminals (`libghostty-vt`).
  - Automated GitHub Actions Release pipeline builds and publishes macOS (`.dmg`/`.zip`), Windows (`setup.exe`/`.zip`), and Linux (`.deb`/`.rpm`/`.tar.gz`) installers with unified `SHA256SUMS.txt`.
- **In-App GitHub Release Self-Update**:
  - Check for updates automatically on startup or in **Settings → About Agent Desk**, view release notes, and click **Download & update** to stream the platform archive, verify its SHA256 digest, atomically replace the app bundle/binary (or launch the Windows installer), and restart cleanly.
- **Collapsible Sidebar Workspace Rail & 1-Click CLI Upgrades**:
  - Collapse the sidebar Workspace tool rail into a compact 1-line icon bar (persisted across restarts) to reclaim vertical space for sessions.
  - **Settings → Tools** now probes installed versions of **Claude Code**, **Codex CLI**, and **Antigravity (`agy`)** and provides per-CLI and **Upgrade all CLIs** buttons (supporting `claude update`, `codex update` / Homebrew Cask, and `agy update`).
- **Antigravity Composer Suggestions & Minimal Project Layout**:
  - Fixed `agy -p` flag ordering and timeout so Antigravity sessions reliably show AI-predicted follow-up prompts in the empty composer.
  - Consolidated root desktop wiring into `internal/desktop/`, keeping a single clean `main.go` entry point at the repository root.

## v0.3.0 (2026-12-01)

### Highlights
- **Context-Aware & Dirty-Worktree Delegation**:
  - User-delegated child tasks automatically receive recent parent conversation context (wrapped safely in nonce-tagged `<context>` blocks, omitting noisy tool/thinking dumps) so short instructions like "fix these issues" work immediately.
  - Child worktrees created via user delegation automatically snapshot the parent's uncommitted local edits into their base commit (`CarryDirty`), so child agents see your live edits immediately while their diff and subsequent Merge stay strictly incremental with zero duplicate conflicts.
  - Merge Preview now runs a non-destructive pre-merge conflict check (`git apply --check`), showing either **Clean merge** or highlighting exact conflicting files before you click Merge.
- **Global Cross-Session Full-Text Search (`⌥⌘F`)**:
  - Search across all active and archived sessions' titles, prompts, replies, and tool outputs from the sidebar, menu bar (`⌥⌘F`), or Command Palette (`⌘K`).
  - Filter by engine (`Claude` / `Codex` / `Antigravity`), toggle archived sessions, and click any hit to jump directly (auto-restoring archived sessions if needed) and highlight matches in the transcript.
- **Long-Session Performance & Release Notes / Update Checker**:
  - Transcripts exceeding 80 rows automatically window to the latest 60 rows with a one-click **Show earlier / Show all** banner (and auto-expand during `⌘F` find), alongside bounded caps on reply Markdown and tool URL caches.
  - Settings → **About Agent Desk** now includes an embedded **Changelog** viewer and **Check for updates** (supporting GitHub Releases and local semver tags).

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

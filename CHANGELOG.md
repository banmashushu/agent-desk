# Changelog

## v0.7.44 (2026-12-25)

- feat(todos,view,desktop): add Ignored tab, harden ignore dedup, and improve Slack sync freshness (#14 by @zhuiyiccc)
- feat(todos,view,desktop): add Ignored tab, harden ignore dedup, and improve Slack sync freshness (768b553)

## v0.7.43 (2026-12-25)

- test(blocks): fix busy-spin gate poll and stubBlockAgentRunner data race (d6533f1)


## v0.7.42 (2026-12-25)

- feat(workflow,todos,view): context-first dynamic orchestration, case intake hub, and live stage UX (#13 by @zhuiyiccc)
- fix(intake,dossier,blocks,workflow,view): resolve all 11 PR review findings (5 P1 + 6 P2) (c89329a)
- fix(workflow,blocks,claude,antigravity): inherit Settings permissions by default and auto-allow dossier MCP tools (9b8b733)
- feat(workflow,todos,view): context-first dynamic orchestration, case intake hub, and live stage UX (bec8e4d)

## v0.7.41 (2026-12-24)

### Highlights
- **Multi-Agent Memory, Subprocess & FD Eviction (`internal/session`, `internal/changes`, `internal/gitx`, `internal/chromeuse`, `internal/daemon`)**:
  - Fixed `HydrateImported` bypassing `EagerStartupTranscripts` lazy loading so inactive imported sessions no longer pin full transcripts in RAM at startup.
  - Tightened active agent subprocess limits (`defaultMaxActiveSubprocesses: 12 -> 5`, `defaultIdleTimeout: 20m -> 5m`) and closed session log file descriptors in `actor.dropSession()` to prevent idle CLI process and FD accumulation.
  - Bounded `changes.Source.entries` with LRU eviction (cap 24 + `Forget`), capped `gitx` untracked/unstaged patches at `maxPatch` with `strings.Clone`, closed `net.Conn` in `chromeuse` CDP/bridge read loops with ref-counted target locks, and shrank daemon `defaultEventRingSize` (`512 -> 64`) while clearing on close.
- **Driver Payload Clipping & Process-Group Cleanup (`internal/antigravity`, `internal/claude`, `internal/codex`, `internal/cliagent`, `internal/proc`)**:
  - Added 64 KiB UTF-8-safe clipping for Antigravity live/history tool outputs & diffs and Claude imported tool results/thinking, cleared per-turn `tools`/`subagentCalls` maps, replaced backing-array-pinning reslices with `slices.Clone`, zeroed popped Claude queue slots, and added a 10m staleness guard + `parentCache` cleanup in the Antigravity subagent poller.
  - Updated `proc.Process.Stop` to always terminate surviving process groups and close stdout even after the direct child exits, wired `codex`/`antigravity` watch paths and `cliagent` normal exit to stop process groups, capped `codex.Driver.skillsByCwd` (32), and pruned dead tracked helpers.
- **UI Cache, Bitmap & Modal Lifecycle Cleanup (`internal/view`)**:
  - Capped and pruned `fileIndex` (16), `fileTree.dirCache` (64) & `expanded`, `checks.discovered` (16), `scriptCache` (16), `codePreviewDrafts` (16), and `wfCanvas.runs` (100) plus per-run state maps.
  - Released `chromePreview` `*ui.Bitmap` on PiP close and pruned stale sessions on `Refresh()`, cancelled orphaned/window-close checks, pruned leaked per-session/rowKey maps on `Refresh()` and archive deletion, and cleared `artifactPreview.content`, `pastePreview.text`, and `diffPatchLast*` on modal close.

### Commits
- perf(session,drivers,view): fix multi-agent memory, FD, goroutine, and cache leaks (45b86cb)

## v0.7.40 (2026-12-24)

### Highlights
- **Remove Default Child-Task Timeout (`internal/orchestrator/orchestrator.go`, `budget.go`)**:
  - Disabled the hardcoded 2-hour `MaxTreeTime` auto-stop on delegated child-agent trees by default (`Options.MaxTreeTime <= 0` means unlimited), letting long-running child tasks complete naturally while preserving manual Stop / `cancel_agent` cancellation at any time.
- **Cancellable, Unlimited-Duration CLI Upgrades & Homebrew Codex PATH Fix (`internal/view/settings_tools_upgrade.go`, `settings_agents.go`, `settings_model.go`)**:
  - Removed the hardcoded 3-minute `cliUpgradeTimeout` that killed large (~340 MB) native Claude Code downloads mid-flight, and added an inline **Cancel** (`取消`) button next to `Upgrading…` to stop any in-progress upgrade cleanly without error toasts.
  - Enriched upgrade subprocess `PATH` with `proc.FallbackPath` (including `/opt/homebrew/bin`, `/usr/local/bin`, `~/.local/bin`, and the CLI's own directory) and resolved `brew` via `proc.LookPath`, fixing `Codex 升级失败: Error: No such file or directory (os error 2)` when launching from the macOS `.app` bundle and preserving Homebrew's real error instead of masking it behind `codex update`.

### Commits
- fix(orchestrator,view): remove child-task and CLI upgrade timeouts, add upgrade cancel, and fix Homebrew Codex upgrade PATH (b8c94f4)

## v0.7.39 (2026-12-22)

- fix(todos): deduplicate Slack drafts by Jira/issue key and message similarity (#12 by @zhuiyiccc)
- fix(todos): deduplicate Slack drafts by Jira/issue key and message similarity (6fce5e0)

## v0.7.38 (2026-12-22)

- feat(todos): exclude connected Slack App/bot messages by default with toggle in Slack settings (#11 by @zhuiyiccc)
- fix(gitx,changes,workflow): serialize per-repo git worktree mutations and drain background change readers (cf84263)
- fix(workflow): wait for in-flight background worktree & node ops in Engine.Close (9beee0c)
- feat(todos): exclude connected Slack App/bot messages by default with toggle in Slack settings (9ac753e)

## v0.7.37 (2026-12-18)

- feat(todos): add Slack channel category grouping/filtering and lossless todo merging (#10 by @zhuiyiccc)
- feat(todos): add Slack channel category grouping/filtering and lossless todo merging (5d715ab)

## v0.7.36 (2026-12-18)

- ci(release): write gh api/release JSON to temp files to avoid Linux 128 KiB env limit (#9 by @zhuiyiccc)
- ci(release): write gh api/release JSON to temp files to avoid Linux 128 KiB env limit (a5883a4)
- fix(todos): sync new @mentions and follow-up replies inside existing Slack threads (cbf406a)
- fix(todos): fallback gracefully when dispatching worktree sessions in non-git folders (92d0276)
- test(view,ci): increase Todos UI test viewport height to avoid Linux toast overlap and run todos tests on Windows CI (f910097)
- feat(todos,desktop,view): sync personal Slack DMs without @mentions and self-sent todo memos (4550e9d)
- feat(todos,view,desktop): add link-based todo creation, AI-first UX, workflow/squad dispatch, and due reminders (c4f07ad)

## v0.7.35 (2026-12-17)

- ci(release): allow repository collaborators to trigger auto-release on PR merge (#7 by @zhuiyiccc)
- ci(release): allow repository collaborators to trigger auto-release on PR merge (ed45489)
- fix(todos,view): decouple linked session chip from todo status and persist status edits (127f191)

## v0.7.34 (2026-12-16)

- feat(todos,view,desktop): add workbench Todos with Claude Slack MCP sync (#5 by @zhuiyiccc)
- fix(antigravity): prevent stale BackgroundTasks snapshot from overwriting newer poller completion (98e911f)
- fix(desktop,workflow): drain terminal Slack sync outcome before EOF and stabilize parallel worktree conflict test (555adfa)
- feat(todos,view,desktop): add workbench Todos with Claude Slack MCP sync (1ed9b72)
- ci: avoid macOS runner contention on release pushes and allow manual runner fallback (7daeb73)

## v0.7.33 (2026-12-14)

### Highlights
- **Codex Guardian Auto-Approval Notice Cleanup (`internal/codex/thread_events.go`, `internal/session/events.go`, `internal/view/chat.go`)**:
  - Silently suppresses routine Codex Guardian approval audit notifications (`Automatic approval review approved...` / `Approved using a current low-risk async score...`) instead of surfacing them as red `agent 报错` rows, and hides legacy persisted rows of the same pattern in existing transcripts.
  - Introduces `agent.Notice.Warning` + `agent.NoteWarning` so genuine non-fatal `warning` and `guardianWarning` notifications render with an amber warning badge (`提示` / `Note`) rather than an error badge.
- **Inline Chat & Artifact Markdown Local Images + Cross-Project Image Links (`internal/view/file_links.go`, `transcript_items.go`, `artifact_preview.go`)**:
  - Wires a goroutine-safe `LoadImage` callback into chat replies and artifact preview Markdown views so `![alt](/path/to/image.png)` renders inline instead of falling back to a gray alt-text pill.
  - Safely resolves local images across the active session workspace (`cwd`), registered Agent Desk project roots (for sibling-repo screenshots), and allowlisted brain/artifact roots via `previewPath` + `O_NOFOLLOW` confinement, while opening clicked workspace/cross-project image links directly in the native image lightbox (`Cmd+Click` opens externally) and continuing to block out-of-workspace paths and symlink escapes.

### Commits
- fix(codex,view): suppress routine Guardian approval errors and render local Markdown images (716f1f8)

## v0.7.32 (2026-12-14)

### Highlights
- **Codex `visualize` Prototype Cards & PUA Directive Sanitization (`internal/view/transcript_items.go`, `web_preview.go`, `reply_tools.go`, `memory_modal.go`)**:
  - Parses Codex `\ue200visualize\ue202{"path":"...","mode":"wide"}\ue201` blocks into interactive preview cards that open directly in the built-in `WKWebView` previewer (and filters XML/SVG namespace URLs such as `http://www.w3.org/2000/svg` from tool link pills).
  - Hardens OpenAI PUA directive handling to suppress non-`visualize` markers (`cite`, `filecite`, `entity`, `navlist`) and incomplete streaming tokens, preserve literal directives inside fenced code blocks, and strip control markers from copy, quote, translate, and knowledge-base distillation.
- **Codex v2 Protocol Compatibility (`internal/codex/`)**:
  - Completes `webSearch` (`action` + `results`), `mcpToolCall` (`arguments` title summary, MCP `content` unwrapping, `[image]` base64 placeholder), `dynamicToolCall` (`namespace` + `contentItems`), and v2 `ThreadItem` variants (`imageView`, `imageGeneration`, `enteredReviewMode`, `exitedReviewMode`, `functionCallOutput`, `sleep`).
  - Adds support for external history media/mention/skill inputs, `item/fileChange/patchUpdated`, `item/mcpToolCall/progress`, `model/rerouted`, `warning`/`guardianWarning`, `thread/closed`, `thread/status/changed` (`systemError`), `ApprovalFileChange` `grantRoot`/diff preservation, and non-blocking `request_user_input_async` (`isBlocking: false`).
- **Claude Code Protocol & History Compatibility (`internal/claude/`, `internal/quota/quota.go`)**:
  - Deduplicates token usage by `message.id` across multi-block JSONL records, preserves forked `ProviderID` after pre-init `SetModel`, keeps `Allow` intact on large `ExitPlanMode` (>16 KiB) and `MultiEdit` approvals, and supports live `"max"` effort plus `onRateLimits` top-level fallbacks.
  - Filters synthetic/compact/API-error records and `<system-reminder>` tags, honors `custom-title`/`ai-title` and 1M context window inference, improves subagent model priority, parses `ToolSearch` `tool_reference` results, and makes `TaskCreate` IDs monotonic across deletions.
- **Antigravity, Generic ACP & CLI Agent Fixes (`internal/antigravity/`, `internal/quota/antigravity.go`, `internal/cliagent/`, `internal/session/import.go`)**:
  - Prevents omitted `remaining_fraction` in `agy usage --json` from misreporting `100%` used; formats ACP `diff` content blocks as unified diffs with `content` fallback; cancels pending `session/request_permission` requests on `Interrupt()`.
  - Fixes sparse `tool_call_update` handling for `update_steps`/`update_plan` (and `"Run update_steps"` backfill), prevents `LazyACPDriver` eager spawning and Antigravity skill leakage into third-party ACP drivers, handles `config_option_update`, preserves both errors on `Resume` failure, and switches `cliagent` to newest-first history budgeting + unbounded-line `bufio.Reader`.
- **Transcript Link Security & User Bubble Cleanup (`internal/view/chat.go`, `artifact_preview.go`, `file_links.go`)**:
  - Opens allowlisted Antigravity brain `file://` image links directly in the native image lightbox while blocking out-of-workspace `file://` and missing relative links from falling through to Web Preview.
  - Formats persisted `<send_user_message_question_reply>` and `<pasted_content>` tags cleanly and strips `<system-reminder>` in user chat bubbles.

### Commits
- feat(agents,view): add Codex visualize card and fix multi-agent protocol compatibility (006003a)

## v0.7.31 (2026-12-14)

### Highlights
- **Codex Computer Use Auto-Close & Detached `node_repl` Cleanup (`internal/codex/server.go`, `cua_cleanup.go`, `cua_cleanup_unix.go`)**:
  - Automatically triggers `SkyComputerUseClient turn-ended` (when `Codex Computer Use.app` is running, deduplicated per thread/turn) on completed, interrupted, or failed Codex turns as well as mid-turn thread closes and server shutdowns so Codex Computer Use releases control instead of staying open indefinitely.
  - Tracks and cleanly terminates detached `node_repl` / `codex-code-mode-host` helper processes spawned in their own process groups by Agent Desk's `codex app-server` when all threads close or when the server exits, strictly scoping to the owned `serverPID` tree so unrelated ChatGPT.app processes are never touched.
- **Anti-Mis-Send Multi-Agent UX — L1/L2/L3 (`internal/view/composer_context.go`, `composer.go`, `chat.go`, `split.go`)**:
  - Added deterministic per-project color pills across the chat header, split header, and composer target identity strip (`[● project] · session · provider`), dynamic target-aware composer placeholder, project-tinted composer borders when drafting or attaching files, explicit `Sending to {project}` badge on attached screenshots/files, and active-pane border highlighting in Split View.
  - Added one-click **Move draft** (`转到其他对话`) on the composer bar to transfer draft text, collapsed pasted blocks, and attached screenshots/files into another session (prioritizing the open split partner and recent sessions).
  - Added one-click **Retract & move to another chat** (`撤回并转到其他对话` / `转到其他对话`) on sent user message bubbles (including image-only messages) to interrupt an active mistakenly triggered turn and move the text + attachments straight into the intended session's composer.

### Commits
- feat(codex,view): auto-close Codex Computer Use on turn end/exit and add anti-mis-send session target UX (a1f48f3)

## v0.7.30 (2026-12-14)

### Highlights
- **Mid-Turn Codex Async Question Cards & Background Alerts (`internal/view/question_card.go`, `internal/alerts/alerts.go`)**:
  - Updated `latestAsyncQuestions` so structured non-blocking questions (such as Codex `request_user_input_async`) pop up immediately above the composer while the session is still running (`StatusWorking`) and stay visible across subsequent tool calls and commentary updates until answered (steering Codex mid-turn via `turn/steer`) or dismissed, while keeping plain-Markdown trailing choice detection idle-only.
  - Added background alert detection for newly arrived mid-turn structured async questions while ignoring idle/historical reloads.

### Commits
- fix(view,alerts): surface mid-turn Codex async question cards while working (a968bfc)

## v0.7.29 (2026-12-14)

### Highlights
- **Claude CLI 2.1.340+ Quota Parsing Fix (`internal/quota/claude.go`)**:
  - Updated `claude /usage` line parsing (`claudeUsageLineRe` + `extractClaudeReset`) to handle intermediate elapsed-time segments inserted by newer Claude Code releases (such as `· 1h 29m of 5h` and `· day 7 of 7`) as well as hyphenated timezone names and trailing segments, restoring 5-hour session and weekly all-models quota readings.

### Commits
- fix(quota): parse Claude CLI /usage lines with elapsed-time segments (2f8ada6)

## v0.7.28 (2026-12-11)

- feat(claude): enable Claude in Chrome by default with settings toggle (#4 by @zhuiyiccc)
- fix(claude,desktop,view): address PR #4 review feedback on Chrome flag (e3f98e0)
- feat(claude): enable Claude in Chrome by default with settings toggle (944cbc5)

## v0.7.27 (2026-12-11)

### Highlights
- **Claude Built-In Live Task Progress Checklist (`internal/mcpserver/plan_tools.go`, `internal/claude/driver.go`, `internal/claude/external.go`)**:
  - Exposed Agent Desk's built-in `update_plan` MCP tool for Claude sessions (`PlanToolEnabled` in `internal/desktop/wiring.go`) and guided Claude via `--append-system-prompt` so multi-step tasks render live step checklists in `steps_card.go`.
  - Auto-approved Agent Desk's own `mcp__<MCPName>__update_plan` silently in all permission modes (Ask / Edit / Auto / Plan), added `clear: true` support, and kept `update_plan` hidden as a meta-tool in the transcript.
- **Unified Computer Use (`computer_*`) Policy Auto-Approval & Grouped `AllowForSession` (`internal/claude`, `internal/codex`, `internal/antigravity`)**:
  - Auto-approved Agent Desk's own `computer_*` tools (already governed by the Computer Use app Bundle ID allow/deny policy and HUD emergency stop) and built-in read-only tools in **Edit** and **Auto** modes across Claude, Codex, and Antigravity, while continuing to ask in **Ask** / **Plan** modes and never auto-trusting third-party MCP servers.
  - Added grouped `AllowForSession` caching (`agent_desk:computer`, `agent_desk:chrome:*`) for Claude and Codex (clearing session allowances on permission downgrade), and fixed Antigravity MCP tool identity resolution when `call_mcp_tool` omits `ServerName` in `RawInput`.

### Commits
- feat(claude,mcp,approvals): add Claude update_plan checklist and unified Computer Use policy approvals (d284d96)

## v0.7.26 (2026-12-11)

### Highlights
- **macOS Menu Bar Tray Flyout Flicker & Freeze Fix (`internal/desktop/tray.go`, `internal/view/tray_flyout.go`)**:
  - Switched the menu bar flyout from `NSPopover` (`Popover: true`) to a native non-activating translucent flyout panel (`VibrancyPopover` + `12pt` continuous corners + native shadow), eliminating macOS 26 Space-switching flicker and transient popover re-anchor races.
  - Deferred all flyout actions (`OpenWindow`, `OpenSession`, `NewSession`, `Quit`) onto the next main-loop turn so `fly.Close()` never tears down the active Metal surface mid-frame, added a `150ms` coalescing throttle + title deduplication on streaming desk updates, added a `180ms` toggle bounce guard, and read cached `m.sessions` directly in the flyout footer.
- **Archived Preview, Lazy Session Loading, Task Workflows & Remote Human Gates (`abbb937`)**:
  - Added read-only archived session preview, lazy transcript loading for inactive sessions, per-node workflow model/profile selection, PR creation & handoff improvements, task-board workflow integration, and remote companion workflow human-gate approvals.

### Commits
- fix(tray): replace macOS NSPopover with non-activating flyout panel and throttle updates (eddf62b)
- feat: archived preview, workflow model/PR/handoff, lazy loading, task workflows, and remote gates (abbb937)

## v0.7.25 (2026-12-11)

- feat(workflow,view): flag updated templates on historical runs and sync on rerun (#3 by @zhuiyiccc)
- test(desktop): wait for prompt dispatch before emitting TurnEnded (e9f526b)
- test(workflow): synchronize parallel branch startup in worktree conflict test (962b990)
- fix(workflow,view,config): address PR #3 review feedback on template sync (3d754b0)
- feat(workflow,view): flag updated templates on historical runs and sync on rerun (ba6a942)
- fix(logx,workflow): close log file before rename on Windows and avoid auto-archive race in quota test (907c55a)

## v0.7.24 (2026-12-10)

### Highlights
- **Chat Header Inline Pencil Rename Button (`internal/view/archive.go`, `model.go`)**:
  - Added a lightweight pencil edit button beside the chat header title (alongside existing double-click editing), opening an auto-focused inline input with Enter to save, Escape to cancel, and compact Save/Cancel icon controls.
- **Cross-OS & Concurrency Fixes (`internal/workflow/engine.go`, `internal/app/worktrees.go`, `internal/config/automations.go`)**:
  - Fixed a race in `workflow.Engine.RenameRun` where renaming a run immediately after `Wait()` could be dropped if `publishAndMaybeClose` evicted the run concurrently.
  - Fixed Windows path separator matching in `app.inside` (worktree-to-session association) and Windows non-directory parent detection in `config.Automations.reloadLocked`.
- **Release & CI Stability (`.github/workflows/release.yml`, cross-platform test portability)**:
  - Fixed Linux release packaging `SIGPIPE` under `set -o pipefail` when verifying the bundled `extensions/chrome-bridge/manifest.json` inside `.tar.gz` artifacts, and resolved Linux/Windows CI test portability issues.

### Commits
- fix(view,workflow,ci): add header pencil rename button and fix Linux release pipefail & cross-OS bugs (8a6c9b7)

## v0.7.23 (2026-12-10)

### Highlights
- **Security & Permission Depth Hardening (`internal/workflow`, `internal/mcpserver`, `internal/antigravity`, `internal/codex`, `internal/chromeuse`, `internal/computeruse`, `internal/remote`, `internal/desktop`)**:
  - Enforced `PermissionCeiling` and `DisallowShell` for MCP-triggered workflows (preventing non-`Auto` agents from running arbitrary `NodeShell` commands via workspace workflows), and closed cross-session `get_workflow_status` IDOR via `WorkflowStatusForCaller`.
  - Added loopback `Host` header validation to `mcpserver` against DNS rebinding and blocked `memory_save` / `shared_kv_set` while in `PlanMode`.
  - Hardened Antigravity MCP tool identity resolution, split read-only vs mutating permission scopes, cleared `sessionAllowed` on permission downgrade, surfaced redacted argument summaries in approvals, capped inline image reads, and prevented Codex `allowedTools` bypass in `PlanMode`.
  - Made ChromeUse `checkCurrentTabOrigin` fail closed, rolled back rejected `SelectTab` bindings, normalized host trailing dots / default ports, strictly parsed `isLoopbackWS`, enforced `32 MiB` fragmented WebSocket frame limits, checked Computer Use emergency stop on read-only tools, blocked `-` flag injection in MCP OAuth, stripped plaintext `?token=` from outbound webhooks, and routed CLI/daemon logs through `logx.NewHandler`.
- **Per-Frame UI Rendering Performance Optimizations (`internal/view`)**:
  - Skipped `paletteModal` item rebuilding and transcript scanning while closed (preserving exit animation), cached `detectEditor` filesystem probes (30s TTL) and allowlisted `.md` artifact path resolution (3s TTL), eliminated O(N²) `sidebarItems` subtree cloning with an O(N) busy-tree index and zero-copy slicing, and added a 24-entry LRU render cache for `diffModal` syntax highlighting and intraline diffs.
- **Cross-Platform Packaging, Full CI Coverage & Core Cleanup (`.github/workflows`, `internal/desktop`, `internal/buildinfo`, `internal/store`, `internal/orchestrator`, `internal/gitx`)**:
  - Bundled `extensions/chrome-bridge/` into macOS `.app`, Linux `.tar.gz`/`.deb`/`.rpm`, and Windows `.zip`/installer releases and expanded `chrome_extension.go` discovery paths so "Open Extension Directory" works out of the box in release builds.
  - Added pre-flight install directory writability checks (`ErrReadOnlyInstall`) for self-update on read-only Linux package installs, expanded CI & release workflows to test all non-view packages with `-race`, hardened `WriteFileAtomic` temp cleanup, added `Orchestrator.Close()` timer teardown on shutdown, and added automatic Git checkpoint ref pruning (`PruneCheckpoints`).

### Commits
- feat(security,perf,ci): Wave 3 security hardening, UI per-frame perf, extension packaging & CI coverage (7eccef5)

## v0.7.22 (2026-12-10)

### Highlights
- **Federated External Codex & Claude Scheduled Tasks (`internal/view/automations_external.go`, `settings_automation.go`)**:
  - Automatically discovers native Codex (`~/.codex/automations/*/automation.toml` + rollout JSONL) and Claude (`scheduled-tasks.json` + `SKILL.md` + `projects/*/*.jsonl`) scheduled jobs, shows their external execution history in-app, and supports 1-click import and re-sync into Agent Desk automations.
- **Persistent Sidebar Attention Triage, Grouped Archives & Workflow Worker Auto-Archiving (`internal/view/sidebar_attention.go`, `settings_archived.go`, `internal/workflow/engine.go`)**:
  - Persists per-session seen timestamps, user-flagged "Follow up" sessions, and dismissed attention signals across restarts, adds inline per-project archived session drawers and searchable/grouped Archive management in Settings, propagates `WorkflowRunID`/`WorkflowNodeID` to delegated children, and auto-archives internal workflow worker sessions when runs finish, stop, or are deleted/cleared.
- **Wave 1 Security & P0 Reliability Hardening**:
  - Hardened MCP automation file import (`file_path` symlink confinement, regular-file & size limits, caller workspace scoping, permission ceiling, and human-gate approval guard), fixed automation circuit breaker & `ReuseSession` watcher races, fixed half-hour timezone cron scheduling, hardened `RRuleToCron`/`parseSimpleTOML` and external log scanning.
  - Eliminated DOM XSS in Mobile Remote Companion (`internal/remote/ui.go`) with delegated `data-*` handlers, per-request CSP nonce, and `nosniff`; persisted `WorkflowRunID`/`WorkflowNodeID` in `store/sessions.go`; upgraded `buildinfo` self-update verification to fail-closed SHA-256 + macOS `codesign --verify --deep --strict` + exact-arch asset matching; hardened Antigravity subagent polling and modal main-thread dispatch.
- **Wave 2 Threading, Workflow Engine, Gitx & Subprocess Reliability**:
  - Enforced MyGo main-thread dispatch across settings/companion/MCP/Git tree/code search/workflow subscribers, capped `mainRelay.pending`, synchronized `desktop.shell.win` via `atomic.Pointer`, fixed Quick Ask closed-window wedge, added modal/window-close cancellation, and pruned stale per-session terminals/maps in `Model.Refresh`.
  - Added monotonic `rev` ordering to `workflow.Engine.publish`, transactional clone-before-swap in `RunStore`, shell process-group cleanup & bounded 256 KiB output, per-node worktree conflict handling (`NodeFailed`) with clean loop retries and orphan cleanup, serialized `MergeRun`/`RerunFromNode`, and hardened `gitx` checkpoint/revert/staging commands.
  - Prevented orphaned Codex/Antigravity server processes on JSON-RPC drop, added 30s `WriteTimeout` to shared `jsonrpc.Conn`, reaped Chrome processes, guarded `proc.Stop` against recycled PIDs, and fixed `session` archive/import/fork/compact races and `orchestrator` pending report delivery + transient flush retries.

### Commits
- feat(sidebar,workflow): persistent attention/follow-up triage, grouped archives & workflow worker auto-archiving (843dd22)
- fix(runtime,workflow,ui): Wave 2 threading, workflow engine, gitx & subprocess reliability fixes (10fbd82)
- feat(automations,security): federated Codex/Claude sync & Wave 1 P0 security/reliability fixes (d5a8a4b)

## v0.7.21 (2026-12-10)

- feat(automations): default auto permission, run history, session reuse, hot-reload & MCP import (4832788)
- fix(antigravity): resolve subagent transcript paths from parent log and poll completion (e6339f1)

## v0.7.20 (2026-12-09)

- fix(sidebar): compact footer into single row and remove duplicate settings icon (ed3715e)

## v0.7.19 (2026-12-09)

- fix(buildinfo): fall back to github.com web redirect and SHA256SUMS on API 403/429 (6ff54df)

## v0.7.18 (2026-12-09)

- ci: fix PR auto-release lookup lag and trim CR/LF on macOS signing secret (315c410)
- fix(workflow,view,cli,mcp): address PR review feedback on stage rerun (a354b8d)
- feat(workflow,view,cli,mcp): support in-place workflow rerun from any stage (a4265b9)

## v0.7.17 (2026-12-09)

- feat(mcp): auto-open OAuth browser from CLI stream and display live OAuth status (2952c15)
- feat(sidebar): add cross-project Recent view with project tags and freshness cues (6834dd9)
- fix(antigravity): parse ACP Title/RawInput for MCP auto-allow and session scoping (7ec106a)
- ci(macos): add fixed code signing scripts and release workflow support (09d49df)

## v0.7.16 (2026-12-09)

### Highlights
- **Built-In Rich File Preview for Markdown, SVG, Images, and CSV/TSV (#1 by @zhuiyiccc)**:
  - Upgraded the in-app file previewer (`internal/view/code_preview*.go`, `file_links.go`, `file_tree.go`, `rules_modal.go`, `skills_modal.go`) with native rich rendering for Markdown documents, SVG graphics, raster images, and tabular CSV/TSV files, alongside full source toggle and localized UI labels.
- **Public-Repo-Compatible PR Merge Auto-Release Workflow (`.github/workflows/auto-release-pr.yml`)**:
  - Switched `Auto Release on PR Merge` from `pull_request_target` (which GitHub restricts by default on public repositories) to `push` on `main`, resolving the merged PR via the GitHub API and keeping owner-merge verification, `skip-release`/`no-release` label checks, and idempotent tag reuse intact.

### Commits
- ci(release): trigger auto-release-pr on push to main instead of pull_request_target (1a6c35c)
- fix(view): address PR review feedback on file preview (63feb8b)
- feat(view,locales): add built-in preview for Markdown, SVG, image, and CSV/TSV files (68cf333)

## v0.7.15 (2026-12-09)

### Highlights
- **Sharper Knowledge Base Auto-Capture & Upgraded AI Polish (`internal/desktop/pitfall_detector.go`, `memory_polish.go`)**:
  - Filtered out MCP control-plane/CI-polling/browser/agent-orchestration tools (`mcp_*`, `github_ci_*`, `chrome_*`, `computer_*`, `gh`, `curl`, `git push|pull|fetch`) and transient infrastructure errors (`still in progress`, `dial tcp`, `i/o timeout`, `rate limit`, `index.lock`, `operation not permitted`) so non-code noise no longer creates false `auto:fail-fix` drafts.
  - Tightened `detectUserCorrection` to ignore ephemeral/one-off requests, pasted code blocks, and URLs, and fixed `extractResolutionSummary` / `buildFailFixTitle` to strip markdown bold/links cleanly without dangling `**`, prefer causal root-cause lines over status chatter, and include failing test names in titles.
  - Upgraded `memory_polish.go` with a high-signal L0/L1 prompt-budgeted distillation prompt (forbidding tool calls, stripping commit SHAs / CI run IDs / temp paths) and structured JSON parsing with normalized `tags` and safe repo-relative `paths`.
- **Specific-Session & Single-Reply Knowledge Base Distillation (`internal/view/memory_modal.go`, `transcript_items.go`)**:
  - Upgraded the Knowledge Base modal's distill button into a split control with a **Distill from specific session (`▾`)** dropdown listing project and recent sessions, powered by structured JSON distillation (prefilling title, category, content, `paths`, and `tags` with rune-safe truncation and project env forwarding), and fixed right-edge button clipping in the modal toolbar.
  - Added a 1-click **Distill to Knowledge Base** (`Brain`) icon to every assistant reply's action bar to distill the exact turn into the KB form.
- **In-Place Workflow Retry Without Duplicate Runs (`internal/workflow/engine.go`, `internal/view/workflow_runs.go`)**:
  - Changed `Engine.RetryFromFailed` to resume failed/stopped workflow runs **in-place on the original `RunRecord` ID** (preserving completed `NodeDone` steps, `StartedAt`, custom title, and worktree without spawning duplicate rows in the Runs list).
  - Updated `internal/view/workflow_runs.go` to auto-switch out of the `Finished` filter on retry, key live node log scroll/items by `SessionID` / `Attempts` so new attempt logs stream cleanly, clear stale per-node UI caches on reset nodes, and re-engage Live Flow auto-follow.

### Commits
- feat(memory,workflow,view): refine KB auto-capture & AI polish, add specific-session & reply distillation, and resume workflows in-place (ed817aa)

## v0.7.14 (2026-12-08)

### Highlights
- **Codex v2 `agentMessage.questions` & Markdown Multiple-Choice Clickable Cards (`internal/agent/session.go`, `internal/store/log.go`, `internal/codex/items.go`, `internal/view/question_card.go`, `chat.go`, `split.go`)**:
  - Added `Questions []Question` persistence on `agent.Item` and decoded Codex app-server v2 `AgentMessageThreadItem.questions` (`AsyncUserInputQuestion`) for both live turns and external session imports.
  - Added `asyncQuestionCard` above the composer in main chat and split view to render clickable option cards (with custom "Other" input, Submit, and Dismiss) for both structured `agentMessage.questions` and conservative trailing Markdown question + bullet option lists, sending the chosen answer directly back into the session.
- **Context-Aware Prompt Prediction for Codex (`internal/desktop/suggest.go`, `internal/view/suggestion.go`)**:
  - Wired Codex's own ephemeral, read-only one-shot predictor (`codex exec --ephemeral --sandbox read-only --skip-git-repo-check --ignore-rules --color never -c model_reasoning_effort="low"`) so Codex sessions predict follow-up prompts from recent conversation turns (including structured follow-up questions) instead of always falling back to git diff templates.
  - Reinforced the suggestion prompt with a strict no-tool/no-shell instruction so read-only prediction runs return quickly in a single turn.

### Commits
- feat(codex,view,desktop): render Codex v2 async questions as clickable cards and enable context-aware Codex prompt prediction (a2ad5c6)

## v0.7.13 (2026-12-08)

### Highlights
- **Automatic `workflows.json` Hot-Reload & Canvas Save Conflict Guard (`internal/config/workflows.go`, `internal/view/workflow_canvas*.go`)**:
  - `config.Workflows` now automatically detects external edits to `~/.agent-desk/workflows.json` (by file `ModTime`, `Size`, and SHA-256 digest) and hot-reloads on `List()`, `Catalog()`, `Save()`, and `Delete()` without restarting Agent Desk — ensuring MCP `run_workflow`, the Launch modal, and template pickers always use the latest definition on disk.
  - Added deterministic `WorkflowGraphFingerprint` and optimistic concurrency `SaveChecked(g, expectedDiskFingerprint)` returning `ErrWorkflowConflict`: when the 2D canvas has no local edits it auto-syncs external disk updates in-place; when local unsaved edits conflict with an external update, saving is safely blocked with an actionable warning banner (**Reload from disk** / **Save as copy**).
  - Increased project-tracked workflow file size limit (`LoadProjectWorkflows`) from 128 KB to 512 KB for large multi-stage graphs.
- **MCP `cancel_workflow` Tool & Human Gate Safety Enforcement (`internal/mcpserver/workspace_tools.go`, `internal/desktop/mcp_control_plane.go`)**:
  - Added the `cancel_workflow` MCP tool scoped strictly to the calling session tree (`rootSessionID`), allowing agents to cleanly stop workflow runs they launched via `run_workflow` while refusing cross-session cancellation.
  - Fixed a high-risk safety issue where MCP `run_workflow` hardcoded `AutoApproveGates: true`: MCP-triggered workflows now enforce `AutoApproveGates: false` so human approval gate nodes (e.g. deployment confirmation gates) always pause at `waiting_gate` for human approval in the UI.
- **Live Animated 2D DAG Flow Canvas in Workflow Runs (`internal/view/workflow_run_graph.go`, `workflow_runs.go`)**:
  - Replaced the flat horizontal pill strip in the Run detail view with an embedded interactive **Live Flow** 2D DAG viewport featuring animated dashed Bezier edges, glowing traveling energy packets, pulsing auras around active/waiting nodes, drag-to-pan, auto-follow on active steps, **Focus active** / **Reset view** / **Expand** controls, and 1-click node log inspection.
  - Promoted pending human Gate approval cards to the top action area of the Run detail view so users can immediately review and approve gates in large multi-node graphs without scrolling.

### Commits
- fix(workflow,mcp,view): hot-reload workflows.json with save conflict guard, add cancel_workflow, enforce MCP gate pauses, and restore live animated DAG flow (7be72c1)

## v0.7.12 (2026-12-08)

### Highlights
- **1-Click Workflow Run Diff Preview & Merge to Main (`internal/gitx/worktrees.go`, `internal/workflow/engine.go`, `internal/view/workflow_run_diff.go`, `workflow_runs.go`)**:
  - Added `Worktrees.Changes`, `Engine.RunChanges`, and `Engine.MergeRun` (persisting `WorktreeBase`, `WorktreeMerged`, and `WorktreeMergeFiles` on `RunRecord`) so finished workflow runs executed in isolated git worktrees can be reviewed and merged cleanly back into the main checkout (`rec.Cwd`).
  - Built a wide 2-pane **Run Diff Modal** with changed file list (`+N/-M`), syntax-highlighted + intraline unified diff, refresh action, and 1-click **Merge to Main**, plus direct **View Diff**, **Merge to Main**, and **Merged to Main** controls in the Run detail header.
- **Lightweight "Run Workflow" Launch Modal (`internal/view/workflow_launch_modal.go`, `workflow_runs.go`)**:
  - Clicking **Run Template** from the Runs view now opens a focused launch dialog with template selection (showing node count & description), project folder picker/input, optional short requirement title, task prompt, isolated worktree toggle, and an **Edit Template** shortcut — letting users spin up concurrent workflow runs without entering the 2D canvas editor.
- **Sidebar Active Section Workflow Progress Rows (`internal/view/sidebar_active.go`)**:
  - Surfaced active and waiting workflow runs directly inside the collapsible top **Active** section of the sidebar, displaying each run's requirement title, `done/total` step count, 2px progress bar, waiting/running status indicator, hover stop button, and 1-click navigation straight to the Run detail view.

### Commits
- feat(workflow,view): add run worktree diff/merge, launch modal, and sidebar active progress (8af7390)

## v0.7.11 (2026-12-08)

### Highlights
- **Smart Workflow Run Titles & Inline Rename (`internal/workflow/types.go`, `engine.go`, `internal/view/workflow_runs.go`)**:
  - Added a dedicated `Title` field and `DisplayTitle()` helper to `workflow.RunRecord` powered by `session.InitialTitle`, automatically distilling ticket keys and concise requirement titles (e.g. `POS-60536 · ...`) instead of raw URLs or repeating the template name across concurrent runs.
  - Inverted the visual hierarchy in both the Runs list cards and Run detail header so each run's **requirement title** is the bold headline, with the workflow template, start timestamp, elapsed duration, project folder, and worktree indicator shown cleanly underneath; added inline renaming (`Engine.RenameRun`, persisted across restarts and inherited by `RetryFromFailed`).
- **Workflow Runs Search & Template Filter (`internal/view/workflow_runs.go`)**:
  - Added a live search bar (matching requirement title, task body, template name, project folder, worktree branch, or run ID) and a **Filter by Template** dropdown with per-template run counts plus a 1-click **Reset filters** action.

### Commits
- feat(workflow,view): add smart run titles, inline rename, search, and template filtering for workflow runs (dcd9402)

## v0.7.10 (2026-12-08)

### Highlights
- **Per-Node Isolated Worktrees Under Run Worktrees & Automatic Downstream Merge (`internal/workflow/engine.go`, `types.go`, `internal/view/workflow_runs.go`)**:
  - Lifted the `!r.runHasWorktree` restriction so parallel write nodes with `node.Worktree: true` now execute in their own isolated git worktrees even when a workflow-level Worktree is active, inheriting uncommitted upstream edits via `gitx.Worktrees.CarryDirty` while keeping each branch's diff strictly incremental.
  - Serialized per-node worktree creation and completion merges (`activeRun.wtMu`) so finished parallel branches automatically merge back into the shared run worktree before unlocking downstream nodes, while cleanly surfacing conflict metadata, branch/path details, and conflict diffs into `{{upstream}}` when two parallel branches collide on the same lines.
  - Added real-time **Merged (N files)** / **Merge conflict** tags on workflow step cards in the Runs progress view.
- **Dirty Worktree Force Cleanup on Run History Deletion (`internal/gitx/gitx.go`, `worktrees.go`, `internal/workflow/engine.go`)**:
  - Added `Worktrees.ForceRemove` (strictly scoped to Agent Desk's managed worktree root) so deleting or clearing finished workflow runs reliably removes both per-node and run-level worktrees even when they hold uncommitted edits or untracked files, while preserving shared worktrees still referenced by other runs.

### Commits
- feat(workflow): support per-node isolated worktrees under run worktrees with auto-merge and force cleanup (9103e52)

## v0.7.9 (2026-12-08)

### Highlights
- **Automatic Git Worktree Cleanup on Workflow History Deletion (`internal/workflow/engine.go`, `store.go`, `types.go`, `internal/view/workflow_runs.go`)**:
  - Deleting a single workflow run (`DeleteRun`) or batch-clearing finished history (`ClearFinishedRuns`) now automatically removes the associated run-level git worktree and branch via `gitx.Worktrees.Remove` (persisting `WorktreePath`, `WorktreeRepo`, and `WorktreeCarriedDirty`, with clean fallback for legacy run records).
  - Added reference-count protection so shared worktrees reused by `RetryFromFailed` or still-active runs are never deleted prematurely until the last referencing run is removed.
  - Offloaded delete/clear operations in the Runs UI to background goroutines so `git worktree remove` never blocks UI frame rendering.

### Commits
- fix(workflow): clean up unreferenced git worktrees when deleting or clearing run history (db04534)

## v0.7.8 (2026-12-08)

### Highlights
- **Decoupled Workflow Templates & Concurrent Multi-Run Hub (`internal/view/workflow_runs.go`, `workflow_canvas*.go`, `internal/workflow/`)**:
  - Separated reusable **Templates** (`wfTabTemplates`) from live **Runs** (`wfTabRuns`) so any workflow template can spawn multiple independent concurrent runs (from the canvas, Composer `/workflow`, or **Run Again**) without locking or cancelling active runs.
  - Added a 2-pane **Runs Progress View** featuring `All / Active / Finished` filters, per-run progress bars, `done/total` step counters, active step labels, elapsed durations, and a clickable horizontal pipeline stepper.
- **Hidden Workflow Worker Sessions & Aggregated Approvals (`internal/store/sessions.go`, `internal/session/`, `internal/view/sidebar_*.go`, `chat.go`)**:
  - Tagged workflow-spawned agent sessions with `WorkflowRunID` and `WorkflowNodeID` and hid them from the main sidebar & active-agent strip so multi-step runs never clutter your regular chat list, while surfacing active run counts as a badge on the Workflows nav entry.
  - Surfaced pending tool approvals from hidden worker sessions directly inside the owning Run detail view, and added a 1-click **Back to workflow run** pill in the session header when drilling into a node's full chat.
- **Inline Node Execution Logs, Manual Stop / Rerun, Retry from Failed Node & History Cleanup (`internal/workflow/engine.go`, `store.go`, `internal/view/workflow_runs.go`)**:
  - Clicking any pipeline stepper node (or **View log** on a step card) opens an inline live execution log showing underlying Agent session entries (`Prompt` / `Thinking` / `Tool` / `Reply` / streaming `Live`) or Shell command output without leaving the Runs view.
  - Added **Stop** & **Run Again** controls on both Run list cards and the Run detail header, **Retry from Failed Node** (`Engine.RetryFromFailed`) preserving completed upstream step outputs & worktrees without re-running finished steps, single-run **Delete** + 2-click **Clear History** for finished runs, and automatic recovery of stale non-terminal persisted runs on app restart.

### Commits
- feat(view): decouple workflow templates from concurrent runs with live progress, node logs, stop/rerun, retry, and history deletion (4638b29)
- feat(workflow): tag worker sessions, recover stale runs, and support retry-from-failed and history cleanup (2f6c35b)

## v0.7.7 (2026-12-08)

### Highlights
- **Codex MCP Tool Approval Improvements (`internal/codex/`)**:
  - In **Auto-Approve (`PermissionAuto`)** mode (outside read-only Plan mode), Codex now automatically approves readable `mcpServer/elicitation/request` MCP tool calls instead of pausing on every step, while keeping unreadable/partial arguments, Plan mode, and non-tool elicitations strictly protected.
  - Added **Allow for Session (`AllowForSession`)** to Codex MCP tool approval cards, sending `_meta: {"persist": "session"}` when offered by the server and caching session-approved `server.tool` permissions locally (auto-clearing when switching back to Ask/Plan mode).
- **AI Knowledge Draft Polish & Clear All (`internal/desktop/memory_polish.go`, `internal/view/memory_modal.go`)**:
  - Added 1-click **AI Polish** on Knowledge Base draft cards and inside the Edit & Adopt form to distill noisy error-fix transcripts into clean, structured title/category/body/paths/tags entries, plus a 2-step **Clear All** action for pending drafts.
- **Single & Per-Project Batch Long-Title AI Rewrite (`internal/desktop/auto_title.go`, `internal/view/sidebar.go`, `sidebar_groups.go`)**:
  - Added **AI Regenerate Title** to the session context menu and **AI Clean Long Titles (N)** to project group context menus so existing URL/long historical session titles can be summarized on demand.
- **Session Eviction Reliability Fix (`internal/session/actor.go`)**:
  - Fixed a race condition (causing intermittent `TestEvictionKeepsTheFinishedTaskCard` CI failures on Linux) by clearing stale finished background task cards before publishing `StatusWorking` when starting a new turn after idle process eviction.

### Commits
- feat(memory,sidebar): add AI draft polish, clear-all drafts, and single/batch long-title rewrite (26f77a8)
- feat(codex): auto-approve readable MCP tool calls in auto mode and support allow-for-session (6c69bd5)
- fix(session): clear stale background tasks before publishing next turn after eviction (89467d1)

## v0.7.6 (2026-12-07)

### Highlights
- **Smart Initial Titles & Background AI Topic Summarization (`internal/session/title.go`, `internal/desktop/auto_title.go`, `wiring.go`)**:
  - Upgraded initial session titling (`session.InitialTitle`) so pasting Jira/work-order URLs immediately extracts ticket keys (e.g. `POS-60536`) or compact `<host> · <path>` + descriptive text instead of raw `https://...` links, capped cleanly at 36 runes on word/punctuation boundaries.
  - Added non-blocking background **AI Turn-1 auto-titling** (`autoTitler`) using lightweight headless CLI calls (`claude -p --no-session-persistence --model haiku` with `codex exec` fallback) to distill each new root session's first prompt + reply into a concise 6–14 character (or 3–6 word) sidebar topic title without ever overwriting manual user renames or pre-named task/subagent sessions.
- **High-Signal Knowledge Draft Mining (`internal/desktop/pitfall_detector.go`)**:
  - Filtered out file-edit mismatch retries (`File ...`, `edit_file`, `no edits were applied`), MCP/bare shell noise, read-only Git subcommands (`git diff`, `status`, `log`, `show`), and read-only text/search utilities (`rg`, `grep`, `sed`, `awk`, `jq`, `cat`, `ls`, `find`).
  - Added recursive shell/env wrapper unwrapping (`/bin/zsh -lc`, `bash -c`, `env KEY=VAL`) so real `go test`/`build`/`vet` loops are accurately detected while stripping verbose `PATH`/`GOPATH`/`GOCACHE` boilerplate from displayed commands.
  - Improved readability with sentence/word-boundary `smartTruncate` (no dangling `**` or unclosed backticks), combined `--- FAIL:` + assertion detail lines, deduplicated tags, comma-split path extraction, and passing `ok`/`PASS` line filtering.

### Commits
- feat(session): add smart URL-aware initial titles and background AI Turn-1 topic summarization (dbf9f0a)
- fix(memory): unwrap zsh/env command wrappers and compact draft display in pitfall detector (d10a8d9)
- fix(memory): filter noisy edit/read-only commands and improve draft truncation in pitfall detector (69a1bf8)

## v0.7.5 (2026-12-07)

### Highlights
- **Settings 2-Pane Scroll & Clipping Fix (`internal/view/settings_page.go`)**:
  - Fixed a flexbox cross-axis height constraint bug in the 2-pane Settings page where long content (e.g. Archived Sessions & Worktrees) expanded both scroll panes beyond viewport height, overlapping the header search bar and preventing scrolling. Both panes now clip cleanly below the header and scroll independently.
- **Per-Engine Default Model Selection (`internal/config/`, `internal/view/settings_agents.go`, `settings_children.go`, `newsession.go`, `task_board.go`, `quick_ask.go`, `handoff.go`)**:
  - Added a persistent **Default Model** picker inside **Settings → AI Agents & Accounts → Configure** for every built-in, discovered, and custom agent, plus a compact default-model summary right on each agent card.
  - Automatically applies each engine's configured default model (while respecting per-project Environment model overrides) across new draft sessions, draft provider switches, Quick Ask, Handoff, and Task Board manual & dependency auto-start launches.
- **Verified CLI Update Detection (`internal/view/settings_tools_upgrade.go`, `settings_agents.go`)**:
  - Gated per-agent **Upgrade** buttons and **Upgrade all** behind real remote latest-version detection and strict SemVer comparison (`hasNewerCLIVersion`).
  - Only shows **Upgrade to X.Y.Z** when a strictly newer release is detected; up-to-date CLIs display a green **Up to date** badge with no redundant Upgrade button, alongside a **Check CLI updates** toolbar button for on-demand checks.

### Commits
- fix(settings): repair 2-pane scroll clipping, add per-engine default model picker, and gate CLI upgrades on detected updates (ee4d6ca)

## v0.7.4 (2026-12-07)

### Highlights
- **Project Checks Gate (`internal/checks/`, `internal/view/panel_checks.go`)**:
  - Added a collapsible **Project Checks** card inside the right-hand Changes panel that discovers configured project scripts or auto-detects stack verification checks (`go vet`/`go test`, `package.json` scripts, `cargo check`/`test`, `pytest`).
  - Supports **Run All / Stop**, individual check runs, duration & pass/fail badges, collapsible tail logs (32 KB cap), and 1-click **Fix with Agent** to send failed check output straight to the active session.
- **IDE-Grade Diff Modal Upgrades (`internal/gitx/staging.go`, `internal/app/staging.go`, `internal/view/diff_*.go`)**:
  - Added **Hunk-level Stage / Unstage** (`git apply --cached` with safe path validation) directly on `@@` hunk headers in both Split and Unified Diff modes.
  - Added pure-Go multi-language **syntax highlighting** (`diff_syntax.go`) blended with intraline diff highlights, upgraded **Unified Diff** with tinted add/delete row backgrounds and dual old/new line-number gutters, added hover `+` comment affordances with `Enter`/`⌘Enter` submission, and added per-file **Mark Reviewed / Reviewed ✓** toggles with a `done/total` progress counter.
- **Task Board Detail Drawer, Squads Completeness & MCP Profile Delegation (`internal/view/task_board.go`, `squads_page.go`, `internal/orchestrator/`, `internal/mcpserver/`)**:
  - Added a **Task Detail Drawer** for viewing/editing title, description, status, folder, engine, worktree, auto-start, and cycle-safe multi-select dependencies, plus a **Project Filter bar**, backward status transitions (**Rework** / **Reopen**), live linked-session status & branch badges, `N` shortcut & Enter-to-add, and 2-click delete confirmation.
  - Completed Squads with a **Lead Agent** (`LeadProfileID`) selector, editable Profile **Model** field, and visible **Launch Folder** picker, and added optional `profile` delegation to the `create_agent` MCP tool (applying provider, model, instructions, and strictly clamped permission ceilings).
- **429 Auto-Failover & Resume + Coding Plan Presets & CC Switch Import (`internal/config/accounts.go`, `routing.go`, `internal/view/scheduled_resume.go`, `settings_accounts.go`)**:
  - Added opt-in **Auto-Failover on 429 / Quota Limit** (`Routing.AutoFailoverAccount`) that automatically rotates to a backup account, refreshes quotas, and resumes the interrupted turn once (with loop-prevention guard).
  - Added 1-click **Coding Plan Templates** (Volcengine Ark, Zhipu GLM, MiniMax, Kimi, OpenRouter, Custom) and **Import from CC Switch** (auto-detecting `~/.cc-switch` or importing pasted JSON with deduplication).
- **Automation Circuit Breaker & Session Concurrency LRU Eviction (`internal/config/automations.go`, `internal/desktop/automation_runner.go`, `internal/session/`)**:
  - Added a 5-consecutive-failure **circuit breaker** that auto-pauses failing automations with desktop notification and red `Auto-Paused` badge while keeping manual **Run Now** test runs available (auto-resetting on success or re-enable).
  - Added configurable `MaxActiveSubprocesses` LRU eviction in `session.Manager` to gracefully recycle the longest-idle background subprocess when the cap is reached while preserving transcripts and resume IDs (never killing active or waiting turns).
- **Embedded Web Preview Console & Network Error Capture (`modules/webpreview/`, `internal/view/web_preview.go`)**:
  - Injected a `.atDocumentStart` WKWebView interceptor capturing `console.error`/`warn`, uncaught errors, unhandled rejections, and failed `fetch`/`XHR` requests, surfaced via a **Console (N)** toolbar badge, docked **Console & Network** log drawer, and 1-click **Send Errors to Agent**.
- **Full EN/ZH Localization & Windows CI Fix**:
  - Added complete English and Simplified Chinese localization for all new features and fixed `openHandoffDialog` to preserve `s.Cwd` on Windows.

### Commits
- feat: add project checks gate, IDE diff upgrades, task drawer, 429 failover, circuit breaker, and web console capture (6c66306)

## v0.7.3 (2026-12-07)

### Highlights
- **Dual-Row Card Composer, Floating Completions & Plan/Auto Safety Cues**:
  - Upgraded the active session composer (`internal/view/composer.go`) into a spacious dual-row card (full-width auto-growing input above a steady bottom toolbar) eliminating narrow-width wrapping and control jumps.
  - Added 1-click **Plan Mode** toggle pill + `Shift+Tab` keyboard shortcut with primary border tint, amber warning accent for `Auto` permission mode, pinnable custom **Quick Prompt Snippets** (`config.Snippet.Pinned`), interactive clickable **Context Meter** popover (live `%`, token/USD cost breakdown, and 1-click `/compact`), floating non-shifting `@`/`/`/`$` completion popups (`slash_hints.go`), and indexed queue items with attachment badges (`queue.go`).
- **Transcript Readability, Inline Diff & Bash Tool Cards, Markdown Thinking & Translations**:
  - Unified the transcript into a centered `820px` reading column with sharper light-mode user bubble contrast, quieter unhovered action bars, a floating **Jump to bottom** button, and Split View parity (`chat.go`, `split.go`).
  - Added specialized inline colored **Diff tool cards** (`+N / -M` header counts + green/red hunks) and recessed **Bash terminal cards** (`$ command`, status badge, ANSI escape stripping), upgraded expanded thinking blocks and reply translations to full Markdown rendering with thinking duration tracking, and enabled `⌘F` auto-expansion + highlight on collapsed matches (`transcript_items.go`, `reply_tools.go`, `find.go`).
- **Compact Sidebar & Single-Row Right Inspector Icon Rail**:
  - Converted the sidebar's 9-item Workspace nav into a compact 2-column pill grid (freeing ~150px for sessions), preserved active/badge states when collapsed, added customizable project color dots and relative last-activity timestamps (`sidebar.go`, `sidebar_groups.go`).
  - Consolidated the right inspector's 6–7 wrapping tabs into a single-row 26px icon rail with tooltips & numeric badges, removed double borders on Files/Preview, removed the duplicate External Browser button in Web Preview, and added tooltips to status bar icons (`file_tree.go`, `web_preview.go`, `status_bar.go`).
- **Dual-Pane Settings, Full Multi-Account CRUD & Theme Appearance Modes**:
  - Refactored Settings (`internal/view/settings_page.go`) into a 2-pane layout with a fixed left category rail and live settings search filter.
  - Added full **Multi-Account Pool** CRUD (`internal/view/settings_accounts.go`: add, edit, switch, delete, folder picker, extra env) inside **Settings → AI Agents & Accounts**, plus manual **Appearance Mode (System / Light / Dark)** and **Interface Density (Compact / Default / Comfortable)** controls (`settings_appearance.go`, `appearance.go`, `root.go`).

### Commits
- feat(ui): dual-row composer, inline diff/bash tool cards, single-row right panel rail, compact sidebar, and dual-pane settings (b2c3128)

## v0.7.2 (2026-12-07)

### Highlights
- **Cross-Folder & Same-Engine Conversation Handoff**:
  - Upgraded the Handoff modal (`internal/view/handoff.go`) to list all available engines (including the current engine with a `Current` badge) and let you choose any target directory via editable path input, native folder picker, or 1-click known project chips, with optional isolated Git Worktree launch.
  - Cross-folder handoffs automatically apply the target project's environment variables, `SetupScript`, and active multi-account credentials while carrying over conversation context, steps, and source workspace diffs.
- **1-Click Copy as Markdown, Session ID, Provider Thread ID & Folder Path**:
  - Added **Copy as Markdown**, **Copy Session ID**, **Copy Provider Thread ID** (when distinct), and **Copy Folder Path** across the session header `…` menu, sidebar right-click menu, and `⌘K` Command Palette (`internal/view/export.go`, `chat.go`, `sidebar.go`, `palette.go`), and included `Session ID` / `Provider Session ID` metadata in exported Markdown.
- **Bidirectional IM Bot Channels Settings UI & Docs**:
  - Added a dedicated **Bidirectional IM Bot Channels (Feishu / DingTalk / Slack)** card inside **Settings → Remote Approval & Mobile Bridge** (`internal/view/settings_remote.go`) with live Locked/Ready status badge, `Channel Secret` input + random generator, `Allowed Senders` allowlist input, and 1-click copyable callback URLs for Feishu, DingTalk, and Slack.
  - Added full configuration & security reference documentation in `docs/remote-channels.md` and `README.md`.
- **Windows Monotonic ID Fix**:
  - Added atomic monotonic sequence suffixes alongside `UnixNano()` in `tasks.Store`, `config.AccountsStore`, `config.ProfilesStore`, and `schedule.Store` to eliminate ID collisions under Windows' coarse timer resolution.

### Commits
- feat: cross-folder handoff, copy Markdown/Session ID, IM channel settings UI, and Windows ID collision fix (87e1f61)

## v0.7.1 (2026-12-07)

### Highlights
- **Refined Thinking Guide Rail, Activity Timeline & Live Working Bar**:
  - Redesigned thinking blocks into an Antumi-style borderless layout with a 2px vertical guide rail, bounded scroll viewport, and cleaned headings; upgraded grouped thinking + tool bursts into a connected circular-node vertical activity timeline.
  - Added a live working status strip (`internal/view/working_bar.go`) showing active phase, elapsed duration, and live output tokens, plus per-reply token/speed performance footers.
- **Custom Agent Profiles, Delivery Squads & `@Profile` Delegation**:
  - Added persistent Agent Profiles & Delivery Squads (`internal/config/profiles.go`, `internal/view/squads_page.go`) with built-in personas (Code Reviewer, Test Verifier, Root-Cause Analyst) and `@Profile` composer autocomplete, per-squad prompts, project/account environment inheritance, and corrupt-file overwrite protection.
- **Side Helper Chat, Local Ports Inspector & Real Daemon Attach Mode**:
  - Added a context-isolated read-only **Helper** tab (`internal/view/panel_helper_tab.go`) with 1-click **Quote to main** and clean Reset (interrupt + archive).
  - Added a cross-platform **Ports** tab (`internal/ports`, `internal/view/panel_ports_tab.go`) with Web Preview / external browser open, localized Windows `netstat` support, hidden console execution, protected self/daemon PID guards, graceful `SIGTERM`, and 2-click inline stop confirmation.
  - Added `daemon.CoreProxy` (`internal/daemon/proxy.go`) with monotonic event sequence protection and wired `--attach-daemon` / `AGENT_DESK_ATTACH_DAEMON=1` directly into the desktop shell.
- **Kanban Task Board, Multi-Account Pool & Hardened Bidirectional IM Channels**:
  - Added a 4-column **Task Board** (`internal/tasks`, `internal/view/task_board.go`) with prerequisite dependency tracking, idempotent completion, double-click & deletion guards, and automatic downstream task startup.
  - Added a persistent **Multi-Account Pool** (`internal/config/accounts.go`) with automatic active-account promotion on deletion and automatic credential injection across new sessions, `@Profile` delegations, Squads, and Task Board launches.
  - Added bidirectional Feishu / DingTalk / Slack IM channels (`internal/remote/channels.go`) hardened with dedicated `ChannelSecret`, platform HMAC/SHA256 signatures, ±5m replay window, `AllowedSenders` allowlist, bot-loop & event-ID deduplication, DingTalk webhook SSRF validation, strict read-only `PermissionPlan` enforcement, and UTF-8-safe rune truncation.
- **Conventional Commit Drafter, Streaming Reply Translation & Inline Annotations**:
  - Added 1-click Conventional Commit message auto-drafting (`internal/view/commit_gen.go`), streaming 1-click reply translation with code-block-aware language detection and ephemeral session auto-archiving, and inline reply/plan batch annotations with editable quoted excerpts (`internal/view/reply_tools.go`).
- **Session Delivery Reliability & Permission Ceiling Enforcement**:
  - Fixed `internal/session/queue.go` (`deliverNotes`) to queue child-agent result deliveries while single-turn agents (Antigravity / Claude) are mid-turn instead of failing with `NoteSendFailed`.
  - Enforced strict permission ceilings (`strictPermissionWithin`) across Group Discussions, `@Profile` delegations, Squads, Helper, and Translation so unsupported modes are refused rather than silently widened.

### Commits
- fix: harden IM channel security, strict permission ceilings, daemon proxy, and Wave 1-4 bugs (75d69d8)
- fix(session): queue child deliveries while single-turn agents are busy instead of failing mid-turn (4ff3835)
- feat(chat): Wave 4 auto-draft Conventional Commit messages, 1-click reply translation, and inline plan/reply batch annotations (0817568)
- feat(tasks): Wave 3 Kanban Task Board with dependency auto-start, bidirectional Feishu/DingTalk/Slack IM channels, and multi-account pool switcher (818640d)
- feat(panel): Wave 2 right-panel Helper side-chat, local Ports scanner with Web Preview/stop, and Daemon CoreProxy attach mode (fd5945f)
- feat(agents): Wave 1 live working status bar, turn performance metrics, Agent Profiles & Squads with @Profile delegation (3ae3fd4)
- feat(ui): Antumi-style borderless thinking guide rail and connected vertical activity timeline (f40a860)

## v0.7.0 (2026-12-05)

### Highlights
- **Global Bottom Quota & Workspace Status Bar + Right Inspector Overhaul (M1)**:
  - Added a compact global bottom status bar (`internal/view/status_bar.go`) with quick Settings/Shortcuts/Daemon controls on the left, live multi-engine quota progress bars in the center, and quick Changes / Branch / Terminal workspace toggles on the right.
  - Upgraded delegated child sessions and native background sub-agents into structured white-bordered delegation cards with provider avatars, model tags, live excerpts, and accent **Open** / **Details** actions.
  - Enhanced composer `@` autocomplete with `All | Agents | Files | Sessions` category tabs (clickable & `←`/`→` switchable), live inline quota badges (`5h XX%` / `7d XX%`) on agent rows, past-session `[Ref: ...]` context citations, and a keyboard hint footer.
  - Expanded the right inspector into four compact tabs: **Changes**, **Branch** (embedded branch switcher, Fetch/Pull/Push, and live commit graph), **Tasks** (unified checklist + delegated sub-agents + background tasks), and **Files** (plus conditional **Preview**).
- **Multi-Agent Read-Only Group Discussion Mode (M2)**:
  - Added a dedicated **Group Discussion** workspace (`internal/view/discussion.go`, accessible from the Workspace rail and `⌘K` palette) where 2–5 read-only (`PermissionPlan`) agents with customizable roles and a designated Moderator debate architecture and trade-offs across independent analysis and cross-critique rounds.
  - Supports interactive `@member` targeted follow-ups, Moderator-synthesized **Discussion Summary** cards, and 1-click **Create Task from Conclusion** handoff directly into a pre-seeded new session draft.
- **Quota-Reset Auto-Resume & Composer Scheduled Send (M3)**:
  - Added persistent scheduling (`internal/schedule`, saved to `scheduled-resumes.json`) with a background dispatcher that survives restarts.
  - Automatically detects 429 / quota-exhausted sessions and surfaces a 1-click **Auto-resume at HH:MM** (aligned to `quota.Snapshot.ResetsAt`) or **Switch Engine** handoff banner, plus a composer clock popover for `15m / 30m / 1h / quota reset` delayed sends with live countdown cards.
- **Independent Agent Host Daemon (M4)**:
  - Added `internal/daemon` (`agent-desk --daemon` & `agent-desk daemon <start|status|stop>`) communicating over token-authenticated local IPC (`0600` Unix socket with macOS 104-byte path protection / Windows loopback TCP) with a 512-event sequenced ring buffer for seamless reconnect replay across UI restarts.
  - Integrated a live **Daemon / Local Host** status pill & start/stop popover directly into the bottom status bar.
- **Accurate Claude Context Window Reporting**:
  - Fixed Claude context occupancy to report last-request context size instead of cumulative turn input tokens (`9e41140`).

## v0.6.7 (2026-12-04)

### Highlights
- **Interactive Question Card for Antigravity / ACP (`ask_question`)**:
  - Added full ACP `ask_question` / `ask_user_question` / `request_user_input` detection and `agent.AnswerResponder` support in `internal/antigravity`, surfacing the interactive `ApprovalQuestion` card (single-select, multi-select, custom "Other" text, Dismiss/Interrupt) and seamlessly resuming the turn with formatted answers.
  - Polished `questionCard` option rows with full-width click targets, distinct single-select circle vs. multi-select square icons + `Multi-select` badge, and collision-free option keys.
- **Native Codex Collaboration Sub-Agent Visibility (`collabAgentToolCall` & Background Tasks)**:
  - Decoded Codex App-Server v2 `collabAgentToolCall` (`spawnAgent`, `followupTask`, `sendMessage`, `wait`, `closeAgent`, etc.) and `subAgentActivity` items into the transcript and synced them live into the **Background Tasks** strip.
  - Implemented `agent.BackgroundTaskLoader` on the Codex driver via `thread/read`, allowing 1-click inspection of any Codex native sub-agent's full command, tool, and reply history in the Background Task modal.
- **Complete External Conversation Import (No 30-Item Cap & Noise Filtering)**:
  - Removed the hardcoded 30-session limit in Claude (`internal/claude/external.go`) and replaced `bufio.Scanner` (128 KB limit) with an oversized-line-safe bounded reader (`readBoundedLine`) so sessions with large initial tool/image payloads are never dropped.
  - Added `nextCursor` pagination (`limit: 100`) for Codex `thread/list` and ACP `session/list`, filtered out internal Ghost Text predictor sessions, and parallelized external session listing across all providers.
- **Non-Blocking macOS Native Dialog Sheets (Fix Folder Picker Freeze)**:
  - Passed the active window as `Parent` to native open/save/message dialogs (`pickFolderDialog`, `pickFilesDialog`, `saveExportDialog`, `askToQuit`) so macOS presents them as non-blocking window sheets (`beginSheetModalForWindow:completionHandler:`) instead of synchronous `runModal()` loops.
- **Routing, Workflow, Handoff & History Sync Reliability Fixes**:
  - Preserved Plan mode and permission ceilings across cross-engine handoffs, enabled built-in engine recovery after abnormal exit, enforced fallback preferences and retained/archived session budgets without double-counting legacy imports.
  - Preserved duplicate-named legacy templates during migration, honored project workflow overrides, retained drafts & attachments if a workflow target is missing or fails to start, handled queued provider 429/quota retries safely, recovered complete imported Codex tool history without duplicating turns, and acknowledged manual history sync only after durable publication.

## v0.6.6 (2026-12-04)

## v0.6.5 (2026-12-04)

### Highlights
- **Unified Agent Capability Registry, Built-in Engine Toggle & Single "AI Agents" Settings Hub**:
  - Replaced scattered provider `switch` checks with a declarative `agent.Capabilities` registry (`internal/agent/registry.go`), fixing 3 ACP/CLI defects: discovered ACP agents now queue follow-ups while busy (`queuesWhileBusy`), receive accurate non-Codex edit-freedom levels & permission copy instead of Codex sandbox defaults, and no longer silently fall back to Codex child model settings.
  - Enabled zero-restart **Enable/Disable** toggles and connection testing for the 3 built-in engines (**Claude**, **Codex**, **Antigravity**) alongside auto-discovered & custom agents, persisted in `~/.agent-desk/agents.json`.
  - Consolidated **Tools**, **Child Agents**, **Auto-Discovered Agents**, and per-provider permissions into a single **Settings → AI Agents** hub with expandable per-agent configuration drawers and a collapsible **Not installed** footer drawer (moving Git path into **General**).
- **Quota-Aware Auto Routing, Fallback Chains, USD Cost Guardrails & `@auto`**:
  - Added `internal/router` (`config.RoutingSettings`) with real-time quota headroom scoring, ordered fallback chains, interactive vs. background quota reservation (`MinHeadroomPercent` / `BackgroundReservePercent`), and daily/session-tree USD spend guardrails (`DailyBudgetUSD` / `TreeMaxCostUSD`).
  - Wired quota-aware routing and automatic 429/quota retry fallback into MCP sub-agent creation (`create_agent`), headless DAG workflow nodes, and background scheduled automations—while strictly respecting explicit user `@claude`/`@codex` selections.
  - Added `@auto` target completion & chip in the composer, routing controls under **Settings → New Sessions**, and USD spend + cache savings + dynamic multi-provider breakdowns in **Analytics**.
- **Unified DAG Workflows (Legacy `templates.json` Removal & Project Workflows)**:
  - Removed the redundant legacy `templates.json` workflow template system and Settings page, unifying all workflows onto the DAG engine & Workflow Canvas (`workflows.json`).
  - Added automatic one-time migration (`config.MigrateLegacyTemplates`) that converts existing `templates.json` entries into 2-node `Input → Agent (auto)` DAG workflows (backing up to `templates.json.migrated`), plus Git-tracked project workflow discovery from `<project>/.agent-desk/workflows/*.json`.
  - Wired composer `/` slash completions and `+` workflow chips to launch DAG workflows directly in the Workflow Canvas with expanded paste blocks as task input.
- **Knowledge Base, Chrome Use, MCP Diff, Quota & Sidebar Stability Fixes**:
  - Hardened atomic Knowledge Base Markdown export/publish recovery, concurrent save preservation, verified test fail→fix pitfall detection, and Turn-1 injection boundaries across control commands and approvals.
  - Closed Chrome Use tab ownership and lifecycle race conditions across concurrent turns, ordered release detaches, and kept shared Chrome activity indicators consistent.
  - Persisted MCP blackboard writes before publishing, bounded `get_agent_diff` output safely on UTF-8 character boundaries with accurate line counts, merged Antigravity quota buckets per group while dropping disabled windows, and refined sidebar archive scope and row layout.

## v0.6.4 (2026-12-04)

### Highlights
- **Local Markdown Knowledge Base, Zero-Token Pitfall Capture, Draft Inbox & Proactive Injection**:
  - Upgraded Project Memory into a full local **Knowledge Base** (`internal/config/memory_kb.go`) supporting Git-friendly `.agent-desk/kb/**/*.md` & global `~/.agent-desk/kb/**/*.md` notes with YAML frontmatter (`title`, `category`, `pinned`, `paths`, `tags`), 1-click `.agent-desk/kb/` export + `INDEX.md`, CJK/Latin ranked search, and path-glob matching (`*` / `**`).
  - Added a **zero-token automatic pitfall detector** (`internal/desktop/pitfall_detector.go`) hooked into `OnTurnEnded` that captures **Fail → Fix closed loops** and **explicit user corrections** directly into a deduplicated **Pending Drafts** inbox (with persistent ignore memory in `memory-ignored.json` and a sidebar draft count badge) without spending any LLM tokens or polluting rule files until confirmed.
  - Added **Turn-1 proactive L0/L1 knowledge injection** across all engines (`session.Options.PromptContext` via transient wire prefix) — automatically injecting pinned core rules + query/path-relevant pitfalls within a strict token budget while keeping the visible chat bubble and session title 100% clean, and injecting zero tokens for repos with no memories.
  - Persisted the multi-agent shared MCP blackboard atomically to `~/.agent-desk/blackboard.json` across restarts and upgraded MCP `memory_search` to ranked KB search.
- **Visual Hierarchy Polish & Curated Theme Presets**:
  - Added 3 curated theme presets (**Alabaster / Ink Graphite**, **Warm Paper**, **Ocean Slate**) selectable in **Settings → Appearance**, unified the right side panel into a calmer single-sheet surface, deduplicated the titlebar & session header, refined the elevated composer and soft bottom trays, hover-revealed reply action bars, and sleeked down sidebar session rows with a left active indicator bar.

## v0.6.3 (2026-12-04)

### Highlights
- **Multi-Project Sidebar Overhaul (Default-Collapsed Sub-Agents, Persisted Folds/Pins & Project Filter)**:
  - Completed sub-agent subtrees now collapse by default under their parent session with a right-pinned toggle pill (`▸ N` / `▸ active/total`), auto-expanding whenever a child is working, waiting, selected, or matched by search/filters.
  - Persisted project collapse (`sidebarFoldedProjects`) and pin (`sidebarPinnedProjects`) states to `settings.json` across restarts, added per-project activity/waiting badges and a **Recent 5 + Show more…** cap for completed trees while keeping active, pinned, unread, and selected sessions visible.
  - Added a top **All projects** dropdown filter, a sidebar **Collapse All / Expand All** toggle, and a project right-click menu with **Pin Project**, **Show Only This Project**, **Collapse Other Projects**, and 1-click **Archive Finished Sessions**.
- **Session-Scoped, Draggable & Auto-Detaching Live Chrome Preview**:
  - Scoped the floating Chrome Use PiP preview strictly to its owning conversation (never leaking across unrelated sessions or full-page views like Settings/Overview/Workflow Canvas) and added smooth header drag-to-move with viewport clamping and double-click corner reset.
  - Automatically detaches Chrome debugger control (`detach_tab` / `Target.detachFromTarget`) and dismisses the live PiP preview as soon as a session's turn finishes (`Done` / `Interrupted` / `Failed` / closed).

## v0.6.2 (2026-12-04)

### Highlights
- **100% Native Quota Reading Across Codex, Claude & Antigravity (Zero CodexBar Dependency)**:
  - Added native **Antigravity (`agy`)** quota probing via `agy usage --json` (`internal/quota/antigravity.go`), parsing Gemini 5-hour/weekly and Claude/GPT buckets while omitting disabled buckets.
  - Added native **Claude Code** quota probing via the built-in zero-token `claude -p /usage --output-format json --no-session-persistence` command plus subscription tier detection from `claude auth status` (`internal/quota/claude.go`).
  - Removed all obsolete CodexBar helper code, fallback wiring, test fixtures, and UI hints.
- **Discovered & Custom Agents in New Session & Child Agent Settings**:
  - Extended `Settings` (`ProviderPermissions`) and `ChildModels` (`Extra`) to persist default permissions and sub-agent models for any auto-discovered or custom agent, and dynamically listed all enabled providers under **Settings → New Sessions** and **Settings → Child Agents**.
- **Auto-Clear Stale Task Steps on New Turns**:
  - Starting a new turn (via user send or `TurnStarted`) now automatically clears leftover steps from the previous turn so finished or abandoned checklists never keep spinning into a new turn, while preserving live steps during mid-turn steers and on session reopen.

## v0.6.1 (2026-12-03)

### Highlights
- **Mobile Full Session Takeover, Remote New Task Launcher & Offline Settings QR Code**:
  - Expanded the opt-in remote bridge API (`internal/remote/bridge.go`) with `GET /api/meta`, `GET /api/session?id=...` (full transcript, tool calls, live stream, steps checklist, approvals, structured questions, and file diff preview), `POST /api/session/new` (launch tasks on any engine with Worktree & Plan mode toggles), `POST /api/answer` (structured `ApprovalQuestion` replies), and `POST /api/mode` (toggle Plan mode / permissions), plus improved RFC1918 / Tailscale LAN IP detection.
  - Upgraded the mobile companion web app (`internal/remote/ui.go`) into a full responsive task takeover interface with **Chat** & **Changes (Diff)** tabs, inline approvals & structured question forms, sticky Plan/Stop controls, and a **+ New** remote task modal.
  - Added an offline scannable QR code card (`rsc.io/qr`, zero external requests) directly inside **Settings → Remote Approval & Mobile Bridge** with LAN/localhost hints, 1-click URL copy, and token rotation.
- **Session, Browser/Desktop Automation & Git/Release Reliability Fixes**:
  - Hardened Plan mode / permission enforcement, restored-message resend confirmation after restarts, and deep-link draft isolation across sessions.
  - Verified screenshot window ownership, authenticated Chrome bridge peers per pairing generation, and routed tab cancellation to its owning session.
  - Bound Git push/tag confirmation dialogs to the exact previewed state and improved automated release workflow recovery on draft or unclear release states.

## v0.6.0 (2026-12-03)

### Highlights
- **Headless Workflow Engine v2 (Conditional Branches, Bounded Retry Loops & Worktree Isolation)**:
  - Extracted an independent GUI-free workflow engine (`internal/workflow`) with conditional edges (`Always` / `On Success` / `On Failure`), explicit bounded retry back-edges (`Loop`, configurable `MaxIterations`, default 3), run-level & per-node Git Worktree isolation, cross-platform Shell execution, `{{task}}` / `{{upstream}}` / `{{iteration}}` / `{{exit_code}}` templates, session reuse across loop retries, and persistent run history (`~/.agent-desk/workflow-runs.json`).
  - Added zero-GUI CLI subcommands (`agent-desk run`, `agent-desk ci-fix`, `agent-desk agents`, `agent-desk workflows`, `agent-desk version`) and `agentdesk://workflow/<id>?path=<dir>&task=<prompt>` deep links.
  - Upgraded the 2D Workflow Canvas to run directly on the headless engine with toolbar & per-node Worktree toggles, color-coded conditional/loop arcs, an inline **Connection Rules** edge inspector, and updated built-in loop templates (`builtin:dev-loop` and `builtin:ci-autofix`).
- **GitHub Actions CI Failure Auto-Fix Loop & PR Auto-Drafting**:
  - Added `gh run list` / `gh run view --log-failed` (trimmed 16 KB tail), automatic local verify command detection (`go.mod`, `Cargo.toml`, `package.json`, `pytest`, `Makefile`), and `AutoDraftPR` (generates PR title & summary from branch commits + diff stats).
  - Added a **CI Runs** tab in the GitHub modal with 1-click **Auto-Fix CI**, an **Auto-fill from Diff** button in the Create PR dialog, and **GitHub CI Failure** event triggers + workflow execution targets in Scheduled Automations.
- **Workspace Control Plane MCP & Smart Sub-Agent Reuse**:
  - Upgraded Agent Desk's built-in MCP server into a full workspace control plane exposing `memory_search` / `memory_save`, per-session-tree multi-agent shared blackboard (`shared_kv_get` / `shared_kv_set` / `shared_kv_list`), `get_agent_diff`, `run_workflow` (blocked in Plan mode) / `get_workflow_status`, and `github_ci_runs` / `github_ci_logs`.
  - Refined `create_agent` / `send_agent_prompt` / `list_agents` MCP descriptions to encourage models to check existing child sessions first and prefer reusing them via `send_agent_prompt` before spawning new worktrees.
- **`.worktreeinclude` Automatic Local Config Copy**:
  - Cutting a new Git Worktree now automatically reads `.worktreeinclude` at repo root and safely copies matching untracked/ignored local files (such as `.env.local` or local configs) into the new worktree without overwriting tracked files or following symlinks outside the repository.
- **Opt-In Remote Approval Mobile Web & Webhook Bridge**:
  - Added a bearer-token-protected local/LAN mobile web companion (`internal/remote`, disabled by default, loopback-only unless LAN access is explicitly opted in) to monitor all engines (Claude, Codex, Antigravity, ZCode, etc.), approve/deny pending tool requests, and send follow-ups from any phone or browser, plus automatic Webhook alerts for **Slack, Feishu/Lark, DingTalk, Discord**, and generic JSON endpoints under **Settings → Remote Approval & Mobile Bridge**.

## v0.5.4 (2026-12-03)

### Highlights
- **Automatic AI Agent Discovery & Zero-Restart Hot-Plug (`zcode`, `opencode`, `gemini`, `*-acp`, & Custom CLIs)**:
  - Opened `agent.Provider` from a closed 3-engine enum to an extensible provider registry with dynamic display metadata and crisp 2-letter monogram badges (`ZC`, `OC`, `GC`, etc.) across new-session drafts, environments, automations, analytics, and onboarding.
  - Added a 3-tier auto-discovery engine (`internal/discovery`) covering 14+ popular CLIs (including `zai-org/ZCode` via `zcode-acp-server` or `zcode`/`zcodex`, OpenCode, Gemini CLI, Goose, Kimi, Qwen, Kiro, Auggie, Copilot, AtomCode, Cursor Agent, Amp, Factory Droid, and Aider), wildcard `*-acp` / `*-acp-server` binaries on `PATH`, and user-defined agents persisted in `~/.agent-desk/agents.json`.
  - Added `LazyACPDriver` (zero idle memory until a session starts) and a universal streaming prompt-per-turn CLI driver (`internal/cliagent`) with automatic `--help` protocol probing (`ACP` → `Claude stream-json` → streaming `CLI`).
  - Added **Settings → Auto-Discovered & Custom AI Agents** with 1-click **Rescan Installed Agents**, **Test Connection**, per-agent **Enable/Disable** hot-plug switches, and an inline **Add Custom Agent** form—newly installed CLIs appear immediately without restarting Agent Desk.

## v0.5.3 (2026-12-03)

### Highlights
- **External Deep Links (`agentdesk://new?path=<dir>&prompt=<text>`)**:
  - Registered the `agentdesk://` custom URL scheme across macOS (`CFBundleURLTypes`), Linux (`.desktop`), and Windows (installer + runtime registration) so external tools (Slack, Jira, Raycast, scripts) can hand off context straight into Agent Desk.
  - Opens an inline new-session draft with the target directory selected (expanding `~` and falling back to the usual default directory if `path` is missing or not an existing directory) and the composer pre-filled with `prompt`—never auto-sending and never creating a worktree eagerly.
  - Both `path` and `prompt` are optional (`agentdesk://new` opens a blank draft), in-progress worktree draft creations are never overwritten, and unknown paths (anything other than `new`) are silently ignored.
- **Auto Patch Release CI on Owner PR Merge**:
  - Added `.github/workflows/auto-release-pr.yml` and `workflow_call` support to `release.yml` so whenever the repository owner merges a PR into `main` (unless labeled `skip-release`/`no-release`), CI automatically bumps the patch version, updates `CHANGELOG.md`, tags `vX.Y.Z`, and builds & publishes the cross-platform GitHub Release.

## v0.5.2 (2026-12-03)

### Highlights
- **Interactive First-Run Getting Started Guide (`新手指引`)**:
  - Added a 4-step interactive onboarding walkthrough that automatically welcomes new users on first launch (persisted via `onboardingDone` so returning users are never interrupted), featuring live CLI detection for **Claude Code**, **Codex CLI**, **Antigravity (`agy`)**, and **Git** with 1-click install command copy, session/worktree guidance, review & Git tips, and power-tool shortcuts.
  - Re-open anytime from the sidebar footer book icon, empty state, **Settings → About**, Command Palette (`Cmd+K`), or **View → Getting Started Guide**.
- **Git Tree Push Preview & Live Background Auto-Fetch**:
  - Clicking **Push** in the Git Tree branch context menu or toolbar now opens an inline **Push Preview** panel listing the target (`branch → origin/branch`), clickable outgoing commits, and aggregated changed files (`A`/`M`/`D` with `+added`/`-deleted` counts) before confirming push.
  - Opening the Git Tree modal automatically runs silent background `git fetch --all --prune --tags` on open and every 45s while open, updating branch `↓N` behind badges, commit graphs, and live sync timestamps (`Synced HH:MM`) automatically.
- **Full Local & Remote Git Tag Management**:
  - Added a dedicated **Tags** panel in the Git Tree modal with live remote tag comparison (`Local`, `Synced`, `Remote`), independent tag search filtering (`Filter tags…`), 1-click single-tag or push-all-tags actions, and Push Preview opt-in **Push tags too** integration.
  - Right-click any commit in the commit graph (or click `+` in Tags) to open a top **Create Tag** card with optional annotation message and **Push after creating** toggle; right-click any tag or tagged commit to delete local, remote, or both—with a dedicated **Confirm Delete Remote Tag** modal to prevent accidental remote deletions.
- **macOS One-Click Chrome Remote Debugging Fix**:
  - Switched macOS `Open Remote Debugging` to open `chrome://inspect/#remote-debugging` directly in Chrome/Canary/Chromium/Edge via AppleScript (`NSAppleEventsUsageDescription`), with automatic clipboard + browser activation fallback when Automation permission is declined.

## v0.5.1 (2026-12-03)

### Highlights
- **One-Click Open Chrome Remote Debugging (`chrome://inspect/#remote-debugging`)**:
  - Added a prominent **Open Remote Debugging** (`一键打开 Chrome 远程调试`) button under **Settings → Browser & Desktop Control (MCP)** that launches your main Chrome/Chromium/Edge directly to `chrome://inspect/#remote-debugging` across macOS, Linux, and Windows with guided toast feedback so enabling native main-Chrome takeover takes one checkbox click.
- **Stop Idle Task Progress Spinner on Imported & Finished Sessions**:
  - Fixed the task checklist card (`任务进度`) continuously spinning at 60fps when an imported or idle session retained a stale `in_progress` step; spinners now animate strictly while the session is actively working (`StatusWorking`), rendering clean static indicators otherwise.

## v0.5.0 (2026-12-03)

### Highlights
- **Background-First Chrome Use Across Codex, Claude Code & Antigravity (MCP)**:
  - Exposed unified `chrome_*` browser automation tools (`chrome_list_tabs`, `chrome_new_tab`, `chrome_select_tab`, `chrome_navigate`, `chrome_snapshot`, `chrome_screenshot`, `chrome_click`, `chrome_type`, `chrome_press_key`, `chrome_scroll`, `chrome_console_network`, and opt-in `chrome_eval_js`) through Agent Desk's built-in local MCP server with bounded `1280px` PNG `ImageContent` returns, origin allow/deny rules, and automatic read-only enforcement during Plan Mode.
  - **Main Chrome Takeover Without Focus Stealing**: Connects automatically in priority order via (1) the bundled Manifest V3 **`extensions/chrome-bridge`** extension (`127.0.0.1:19222`, showing Chrome's native `"Agent Desk" started debugging this browser [Cancel]` bar with cancel-as-kill-switch), (2) native Chrome 144+ **`DevToolsActivePort`** (`chrome://inspect/#remote-debugging`, zero extension required), (3) explicit loopback CDP port, or (4) an isolated `--headless=new` persistent profile (`~/.agent-desk/chrome-profile`), reusing already-open SSO/Okta tabs and preserving existing login cookies.
  - **In-Page Glowing Virtual Cursor & In-App Live Browser Preview PiP**: Renders a click-through glowing virtual pointer + click ripple inside controlled pages and streams a live browser preview PiP card right inside Agent Desk with expand/collapse, one-click **Show tab in Chrome**, and emergency **Stop**.
- **Background-First macOS Computer Use & Floating Status HUD**:
  - Added the `modules/computeruse` Swift native module (`ScreenCaptureKit` background/occluded window screenshots, `AXUIElement` semantic tree with stable refs `ax1..axN`, zero-focus-steal Tier 1 `AXPress`/`AXSetValue`, Tier 2 PID-targeted `CGEvent.postToPid`, and opt-in Tier 3 foreground fallback with automatic cursor & active-app restore—disabled by default).
  - Protected sensitive macOS apps (1Password, Keychain Access, SecurityAgent, System Settings, Bitwarden, KeePassXC) via built-in denylist, added a non-activating macOS top **Floating Status HUD** + click-through **Virtual Pointer Overlay**, and wired a titlebar emergency stop pill alongside Settings TCC permission checks.
- **Smoother Antigravity MCP Approvals**:
  - Auto-approves enabled read-only Agent Desk observation tools outside strict Ask mode, and adds per-session group approval memory (`Allow for session`) for `chrome_*` and `computer_*` tool groups even when ACP only supplies `allow_once`.

## v0.4.3 (2026-12-03)

### Highlights
- **Instant Draft Chat with Inline Composer Agent & Worktree Controls**:
  - Clicking `+` on any project or pressing `Cmd+N` now opens a **0ms blank draft chat** directly without a blocking modal—creating no empty sessions or premature Git worktrees until the first message is sent.
  - Switch **Agent (Codex / Claude / Antigravity)**, **Worktree toggle**, **Model / Reasoning Effort / Fast Mode**, **Plan Mode**, and **Approval Permission** right inside the composer bar, with automatic project environment defaults and full draft/attachment retention if worktree creation fails.
- **Antigravity Subagent Live Status Card & Transcript Inspector**:
  - Antigravity's `invoke_subagent` and `manage_subagents` calls now emit live `BackgroundTasks` events so parallel subagents appear in the bottom status strip with live tool counts, status badges, and summaries.
  - Clicking any Antigravity subagent row opens the live transcript inspector modal directly from its `transcript.jsonl`.
- **Atomic Edit & Resend with Interrupted Turn Dividers**:
  - Editing and resending a message while the agent is busy now atomically interrupts the running turn before dispatching the revised prompt (cancelable via chip or `Esc`), and records a clear inline **Turn interrupted** divider in the transcript.
- **Full Wrapped AI Prompt Suggestion Bar & Restart Persistence**:
  - Replaced single-line truncated placeholder suggestions with a full-width wrapped suggestion bar (clickable, `Tab` to accept, `×`/`Esc` to dismiss) persisted across restarts (`~/.agent-desk/suggestions.json`) with a 60s predictor timeout for reliable cold starts.
- **Windows & Cross-Platform Fixes**:
  - Fixed Windows `gitx` worktree path handling, `file:///C:/...` artifact URLs, Windows ConPTY quick-script carriage-return (`\r`) submission, and portable CI unit tests across macOS, Linux, and Windows.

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

package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/claude"
	"agent-desk/internal/config"
	"agent-desk/internal/proc"
	"agent-desk/internal/todos"
)

const (
	slackSyncTimeout     = 150 * time.Second
	slackDiscoverTimeout = 60 * time.Second
	linkResolveTimeout   = 45 * time.Second
	pasteExtractTimeout  = 30 * time.Second
	syncStopGrace        = time.Second
)

var syncModelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\[\]-]*$`)

type syncProcess struct {
	stdio  io.ReadWriteCloser
	stop   func()
	stderr func() string
}

// todoSyncer drives read-only Claude Slack MCP synchronization and tool-free
// chat-paste todo extraction.
type todoSyncer struct {
	tools  func() config.Tools
	env    []string
	logger *slog.Logger

	spawn     func(proc.Spec) (syncProcess, error)
	runPrompt func(ctx context.Context, prompt string) (string, error)
	now       func() time.Time
}

func newTodoSyncer(tools func() config.Tools, env []string, logger *slog.Logger) *todoSyncer {
	if logger == nil {
		logger = slog.Default()
	}
	s := &todoSyncer{
		tools:  tools,
		env:    env,
		logger: logger,
		now:    time.Now,
	}
	s.spawn = s.defaultSpawn
	s.runPrompt = func(ctx context.Context, prompt string) (string, error) {
		var tl config.Tools
		if s.tools != nil {
			tl = s.tools()
		}
		return runLightweightAIPrompt(ctx, tl, s.env, prompt)
	}
	return s
}

func (s *todoSyncer) defaultSpawn(spec proc.Spec) (syncProcess, error) {
	p, err := proc.Start(spec)
	if err != nil {
		return syncProcess{}, err
	}
	return syncProcess{
		stdio:  p.Stdio(),
		stop:   func() { p.Stop(syncStopGrace) },
		stderr: p.StderrTail,
	}, nil
}

// SyncSlack runs a non-persistent headless Claude session that uses the user's
// already-connected Slack MCP (claude.ai cloud connector or local MCP) under a
// strict programmatic read-only tool gate to pull recent messages and extract
// actionable todo drafts.
func (s *todoSyncer) SyncSlack(
	ctx context.Context,
	cfg todos.SlackSyncConfig,
	existingTitles []string,
	onProgress func(stage string),
) (todos.SyncResult, error) {
	now := s.now()
	prompt := buildSlackMCPSyncPrompt(cfg, existingTitles, now)
	runCtx, cancel := context.WithTimeout(ctx, slackSyncTimeout)
	defer cancel()

	raw, connector, err := s.runClaudeSlackReadOnly(runCtx, cfg.Model, prompt, onProgress)
	if err != nil {
		return todos.SyncResult{}, err
	}
	items, parsedConnector, channels, err := parseExtractedSlackTodosJSON(raw, connector, now, cfg)
	if err != nil {
		return todos.SyncResult{}, err
	}
	if parsedConnector == "" {
		parsedConnector = connector
	}
	return todos.SyncResult{
		Connector: parsedConnector,
		Items:     items,
		Channels:  channels,
		SyncedAt:  now,
	}, nil
}

// DiscoverSlackChannels queries the user's connected Slack MCP via read-only
// Claude tools to list accessible channels for quick selection in the UI.
func (s *todoSyncer) DiscoverSlackChannels(ctx context.Context, model string) ([]string, string, error) {
	runCtx, cancel := context.WithTimeout(ctx, slackDiscoverTimeout)
	defer cancel()

	prompt := "Use the connected Slack MCP read/list/search channel tools to list up to 35 active public/private Slack channels (`#channel`) AND recent human direct-message contacts (`@username`) I communicate with.\n" +
		"Strict rules:\n" +
		"- ONLY call read-only channel/DM listing or searching tools; NEVER post messages or modify anything.\n" +
		"- Exclude Slack Apps / Bots (such as Slackbot, Jira, GitHub, Google Calendar, CI/alert bots) — only list real human `@username` DM contacts and `#channel` channels.\n" +
		"- Prefix channels with `#` and 1-on-1 DM contacts with `@`.\n" +
		"- Respond with ONLY a single valid JSON object (no markdown fences, no commentary):\n" +
		`  {"channels":["#general","#backend","@alice"]}`

	raw, connector, err := s.runClaudeSlackReadOnly(runCtx, model, prompt, nil)
	if err != nil {
		return nil, "", err
	}
	payload := extractTodoJSONPayload(raw)
	if payload == "" {
		return nil, connector, errors.New("AI response did not contain channel list JSON")
	}
	var parsed struct {
		Channels []string `json:"channels"`
	}
	if err := json.Unmarshal([]byte(payload), &parsed); err != nil {
		return nil, connector, fmt.Errorf("parse Slack channel list: %w", err)
	}
	seen := map[string]bool{}
	var clean []string
	for _, ch := range parsed.Channels {
		c := strings.TrimSpace(ch)
		if c == "" {
			continue
		}
		if !strings.HasPrefix(c, "#") && !strings.HasPrefix(c, "@") {
			c = "#" + c
		}
		key := strings.ToLower(c)
		if !seen[key] {
			seen[key] = true
			clean = append(clean, c)
		}
	}
	return clean, connector, nil
}

// ExtractFromPaste distills raw pasted chat messages (from Slack, WeChat,
// Feishu, DingTalk, etc.) into actionable todo drafts. If no AI CLI is
// available, it falls back to deterministic line-based draft creation.
func (s *todoSyncer) ExtractFromPaste(ctx context.Context, text string) ([]todos.Item, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, nil
	}
	now := s.now()
	if s.runPrompt != nil {
		runCtx, cancel := context.WithTimeout(ctx, pasteExtractTimeout)
		raw, err := s.runPrompt(runCtx, buildPasteExtractPrompt(trimmed, now))
		cancel()
		if err == nil && strings.TrimSpace(raw) != "" {
			items, _, _, perr := parseExtractedTodosJSON(raw, todos.PlatformPaste, "", now)
			if perr == nil && len(items) > 0 {
				for i := range items {
					if items[i].Source.RawSnippet == "" {
						items[i].Source.RawSnippet = smartTruncate(trimmed, 400)
					}
				}
				return items, nil
			}
		}
	}
	// Deterministic fallback when no local AI CLI is reachable.
	return fallbackExtractPaste(trimmed, now), nil
}

// DraftReply generates a concise, polite status or completion reply message
// (suitable for pasting back into Slack/IM) from the todo context and any
// linked Agent output summary, falling back to a deterministic template when
// no local AI CLI is available.
func (s *todoSyncer) DraftReply(ctx context.Context, it todos.Item, agentSummary string) (string, error) {
	if s != nil && s.runPrompt != nil {
		runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		raw, err := s.runPrompt(runCtx, buildTodoReplyDraftPrompt(it, agentSummary))
		cancel()
		if err == nil {
			cleaned := cleanDraftedReplyText(raw)
			if cleaned != "" {
				return cleaned, nil
			}
		}
	}
	return todos.BuildReplyDraftFallback(it, agentSummary), nil
}

func buildTodoReplyDraftPrompt(it todos.Item, agentSummary string) string {
	var b strings.Builder
	b.WriteString("Write a concise, natural, ready-to-send chat reply (2-4 short lines) for a teammate in Slack or IM about the following work item.\n")
	b.WriteString("Match the language of the work item title/context (Chinese if Chinese, English if English). Output ONLY the reply text itself with no surrounding quotes or markdown fences.\n\n")
	fmt.Fprintf(&b, "Todo Title: %s\n", strings.TrimSpace(it.Title))
	fmt.Fprintf(&b, "Current Status: %s\n", it.Status)
	if done, total := it.ChecklistProgress(); total > 0 {
		fmt.Fprintf(&b, "Checklist Progress: %d/%d completed\n", done, total)
	}
	if sender := strings.TrimSpace(it.Source.SenderName); sender != "" {
		fmt.Fprintf(&b, "Original Requester: @%s\n", strings.TrimPrefix(sender, "@"))
	}
	if snippet := strings.TrimSpace(it.Source.RawSnippet); snippet != "" {
		fmt.Fprintf(&b, "Original Chat Message:\n%s\n", snippet)
	}
	if notes := strings.TrimSpace(it.Notes); notes != "" {
		fmt.Fprintf(&b, "Notes:\n%s\n", notes)
	}
	if sum := strings.TrimSpace(agentSummary); sum != "" {
		fmt.Fprintf(&b, "AI Agent Execution Summary:\n%s\n", smartTruncate(sum, 800))
	}
	return b.String()
}

func cleanDraftedReplyText(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
	}
	return strings.TrimSpace(s)
}

// ResolveFromLink fetches and distills actionable todo metadata (title, notes,
// subtasks, category, priority, author/ref) for a pasted URL (Jira, GitHub
// PR/Issue, Slack thread, Linear, Notion, Confluence, Feishu, or web doc) under
// a strict read-only tool gate.
func (s *todoSyncer) ResolveFromLink(ctx context.Context, rawURL string, userHint string) (todos.Item, error) {
	parsed := todos.ParseInputWithLink(userHint, rawURL)
	if !parsed.HasLink {
		return todos.Item{}, errors.New("todos: no valid http(s) link provided")
	}
	now := s.now()
	base := todos.Item{
		Title:    firstNonEmptySync(parsed.RemainingText, parsed.FallbackTitle),
		Category: parsed.SuggestedCategory,
		Priority: todos.PriorityMedium,
		Source: todos.Source{
			Platform:    parsed.Platform,
			ChannelName: parsed.RefLabel,
			Permalink:   parsed.URL,
		},
	}

	// 1. Fast zero-token path for GitHub Issues & PRs when local `gh` is signed in.
	if parsed.Platform == todos.PlatformGitHub && strings.Contains(parsed.RefLabel, "#") {
		if ghItem, ok := resolveGitHubLinkViaCLI(ctx, parsed); ok {
			return ghItem, nil
		}
	}

	// 2. Read-only Claude MCP + WebFetch path (supports claude.ai Atlassian/Jira/Confluence,
	//    Slack, Linear, Notion, Feishu, and web pages without allowing any mutations).
	prompt := buildLinkResolvePrompt(parsed)
	runCtx, cancel := context.WithTimeout(ctx, linkResolveTimeout)
	defer cancel()

	raw, connector, err := s.runClaudeReadOnlyGate(runCtx, "sonnet", prompt, false, isAllowedLinkResolveTool, nil)
	if (err != nil || strings.TrimSpace(raw) == "") && s != nil && s.runPrompt != nil {
		raw, err = s.runPrompt(runCtx, prompt)
	}
	if err == nil && strings.TrimSpace(raw) != "" {
		items, parsedConn, _, perr := parseExtractedTodosJSON(raw, parsed.Platform, connector, now)
		if perr == nil && len(items) > 0 {
			resolved := items[0]
			if resolved.Source.Permalink == "" {
				resolved.Source.Permalink = parsed.URL
			}
			if resolved.Source.Platform == "" {
				resolved.Source.Platform = parsed.Platform
			}
			if resolved.Source.ChannelName == "" && parsed.RefLabel != "" {
				resolved.Source.ChannelName = parsed.RefLabel
			}
			if resolved.Source.Connector == "" {
				resolved.Source.Connector = firstNonEmptySync(parsedConn, connector)
			}
			// Preserve explicit user instructions in Notes if the user typed extra context.
			if parsed.RemainingText != "" && !strings.Contains(resolved.Notes, parsed.RemainingText) {
				if resolved.Notes == "" {
					resolved.Notes = parsed.RemainingText
				} else {
					resolved.Notes = parsed.RemainingText + "\n\n" + resolved.Notes
				}
			}
			return resolved, nil
		}
	}
	return base, nil
}

func resolveGitHubLinkViaCLI(ctx context.Context, parsed todos.ParsedLinkInput) (todos.Item, bool) {
	isPR := strings.Contains(parsed.URL, "/pull/")
	subcmd := "issue"
	if isPR {
		subcmd = "pr"
	}
	ghCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ghCtx, "gh", subcmd, "view", parsed.URL, "--json", "title,body,author")
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return todos.Item{}, false
	}
	var payload struct {
		Title  string `json:"title"`
		Body   string `json:"body"`
		Author struct {
			Login string `json:"login"`
		} `json:"author"`
	}
	if json.Unmarshal(out, &payload) != nil || strings.TrimSpace(payload.Title) == "" {
		return todos.Item{}, false
	}
	title := strings.TrimSpace(payload.Title)
	if parsed.RefLabel != "" && !strings.Contains(title, parsed.RefLabel) {
		title = parsed.RefLabel + ": " + title
	}
	notes := strings.TrimSpace(parsed.RemainingText)
	snippet := smartTruncate(strings.TrimSpace(payload.Body), 500)
	if notes == "" && snippet != "" {
		notes = snippet
	}
	return todos.Item{
		Title:    title,
		Notes:    notes,
		Category: parsed.SuggestedCategory,
		Priority: todos.PriorityMedium,
		Source: todos.Source{
			Platform:    todos.PlatformGitHub,
			Connector:   "gh",
			ChannelName: parsed.RefLabel,
			SenderName:  strings.TrimSpace(payload.Author.Login),
			Permalink:   parsed.URL,
			RawSnippet:  snippet,
		},
	}, true
}

func buildLinkResolvePrompt(parsed todos.ParsedLinkInput) string {
	var b strings.Builder
	b.WriteString("Inspect the following work link using read-only MCP connector tools (use `ToolSearch` first if needed for Jira/Atlassian, Confluence, Slack, Linear, Notion, GitHub, Feishu) or `WebFetch`, and extract 1 structured todo item.\n")
	b.WriteString("Strict rules:\n")
	b.WriteString("1. READ-ONLY: NEVER post comments, edit tickets, transition statuses, or modify anything.\n")
	b.WriteString("2. Prefix the title with the ticket/PR identifier when applicable (e.g. `POS-60536: ...` or `owner/repo#42: ...`).\n")
	b.WriteString("3. Summarize key problem context / acceptance criteria in `notes` and break down 2-4 concrete implementation/verification steps in `checklist` when appropriate.\n")
	b.WriteString("4. Output ONLY valid JSON matching:\n")
	b.WriteString(`   {"connector":"server name","items":[{"title":"...","notes":"...","category":"dev|review|comm|meeting|ops|general","priority":"high|medium|low","channelName":"ref","senderName":"author","permalink":"url","rawSnippet":"excerpt","checklist":["step 1","step 2"]}]}` + "\n\n")
	fmt.Fprintf(&b, "Target Link: %s\nPlatform Hint: %s (%s)\n", parsed.URL, parsed.Platform, parsed.RefLabel)
	if parsed.RemainingText != "" {
		fmt.Fprintf(&b, "User Instructions: %s\n", parsed.RemainingText)
	}
	return b.String()
}

func (s *todoSyncer) runClaudeSlackReadOnly(
	ctx context.Context,
	model string,
	prompt string,
	onProgress func(stage string),
) (resultText string, connector string, err error) {
	return s.runClaudeReadOnlyGate(ctx, model, prompt, true, isAllowedSlackSyncTool, onProgress)
}

func (s *todoSyncer) runClaudeReadOnlyGate(
	ctx context.Context,
	model string,
	prompt string,
	requireSlack bool,
	allowTool func(string) bool,
	onProgress func(stage string),
) (resultText string, connector string, err error) {
	if s == nil {
		return "", "", todos.ErrClaudeMissing
	}
	var bin string
	if s.tools != nil {
		bin = strings.TrimSpace(s.tools().Claude)
	}
	if bin == "" && s.spawn == nil {
		return "", "", todos.ErrClaudeMissing
	}
	// When using the real process spawner, require a discovered Claude binary.
	if bin == "" {
		return "", "", todos.ErrClaudeMissing
	}

	args := []string{
		"-p",
		"--no-session-persistence",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--permission-prompt-tool", "stdio",
		"--permission-mode", "plan",
	}
	chosenModel := strings.TrimSpace(model)
	if chosenModel == "" {
		chosenModel = "sonnet"
	}
	if syncModelRE.MatchString(chosenModel) {
		args = append(args, "--model", chosenModel)
	}

	spawn := s.spawn
	if spawn == nil {
		spawn = s.defaultSpawn
	}
	procInst, err := spawn(proc.Spec{
		Path: bin,
		Args: args,
		Env:  s.env,
	})
	if err != nil {
		return "", "", fmt.Errorf("start Claude for Slack MCP sync: %w", err)
	}
	defer func() {
		if procInst.stop != nil {
			procInst.stop()
		}
	}()

	type outcome struct {
		text string
		err  error
	}
	doneCh := make(chan outcome, 1)
	var (
		mu             sync.Mutex
		detectedServer string
		assistantParts []string
		conn           *claude.Conn
		finished       bool
	)
	finish := func(txt string, ferr error) {
		mu.Lock()
		if finished {
			mu.Unlock()
			return
		}
		finished = true
		mu.Unlock()
		doneCh <- outcome{text: txt, err: ferr}
	}

	report := func(stage string) {
		if onProgress != nil && strings.TrimSpace(stage) != "" {
			onProgress(stage)
		}
	}

	conn = claude.NewConn(procInst.stdio, claude.ConnOptions{
		Logger: s.logger,
		OnMessage: func(m claude.Message) {
			switch m.Type {
			case "system":
				if m.Subtype == "init" && requireSlack {
					srvName, initErr := inspectSlackMCPInit(m.Raw)
					if srvName != "" {
						mu.Lock()
						detectedServer = srvName
						mu.Unlock()
						report(srvName)
					}
					if initErr != nil {
						finish("", initErr)
					}
				}
			case "assistant":
				txt, toolLabel, inferredServer := parseAssistantPreview(m.Raw)
				if inferredServer != "" {
					mu.Lock()
					if detectedServer == "" {
						detectedServer = inferredServer
					}
					mu.Unlock()
				}
				if toolLabel != "" {
					report(toolLabel)
				}
				if txt != "" {
					mu.Lock()
					assistantParts = append(assistantParts, txt)
					mu.Unlock()
				}
			case "control_request":
				go handleReadOnlyToolControl(conn, m, allowTool, report)
			case "result":
				txt, rerr := parseTurnResult(m.Raw)
				if txt == "" {
					mu.Lock()
					txt = strings.Join(assistantParts, "\n")
					mu.Unlock()
				}
				finish(txt, rerr)
			}
		},
	})
	defer func() { _ = conn.Close() }()

	initCtx, initCancel := context.WithTimeout(ctx, 15*time.Second)
	err = conn.Control(initCtx, map[string]any{"subtype": "initialize", "hooks": nil}, nil)
	initCancel()
	if err != nil {
		if procInst.stderr != nil {
			if tail := strings.TrimSpace(procInst.stderr()); tail != "" {
				return "", "", fmt.Errorf("claude initialize failed: %w (%s)", err, smartTruncate(tail, 240))
			}
		}
		return "", "", fmt.Errorf("claude initialize failed: %w", err)
	}

	if err := conn.Send(map[string]any{
		"type":               "user",
		"message":            map[string]any{"role": "user", "content": prompt},
		"parent_tool_use_id": nil,
		"session_id":         "",
	}); err != nil {
		return "", "", fmt.Errorf("send Slack sync prompt: %w", err)
	}

	select {
	case out := <-doneCh:
		mu.Lock()
		srv := detectedServer
		mu.Unlock()
		return out.text, srv, out.err
	case <-conn.Done():
		// Prefer any terminal outcome already queued by OnMessage before EOF.
		select {
		case out := <-doneCh:
			mu.Lock()
			srv := detectedServer
			mu.Unlock()
			return out.text, srv, out.err
		default:
		}
		mu.Lock()
		srv := detectedServer
		fallbackTxt := strings.Join(assistantParts, "\n")
		mu.Unlock()
		if strings.TrimSpace(fallbackTxt) != "" {
			return fallbackTxt, srv, nil
		}
		return "", srv, errors.New("Claude exited before completing Slack MCP sync")
	case <-ctx.Done():
		mu.Lock()
		srv := detectedServer
		mu.Unlock()
		return "", srv, ctx.Err()
	}
}

func inspectSlackMCPInit(raw json.RawMessage) (serverName string, err error) {
	var initMsg struct {
		MCPServers []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Source string `json:"source"`
		} `json:"mcp_servers"`
	}
	if json.Unmarshal(raw, &initMsg) != nil || len(initMsg.MCPServers) == 0 {
		return "", nil
	}
	var needsAuthName, failedName string
	sawCloudCatalog := false
	for _, srv := range initMsg.MCPServers {
		if strings.EqualFold(strings.TrimSpace(srv.Source), "claudeai") || strings.HasPrefix(strings.ToLower(strings.TrimSpace(srv.Name)), "claude.ai ") {
			sawCloudCatalog = true
		}
		name := strings.TrimSpace(srv.Name)
		if !strings.Contains(strings.ToLower(name), "slack") {
			continue
		}
		st := strings.ToLower(strings.TrimSpace(srv.Status))
		switch {
		case st == "connected" || st == "ready" || st == "pending" || st == "":
			return name, nil
		case strings.Contains(st, "auth") || strings.Contains(st, "login"):
			if needsAuthName == "" {
				needsAuthName = name
			}
		default:
			if failedName == "" {
				failedName = name
			}
		}
	}
	if needsAuthName != "" {
		return needsAuthName, fmt.Errorf("%w (%s)", todos.ErrSlackMCPNeedsAuth, needsAuthName)
	}
	if failedName != "" {
		return failedName, fmt.Errorf("%w (%s)", todos.ErrSlackMCPNeedsAuth, failedName)
	}
	// Do NOT fail early when `init` only reported local user MCP servers:
	// Claude Code loads claude.ai cloud connectors (e.g. `claude.ai Slack`)
	// asynchronously after `initialize` and discovers them via `ToolSearch`.
	// Only if the full claude.ai cloud catalog was already enumerated in `init`
	// with zero Slack entry do we know Slack is absent.
	if sawCloudCatalog {
		return "", todos.ErrSlackMCPNotConfigured
	}
	return "", nil
}

func handleReadOnlySlackControl(conn *claude.Conn, m claude.Message, report func(string)) {
	handleReadOnlyToolControl(conn, m, isAllowedSlackSyncTool, report)
}

func handleReadOnlyToolControl(conn *claude.Conn, m claude.Message, allowFn func(string) bool, report func(string)) {
	if m.Subtype != "can_use_tool" {
		_ = conn.ReplyError(m.RequestID, fmt.Sprintf("unsupported control request %q", m.Subtype))
		return
	}
	var req struct {
		Request struct {
			ToolName string          `json:"tool_name"`
			Input    json.RawMessage `json:"input"`
		} `json:"request"`
	}
	if json.Unmarshal(m.Raw, &req) != nil {
		_ = conn.ReplyError(m.RequestID, "invalid permission request")
		return
	}
	toolName := strings.TrimSpace(req.Request.ToolName)
	if allowFn != nil && allowFn(toolName) {
		if label := friendlySlackToolStage(toolName); label != "" && report != nil {
			report(label)
		}
		input := req.Request.Input
		if len(input) == 0 {
			input = json.RawMessage(`{}`)
		}
		_ = conn.Reply(m.RequestID, map[string]any{
			"behavior":     "allow",
			"updatedInput": input,
		})
		return
	}
	_ = conn.Reply(m.RequestID, map[string]any{
		"behavior":  "deny",
		"interrupt": false,
		"message":   "Blocked by Agent Desk read-only todo gate: only read/fetch/search tools are permitted.",
	})
}

var slackMutatingTokens = []string{
	"post", "send", "write", "create", "update", "edit", "delete", "remove",
	"add_", "complete_", "archive", "invite", "kick", "join", "leave",
	"reply", "add_reaction", "remove_reaction", "pin", "unpin", "upload",
	"set_", "schedule", "remind", "workflow", "approve", "deny", "close",
	"open_dm",
}

var slackReadOnlyTokens = []string{
	"search", "read", "get", "list", "fetch", "find", "history", "replies",
	"thread", "channel", "user", "profile", "star", "saved", "bookmark",
	"mention", "activity", "unread", "info", "view", "query", "message",
}

// isAllowedSlackSyncTool strictly permits only Claude Code's in-memory MCP
// schema lookup (ToolSearch) and read-only Slack MCP tools (`mcp__*slack*__*`),
// blocking all Slack write/post tools as well as all local filesystem/shell tools.
func isAllowedSlackSyncTool(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "ToolSearch" || trimmed == "MCPSearch" {
		return true
	}
	low := strings.ToLower(trimmed)
	rest, ok := strings.CutPrefix(low, "mcp__")
	if !ok {
		return false
	}
	sep := strings.LastIndex(rest, "__")
	if sep <= 0 || sep+2 >= len(rest) {
		return false
	}
	server := rest[:sep]
	tool := rest[sep+2:]
	if !strings.Contains(server, "slack") {
		return false
	}
	for _, bad := range slackMutatingTokens {
		if strings.Contains(tool, bad) {
			return false
		}
	}
	for _, good := range slackReadOnlyTokens {
		if strings.Contains(tool, good) {
			return true
		}
	}
	return false
}

var linkMutatingExtraTokens = []string{
	"comment", "transition", "assign", "merge", "executewrite", "executedestructive",
	"publish", "trigger", "exec_", "_exec", "shell", "terminal", "click", "navigate", "eval", "javascript",
}

var linkReadOnlyExtraTokens = []string{
	"issue", "page", "content", "document", "doc", "pull", "commit", "diff",
	"discover", "resource", "jira", "confluence", "executeread", "lookup",
}

// isAllowedLinkResolveTool permits read-only MCP lookup tools across connected
// providers (Jira/Atlassian, Confluence, Slack, Linear, Notion, GitHub, Feishu)
// plus ToolSearch and WebFetch, while blocking all mutating, browser-control,
// shell, and filesystem tools.
func isAllowedLinkResolveTool(name string) bool {
	trimmed := strings.TrimSpace(name)
	switch trimmed {
	case "ToolSearch", "MCPSearch", "WebFetch", "ReadMcpResourceTool", "ListMcpResourcesTool":
		return true
	}
	low := strings.ToLower(trimmed)
	rest, ok := strings.CutPrefix(low, "mcp__")
	if !ok {
		return false
	}
	sep := strings.LastIndex(rest, "__")
	if sep <= 0 || sep+2 >= len(rest) {
		return false
	}
	tool := rest[sep+2:]
	for _, bad := range slackMutatingTokens {
		if strings.Contains(tool, bad) {
			return false
		}
	}
	for _, bad := range linkMutatingExtraTokens {
		if strings.Contains(tool, bad) {
			return false
		}
	}
	for _, good := range slackReadOnlyTokens {
		if strings.Contains(tool, good) {
			return true
		}
	}
	for _, good := range linkReadOnlyExtraTokens {
		if strings.Contains(tool, good) {
			return true
		}
	}
	return false
}

func firstNonEmptySync(ss ...string) string {
	for _, s := range ss {
		if t := strings.TrimSpace(s); t != "" {
			return t
		}
	}
	return ""
}

func friendlySlackToolStage(toolName string) string {
	low := strings.ToLower(strings.TrimSpace(toolName))
	if sep := strings.LastIndex(low, "__"); sep >= 0 && sep+2 < len(low) {
		return low[sep+2:]
	}
	return ""
}

func inferSlackConnectorFromTool(toolName string) string {
	trimmed := strings.TrimSpace(toolName)
	low := strings.ToLower(trimmed)
	if !strings.HasPrefix(low, "mcp__") {
		return ""
	}
	rest := trimmed[5:]
	sep := strings.LastIndex(rest, "__")
	if sep <= 0 {
		return ""
	}
	srv := rest[:sep]
	if !strings.Contains(strings.ToLower(srv), "slack") {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(srv), "claude_ai_") {
		return "claude.ai " + strings.ReplaceAll(srv[len("claude_ai_"):], "_", " ")
	}
	return srv
}

func parseAssistantPreview(raw json.RawMessage) (text string, toolStage string, connector string) {
	var env struct {
		Message struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
				Name string `json:"name"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return "", "", ""
	}
	var parts []string
	for _, c := range env.Message.Content {
		switch c.Type {
		case "text":
			if t := strings.TrimSpace(c.Text); t != "" {
				parts = append(parts, t)
			}
		case "tool_use":
			if connector == "" {
				connector = inferSlackConnectorFromTool(c.Name)
			}
			if stage := friendlySlackToolStage(c.Name); stage != "" && toolStage == "" {
				toolStage = stage
			}
		}
	}
	return strings.Join(parts, "\n"), toolStage, connector
}

func parseTurnResult(raw json.RawMessage) (string, error) {
	var res struct {
		Subtype string   `json:"subtype"`
		IsError bool     `json:"is_error"`
		Result  string   `json:"result"`
		Errors  []string `json:"errors"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	if res.IsError || (res.Subtype != "" && res.Subtype != "success") {
		msg := strings.TrimSpace(res.Result)
		if msg == "" && len(res.Errors) > 0 {
			msg = strings.TrimSpace(res.Errors[0])
		}
		if msg == "" {
			msg = "Slack MCP sync failed (" + res.Subtype + ")"
		}
		return "", errors.New(msg)
	}
	return strings.TrimSpace(res.Result), nil
}

func buildSlackMCPSyncPrompt(cfg todos.SlackSyncConfig, existingTitles []string, now time.Time) string {
	// Always scan at least the rolling lookback window (default 24h) even when
	// LastSyncedAt is recent: Slack search indexing can lag by several minutes,
	// and Go-side messageTs/threadTs watermark deduplication guarantees zero
	// duplicate drafts while catching new @mentions inside older threads.
	lookback := time.Duration(cfg.EffectiveLookbackHours()) * time.Hour
	since := now.Add(-lookback)
	checkpointNote := ""
	if !cfg.LastSyncedAt.IsZero() {
		cursor := cfg.LastSyncedAt.Add(-15 * time.Minute)
		if cursor.Before(since) {
			since = cursor
		}
		maxSince := now.Add(-168 * time.Hour)
		if since.Before(maxSince) {
			since = maxSince
		}
		checkpointNote = fmt.Sprintf(" (last sync checkpoint: %s — prioritize messages & new thread replies after this checkpoint, plus any unsynced @mentions within the window)",
			cfg.LastSyncedAt.In(now.Location()).Format("2006-01-02 15:04 -07:00"))
	}

	var scopes []string
	if cfg.IncludeMentions {
		scopes = append(scopes,
			"- Direct `@mentions` of me (`<@MY_USER_ID>`) across ALL public channels, private channels, group DMs, AND **new replies inside older/existing threads**:\n"+
				"  * STEP 1 (Mandatory): Call `slack_read_user_profile` (with empty args `{}`) FIRST to get my real Slack `user_id` (e.g. `U04...`) and username/display name. Note: in Slack search, `to:me` ONLY searches 1-on-1 DMs and misses all channel/thread `@mentions`, and literal `\"@me\"` does NOT match `<@MY_USER_ID>`!\n"+
				"  * STEP 2 (Mandatory): Call `slack_search_public_and_private` with `query: \"<@MY_USER_ID> after:YYYY-MM-DD\"`, `sort: \"timestamp\"`, `sort_dir: \"desc\"` (NEVER leave `sort` on default relevance score, which buries short recent thread replies like `@me 这个再看下`!).\n"+
				"  * STEP 3 (Thread expansion): Whenever ANY search hit is inside a thread (has `thread_ts` or `?thread_ts=` in `permalink`, even if the parent thread started days/weeks ago!), call `slack_read_thread` on `(channel_id, thread_ts)` to read the parent context + latest replies.")
	}
	if cfg.EffectiveDirectMessages() {
		dmScope := "- Personal 1-on-1 direct messages (`im`) and small group DMs (`mpim`): in personal DMs people almost NEVER write `@me`, so:\n" +
			"  * Query DM conversations via `slack_search_public_and_private` with `channel_types: \"im,mpim\"`, `sort: \"timestamp\"`, `sort_dir: \"desc\"`, `after:...`; AND\n" +
			"  * BYPASS SLACK SEARCH INDEX LAG FOR BRAND-NEW MESSAGES: Slack's search index often lags by several minutes and misses messages sent moments ago! Also list my recent DM / group-DM channels (e.g. `slack_list_user_channels` / channel list for `im,mpim`) and call `slack_read_channel` directly on the most recently active human DM / group-DM channels (real-time history, zero search lag). Any request, question, bug report, review link, or task sent to me in a human DM is actionable!"
		if !cfg.IncludeAppMessages {
			dmScope += " IMPORTANT: Skip all Slack App / Bot DM channels (under Slack's Apps section, `USLACKBOT`, `is_bot: true`, `is_app_user: true`, or third-party app DMs like Jira, GitHub, Google Calendar, Sentry, Datadog, PagerDuty, CI/approval bots) — ONLY read DMs with real human colleagues (plus my own Self-DM)!"
		}
		scopes = append(scopes, dmScope)
	}
	if cfg.EffectiveSelfMessages() {
		scopes = append(scopes,
			"- Actionable messages sent BY ME (`from:me`, searched with `sort: \"timestamp\"`, `sort_dir: \"desc\"`): (a) Self-DM / personal memo messages I sent to myself (notes, links, tickets, reminders, TODOs), (b) commitments I made in any DM or channel (e.g. '我来看下', '我晚点修', '我跟进一下', 'I will check/fix this', 'TODO'), AND (c) threads I recently participated in where a teammate subsequently posted a newer reply asking me a follow-up question or action (inspect via `slack_read_thread`)")
	}
	if cfg.IncludeSaved {
		scopes = append(scopes, "- Messages I starred / saved for later (if the Slack MCP exposes saved/starred search or list)")
	}
	if cfg.IncludeAppMessages {
		scopes = append(scopes,
			"- Connected Slack Apps & Bot notifications: include actionable tasks, assigned tickets, PR review requests, approvals, or incident alerts sent to me by connected Slack Apps / Bots (filter out pure informational/resolved noise)")
	}
	channels := cfg.ChannelList()
	if len(channels) > 0 {
		scopes = append(scopes,
			"- Watched channels or specific `@person` DM contacts ("+strings.Join(channels, ", ")+"): when calling `slack_read_channel`, remember Slack channel history lists parent messages by parent `ts` — also check parent messages whose `latest_reply` falls within the sync window and call `slack_read_thread` on them so new `@mentions` or replies in older threads are never missed")
	}
	if len(scopes) == 0 {
		scopes = append(scopes, "- Personal 1-on-1 DMs, direct mentions, thread replies mentioning me, self-memos, and recent work discussions relevant to me")
	}

	var activeTitles, ignoredTitles []string
	for _, rawHint := range existingTitles {
		trimmed := strings.TrimSpace(rawHint)
		if trimmed == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(trimmed, "[IGNORED] "); ok {
			if clean := strings.TrimSpace(rest); clean != "" {
				ignoredTitles = append(ignoredTitles, clean)
			}
			continue
		}
		activeTitles = append(activeTitles, trimmed)
	}

	existingHint := "(none)"
	if len(activeTitles) > 0 {
		limit := min(len(activeTitles), 40)
		existingHint = strings.Join(activeTitles[:limit], " | ")
	}
	ignoredHint := "(none)"
	if len(ignoredTitles) > 0 {
		limit := min(len(ignoredTitles), 30)
		ignoredHint = strings.Join(ignoredTitles[:limit], " | ")
	}

	selfRule := "5. Filter out non-actionable noise: casual greetings, 'ok/+1/收到/thanks', resolved announcements, or items requiring no action from me."
	if cfg.EffectiveSelfMessages() {
		selfRule += " Do NOT discard actionable self-notes/links I sent in my Self-DM or tasks I explicitly committed to handle myself."
	}

	appRule := "6. Connected Slack Apps & Bots are ENABLED: you may include genuinely actionable items from Slack Apps/Bots (set `\"isAppOrBot\": true` on items sent by an App/Bot), while filtering out routine non-actionable bot status noise."
	if !cfg.IncludeAppMessages {
		appRule = "6. CRITICAL — EXCLUDE CONNECTED SLACK APPS & BOTS: Do NOT proactively pull or extract messages from Slack Apps, Integrations, Webhooks, or Bots (any message or DM with `bot_id`, `app_id`, `subtype: \"bot_message\"`, `is_bot: true`, `is_app_user: true`, `USLACKBOT`, or third-party Apps like Jira, GitHub, GitLab, Google Calendar, Zoom, Confluence, Notion, Linear, Sentry, Datadog, PagerDuty, Jenkins, CI/alert/standup/approval bots) — EVEN IF an automated bot message `@mentions` `<@MY_USER_ID>`! Only extract messages written by REAL HUMAN colleagues (or by myself). (If a human colleague shares a Jira/GitHub link and asks me to act on it, DO extract the human colleague's message with `\"isAppOrBot\": false`.)"
	}

	return fmt.Sprintf(
		"You are syncing actionable personal work todo items from Slack using the connected read-only Slack MCP tools.\n"+
			"Current local time: %s\n"+
			"Sync scan window: messages and thread replies updated since %s%s (Slack search date filter hint: after:%s).\n\n"+
			"Target Slack scopes & retrieval steps (keep tool calls focused, up to 6-14 read-only calls):\n%s\n\n"+
			"Already-synced todos & thread watermarks: %s\n"+
			"Recently ignored / dismissed by user (DO NOT re-extract): %s\n\n"+
			"Strict rules:\n"+
			"1. ONLY call read-only Slack MCP search/read/channel/thread/user tools (`ToolSearch` first if needed). NEVER send messages, react, or access local files.\n"+
			"2. CRITICAL — NEW `@MENTIONS` OR FOLLOW-UPS IN EXISTING THREADS: An older thread (even one started days ago, or one already listed in `Already-synced todos`) often receives a NEW reply that `@mentions` me or asks me for a follow-up / re-check / additional change. NEVER skip a new actionable reply whose timestamp `ts` is NEWER than the item's `syncedUpToTs`! Only skip a thread when its latest actionable message for me has `ts <= syncedUpToTs`.\n"+
			"3. CRITICAL — TIMESTAMPS FOR THREAD REPLIES: When the actionable request comes from a reply inside a thread, you MUST set `\"messageTs\"` to that **latest actionable reply's `ts`** (NEVER put the old parent root `thread_ts` into `\"messageTs\"`!), set `\"threadTs\"` to the parent root `thread_ts`, and set `\"permalink\"` to that specific reply's permalink (`.../archives/.../p...?thread_ts=...`). Combine consecutive replies from the same burst into one todo anchored at the newest actionable reply's `messageTs`.\n"+
			"4. CRITICAL — DEDUPLICATE ACROSS CHANNELS, DMs, AND THREADS (SAME TICKET / SAME BUG) & RESPECT IGNORED ITEMS: Multiple messages across different channels, DMs, threads, or my own `from:me` replies often discuss the **same Jira / Linear / GitHub ticket** (e.g. `POS-60536`, `ENG-123`, `owner/repo#42`) or the **same bug/request** (e.g. QA filed a bug in a channel AND sent me a DM or I replied '我来看下'). You MUST consolidate all messages referring to the same ticket key or identical bug into **ONE single todo item** (anchored at the newest actionable message's `messageTs` with combined context in `notes`). Always preserve the exact ticket key (e.g. `POS-60536`) in `title` or `notes`. If a ticket key or task is already listed in `Already-synced todos` (open/active), skip old/already-covered messages with `ts <= syncedUpToTs`, ONLY emitting it when there is a genuinely NEW actionable follow-up, new context, or post-completion reopen strictly newer than `syncedUpToTs` (`ts > syncedUpToTs`). NEVER re-extract any item, ticket, or thread listed in `Recently ignored / dismissed by user` (including older/adjacent messages in that conversation or routine 'ok/收到/+1' replies) unless a teammate posted a brand-new explicit actionable request or escalation strictly newer than its `ignoredUpToTs`.\n"+
			"%s\n"+
			"%s\n"+
			"7. For 1-on-1 DMs (`channelId` starting with `D`), set `channelName` to `@<other person's display name>` (or `@me (Self-DM)` for notes to myself) instead of `#`, and always include `channelId` (`C...`/`D...`/`G...`) whenever available from tool output.\n"+
			"8. Match the language of the Slack conversation (Simplified Chinese for Chinese messages, English for English).\n"+
			"9. If no Slack MCP tools are available at all, return `{\"error\":\"no_slack_mcp\",\"items\":[]}`.\n"+
			"10. Respond with ONLY a single valid JSON object (no markdown fences, no commentary) matching this exact schema:\n"+
			`{"items":[{"actionable":true,"isAppOrBot":false,"title":"<= 40 chars imperative action title","notes":"concise context (include parent thread topic + what the latest @mention/reply asks)","subtasks":["optional step 1","optional step 2"],"category":"dev|review|comm|meeting|ops|general","priority":"high|medium|low","dueAt":"optional RFC3339 or YYYY-MM-DD HH:MM local time inferred from chat","channelId":"C... or D...","channelName":"#channel or @person","senderName":"display name of latest requester","messageTs":"1734410500.002300 (MUST be the latest actionable reply ts, not old root ts)","threadTs":"1734314400.001000 (parent thread_ts when in a thread)","permalink":"https://...slack.com/archives/...","rawSnippet":"<= 240 chars original quote of the latest actionable @mention/message"}]}`,
		now.Format("2006-01-02 15:04:05 -07:00 (Monday)"),
		since.In(now.Location()).Format("2006-01-02 15:04 -07:00"),
		checkpointNote,
		since.In(now.Location()).Add(-24*time.Hour).Format("2006-01-02"),
		strings.Join(scopes, "\n"),
		existingHint,
		ignoredHint,
		selfRule,
		appRule,
	)
}

func buildPasteExtractPrompt(rawText string, now time.Time) string {
	return fmt.Sprintf(
		"Extract concrete, actionable work todo items from the pasted chat messages below (including 1-on-1 personal DMs without @mentions, personal memo notes, and tasks the speaker committed to handle).\n"+
			"Current local time: %s\n\n"+
			"Strict rules:\n"+
			"- Do NOT call any tools, shell commands, or file reads.\n"+
			"- Group messages discussing the same task into a single todo item; ignore casual chatter ('收到', 'ok', '+1', greetings).\n"+
			"- Extract both requests from others (even in 1-on-1 private chat with no @mention) AND self-notes or commitments ('我稍后看下', '我来处理', personal reminders/links).\n"+
			"- Keep the primary language of the pasted text (Simplified Chinese if Chinese).\n"+
			"- Respond with ONLY a single valid JSON object (no markdown fences, no commentary) matching:\n"+
			`  {"items":[{"actionable":true,"title":"<= 40 chars imperative action title","notes":"concise context & details","subtasks":["optional step"],"category":"dev|review|comm|meeting|ops|general","priority":"high|medium|low","dueAt":"optional YYYY-MM-DD HH:MM","channelName":"optional #channel or @person if visible","senderName":"optional sender if visible","rawSnippet":"<= 200 chars key quote"}]}`+"\n\n"+
			"Pasted Chat Log:\n%s",
		now.Format("2006-01-02 15:04 -07:00 (Monday)"),
		smartTruncate(rawText, 4000),
	)
}

type rawExtractedPayload struct {
	Error     string             `json:"error"`
	Connector string             `json:"connector"`
	Channels  []string           `json:"channels"`
	Items     []rawExtractedTodo `json:"items"`
}

type rawExtractedTodo struct {
	Actionable  *bool    `json:"actionable"`
	IsAppOrBot  *bool    `json:"isAppOrBot"`
	Title       string   `json:"title"`
	Notes       string   `json:"notes"`
	Subtasks    []string `json:"subtasks"`
	Checklist   []string `json:"checklist"`
	Category    string   `json:"category"`
	Priority    string   `json:"priority"`
	DueAt       string   `json:"dueAt"`
	ChannelID   string   `json:"channelId"`
	ChannelName string   `json:"channelName"`
	SenderName  string   `json:"senderName"`
	MessageTS   string   `json:"messageTs"`
	ThreadTS    string   `json:"threadTs"`
	Permalink   string   `json:"permalink"`
	RawSnippet  string   `json:"rawSnippet"`
}

func parseExtractedSlackTodosJSON(
	raw string,
	connector string,
	now time.Time,
	cfg todos.SlackSyncConfig,
) (items []todos.Item, outConnector string, channels []string, err error) {
	return parseExtractedTodosJSONInternal(raw, todos.PlatformSlack, connector, now, &cfg)
}

func parseExtractedTodosJSON(
	raw string,
	platform todos.Platform,
	connector string,
	now time.Time,
) (items []todos.Item, outConnector string, channels []string, err error) {
	return parseExtractedTodosJSONInternal(raw, platform, connector, now, nil)
}

func parseExtractedTodosJSONInternal(
	raw string,
	platform todos.Platform,
	connector string,
	now time.Time,
	slackCfg *todos.SlackSyncConfig,
) (items []todos.Item, outConnector string, channels []string, err error) {
	payload := extractTodoJSONPayload(raw)
	if payload == "" {
		return nil, connector, nil, errors.New("AI response did not contain valid todo JSON")
	}

	var env rawExtractedPayload
	if strings.HasPrefix(payload, "[") {
		if uerr := json.Unmarshal([]byte(payload), &env.Items); uerr != nil {
			return nil, connector, nil, fmt.Errorf("parse extracted todo array: %w", uerr)
		}
	} else {
		if uerr := json.Unmarshal([]byte(payload), &env); uerr != nil {
			return nil, connector, nil, fmt.Errorf("parse extracted todo JSON: %w", uerr)
		}
	}

	if strings.EqualFold(strings.TrimSpace(env.Error), "no_slack_mcp") {
		return nil, connector, nil, todos.ErrSlackMCPNotConfigured
	}
	outConnector = strings.TrimSpace(env.Connector)
	if outConnector == "" {
		outConnector = connector
	}

	loc := time.Local
	if !now.IsZero() && now.Location() != nil {
		loc = now.Location()
	}

	var explicitWatched map[string]bool
	excludeApps := slackCfg != nil && !slackCfg.IncludeAppMessages
	if excludeApps {
		explicitWatched = map[string]bool{}
		for _, ch := range slackCfg.ChannelList() {
			explicitWatched[strings.ToLower(strings.TrimSpace(ch))] = true
		}
	}

	out := make([]todos.Item, 0, len(env.Items))
	for _, cand := range env.Items {
		if cand.Actionable != nil && !*cand.Actionable {
			continue
		}
		title := strings.TrimSpace(cand.Title)
		if title == "" {
			continue
		}
		stepsRaw := cand.Subtasks
		if len(stepsRaw) == 0 {
			stepsRaw = cand.Checklist
		}
		var checklist []todos.SubTask
		for _, st := range stepsRaw {
			if s := strings.TrimSpace(st); s != "" {
				checklist = append(checklist, todos.SubTask{Title: s})
			}
		}
		due := parseFlexibleDueTime(cand.DueAt, loc)
		chID := strings.TrimSpace(cand.ChannelID)
		sender := strings.TrimPrefix(strings.TrimSpace(cand.SenderName), "@")
		src := todos.NormalizeSlackSource(todos.Source{
			Platform:   platform,
			Connector:  outConnector,
			ChannelID:  chID,
			SenderName: sender,
			MessageTS:  strings.TrimSpace(cand.MessageTS),
			ThreadTS:   strings.TrimSpace(cand.ThreadTS),
			Permalink:  sanitizeSlackLink(cand.Permalink),
			RawSnippet: strings.TrimSpace(cand.RawSnippet),
		})
		src.ChannelName = normalizeExtractedSlackChannelName(cand.ChannelName, src.ChannelID, sender, platform)
		src.MessageAt = parseSlackTS(firstNonEmptySync(src.MessageTS, src.ThreadTS))

		if excludeApps && !isExplicitlyWatchedSlackSource(src, explicitWatched) {
			if (cand.IsAppOrBot != nil && *cand.IsAppOrBot) || isLikelySlackAppOrBotSource(src) {
				continue
			}
		}

		out = append(out, todos.Item{
			Title:       title,
			Notes:       strings.TrimSpace(cand.Notes),
			Checklist:   checklist,
			Status:      todos.StatusInbox,
			Category:    todos.NormalizeCategory(todos.Category(cand.Category)),
			Priority:    todos.NormalizePriority(todos.Priority(cand.Priority)),
			DueAt:       due,
			Source:      src,
			Fingerprint: todos.ComputeFingerprint(src),
		})
	}
	return out, outConnector, env.Channels, nil
}

var knownSlackAppIdentityNames = map[string]bool{
	"slackbot":           true,
	"uslackbot":          true,
	"jira":               true,
	"jira cloud":         true,
	"jira server":        true,
	"confluence":         true,
	"confluence cloud":   true,
	"github":             true,
	"github actions":     true,
	"gitlab":             true,
	"bitbucket":          true,
	"linear":             true,
	"notion":             true,
	"asana":              true,
	"trello":             true,
	"monday.com":         true,
	"clickup":            true,
	"google calendar":    true,
	"outlook calendar":   true,
	"zoom":               true,
	"google drive":       true,
	"google docs":        true,
	"figma":              true,
	"sentry":             true,
	"datadog":            true,
	"pagerduty":          true,
	"opsgenie":           true,
	"new relic":          true,
	"grafana":            true,
	"prometheus":         true,
	"alertmanager":       true,
	"jenkins":            true,
	"circleci":           true,
	"buildkite":          true,
	"argo cd":            true,
	"argocd":             true,
	"vercel":             true,
	"netlify":            true,
	"polly":              true,
	"geekbot":            true,
	"standuply":          true,
	"donut":              true,
	"zapier":             true,
}

func isExplicitlyWatchedSlackSource(src todos.Source, watched map[string]bool) bool {
	if len(watched) == 0 {
		return false
	}
	if id := strings.ToLower(strings.TrimSpace(src.ChannelID)); id != "" && watched[id] {
		return true
	}
	if ch := strings.ToLower(strings.TrimSpace(src.ChannelName)); ch != "" {
		if watched[ch] || watched["#"+strings.TrimPrefix(ch, "#")] || watched["@"+strings.TrimPrefix(ch, "@")] {
			return true
		}
	}
	if sender := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(src.SenderName), "@")); sender != "" {
		if watched["@"+sender] {
			return true
		}
	}
	return false
}

func isLikelySlackAppOrBotSource(src todos.Source) bool {
	if looksLikeSlackAppName(src.SenderName) {
		return true
	}
	ch := strings.TrimSpace(src.ChannelName)
	if strings.HasPrefix(ch, "@") || strings.HasPrefix(src.ChannelID, "D") {
		if looksLikeSlackAppName(strings.TrimPrefix(ch, "@")) {
			return true
		}
	}
	return false
}

func looksLikeSlackAppName(raw string) bool {
	low := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
	if low == "" || low == "me" || strings.HasPrefix(low, "me (") {
		return false
	}
	for _, marker := range []string{"[app]", "(app)", "[bot]", "(bot)", "webhook"} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	for _, suffix := range []string{" bot", "-bot", "_bot", " app"} {
		if strings.HasSuffix(low, suffix) {
			return true
		}
	}
	// Strip trailing bracket/paren annotations (e.g. "Jira Cloud (Official)") before catalog match.
	base := low
	if idx := strings.IndexAny(base, "(["); idx > 0 {
		base = strings.TrimSpace(base[:idx])
	}
	return knownSlackAppIdentityNames[low] || knownSlackAppIdentityNames[base]
}

func normalizeExtractedSlackChannelName(rawName, channelID, sender string, platform todos.Platform) string {
	ch := strings.TrimSpace(rawName)
	if platform != todos.PlatformSlack {
		return ch
	}
	low := strings.ToLower(ch)
	isDM := strings.HasPrefix(channelID, "D") ||
		low == "dm" ||
		low == "direct message" ||
		low == "私信" ||
		strings.HasPrefix(low, "dm ") ||
		strings.HasPrefix(low, "dm·") ||
		strings.HasPrefix(low, "dm:")
	if isDM {
		if ch == "" || low == "dm" || low == "direct message" || low == "私信" {
			if sender != "" {
				return "@" + sender
			}
			return "DM"
		}
		if strings.HasPrefix(ch, "#") {
			return "@" + strings.TrimPrefix(ch, "#")
		}
		if !strings.HasPrefix(ch, "@") && !strings.HasPrefix(low, "dm") {
			return "@" + ch
		}
		return ch
	}
	if ch != "" && !strings.HasPrefix(ch, "#") && !strings.HasPrefix(ch, "@") {
		return "#" + ch
	}
	return ch
}

func extractTodoJSONPayload(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Prefer fenced ```json ... ``` blocks when the model emitted leading prose.
	if idx := strings.Index(s, "```"); idx >= 0 {
		rest := s[idx+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
			if end := strings.Index(rest, "```"); end >= 0 {
				candidate := strings.TrimSpace(rest[:end])
				if json.Valid([]byte(candidate)) {
					return candidate
				}
			}
		}
	}
	// Scan for the outermost valid JSON object or array.
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{':
			for j := len(s) - 1; j > i; j-- {
				if s[j] == '}' && json.Valid([]byte(s[i:j+1])) {
					return s[i : j+1]
				}
			}
		case '[':
			for j := len(s) - 1; j > i; j-- {
				if s[j] == ']' && json.Valid([]byte(s[i:j+1])) {
					return s[i : j+1]
				}
			}
		}
	}
	return ""
}

func parseFlexibleDueTime(raw string, loc *time.Location) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if loc == nil {
		loc = time.Local
	}
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
	} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return &t
		}
	}
	if d, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		endOfWorkday := time.Date(d.Year(), d.Month(), d.Day(), 18, 0, 0, 0, loc)
		return &endOfWorkday
	}
	return nil
}

func parseSlackTS(ts string) time.Time {
	ts = strings.TrimSpace(ts)
	if ts == "" {
		return time.Time{}
	}
	secPart, _, _ := strings.Cut(ts, ".")
	var sec int64
	for _, ch := range secPart {
		if ch < '0' || ch > '9' {
			return time.Time{}
		}
		sec = sec*10 + int64(ch-'0')
	}
	if sec <= 1_000_000_000 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

func sanitizeSlackLink(raw string) string {
	s := strings.TrimSpace(raw)
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "slack://") {
		return s
	}
	return ""
}

func fallbackExtractPaste(text string, now time.Time) []todos.Item {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var firstLine string
	for _, ln := range lines {
		s := strings.TrimLeft(strings.TrimSpace(ln), "-*•0123456789.) ")
		if s != "" {
			firstLine = s
			break
		}
	}
	if firstLine == "" {
		return nil
	}
	title := smartTruncate(firstLine, 42)
	src := todos.Source{
		Platform:   todos.PlatformPaste,
		RawSnippet: smartTruncate(text, 400),
		MessageAt:  now,
	}
	return []todos.Item{
		{
			Title:       title,
			Notes:       smartTruncate(text, 800),
			Status:      todos.StatusInbox,
			Category:    todos.CategoryGeneral,
			Priority:    todos.PriorityMedium,
			Source:      src,
			Fingerprint: todos.ComputeFingerprint(src),
		},
	}
}

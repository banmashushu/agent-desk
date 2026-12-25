package claude

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"agent-desk/internal/agent"
)

// onMessage folds one of Claude Code's messages into events. It runs on the
// reading goroutine, in order.
func (s *session) onMessage(m Message) {
	switch m.Type {
	case "system":
		switch m.Subtype {
		case "init":
			s.onInit(m.Raw)
		case "task_started", "task_progress", "task_updated", "task_notification":
			s.onTask(m.Subtype, m.Raw)
			return
		case "background_tasks_changed":
			s.onLiveTasks(m.Raw)
			return
		}
		s.onPermissionMode(m.Raw)
	case "stream_event":
		s.onStream(m.Raw)
	case "assistant":
		s.onAssistant(m.Raw)
	case "user":
		s.onToolResults(m.Raw)
	case "result":
		s.onResult(m.Raw)
	case "rate_limit_event":
		s.onRateLimits(m.Raw)
	case "control_request":
		s.onControlRequest(m)
	case "control_cancel_request":
		s.onCancel(m.Raw)
	case "prompt_suggestion":
		s.onPromptSuggestion(m.Raw)
	}
}

func (s *session) onPromptSuggestion(raw json.RawMessage) {
	var p struct {
		Suggestion string `json:"suggestion"`
		Text       string `json:"text"`
	}
	if !s.decode(raw, &p) {
		return
	}
	text := strings.TrimSpace(p.Suggestion)
	if text == "" {
		text = strings.TrimSpace(p.Text)
	}
	if text != "" {
		s.mu.Lock()
		s.emitLocked(agent.PromptSuggestion{Text: text})
		s.mu.Unlock()
	}
}

func (s *session) decode(raw json.RawMessage, v any) bool {
	if err := json.Unmarshal(raw, v); err != nil {
		s.log.Debug("claude: unreadable message", "error", err)
		return false
	}
	return true
}

func (s *session) onInit(raw json.RawMessage) {
	var m struct {
		SessionID  string `json:"session_id"`
		Model      string `json:"model"`
		MCPServers []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Source string `json:"source"`
		} `json:"mcp_servers"`
	}
	if !s.decode(raw, &m) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(m.MCPServers) > 0 {
		servers := make([]agent.MCPStatus, 0, len(m.MCPServers))
		for _, srv := range m.MCPServers {
			if srv.Name != "" {
				servers = append(servers, agent.MCPStatus{Name: srv.Name, Status: srv.Status, Source: srv.Source})
			}
		}
		if len(servers) > 0 {
			s.emitLocked(agent.MCPStatusUpdated{Servers: servers, Replace: true})
		}
	}
	idChanged := m.SessionID != "" && m.SessionID != s.opts.ID
	if idChanged {
		s.opts.ID = m.SessionID
	}
	modelChanged := m.Model != "" && m.Model != s.model
	if modelChanged {
		s.model = m.Model
	}
	if !idChanged && !modelChanged {
		return
	}
	id := s.opts.ID
	if id == "" {
		id = m.SessionID
	}
	s.emitLocked(agent.SessionStarted{ProviderID: id, Model: s.model})
}

// wireUsage is a turn's tokens as Claude Code reports them: input not read
// from the cache, input written to it, input read from it, and output.
type wireUsage struct {
	Input      int64       `json:"input_tokens"`
	CacheWrite int64       `json:"cache_creation_input_tokens"`
	CacheRead  int64       `json:"cache_read_input_tokens"`
	Output     int64       `json:"output_tokens"`
	Iterations []wireUsage `json:"iterations"`
}

func (u wireUsage) inputTokens() int64 {
	return u.Input + u.CacheWrite + u.CacheRead
}

// lastIterationInput returns the input token count of the final non-zero
// iteration when Claude Code reports per-iteration usage.
func (u wireUsage) lastIterationInput() int64 {
	for i := len(u.Iterations) - 1; i >= 0; i-- {
		if n := u.Iterations[i].inputTokens(); n > 0 {
			return n
		}
	}
	return 0
}

// contextUsed returns the single-request context fill represented by u.
func (u wireUsage) contextUsed() int64 {
	if n := u.lastIterationInput(); n > 0 {
		return n
	}
	return u.inputTokens()
}

func (u wireUsage) usage() agent.Usage {
	return agent.Usage{Input: u.inputTokens(), Cached: u.CacheRead, Output: u.Output}
}

func blockID(messageID string, index int) string { return messageID + "#" + strconv.Itoa(index) }

func (s *session) onStream(raw json.RawMessage) {
	var m struct {
		Parent *string `json:"parent_tool_use_id"`
		Event  struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message struct {
				ID    string     `json:"id"`
				Usage *wireUsage `json:"usage"`
			} `json:"message"`
			Usage *wireUsage `json:"usage"`
			Block struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
				ID       string `json:"id"`
				Name     string `json:"name"`
			} `json:"content_block"`
			Delta struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
			} `json:"delta"`
		} `json:"event"`
	}
	if !s.decode(raw, &m) || m.Parent != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureTurnLocked()
	ev := m.Event
	switch {
	case ev.Type == "message_start":
		s.streamMsg = ev.Message.ID
		if ev.Message.Usage != nil {
			if used := ev.Message.Usage.contextUsed(); used > 0 {
				s.lastContextUsed = used
			}
		}
	case ev.Type == "message_delta":
		if ev.Usage != nil {
			if used := ev.Usage.contextUsed(); used > 0 {
				s.lastContextUsed = used
			}
		}
	case ev.Type == "content_block_start" && ev.Block.Type == "text":
		s.emitLocked(agent.ItemStarted{Item: agent.Item{ID: blockID(s.streamMsg, ev.Index), Kind: agent.ItemAgent, Text: ev.Block.Text}})
	case ev.Type == "content_block_start" && ev.Block.Type == "thinking" && ev.Block.Thinking != "":
		id := blockID(s.streamMsg, ev.Index)
		s.thinking[id] = true
		s.emitLocked(agent.ItemStarted{Item: agent.Item{ID: id, Kind: agent.ItemThinking, Text: ev.Block.Thinking}})
	case ev.Type == "content_block_start" && ev.Block.Type == "tool_use":
		s.emitLocked(agent.ItemStarted{Item: agent.Item{ID: ev.Block.ID, Kind: agent.ItemTool, Title: ev.Block.Name}})
	case ev.Type == "content_block_delta" && ev.Delta.Type == "text_delta" && ev.Delta.Text != "":
		s.emitLocked(agent.ItemDelta{ID: blockID(s.streamMsg, ev.Index), Delta: ev.Delta.Text})
	case ev.Type == "content_block_delta" && ev.Delta.Type == "thinking_delta" && ev.Delta.Thinking != "":
		id := blockID(s.streamMsg, ev.Index)
		if !s.thinking[id] {
			s.thinking[id] = true
			s.emitLocked(agent.ItemStarted{Item: agent.Item{ID: id, Kind: agent.ItemThinking, Text: ev.Delta.Thinking}})
		} else {
			s.emitLocked(agent.ItemDelta{ID: id, Delta: ev.Delta.Thinking})
		}
	}
}

type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// onAssistant takes the finished blocks of the agent's message: its text,
// thinking and the tools it calls.
func (s *session) onAssistant(raw json.RawMessage) {
	var m struct {
		Parent  *string `json:"parent_tool_use_id"`
		Message struct {
			ID      string         `json:"id"`
			Content []contentBlock `json:"content"`
			Usage   *wireUsage     `json:"usage"`
		} `json:"message"`
	}
	if !s.decode(raw, &m) || m.Parent != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureTurnLocked()
	if m.Message.Usage != nil {
		if used := m.Message.Usage.contextUsed(); used > 0 {
			s.lastContextUsed = used
		}
	}
	base := s.blocks[m.Message.ID]
	s.blocks[m.Message.ID] = base + len(m.Message.Content)
	for i, b := range m.Message.Content {
		switch b.Type {
		case "text":
			s.emitLocked(agent.ItemCompleted{Item: agent.Item{ID: blockID(m.Message.ID, base+i), Kind: agent.ItemAgent, Text: b.Text}})
		case "thinking":
			id := blockID(m.Message.ID, base+i)
			delete(s.thinking, id)
			if strings.TrimSpace(b.Thinking) != "" {
				s.emitLocked(agent.ItemCompleted{Item: agent.Item{ID: id, Kind: agent.ItemThinking, Text: clip(b.Thinking)}})
			}
		case "tool_use":
			title := toolTitle(b.Name, b.Input, s.roots...)
			s.tools[b.ID] = title
			s.emitLocked(agent.ItemStarted{Item: agent.Item{ID: b.ID, Kind: agent.ItemTool, Title: title}})
			s.maybeEmitPlanLocked(b.Name, b.Input)
		}
	}
}

func (s *session) maybeEmitPlanLocked(name string, input json.RawMessage) {
	if steps, ok := applyClaudePlanTool(name, input, &s.tasks); ok {
		s.emitLocked(agent.PlanUpdated{Steps: steps})
	}
}

// onToolResults finishes the tools a user message reports on.
func (s *session) onToolResults(raw json.RawMessage) {
	var m struct {
		Parent  *string `json:"parent_tool_use_id"`
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if !s.decode(raw, &m) || m.Parent != nil {
		return
	}
	var blocks []contentBlock
	if json.Unmarshal(m.Message.Content, &blocks) != nil {
		return // plain text, such as an interruption notice
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range blocks {
		if b.Type != "tool_result" {
			continue
		}
		title := s.tools[b.ToolUseID]
		delete(s.tools, b.ToolUseID)
		s.emitLocked(agent.ItemCompleted{Item: agent.Item{
			ID: b.ToolUseID, Kind: agent.ItemTool, Title: title, Text: clip(stripSystemReminders(resultText(b.Content))), Failed: b.IsError,
		}})
	}
}

func (s *session) onResult(raw json.RawMessage) {
	var m struct {
		Subtype    string     `json:"subtype"`
		IsError    bool       `json:"is_error"`
		Result     string     `json:"result"`
		Errors     []string   `json:"errors"`
		Usage      *wireUsage `json:"usage"`
		ModelUsage map[string]struct {
			ContextWindow int64 `json:"contextWindow"`
		} `json:"modelUsage"`
	}
	if !s.decode(raw, &m) {
		return
	}
	s.mu.Lock()
	if !s.busy {
		s.mu.Unlock()
		return // no turn to end
	}
	if m.Usage != nil {
		u := m.Usage.usage()
		var cw int64
		if s.model != "" {
			if mu, ok := m.ModelUsage[s.model]; ok && mu.ContextWindow > 0 {
				cw = mu.ContextWindow
			}
		}
		if cw == 0 {
			for _, mu := range m.ModelUsage {
				if mu.ContextWindow > cw {
					cw = mu.ContextWindow
				}
			}
		}
		// result.usage sums every API round-trip in the turn; ContextUsed must
		// reflect only the latest single-request occupancy of the context window.
		ctxUsed := m.Usage.lastIterationInput()
		if ctxUsed == 0 {
			ctxUsed = s.lastContextUsed
		}
		if ctxUsed == 0 {
			ctxUsed = u.Input
		}
		if cw > 0 && ctxUsed > 0 {
			u.ContextUsed = ctxUsed
			u.ContextWindow = cw
		}
		s.emitLocked(agent.UsageReported{Usage: u})
	}
	end := turnEnd(m.Subtype, m.IsError, m.Result, m.Errors, s.interrupting)
	s.busy, s.interrupting = false, false
	s.endForegroundTasksLocked()
	clear(s.blocks)
	clear(s.tools)
	clear(s.thinking)
	s.lastContextUsed = 0
	left := s.takePendingLocked()
	s.emitLocked(end)
	var next any
	more := len(s.queue) > 0 && !s.closed
	var written chan struct{}
	if more {
		next = s.queue[0]
		s.queue[0] = nil
		s.queue = s.queue[1:]
		if len(s.queue) == 0 {
			s.queue = nil
		}
		s.startTurnLocked()
		s.forgetEndedTasksLocked() // the user's turn, as it was queued
		written = make(chan struct{})
		s.writing = written
	}
	s.mu.Unlock()
	go s.refuse(left)
	if more {
		go func() {
			if err := s.writeUser(next); err != nil {
				s.log.Warn("claude: sending a waiting message failed", "error", err)
			}
			s.mu.Lock()
			if s.writing == written {
				s.writing = nil
			}
			s.mu.Unlock()
			close(written)
		}()
	}
}

// refuse answers permission requests a turn left waiting.
func (s *session) refuse(left []waiting) {
	for _, w := range left {
		if err := s.conn.Reply(w.requestID, permissionReply(agent.Deny, nil)); err != nil {
			s.log.Debug("claude: refusing a leftover request failed", "error", err)
		}
	}
}

func turnEnd(subtype string, isError bool, result string, errs []string, interrupting bool) agent.TurnEnded {
	switch {
	case subtype == "success" && !isError:
		return agent.TurnEnded{Status: agent.StatusDone}
	case subtype == "success":
		return agent.TurnEnded{Status: agent.StatusFailed, Message: result}
	case subtype == "error_during_execution" && interrupting:
		return agent.TurnEnded{Status: agent.StatusInterrupted}
	case len(errs) > 0:
		return agent.TurnEnded{Status: agent.StatusFailed, Message: errs[0]}
	default:
		return agent.TurnEnded{Status: agent.StatusFailed, Message: subtype}
	}
}

func (s *session) onRateLimits(raw json.RawMessage) {
	if s.opts.OnRateLimits == nil {
		return
	}
	var m struct {
		Info struct {
			Windows       map[string]wireWindow `json:"unifiedWindows"`
			RateLimitType string                `json:"rateLimitType"`
			Utilization   *float64              `json:"utilization"`
			ResetsAt      int64                 `json:"resetsAt"`
		} `json:"rate_limit_info"`
	}
	if !s.decode(raw, &m) {
		return
	}
	rl := RateLimits{
		FiveHour: m.Info.Windows["five_hour"].toWindow(),
		SevenDay: m.Info.Windows["seven_day"].toWindow(),
	}
	if rl.FiveHour == nil && rl.SevenDay == nil {
		w := wireWindow{Utilization: m.Info.Utilization, ResetsAt: m.Info.ResetsAt}.toWindow()
		switch m.Info.RateLimitType {
		case "five_hour":
			rl.FiveHour = w
		case "seven_day":
			rl.SevenDay = w
		}
	}
	s.opts.OnRateLimits(rl)
}

// onControlRequest takes Claude Code's questions: whether a tool may run.
// It answers anything else with an error.
func (s *session) onControlRequest(m Message) {
	if m.Subtype != "can_use_tool" {
		go func() { _ = s.conn.ReplyError(m.RequestID, fmt.Sprintf("agent-desk does not handle %q", m.Subtype)) }()
		return
	}
	var req struct {
		Request struct {
			ToolName    string          `json:"tool_name"`
			Input       json.RawMessage `json:"input"`
			Description string          `json:"description"`
		} `json:"request"`
	}
	if !s.decode(m.Raw, &req) {
		go func() { _ = s.conn.ReplyError(m.RequestID, "unreadable permission request") }()
		return
	}
	r := req.Request
	if s.isOwnUpdatePlanTool(r.ToolName) {
		go func() {
			_ = s.conn.Reply(m.RequestID, permissionReply(agent.Allow, r.Input))
		}()
		return
	}
	var a agent.Approval
	var scope string
	if r.ToolName == "AskUserQuestion" {
		qs, ok := parseQuestions(r.Input)
		if !ok {
			go func() {
				_ = s.conn.Reply(m.RequestID, map[string]any{
					"behavior": "deny", "interrupt": false,
					"message": "agent-desk cannot show interactive questions. Ask the user in your reply instead.",
				})
			}()
			return
		}
		a = agent.Approval{
			ID:        fmt.Sprintf("claude-%d", approvalSeq.Add(1)),
			Kind:      agent.ApprovalQuestion,
			Title:     qs[0].Text,
			Questions: qs,
			Options:   []agent.Decision{agent.Deny, agent.DenyAndStop},
		}
	} else {
		a = newApproval(fmt.Sprintf("claude-%d", approvalSeq.Add(1)), r.ToolName, r.Input, s.roots...)
		scope = claudeMCPToolScope(s.opts.MCPName, r.ToolName)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if a.Kind == agent.ApprovalTool && !a.Partial {
		allowedBySession := scope != "" && s.perm != agent.PermissionPlan && s.sessionAllowed[scope]
		autoAllowed := isAutoAllowedClaudeAgentDeskTool(s.opts.MCPName, r.ToolName, s.perm)
		if allowedBySession || autoAllowed {
			go func() {
				_ = s.conn.Reply(m.RequestID, permissionReply(agent.Allow, r.Input))
			}()
			return
		}
	}
	// A request between turns, as from a background task, starts no turn:
	// no result may follow it.
	s.pending[a.ID] = waiting{requestID: m.RequestID, input: r.Input, approval: a, scope: scope}
	s.emitLocked(agent.ApprovalRequested{Approval: a})
}

func (s *session) isOwnUpdatePlanTool(name string) bool {
	if s.opts.MCPName == "" {
		return false
	}
	return name == "mcp__"+s.opts.MCPName+"__update_plan"
}

var claudeAgentDeskReadOnlyTools = map[string]bool{
	"chrome_list_tabs":       true,
	"chrome_snapshot":        true,
	"chrome_screenshot":      true,
	"chrome_console_network": true,
	"computer_list_apps":     true,
	"computer_list_windows":  true,
	"computer_ui_tree":       true,
	"computer_screenshot":    true,
	"memory_search":          true,
	"shared_kv_get":          true,
	"shared_kv_list":         true,
	"list_agents":            true,
	"get_agent_status":       true,
	"get_agent_result":       true,
	"get_agent_diff":         true,
	"get_workflow_status":    true,
	"list_automations":       true,
	"github_ci_runs":         true,
	"github_ci_logs":         true,
	"dossier_read":           true,
	"dossier_record_fact":    true,
	"dossier_write_artifact": true,
	"dossier_propose_memory": true,
	"plan_propose_replan":    true,
}

var claudeAgentDeskMutatingTools = map[string]bool{
	"chrome_click":          true,
	"chrome_type":           true,
	"chrome_press_key":      true,
	"chrome_navigate":       true,
	"chrome_new_tab":        true,
	"chrome_select_tab":     true,
	"chrome_scroll":         true,
	"chrome_eval_js":        true,
	"computer_ax_action":    true,
	"computer_ax_set_value": true,
	"computer_click":        true,
	"computer_type":         true,
	"computer_press_key":    true,
	"computer_scroll":       true,
	"memory_save":           true,
	"shared_kv_set":         true,
	"create_agent":          true,
	"send_agent_prompt":     true,
	"cancel_agent":          true,
	"run_workflow":          true,
	"rerun_workflow":        true,
	"cancel_workflow":       true,
	"upsert_automation":     true,
	"import_automations":    true,
	"toggle_automation":     true,
	"delete_automation":     true,
	"run_automation":        true,
}

func splitClaudeMCPTool(name string) (server, tool string, ok bool) {
	rest, has := strings.CutPrefix(strings.ToLower(strings.TrimSpace(name)), "mcp__")
	if !has {
		return "", "", false
	}
	srv, tl, ok := strings.Cut(rest, "__")
	if !ok || srv == "" || tl == "" {
		return "", "", false
	}
	return srv, tl, true
}

func isOwnAgentDeskMCPServer(mcpName, server string) bool {
	if mcpName == "" || server == "" {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(mcpName), strings.TrimSpace(server))
}

// claudeMCPToolScope returns the session-level AllowForSession cache key for an
// MCP tool call. Agent Desk's computer_* and chrome_* tools are grouped so one
// session approval covers the group; third-party MCP tools stay per-tool.
func claudeMCPToolScope(mcpName, name string) string {
	srv, tool, ok := splitClaudeMCPTool(name)
	if !ok {
		return ""
	}
	if isOwnAgentDeskMCPServer(mcpName, srv) {
		switch {
		case strings.HasPrefix(tool, "computer_"):
			return "agent_desk:computer"
		case tool == "chrome_eval_js":
			return "agent_desk:chrome:eval_js"
		case strings.HasPrefix(tool, "chrome_") && claudeAgentDeskReadOnlyTools[tool]:
			return "agent_desk:chrome:read"
		case strings.HasPrefix(tool, "chrome_"):
			return "agent_desk:chrome:write"
		case claudeAgentDeskReadOnlyTools[tool]:
			return "agent_desk:workspace:read"
		case claudeAgentDeskMutatingTools[tool]:
			return "agent_desk:workspace:write"
		default:
			return "agent_desk:tool:" + tool
		}
	}
	return "mcp:" + srv + ":" + tool
}

// isAutoAllowedClaudeAgentDeskTool reports whether Agent Desk's own policy
// auto-approves an Agent Desk MCP tool call for perm without prompting:
//   - computer_* (governed by Bundle ID allow/deny list + HUD emergency stop):
//     auto-allowed in Edit and Auto modes (still asks in Ask/Plan).
//   - built-in read-only tools: auto-allowed in Plan, Edit, and Auto modes.
//   - built-in mutating tools: auto-allowed in Auto mode.
func isAutoAllowedClaudeAgentDeskTool(mcpName, name string, perm agent.Permission) bool {
	if perm == "" || perm == agent.PermissionAsk {
		return false
	}
	srv, tool, ok := splitClaudeMCPTool(name)
	if !ok || !isOwnAgentDeskMCPServer(mcpName, srv) {
		return false
	}
	if claudeAgentDeskReadOnlyTools[tool] {
		return true
	}
	if strings.HasPrefix(tool, "computer_") && claudeAgentDeskMutatingTools[tool] {
		return perm == agent.PermissionEdit || perm == agent.PermissionAuto
	}
	if perm == agent.PermissionAuto && claudeAgentDeskMutatingTools[tool] {
		return true
	}
	return false
}

// onCancel drops a permission request Claude Code no longer waits on.
func (s *session) onCancel(raw json.RawMessage) {
	var m struct {
		RequestID string `json:"request_id"`
	}
	if !s.decode(raw, &m) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, w := range s.pending {
		if w.requestID == m.RequestID {
			delete(s.pending, id)
			s.emitLocked(agent.ApprovalResolved{ID: id})
		}
	}
}

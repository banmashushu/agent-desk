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
	if m.Model == s.model {
		return
	}
	s.model = m.Model
	id := m.SessionID
	if id == "" {
		id = s.opts.ID
	}
	s.emitLocked(agent.SessionStarted{ProviderID: id, Model: m.Model})
}

// wireUsage is a turn's tokens as Claude Code reports them: input not read
// from the cache, input written to it, input read from it, and output.
type wireUsage struct {
	Input      int64 `json:"input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	Output     int64 `json:"output_tokens"`
}

func (u wireUsage) usage() agent.Usage {
	return agent.Usage{Input: u.Input + u.CacheWrite + u.CacheRead, Cached: u.CacheRead, Output: u.Output}
}

func blockID(messageID string, index int) string { return messageID + "#" + strconv.Itoa(index) }

func (s *session) onStream(raw json.RawMessage) {
	var m struct {
		Parent *string `json:"parent_tool_use_id"`
		Event  struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message struct {
				ID string `json:"id"`
			} `json:"message"`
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
		} `json:"message"`
	}
	if !s.decode(raw, &m) || m.Parent != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureTurnLocked()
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
	switch name {
	case "TodoWrite":
		var p struct {
			Todos []struct {
				Content    string `json:"content"`
				ActiveForm string `json:"activeForm"`
				Status     string `json:"status"`
			} `json:"todos"`
		}
		if json.Unmarshal(input, &p) != nil {
			return
		}
		steps := make([]agent.Step, 0, len(p.Todos))
		for _, td := range p.Todos {
			title := strings.TrimSpace(td.Content)
			if title == "" {
				title = strings.TrimSpace(td.ActiveForm)
			}
			if title == "" {
				continue
			}
			steps = append(steps, agent.Step{
				Title:  title,
				Status: agent.NormalizeStepStatus(td.Status),
			})
		}
		s.emitLocked(agent.PlanUpdated{Steps: steps})
	case "TaskCreate":
		var p struct {
			Subject string `json:"subject"`
		}
		if json.Unmarshal(input, &p) != nil || strings.TrimSpace(p.Subject) == "" {
			return
		}
		id := strconv.Itoa(len(s.tasks) + 1)
		s.tasks = append(s.tasks, claudeTask{id: id, title: strings.TrimSpace(p.Subject), status: agent.StepPending})
		s.emitTasksLocked()
	case "TaskUpdate":
		var p struct {
			TaskID  string `json:"taskId"`
			Subject string `json:"subject"`
			Status  string `json:"status"`
		}
		if json.Unmarshal(input, &p) != nil || p.TaskID == "" {
			return
		}
		for i := range s.tasks {
			if s.tasks[i].id != p.TaskID {
				continue
			}
			if p.Status == "deleted" {
				s.tasks = append(s.tasks[:i], s.tasks[i+1:]...)
			} else {
				if strings.TrimSpace(p.Subject) != "" {
					s.tasks[i].title = strings.TrimSpace(p.Subject)
				}
				if p.Status != "" {
					s.tasks[i].status = agent.NormalizeStepStatus(p.Status)
				}
			}
			s.emitTasksLocked()
			return
		}
	}
}

func (s *session) emitTasksLocked() {
	steps := make([]agent.Step, 0, len(s.tasks))
	for _, t := range s.tasks {
		steps = append(steps, agent.Step{Title: t.title, Status: t.status})
	}
	s.emitLocked(agent.PlanUpdated{Steps: steps})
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
			ID: b.ToolUseID, Kind: agent.ItemTool, Title: title, Text: clip(resultText(b.Content)), Failed: b.IsError,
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
		for _, mu := range m.ModelUsage {
			if mu.ContextWindow > cw {
				cw = mu.ContextWindow
			}
		}
		if cw > 0 {
			u.ContextUsed = u.Input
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
	left := s.takePendingLocked()
	s.emitLocked(end)
	var next any
	more := len(s.queue) > 0 && !s.closed
	var written chan struct{}
	if more {
		next, s.queue = s.queue[0], s.queue[1:]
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
			Windows map[string]wireWindow `json:"unifiedWindows"`
		} `json:"rate_limit_info"`
	}
	if !s.decode(raw, &m) {
		return
	}
	s.opts.OnRateLimits(RateLimits{FiveHour: m.Info.Windows["five_hour"].toWindow(), SevenDay: m.Info.Windows["seven_day"].toWindow()})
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
	var a agent.Approval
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
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	// A request between turns, as from a background task, starts no turn:
	// no result may follow it.
	s.pending[a.ID] = waiting{requestID: m.RequestID, input: r.Input, approval: a}
	s.emitLocked(agent.ApprovalRequested{Approval: a})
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

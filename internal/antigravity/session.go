package antigravity

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/logx"
)

const (
	maxInlineImageBytes = 15 << 20
	closeRPCTimeout     = 2 * time.Second
	maxToolText         = 64 << 10
)

var (
	acpTurnSeq     atomic.Int64
	acpApprovalSeq atomic.Int64
	// acpRunID tells this run's turns from an earlier run's: the server
	// keeps a session's history across restarts, and items are known by
	// ID, so a reply must not take an ID an old one had.
	acpRunID = strings.ToLower(rand.Text())[:10]
)

// nextTurnID is a turn's ID, unique to this run of agent-desk.
func nextTurnID() string {
	return fmt.Sprintf("acp-turn-%s-%d", acpRunID, acpTurnSeq.Add(1))
}

type acpSession struct {
	client  *Client
	id      string
	onEvent func(agent.Event)

	mu         sync.Mutex
	closed     bool
	turnActive bool
	turnCancel context.CancelFunc
	turnID     string

	// Live streaming item state for the current turn.
	itemSeq  int
	liveID   string
	liveKind agent.ItemKind
	liveText strings.Builder
	// tools tracks started tool call titles so updates keep their heading.
	tools map[string]toolState
	// subagents tracks invoke_subagent background tasks and live transcript polling.
	subagents   map[string]subagentTask
	subagentSeq int
	// subagentCalls are subagent tool calls in progress, by toolCallId, so
	// sparse later updates of one merge with what came before.
	subagentCalls    map[string]subagentCall
	background       []agent.BackgroundTask
	pendingEvents    []versionedBgEvent
	bgSeq            uint64
	bgEmitMu         sync.Mutex
	bgEmittedSeq     uint64
	pollStop         chan struct{}
	pollKick         chan struct{}
	pollRunning      bool
	pollInterval     time.Duration
	pollStaleTimeout time.Duration
	now              func() time.Time
	brainDir         string
	parentCache      parentTranscriptCache
	subagentCache    map[string]subagentTranscriptCache

	approvals       map[string]chan agent.Decision
	pendingQuestion *acpPendingQuestion
	questionWaiters map[string]*acpQuestionWaiter
	perm            agent.Permission
	model           string
	effort          string
	onModels        func([]agent.Model)
	sessionAllowed  map[string]bool
}

type toolState struct {
	name     string
	title    string
	output   string
	started  bool
	question bool
	steps    bool
}

var (
	_ agent.Session          = (*acpSession)(nil)
	_ agent.FileSender       = (*acpSession)(nil)
	_ agent.ModelSwitcher    = (*acpSession)(nil)
	_ agent.PermissionSetter = (*acpSession)(nil)
	_ agent.Compacter        = (*acpSession)(nil)
	_ agent.AnswerResponder  = (*acpSession)(nil)
)

func newACPSession(c *Client, id string, onEvent func(agent.Event)) *acpSession {
	return &acpSession{
		client:          c,
		id:              id,
		onEvent:         onEvent,
		tools:           map[string]toolState{},
		subagents:       map[string]subagentTask{},
		approvals:       map[string]chan agent.Decision{},
		questionWaiters: map[string]*acpQuestionWaiter{},
		sessionAllowed:  map[string]bool{},
	}
}

func (s *acpSession) emit(ev agent.Event) {
	if s.onEvent != nil {
		s.onEvent(ev)
	}
}

// Send sends text as a new ACP turn.
func (s *acpSession) Send(ctx context.Context, text string) error {
	return s.SendFiles(ctx, text, nil)
}

// SendFiles sends text and attached files (images as ACP image blocks, other
// files referenced by path) as a new ACP turn.
func (s *acpSession) SendFiles(ctx context.Context, text string, files []string) error {
	blocks, err := buildPromptBlocks(text, files)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return agent.ErrClosed
	}
	if s.turnActive {
		s.mu.Unlock()
		return errors.New("antigravity: a turn is already running")
	}
	turnCtx, cancel := context.WithCancel(context.Background())
	turnID := nextTurnID()
	s.turnActive = true
	s.turnCancel = cancel
	s.turnID = turnID
	s.liveID = ""
	s.liveText.Reset()
	s.pendingQuestion = nil
	clear(s.tools)
	clear(s.subagentCalls)
	s.forgetEndedTasksLocked()
	bgEvs := s.drainVersionedBgEventsLocked()
	s.mu.Unlock()

	s.emitBgEvents(bgEvs)
	s.emit(agent.TurnStarted{TurnID: turnID})

	go s.runTurn(turnCtx, turnID, blocks)
	return nil
}

func (s *acpSession) runTurn(ctx context.Context, turnID string, blocks []map[string]any) {
	endTurn := func(status agent.Status, msg string, emitEnd bool) {
		if emitEnd {
			s.finishTurnTasksForTurn(turnID, status)
		}
		s.mu.Lock()
		closed := s.closed
		s.pendingQuestion = nil
		if s.turnID == turnID {
			s.turnActive = false
			clear(s.tools)
			clear(s.subagentCalls)
			if s.turnCancel != nil {
				s.turnCancel()
				s.turnCancel = nil
			}
		}
		s.mu.Unlock()
		if closed || !emitEnd {
			return
		}
		s.emit(agent.TurnEnded{Status: status, Message: msg})
	}

	for {
		var res struct {
			StopReason string `json:"stopReason"`
			Usage      *struct {
				InputTokens      int64 `json:"inputTokens"`
				OutputTokens     int64 `json:"outputTokens"`
				CachedReadTokens int64 `json:"cachedReadTokens"`
				TotalTokens      int64 `json:"totalTokens"`
			} `json:"usage"`
		}
		err := s.client.call(ctx, "session/prompt", map[string]any{
			"sessionId": s.id,
			"prompt":    blocks,
		}, &res)

		s.mu.Lock()
		liveItem, hasLive := s.takeLiveLocked()
		closed := s.closed
		pq := s.pendingQuestion
		askNow := !closed && err == nil && res.StopReason != "cancelled" && pq != nil && len(pq.questions) > 0
		s.pendingQuestion = nil
		s.mu.Unlock()

		if closed {
			endTurn(agent.StatusInterrupted, "", false)
			return
		}
		if hasLive {
			s.emit(agent.ItemCompleted{Item: liveItem})
		}
		if res.Usage != nil && (res.Usage.InputTokens > 0 || res.Usage.OutputTokens > 0) {
			s.emit(agent.UsageReported{
				Usage: agent.Usage{
					Input:  res.Usage.InputTokens,
					Cached: res.Usage.CachedReadTokens,
					Output: res.Usage.OutputTokens,
				},
			})
		}
		if askNow {
			answerText, decision, ok := s.awaitQuestion(ctx, pq.questions)
			if !ok {
				endTurn(agent.StatusInterrupted, "", true)
				return
			}
			if answerText == "" {
				status := agent.StatusDone
				if decision == agent.DenyAndStop {
					status = agent.StatusInterrupted
				}
				endTurn(status, "", true)
				return
			}
			blocks = []map[string]any{{"type": "text", "text": answerText}}
			continue
		}
		switch {
		case err != nil:
			if errors.Is(err, context.Canceled) {
				endTurn(agent.StatusInterrupted, "", true)
				return
			}
			if errors.Is(err, agent.ErrClosed) {
				endTurn(agent.StatusFailed, "", false)
				return
			}
			endTurn(agent.StatusFailed, err.Error(), true)
		case res.StopReason == "cancelled":
			endTurn(agent.StatusInterrupted, "", true)
		default:
			endTurn(agent.StatusDone, "", true)
		}
		return
	}
}

// Interrupt cancels the running turn via ACP session/cancel, cancels any
// pending permission approvals so the server does not stall waiting for a
// reply, or cancels a pending ask_question wait if the server already yielded
// for user input.
func (s *acpSession) Interrupt(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return agent.ErrClosed
	}
	waitingQuestion := len(s.questionWaiters) > 0
	cancel := s.turnCancel
	var pending map[string]chan agent.Decision
	if len(s.approvals) > 0 {
		pending = s.approvals
		s.approvals = map[string]chan agent.Decision{}
	}
	if !s.turnActive {
		clear(s.tools)
		clear(s.subagentCalls)
	}
	s.mu.Unlock()
	for id, ch := range pending {
		close(ch)
		s.emit(agent.ApprovalResolved{ID: id})
	}
	if waitingQuestion && cancel != nil {
		cancel()
		return nil
	}
	return s.client.notify("session/cancel", map[string]any{"sessionId": s.id})
}

// Compact asks Antigravity to compact conversation context.
func (s *acpSession) Compact(ctx context.Context) error {
	return s.Send(ctx, "/compact")
}

// SetModel updates model and/or thinking level via ACP session/set_config_option.
func (s *acpSession) SetModel(ctx context.Context, model, effort string) error {
	if model != "" {
		if err := s.client.call(ctx, "session/set_config_option", map[string]any{
			"sessionId": s.id,
			"configId":  "model",
			"value":     model,
		}, nil); err != nil {
			// Fall back to session/set_model if the server prefers it.
			if fallbackErr := s.client.call(ctx, "session/set_model", map[string]any{
				"sessionId": s.id,
				"modelId":   model,
			}, nil); fallbackErr != nil {
				return err
			}
		}
	}
	if effort != "" {
		if err := s.client.call(ctx, "session/set_config_option", map[string]any{
			"sessionId": s.id,
			"configId":  "thought_level",
			"value":     effort,
		}, nil); err != nil {
			return err
		}
	}
	return nil
}

// SetPermission updates the ACP session mode.
func (s *acpSession) SetPermission(ctx context.Context, p agent.Permission) error {
	mode := permissionToMode(p)
	if err := s.client.call(ctx, "session/set_mode", map[string]any{
		"sessionId": s.id,
		"modeId":    mode,
	}, nil); err != nil {
		return err
	}
	s.mu.Lock()
	s.perm = p
	if p == agent.PermissionAsk || p == agent.PermissionPlan {
		clear(s.sessionAllowed)
	}
	s.mu.Unlock()
	return nil
}

func permissionToMode(p agent.Permission) string {
	switch p {
	case agent.PermissionPlan:
		return "plan"
	case agent.PermissionEdit:
		return "accept-edits"
	case agent.PermissionAuto:
		return "auto"
	default:
		return "default"
	}
}

func modeToPermission(mode string) (agent.Permission, bool) {
	switch mode {
	case "plan":
		return agent.PermissionPlan, true
	case "default":
		return agent.PermissionAsk, true
	case "accept-edits":
		return agent.PermissionEdit, true
	case "auto":
		return agent.PermissionAuto, true
	default:
		return "", false
	}
}

// Respond resolves a pending session/request_permission approval or dismisses
// a waiting ask_question card.
func (s *acpSession) Respond(approvalID string, d agent.Decision) error {
	s.mu.Lock()
	if ch, ok := s.approvals[approvalID]; ok {
		delete(s.approvals, approvalID)
		s.mu.Unlock()
		select {
		case ch <- d:
		default:
		}
		return nil
	}
	if w, ok := s.questionWaiters[approvalID]; ok {
		delete(s.questionWaiters, approvalID)
		s.mu.Unlock()
		select {
		case w.ch <- acpQuestionReply{decision: d}:
		default:
		}
		return nil
	}
	s.mu.Unlock()
	return agent.ErrNoApproval
}

// Close closes the session and cancels any pending approvals or running turn.
func (s *acpSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.stopTaskPollerLocked()
	clear(s.tools)
	clear(s.subagentCalls)
	clear(s.subagentCache)
	cancel := s.turnCancel
	s.turnCancel = nil
	pending := s.approvals
	s.approvals = map[string]chan agent.Decision{}
	qPending := s.questionWaiters
	s.questionWaiters = map[string]*acpQuestionWaiter{}
	s.pendingQuestion = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	for id, ch := range pending {
		close(ch)
		s.emit(agent.ApprovalResolved{ID: id})
	}
	for id, w := range qPending {
		close(w.ch)
		s.emit(agent.ApprovalResolved{ID: id})
	}
	s.client.unregister(s)

	go func(c *Client, sid string) {
		ctx, stop := context.WithTimeout(context.Background(), closeRPCTimeout)
		defer stop()
		_ = c.call(ctx, "session/close", map[string]any{"sessionId": sid}, nil)
	}(s.client, s.id)
	return nil
}

func (s *acpSession) disconnected(cause error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.stopTaskPollerLocked()
	clear(s.tools)
	clear(s.subagentCalls)
	clear(s.subagentCache)
	cancel := s.turnCancel
	s.turnCancel = nil
	pending := s.approvals
	s.approvals = map[string]chan agent.Decision{}
	qPending := s.questionWaiters
	s.questionWaiters = map[string]*acpQuestionWaiter{}
	s.pendingQuestion = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	for id, ch := range pending {
		close(ch)
		s.emit(agent.ApprovalResolved{ID: id})
	}
	for id, w := range qPending {
		close(w.ch)
		s.emit(agent.ApprovalResolved{ID: id})
	}
	s.emit(agent.Disconnected{Err: cause})
}

func (s *acpSession) onUpdate(raw json.RawMessage) {
	var head struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return
	}
	switch head.SessionUpdate {
	case "agent_message_chunk":
		s.onChunk(raw, agent.ItemAgent)
	case "agent_thought_chunk":
		s.onChunk(raw, agent.ItemThinking)
	case "tool_call":
		s.onToolCall(raw, false)
	case "tool_call_update":
		s.onToolCall(raw, true)
	case "usage_update":
		s.onUsageUpdate(raw)
	case "plan":
		s.onPlanUpdate(raw)
	case "current_mode_update":
		var m struct {
			CurrentModeID string `json:"currentModeId"`
		}
		if json.Unmarshal(raw, &m) == nil {
			if perm, ok := modeToPermission(m.CurrentModeID); ok {
				s.mu.Lock()
				s.perm = perm
				if perm == agent.PermissionAsk || perm == agent.PermissionPlan {
					clear(s.sessionAllowed)
				}
				s.mu.Unlock()
				s.emit(agent.PermissionChanged{Permission: perm, Allowed: true})
			}
		}
	case "config_option_update":
		s.onConfigOptionUpdate(raw)
	}
}

func (s *acpSession) onConfigOptionUpdate(raw json.RawMessage) {
	var p struct {
		ConfigOptions []acpConfigOption `json:"configOptions"`
		ConfigID      string            `json:"configId"`
		ID            string            `json:"id"`
		Category      string            `json:"category"`
		Value         string            `json:"value"`
		CurrentValue  string            `json:"currentValue"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return
	}
	opts := p.ConfigOptions
	if len(opts) == 0 {
		id := strings.TrimSpace(p.ConfigID)
		if id == "" {
			id = strings.TrimSpace(p.ID)
		}
		val := strings.TrimSpace(p.Value)
		if val == "" {
			val = strings.TrimSpace(p.CurrentValue)
		}
		if id != "" || strings.TrimSpace(p.Category) != "" {
			opts = []acpConfigOption{{ID: id, Category: p.Category, CurrentValue: val}}
		}
	}
	if len(opts) == 0 {
		return
	}
	if s.onModels != nil {
		if models := parseModels(acpSessionMeta{ConfigOptions: opts}); len(models) > 0 {
			s.onModels(models)
		}
	}

	var (
		modelChanged string
		permChanged  agent.Permission
		hasPerm      bool
	)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	for _, opt := range opts {
		cat := strings.ToLower(strings.TrimSpace(opt.Category))
		id := strings.ToLower(strings.TrimSpace(opt.ID))
		val := strings.TrimSpace(opt.CurrentValue)
		switch {
		case cat == "model" || id == "model":
			if val != "" && val != s.model {
				s.model = val
				modelChanged = val
			}
		case cat == "thought_level" || id == "thought_level" || cat == "reasoning_effort" || id == "reasoning_effort":
			if val != "" {
				s.effort = val
			}
		case cat == "mode" || id == "mode":
			if perm, ok := modeToPermission(val); ok && perm != s.perm {
				s.perm = perm
				if perm == agent.PermissionAsk || perm == agent.PermissionPlan {
					clear(s.sessionAllowed)
				}
				permChanged = perm
				hasPerm = true
			}
		}
	}
	s.mu.Unlock()

	if modelChanged != "" {
		s.emit(agent.SessionStarted{ProviderID: s.id, Model: modelChanged})
	}
	if hasPerm {
		s.emit(agent.PermissionChanged{Permission: permChanged, Allowed: true})
	}
}

func (s *acpSession) onChunk(raw json.RawMessage, kind agent.ItemKind) {
	var p struct {
		Content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Content.Text == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	var events []agent.Event
	if s.liveID != "" && s.liveKind != kind {
		events = append(events, agent.ItemCompleted{Item: agent.Item{
			ID:   s.liveID,
			Kind: s.liveKind,
			Text: s.liveText.String(),
		}})
		s.liveID = ""
		s.liveText.Reset()
	}
	if s.liveID == "" {
		s.itemSeq++
		prefix := "msg"
		if kind == agent.ItemThinking {
			prefix = "think"
		}
		s.liveID = fmt.Sprintf("%s-%s-%d", prefix, s.turnID, s.itemSeq)
		s.liveKind = kind
		events = append(events, agent.ItemStarted{Item: agent.Item{ID: s.liveID, Kind: kind}})
	}
	s.liveText.WriteString(p.Content.Text)
	events = append(events, agent.ItemDelta{ID: s.liveID, Delta: p.Content.Text})
	s.mu.Unlock()

	for _, ev := range events {
		s.emit(ev)
	}
}

func (s *acpSession) takeLiveLocked() (agent.Item, bool) {
	if s.liveID == "" {
		return agent.Item{}, false
	}
	item := agent.Item{
		ID:   s.liveID,
		Kind: s.liveKind,
		Text: s.liveText.String(),
	}
	s.liveID = ""
	s.liveText.Reset()
	return item, true
}

func (s *acpSession) onToolCall(raw json.RawMessage, isUpdate bool) {
	var p struct {
		ToolCallID string          `json:"toolCallId"`
		Name       string          `json:"name"`
		Title      string          `json:"title"`
		Status     string          `json:"status"`
		Args       json.RawMessage `json:"args"`
		RawInput   json.RawMessage `json:"rawInput"`
		RawOutput  json.RawMessage `json:"rawOutput"`
		Content    json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &p) != nil || p.ToolCallID == "" {
		return
	}
	rawInput := p.RawInput
	if isEmptyJSON(rawInput) {
		rawInput = p.Args
	}
	rawOutput := p.RawOutput
	if isEmptyJSON(rawOutput) {
		rawOutput = p.Content
	}
	toolOut := extractToolOutputs(p.RawOutput, p.Content)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	liveItem, hasLive := s.takeLiveLocked()
	st := s.tools[p.ToolCallID]
	if name := strings.TrimSpace(p.Name); name != "" {
		st.name = name
	}
	if title := formatToolTitle(st.name, p.Title, rawInput); title != "" {
		if strings.TrimSpace(p.Title) != "" || st.title == "" || title != st.name {
			st.title = title
		}
	}
	if toolOut != "" {
		st.output = toolOut
	}
	// Updates may identify a tool solely by its ID and change its display title.
	st.question = st.question || isQuestionTool(st.name, p.Title) || isQuestionTool(st.name, st.title)
	st.steps = st.steps || isStepsTool(st.name, p.Title) || isStepsTool(st.name, st.title)
	isSteps := st.steps
	var startEv, doneEv agent.Event
	if !st.started {
		st.started = true
		startEv = agent.ItemStarted{Item: agent.Item{
			ID:    p.ToolCallID,
			Kind:  agent.ItemTool,
			Title: st.title,
		}}
	}
	s.tools[p.ToolCallID] = st
	if st.question {
		if p.Status == "completed" || p.Status == "failed" {
			if s.pendingQuestion != nil && s.pendingQuestion.toolCallID == p.ToolCallID {
				s.pendingQuestion = nil
			}
		} else if qs, ok := parseACPQuestions(p.RawInput, p.Args); ok {
			s.pendingQuestion = &acpPendingQuestion{
				toolCallID: p.ToolCallID,
				questions:  qs,
			}
		}
	}
	if p.Status == "completed" || p.Status == "failed" {
		doneEv = agent.ItemCompleted{Item: agent.Item{
			ID:     p.ToolCallID,
			Kind:   agent.ItemTool,
			Title:  st.title,
			Text:   st.output,
			Failed: p.Status == "failed",
		}}
		delete(s.tools, p.ToolCallID)
	}
	needPoll := s.trackSubagentToolCallLocked(p.ToolCallID, st.name, p.Title, p.Status, rawInput, rawOutput)
	bgEvs := s.drainVersionedBgEventsLocked()
	s.mu.Unlock()

	if hasLive {
		s.emit(agent.ItemCompleted{Item: liveItem})
	}
	if startEv != nil {
		s.emit(startEv)
	}
	if doneEv != nil {
		s.emit(doneEv)
	}
	s.emitBgEvents(bgEvs)
	if needPoll {
		s.ensureTaskPoller()
	}
	if isSteps && !isEmptyJSON(rawInput) {
		s.emitStepsFromToolInput(rawInput)
	}
}

func (s *acpSession) onPlanUpdate(raw json.RawMessage) {
	if steps, ok := parseACPPlanUpdate(raw); ok {
		s.emit(agent.PlanUpdated{Steps: steps})
	}
}

func parseACPPlanUpdate(raw json.RawMessage) ([]agent.Step, bool) {
	var p struct {
		Entries []struct {
			Content string `json:"content"`
			Title   string `json:"title"`
			Status  string `json:"status"`
		} `json:"entries"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil, false
	}
	steps := make([]agent.Step, 0, len(p.Entries))
	for _, e := range p.Entries {
		title := strings.TrimSpace(e.Content)
		if title == "" {
			title = strings.TrimSpace(e.Title)
		}
		if title == "" {
			continue
		}
		steps = append(steps, agent.Step{
			Title:  title,
			Status: agent.NormalizeStepStatus(e.Status),
		})
	}
	return steps, true
}

func isStepsTool(name, title string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	t := strings.ToLower(strings.TrimSpace(title))
	for _, kw := range []string{"update_steps", "update steps", "update_plan", "todowrite"} {
		if strings.Contains(n, kw) || strings.Contains(t, kw) {
			return true
		}
	}
	return false
}

func parseStepsFromToolInput(raw json.RawMessage) []agent.Step {
	var p struct {
		Steps []struct {
			Title  string `json:"title"`
			Step   string `json:"step"`
			Status string `json:"status"`
		} `json:"steps"`
		Plan []struct {
			Step   string `json:"step"`
			Title  string `json:"title"`
			Status string `json:"status"`
		} `json:"plan"`
		Entries []struct {
			Content string `json:"content"`
			Title   string `json:"title"`
			Status  string `json:"status"`
		} `json:"entries"`
		Todos []struct {
			Content    string `json:"content"`
			ActiveForm string `json:"activeForm"`
			Status     string `json:"status"`
		} `json:"todos"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	var steps []agent.Step
	for _, st := range p.Steps {
		title := strings.TrimSpace(st.Title)
		if title == "" {
			title = strings.TrimSpace(st.Step)
		}
		if title != "" {
			steps = append(steps, agent.Step{Title: title, Status: agent.NormalizeStepStatus(st.Status)})
		}
	}
	if len(steps) > 0 {
		return steps
	}
	for _, st := range p.Plan {
		title := strings.TrimSpace(st.Step)
		if title == "" {
			title = strings.TrimSpace(st.Title)
		}
		if title != "" {
			steps = append(steps, agent.Step{Title: title, Status: agent.NormalizeStepStatus(st.Status)})
		}
	}
	if len(steps) > 0 {
		return steps
	}
	for _, e := range p.Entries {
		title := strings.TrimSpace(e.Content)
		if title == "" {
			title = strings.TrimSpace(e.Title)
		}
		if title != "" {
			steps = append(steps, agent.Step{Title: title, Status: agent.NormalizeStepStatus(e.Status)})
		}
	}
	if len(steps) > 0 {
		return steps
	}
	for _, td := range p.Todos {
		title := strings.TrimSpace(td.Content)
		if title == "" {
			title = strings.TrimSpace(td.ActiveForm)
		}
		if title != "" {
			steps = append(steps, agent.Step{Title: title, Status: agent.NormalizeStepStatus(td.Status)})
		}
	}
	return steps
}

func (s *acpSession) emitStepsFromToolInput(raw json.RawMessage) {
	if steps := parseStepsFromToolInput(raw); len(steps) > 0 {
		s.emit(agent.PlanUpdated{Steps: steps})
	}
}

func (s *acpSession) onUsageUpdate(raw json.RawMessage) {
	var p struct {
		Used int64 `json:"used"`
		Size int64 `json:"size"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Size <= 0 {
		return
	}
	s.emit(agent.UsageReported{
		Usage: agent.Usage{
			ContextUsed:   p.Used,
			ContextWindow: p.Size,
		},
		Total: true,
	})
}

type permissionRequest struct {
	SessionID string `json:"sessionId"`
	ToolCall  struct {
		ToolCallID string          `json:"toolCallId"`
		Name       string          `json:"name"`
		Title      string          `json:"title"`
		Kind       string          `json:"kind"`
		RawInput   json.RawMessage `json:"rawInput"`
	} `json:"toolCall"`
	Options []permissionOption `json:"options"`
}

type permissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

func (s *acpSession) awaitPermission(ctx context.Context, req permissionRequest) (any, error) {
	id := resolveMCPToolIdentity(req.ToolCall.Name, req.ToolCall.Title, req.ToolCall.RawInput)
	scope := toolPermissionScopeFor(req.ToolCall.Name, req.ToolCall.Title, req.ToolCall.RawInput)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	}
	allowedBySession := scope != "" && s.perm != agent.PermissionPlan && s.sessionAllowed[scope]
	autoAllowed := isAutoAllowedAgentDeskToolFor(req.ToolCall.Name, req.ToolCall.Title, req.ToolCall.RawInput, s.perm)
	s.mu.Unlock()

	if allowedBySession || autoAllowed {
		optID := choosePermissionOption(req.Options, agent.Allow)
		if optID == "" && allowedBySession {
			optID = choosePermissionOption(req.Options, agent.AllowForSession)
		}
		if optID != "" {
			return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": optID}}, nil
		}
	}

	aid := fmt.Sprintf("acp-perm-%s-%d", acpRunID, acpApprovalSeq.Add(1))
	ch := make(chan agent.Decision, 1)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	}
	s.approvals[aid] = ch
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		_, still := s.approvals[aid]
		delete(s.approvals, aid)
		s.mu.Unlock()
		if still {
			s.emit(agent.ApprovalResolved{ID: aid})
		}
	}()

	kind := agent.ApprovalCommand
	switch req.ToolCall.Kind {
	case "edit", "delete":
		kind = agent.ApprovalFileChange
	case "read", "search", "fetch", "other":
		kind = agent.ApprovalTool
	}
	if id.isMCP {
		kind = agent.ApprovalTool
	}
	title := formatToolTitle(req.ToolCall.Name, req.ToolCall.Title, req.ToolCall.RawInput)
	detail := strings.TrimSpace(req.ToolCall.Name)
	if detail == "" || strings.EqualFold(detail, "call_mcp_tool") {
		if id.server != "" && id.tool != "" {
			detail = id.server + "." + id.tool
		} else if id.tool != "" {
			detail = id.tool
		}
	}
	if summary := summarizeApprovalInput(req.ToolCall.RawInput); summary != "" {
		if detail != "" {
			detail += "\n" + summary
		} else {
			detail = summary
		}
	}
	opts := approvalDecisions(req.Options)
	// Always offer AllowForSession for tool approvals when allow_once exists so
	// users can approve a Chrome/Computer Use group once per session instead of
	// clicking Allow on every single step.
	if kind == agent.ApprovalTool && scope != "" && hasDecision(opts, agent.Allow) && !hasDecision(opts, agent.AllowForSession) {
		opts = insertAfterAllow(opts, agent.AllowForSession)
	}
	s.emit(agent.ApprovalRequested{Approval: agent.Approval{
		ID:      aid,
		Kind:    kind,
		Title:   title,
		Detail:  detail,
		Options: opts,
	}})

	select {
	case d, ok := <-ch:
		if !ok {
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
		}
		if d == agent.AllowForSession && scope != "" {
			s.mu.Lock()
			s.sessionAllowed[scope] = true
			s.mu.Unlock()
		}
		s.emit(agent.ApprovalResolved{ID: aid})
		optID := choosePermissionOption(req.Options, d)
		if optID == "" {
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
		}
		return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": optID}}, nil
	case <-ctx.Done():
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	}
}

type mcpToolIdentity struct {
	server      string
	tool        string
	isMCP       bool
	isAgentDesk bool
}

var agentDeskReadOnlyTools = map[string]bool{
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

var agentDeskMutatingTools = map[string]bool{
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

func isKnownAgentDeskTool(tool string) bool {
	return agentDeskReadOnlyTools[tool] || agentDeskMutatingTools[tool]
}

func isAgentDeskServerName(srv string) bool {
	if srv == "" || strings.ContainsAny(srv, " \t\r\n/\\:") {
		return false
	}
	return srv == "agent_desk" || strings.HasPrefix(srv, "agent_desk_")
}

// resolveMCPToolIdentity extracts the MCP server and tool name across the ACP
// shapes Antigravity sends: direct prefixed names (mcp_agent_desk_...,
// mcp__agent_desk_...__..., agent_desk_....tool), lazy call_mcp_tool wrappers
// (ServerName/ToolName in RawInput), and title-only permission requests when
// Name is omitted ("MCP Tool computer_ax_action").
//
// Untrusted rawInput fields and arbitrary title substrings are never used to
// classify non-MCP tools as Agent Desk tools.
func resolveMCPToolIdentity(name, title string, rawInput json.RawMessage) mcpToolIdentity {
	var id mcpToolIdentity
	normName := strings.ToLower(strings.TrimSpace(name))
	normTitle := strings.ToLower(strings.TrimSpace(title))

	if normName == "call_mcp_tool" {
		id.isMCP = true
		if len(rawInput) > 0 {
			var m map[string]any
			if json.Unmarshal(rawInput, &m) == nil {
				for _, k := range []string{"ServerName", "serverName", "server_name", "mcpServer", "mcp_server"} {
					if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
						id.server = strings.ToLower(strings.TrimSpace(v))
						break
					}
				}
				for _, k := range []string{"ToolName", "toolName", "tool_name"} {
					if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
						id.tool = strings.ToLower(strings.TrimSpace(v))
						break
					}
				}
			}
		}
	}

	// Parse direct prefixed names such as:
	//   mcp_agent_desk_chrome_click
	//   mcp__agent_desk_faf3fea9__computer_ax_action
	//   agent_desk_faf3fea9.computer_screenshot
	if normName != "" && normName != "call_mcp_tool" {
		if strings.HasPrefix(normName, "mcp_") || strings.HasPrefix(normName, "mcp__") || strings.HasPrefix(normName, "agent_desk.") || strings.HasPrefix(normName, "agent_desk_") {
			id.isMCP = true
			if srv, tool := splitPrefixedMCPName(normName); tool != "" {
				if id.server == "" && srv != "" {
					id.server = srv
				}
				if id.tool == "" {
					id.tool = tool
				}
			}
		}
	}

	// Parse Antigravity's title-based MCP labels ("MCP Tool computer_ax_action"
	// or "MCP Tool agent_desk_faf3fea9/computer_ax_action") ONLY when the ACP
	// request omitted the tool name or used the call_mcp_tool wrapper.
	if normName == "" || normName == "call_mcp_tool" {
		if rest, ok := strings.CutPrefix(normTitle, "mcp tool "); ok {
			id.isMCP = true
			rest = strings.TrimSpace(rest)
			if rest != "" {
				if srv, tool := splitTitleMCPTarget(rest); tool != "" {
					if id.server == "" && srv != "" {
						id.server = srv
					}
					if id.tool == "" {
						id.tool = tool
					}
				}
			}
		}
	}

	// Determine whether this call targets Agent Desk's own MCP server:
	// - Explicit server name matching agent_desk / agent_desk_* -> true.
	// - Explicit non-agent_desk server name -> false (never auto-allow 3rd-party MCP).
	// - Server omitted by ACP (title-only request with empty Name) -> true only
	//   when the tool matches an exact built-in Agent Desk MCP tool name.
	if id.server != "" {
		id.isAgentDesk = isAgentDeskServerName(id.server)
	} else if (normName == "" || normName == "call_mcp_tool") && id.isMCP && isKnownAgentDeskTool(id.tool) {
		id.isAgentDesk = true
	}

	return id
}

func splitPrefixedMCPName(norm string) (server, tool string) {
	if s, ok := strings.CutPrefix(norm, "mcp__"); ok {
		if srv, rest, ok := strings.Cut(s, "__"); ok && srv != "" && rest != "" {
			return srv, rest
		}
	}
	if srv, rest, ok := strings.Cut(norm, "."); ok && rest != "" && isAgentDeskServerName(srv) {
		return srv, rest
	}
	if rest, ok := strings.CutPrefix(norm, "mcp_agent_desk_"); ok && rest != "" {
		for known := range agentDeskReadOnlyTools {
			if rest == known || strings.HasSuffix(rest, "_"+known) {
				return "agent_desk", known
			}
		}
		for known := range agentDeskMutatingTools {
			if rest == known || strings.HasSuffix(rest, "_"+known) {
				return "agent_desk", known
			}
		}
		return "agent_desk", rest
	}
	return "", strings.TrimPrefix(norm, "mcp_")
}

func splitTitleMCPTarget(rest string) (server, tool string) {
	// Take the first token unless a colon/slash/dot splits server and tool.
	token := rest
	if sp := strings.IndexAny(token, " \t("); sp > 0 {
		token = token[:sp]
	}
	for _, sep := range []string{"/", ":", "."} {
		if srv, t, ok := strings.Cut(token, sep); ok && srv != "" && t != "" {
			return srv, t
		}
	}
	if strings.HasPrefix(token, "mcp_") || strings.HasPrefix(token, "mcp__") || strings.HasPrefix(token, "agent_desk.") || strings.HasPrefix(token, "agent_desk_") {
		return splitPrefixedMCPName(token)
	}
	return "", token
}

func toolPermissionScope(name string) string {
	return toolPermissionScopeFor(name, "", nil)
}

func toolPermissionScopeFor(name, title string, rawInput json.RawMessage) string {
	id := resolveMCPToolIdentity(name, title, rawInput)
	if id.isAgentDesk && id.tool != "" {
		group := "workspace"
		switch {
		case strings.HasPrefix(id.tool, "chrome_"):
			group = "chrome"
		case strings.HasPrefix(id.tool, "computer_"):
			group = "computer"
		}
		switch {
		case agentDeskReadOnlyTools[id.tool]:
			return "agent_desk:" + group + ":read"
		case id.tool == "chrome_eval_js":
			return "agent_desk:chrome:eval_js"
		case agentDeskMutatingTools[id.tool]:
			return "agent_desk:" + group + ":write"
		default:
			return "agent_desk:tool:" + id.tool
		}
	}
	if id.isMCP && id.tool != "" {
		if id.server != "" {
			return "mcp:" + id.server + ":" + id.tool
		}
		return "mcp:" + id.tool
	}
	if norm := strings.ToLower(strings.TrimSpace(name)); norm != "" {
		return norm
	}
	return strings.ToLower(strings.TrimSpace(title))
}

const maxApprovalSummaryRunes = 240

func summarizeApprovalInput(raw json.RawMessage) string {
	if isEmptyJSON(raw) {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return ""
	}
	if m, ok := v.(map[string]any); ok {
		// For call_mcp_tool wrappers, summarize Arguments rather than repeating ServerName/ToolName.
		if _, hasSrv := m["ServerName"]; hasSrv {
			v = m["Arguments"]
		} else if _, hasSrv := m["serverName"]; hasSrv {
			v = m["arguments"]
		} else if _, hasSrv := m["server_name"]; hasSrv {
			v = m["arguments"]
		}
		if v == nil {
			return ""
		}
		if sub, ok := v.(map[string]any); ok && len(sub) == 0 {
			return ""
		}
	}
	redacted := redactApprovalValue(v)
	b, err := json.Marshal(redacted)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(logx.Redact(string(b)))
	if s == "" || s == "{}" || s == "null" {
		return ""
	}
	if runes := []rune(s); len(runes) > maxApprovalSummaryRunes {
		return string(runes[:maxApprovalSummaryRunes]) + "…"
	}
	return s
}

func redactApprovalValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if isSensitiveApprovalKey(k) {
				out[k] = "[redacted]"
			} else {
				out[k] = redactApprovalValue(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = redactApprovalValue(val)
		}
		return out
	case string:
		return logx.Redact(x)
	default:
		return v
	}
}

func isSensitiveApprovalKey(k string) bool {
	low := strings.ToLower(strings.TrimSpace(k))
	for _, kw := range []string{"token", "secret", "password", "passwd", "authorization", "cookie", "apikey", "api_key", "private_key", "privatekey", "credential", "bearer"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func isAutoAllowedAgentDeskTool(name string, perm agent.Permission) bool {
	return isAutoAllowedAgentDeskToolFor(name, "", nil, perm)
}

func isAutoAllowedAgentDeskToolFor(name, title string, rawInput json.RawMessage, perm agent.Permission) bool {
	if perm == agent.PermissionAsk {
		return false
	}
	id := resolveMCPToolIdentity(name, title, rawInput)
	if !id.isAgentDesk || id.tool == "" {
		return false
	}
	if agentDeskReadOnlyTools[id.tool] {
		return true
	}
	if strings.HasPrefix(id.tool, "computer_") && agentDeskMutatingTools[id.tool] {
		return perm == agent.PermissionEdit || perm == agent.PermissionAuto
	}
	if perm == agent.PermissionAuto && agentDeskMutatingTools[id.tool] {
		return true
	}
	return false
}

func hasDecision(list []agent.Decision, target agent.Decision) bool {
	for _, d := range list {
		if d == target {
			return true
		}
	}
	return false
}

func insertAfterAllow(list []agent.Decision, extra agent.Decision) []agent.Decision {
	out := make([]agent.Decision, 0, len(list)+1)
	inserted := false
	for _, d := range list {
		out = append(out, d)
		if d == agent.Allow && !inserted {
			out = append(out, extra)
			inserted = true
		}
	}
	if !inserted {
		out = append(out, extra)
	}
	return out
}

func approvalDecisions(opts []permissionOption) []agent.Decision {
	var hasOnce, hasAlways, hasReject bool
	for _, o := range opts {
		switch o.Kind {
		case "allow_once":
			hasOnce = true
		case "allow_always":
			hasAlways = true
		case "reject_once", "reject_always":
			hasReject = true
		}
	}
	var out []agent.Decision
	if hasOnce || (!hasAlways && len(opts) > 0) {
		out = append(out, agent.Allow)
	}
	if hasAlways {
		out = append(out, agent.AllowForSession)
	}
	if hasReject || len(out) == 0 {
		out = append(out, agent.Deny)
	}
	return out
}

func choosePermissionOption(opts []permissionOption, d agent.Decision) string {
	findKind := func(kinds ...string) string {
		for _, k := range kinds {
			for _, o := range opts {
				if o.Kind == k {
					return o.OptionID
				}
			}
		}
		return ""
	}
	switch d {
	case agent.AllowForSession:
		if id := findKind("allow_always", "allow_once"); id != "" {
			return id
		}
	case agent.Allow:
		if id := findKind("allow_once"); id != "" {
			return id
		}
		// Never silently escalate a single-request Allow to allow_always or a rejection.
		for _, o := range opts {
			switch o.Kind {
			case "allow_always", "reject_once", "reject_always":
				continue
			default:
				return o.OptionID
			}
		}
		return ""
	case agent.Deny, agent.DenyAndStop:
		if id := findKind("reject_once", "reject_always"); id != "" {
			return id
		}
	}
	return ""
}

func formatToolTitle(name, title string, rawInput json.RawMessage) string {
	if isInvokeSubagentTool(name, title) {
		if role, _, _ := parseInvokeSubagentInput(rawInput); role != "" {
			return "Subagent: " + role
		}
	}
	title = strings.TrimSpace(title)
	if title != "" {
		return title
	}
	if len(rawInput) > 0 {
		var m map[string]any
		if json.Unmarshal(rawInput, &m) == nil {
			for _, k := range []string{"CommandLine", "command", "Path", "TargetFile", "path"} {
				if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
					if name != "" {
						return name + ": " + strings.TrimSpace(v)
					}
					return strings.TrimSpace(v)
				}
			}
		}
	}
	return strings.TrimSpace(name)
}

func clipToolText(s string) string {
	if len(s) <= maxToolText {
		return s
	}
	return truncateUTF8(s, maxToolText) + "\n…"
}

func extractToolOutputs(rawOutput, content json.RawMessage) string {
	if out := extractToolOutput(rawOutput); out != "" {
		return clipToolText(out)
	}
	return clipToolText(extractToolOutput(content))
}

type acpContentBlock struct {
	Type    string           `json:"type"`
	Text    string           `json:"text"`
	Path    string           `json:"path"`
	OldText *string          `json:"oldText"`
	NewText *string          `json:"newText"`
	Content *acpContentBlock `json:"content"`
}

func (b *acpContentBlock) extract() string {
	if b == nil {
		return ""
	}
	if b.Type == "diff" || b.OldText != nil || b.NewText != nil {
		var oldText, newText string
		if b.OldText != nil {
			oldText = *b.OldText
		}
		if b.NewText != nil {
			newText = *b.NewText
		}
		return formatACPDiff(b.Path, oldText, newText)
	}
	if t := strings.TrimSpace(b.Text); t != "" {
		return t
	}
	if b.Content != nil {
		return b.Content.extract()
	}
	return ""
}

func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

func formatACPDiff(path, oldText, newText string) string {
	oldLines := splitDiffLines(oldText)
	newLines := splitDiffLines(newText)
	if len(oldLines) == 0 && len(newLines) == 0 {
		return ""
	}
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	if prefix == len(oldLines) && len(oldLines) == len(newLines) {
		return ""
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	const contextLines = 3
	ctxBefore := min(prefix, contextLines)
	ctxAfter := min(suffix, contextLines)

	oldStartIdx := prefix - ctxBefore
	oldEndIdx := len(oldLines) - suffix + ctxAfter
	newStartIdx := prefix - ctxBefore
	newEndIdx := len(newLines) - suffix + ctxAfter

	oldCount := oldEndIdx - oldStartIdx
	newCount := newEndIdx - newStartIdx
	oldLineNo := oldStartIdx + 1
	if oldCount == 0 {
		oldLineNo = oldStartIdx
	}
	newLineNo := newStartIdx + 1
	if newCount == 0 {
		newLineNo = newStartIdx
	}

	var b strings.Builder
	path = strings.TrimSpace(path)
	if path != "" {
		if len(oldLines) == 0 {
			b.WriteString("--- /dev/null\n")
		} else {
			fmt.Fprintf(&b, "--- a/%s\n", path)
		}
		if len(newLines) == 0 {
			b.WriteString("+++ /dev/null\n")
		} else {
			fmt.Fprintf(&b, "+++ b/%s\n", path)
		}
	}
	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@", oldLineNo, oldCount, newLineNo, newCount)
	for i := oldStartIdx; i < prefix && b.Len() <= maxToolText; i++ {
		b.WriteString("\n ")
		b.WriteString(oldLines[i])
	}
	for i := prefix; i < len(oldLines)-suffix && b.Len() <= maxToolText; i++ {
		b.WriteString("\n-")
		b.WriteString(oldLines[i])
	}
	for i := prefix; i < len(newLines)-suffix && b.Len() <= maxToolText; i++ {
		b.WriteString("\n+")
		b.WriteString(newLines[i])
	}
	for i := len(oldLines) - suffix; i < oldEndIdx && b.Len() <= maxToolText; i++ {
		b.WriteString("\n ")
		b.WriteString(oldLines[i])
	}
	return clipToolText(b.String())
}

func extractToolOutput(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		for _, k := range []string{"output", "stdout", "text", "content", "error"} {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		var single acpContentBlock
		if json.Unmarshal(raw, &single) == nil {
			if out := single.extract(); out != "" {
				return out
			}
		}
	}
	// ACP tool_call_update content array:
	//   [{"type":"content","content":{"type":"text","text":"..."}}]
	//   [{"type":"diff","path":"...","oldText":"...","newText":"..."}]
	var blocks []acpContentBlock
	if json.Unmarshal(raw, &blocks) == nil && len(blocks) > 0 {
		var parts []string
		for i := range blocks {
			if out := blocks[i].extract(); out != "" {
				parts = append(parts, out)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

func buildPromptBlocks(text string, files []string) ([]map[string]any, error) {
	var blocks []map[string]any
	var extraPaths []string
	for _, f := range files {
		if mime := imageMIME(f); mime != "" {
			data, err := readInlineImage(f, maxInlineImageBytes)
			if err == nil && len(data) > 0 {
				blocks = append(blocks, map[string]any{
					"type":     "image",
					"mimeType": mime,
					"data":     base64.StdEncoding.EncodeToString(data),
				})
				continue
			}
		}
		extraPaths = append(extraPaths, f)
	}
	body := strings.TrimSpace(text)
	if len(extraPaths) > 0 {
		var b strings.Builder
		if body != "" {
			b.WriteString(body)
			b.WriteString("\n\n")
		}
		b.WriteString("Attached files:\n")
		for _, p := range extraPaths {
			b.WriteString("- ")
			b.WriteString(p)
			b.WriteByte('\n')
		}
		body = strings.TrimSpace(b.String())
	}
	if body != "" {
		blocks = append([]map[string]any{{"type": "text", "text": body}}, blocks...)
	}
	if len(blocks) == 0 {
		return nil, agent.ErrEmptyMessage
	}
	return blocks, nil
}

func readInlineImage(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("antigravity: attachment is not a regular file")
	}
	if info.Size() <= 0 || info.Size() > maxBytes {
		return nil, errors.New("antigravity: attachment exceeds inline size limit")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !finfo.Mode().IsRegular() || finfo.Size() > maxBytes {
		return nil, errors.New("antigravity: attachment exceeds inline size limit")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || int64(len(data)) > maxBytes {
		return nil, errors.New("antigravity: attachment exceeds inline size limit")
	}
	return data, nil
}

func imageMIME(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return ""
	}
}

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	"agent-desk/internal/agent"
)

// approvalSeq numbers approvals across sessions, so an answer meant for an
// approval of an earlier connection never lands on a new one.
var approvalSeq atomic.Int64

// notify handles one of the thread's notifications. It runs on the
// connection's reading goroutine, in the order the server sent them.
func (t *thread) notify(method string, params json.RawMessage) {
	switch method {
	case "turn/started":
		t.turnStarted(params)
	case "turn/completed":
		t.turnCompleted(params)
	case "item/started":
		t.itemStarted(params)
	case "item/completed":
		t.itemCompleted(params)
	case "item/agentMessage/delta", "item/commandExecution/outputDelta", "item/plan/delta":
		t.itemDelta(params)
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		t.reasoningDelta(params)
	case "item/reasoning/summaryPartAdded":
		t.reasoningPartAdded(params)
	case "item/fileChange/patchUpdated":
		t.fileChangePatchUpdated(params)
	case "item/mcpToolCall/progress":
		t.mcpToolCallProgress(params)
	case "model/rerouted":
		t.modelRerouted(params)
	case "warning", "guardianWarning":
		t.warningNotice(params)
	case "thread/closed":
		t.threadClosed()
	case "thread/status/changed":
		t.threadStatusChanged(params)
	case "error":
		t.errorNotice(params)
	case "serverRequest/resolved":
		t.requestResolved(params)
	case "thread/tokenUsage/updated":
		t.tokenUsage(params)
	case "mcpServer/startupStatus/updated":
		t.mcpStatusUpdated(params)
	case "turn/plan/updated", "codex/event/plan_update":
		t.planUpdated(params)
	}
}

func (t *thread) planUpdated(params json.RawMessage) {
	var p struct {
		Plan []struct {
			Step   string `json:"step"`
			Status string `json:"status"`
		} `json:"plan"`
		Msg struct {
			Plan []struct {
				Step   string `json:"step"`
				Status string `json:"status"`
			} `json:"plan"`
		} `json:"msg"`
	}
	if !t.decode(params, &p) {
		return
	}
	rawPlan := p.Plan
	if len(rawPlan) == 0 {
		rawPlan = p.Msg.Plan
	}
	steps := make([]agent.Step, 0, len(rawPlan))
	for _, entry := range rawPlan {
		if entry.Step == "" {
			continue
		}
		steps = append(steps, agent.Step{
			Title:  entry.Step,
			Status: agent.NormalizeStepStatus(entry.Status),
		})
	}
	t.emit(agent.PlanUpdated{Steps: steps})
}

func (t *thread) mcpStatusUpdated(params json.RawMessage) {
	var p struct {
		Name   string  `json:"name"`
		Status string  `json:"status"`
		Error  *string `json:"error"`
	}
	if !t.decode(params, &p) || p.Name == "" {
		return
	}
	status := p.Status
	if status == "ready" {
		status = "connected"
	}
	var errText string
	if p.Error != nil {
		errText = *p.Error
	}
	t.emit(agent.MCPStatusUpdated{Servers: []agent.MCPStatus{{Name: p.Name, Status: status, Error: errText}}})
}

// tokenUsage reports the thread's tokens so far, as Codex counts them.
func (t *thread) tokenUsage(params json.RawMessage) {
	var p struct {
		TokenUsage struct {
			Total struct {
				Input  int64 `json:"inputTokens"`
				Cached int64 `json:"cachedInputTokens"`
				Output int64 `json:"outputTokens"`
			} `json:"total"`
			Last struct {
				TotalTokens int64 `json:"totalTokens"`
			} `json:"last"`
			ModelContextWindow int64 `json:"modelContextWindow"`
		} `json:"tokenUsage"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		t.client.logger().Debug("codex: bad token usage", "thread", t.id, "error", err)
		return
	}
	total := p.TokenUsage.Total
	u := agent.Usage{Input: total.Input, Cached: total.Cached, Output: total.Output}
	if p.TokenUsage.ModelContextWindow > 0 {
		u.ContextUsed = p.TokenUsage.Last.TotalTokens
		u.ContextWindow = p.TokenUsage.ModelContextWindow
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.emitLocked(agent.UsageReported{Usage: u, Total: true})
}

type wireTurn struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (t *thread) turnStarted(params json.RawMessage) {
	var p struct {
		Turn wireTurn `json:"turn"`
	}
	if !t.decode(params, &p) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.turnID = p.Turn.ID
	t.forgetEndedSubagentsLocked()
	stop := t.compacting && t.stopCompact
	t.compacting, t.stopCompact = false, false
	t.emitLocked(agent.TurnStarted{TurnID: p.Turn.ID})
	if stop {
		t.interruptLate(p.Turn.ID)
	}
}

func (t *thread) turnCompleted(params json.RawMessage) {
	var p struct {
		Turn wireTurn `json:"turn"`
	}
	if !t.decode(params, &p) {
		return
	}
	end := agent.TurnEnded{Status: agent.StatusDone}
	switch p.Turn.Status {
	case "interrupted":
		end.Status = agent.StatusInterrupted
	case "failed":
		end.Status = agent.StatusFailed
	}
	if p.Turn.Error != nil {
		end.Message = p.Turn.Error.Message
	}
	t.mu.Lock()
	turnID := firstNonEmpty(p.Turn.ID, t.turnID)
	if t.turnID == p.Turn.ID {
		t.turnID = ""
	}
	t.compacting, t.stopCompact = false, false
	t.endedTurn = p.Turn.ID
	clear(t.started)
	clear(t.reasoning)
	t.finishSubagentsLocked(end.Status)
	t.refuseAllLocked()
	t.emitLocked(end)
	t.mu.Unlock()
	t.client.notifyTurnEnded(t.id, turnID, end.Status)
}

func (t *thread) itemStarted(params json.RawMessage) {
	var p struct {
		Item wireItem `json:"item"`
	}
	if !t.decode(params, &p) {
		return
	}
	it, ok := p.Item.toItem(t.cwd)
	t.mu.Lock()
	defer t.mu.Unlock()
	if p.Item.Type == "collabAgentToolCall" || p.Item.Type == "subAgentActivity" {
		t.trackSubagentLocked(p.Item)
	}
	if !ok {
		return
	}
	t.started[it.ID] = it
	if it.Kind == agent.ItemThinking {
		t.reasoning[it.ID] = it.Text
	}
	t.emitLocked(agent.ItemStarted{Item: it})
}

func (t *thread) itemCompleted(params json.RawMessage) {
	var p struct {
		Item wireItem `json:"item"`
	}
	if !t.decode(params, &p) {
		return
	}
	it, ok := p.Item.toItem(t.cwd)
	t.mu.Lock()
	defer t.mu.Unlock()
	if p.Item.Type == "collabAgentToolCall" || p.Item.Type == "subAgentActivity" {
		t.trackSubagentLocked(p.Item)
	}
	if !ok {
		if p.Item.Type == "reasoning" {
			if streamed, had := t.reasoning[p.Item.ID]; had {
				delete(t.reasoning, p.Item.ID)
				delete(t.started, p.Item.ID)
				t.emitLocked(agent.ItemCompleted{Item: agent.Item{ID: p.Item.ID, Kind: agent.ItemThinking, Text: clip(streamed)}})
			}
		}
		return
	}
	delete(t.started, it.ID)
	delete(t.reasoning, it.ID)
	t.emitLocked(agent.ItemCompleted{Item: it})
	if p.Item.Type == "plan" {
		if steps := parseChecklistSteps(p.Item.Text); len(steps) > 0 {
			t.emitLocked(agent.PlanUpdated{Steps: steps})
		}
	}
}

func (t *thread) reasoningDelta(params json.RawMessage) {
	var p struct {
		ItemID string `json:"itemId"`
		Delta  string `json:"delta"`
	}
	if !t.decode(params, &p) || p.ItemID == "" || p.Delta == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	prev, started := t.reasoning[p.ItemID]
	t.reasoning[p.ItemID] = clip(prev + p.Delta)
	if !started {
		t.emitLocked(agent.ItemStarted{Item: agent.Item{ID: p.ItemID, Kind: agent.ItemThinking, Text: p.Delta}})
		return
	}
	t.emitLocked(agent.ItemDelta{ID: p.ItemID, Delta: p.Delta})
}

func (t *thread) reasoningPartAdded(params json.RawMessage) {
	var p struct {
		ItemID       string `json:"itemId"`
		SummaryIndex int    `json:"summaryIndex"`
	}
	if !t.decode(params, &p) || p.ItemID == "" || p.SummaryIndex <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	prev, started := t.reasoning[p.ItemID]
	if !started || prev == "" {
		return
	}
	t.reasoning[p.ItemID] = clip(prev + "\n\n")
	t.emitLocked(agent.ItemDelta{ID: p.ItemID, Delta: "\n\n"})
}

func (t *thread) itemDelta(params json.RawMessage) {
	var p struct {
		ItemID string `json:"itemId"`
		Delta  string `json:"delta"`
	}
	if !t.decode(params, &p) || p.Delta == "" {
		return
	}
	t.emit(agent.ItemDelta{ID: p.ItemID, Delta: p.Delta})
}

func (t *thread) fileChangePatchUpdated(params json.RawMessage) {
	var p struct {
		ItemID  string       `json:"itemId"`
		Changes []fileChange `json:"changes"`
	}
	if !t.decode(params, &p) || p.ItemID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	it, ok := t.started[p.ItemID]
	if !ok {
		it = agent.Item{ID: p.ItemID, Kind: agent.ItemTool}
	}
	if title := changedPaths(p.Changes, t.cwd); title != "" {
		it.Title = title
	}
	if text := clip(diffs(p.Changes, t.cwd)); text != "" {
		it.Text = text
	}
	t.started[p.ItemID] = it
	t.emitLocked(agent.ItemStarted{Item: it})
}

func (t *thread) mcpToolCallProgress(params json.RawMessage) {
	var p struct {
		ItemID  string `json:"itemId"`
		Message string `json:"message"`
	}
	if !t.decode(params, &p) || p.ItemID == "" {
		return
	}
	msg := strings.TrimSpace(p.Message)
	if msg == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	it, ok := t.started[p.ItemID]
	if !ok {
		it = agent.Item{ID: p.ItemID, Kind: agent.ItemTool}
	}
	if it.Text == "" {
		it.Text = clip(msg)
	} else {
		it.Text = clip(it.Text + "\n" + msg)
	}
	t.started[p.ItemID] = it
	t.emitLocked(agent.ItemStarted{Item: it})
}

func (t *thread) modelRerouted(params json.RawMessage) {
	var p struct {
		FromModel string `json:"fromModel"`
		ToModel   string `json:"toModel"`
		Reason    string `json:"reason"`
	}
	if !t.decode(params, &p) {
		return
	}
	toModel := strings.TrimSpace(p.ToModel)
	if toModel == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.activeModel = toModel
	t.emitLocked(agent.SessionStarted{ProviderID: t.id, Model: toModel})
}

func isRoutineGuardianApprovalNotice(msg string) bool {
	lower := strings.ToLower(strings.TrimSpace(msg))
	return strings.HasPrefix(lower, "automatic approval review approved") ||
		strings.HasPrefix(lower, "approved using a current low-risk async score")
}

func (t *thread) warningNotice(params json.RawMessage) {
	var p struct {
		Message string `json:"message"`
	}
	if !t.decode(params, &p) {
		return
	}
	msg := strings.TrimSpace(p.Message)
	if msg == "" {
		return
	}
	if isRoutineGuardianApprovalNotice(msg) {
		logger(t.client.opts.Logger).Debug("codex: suppressing routine guardian auto-approval notice", "thread", t.id, "message", msg)
		return
	}
	t.emit(agent.Notice{Message: msg, Warning: true})
}

func (t *thread) threadClosed() {
	if t.shut(agent.ErrClosed) {
		t.client.unregister(t)
	}
}

func (t *thread) threadStatusChanged(params json.RawMessage) {
	var p struct {
		Status struct {
			Type string `json:"type"`
		} `json:"status"`
	}
	if !t.decode(params, &p) || p.Status.Type != "systemError" {
		return
	}
	t.mu.Lock()
	turnID := t.turnID
	if turnID == "" {
		t.mu.Unlock()
		return
	}
	t.turnID = ""
	t.compacting, t.stopCompact = false, false
	t.endedTurn = turnID
	clear(t.started)
	clear(t.reasoning)
	t.finishSubagentsLocked(agent.StatusFailed)
	t.refuseAllLocked()
	t.emitLocked(agent.TurnEnded{Status: agent.StatusFailed})
	t.mu.Unlock()
	t.client.notifyTurnEnded(t.id, turnID, agent.StatusFailed)
}

func (t *thread) errorNotice(params json.RawMessage) {
	var p struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		WillRetry bool `json:"willRetry"`
	}
	if !t.decode(params, &p) {
		return
	}
	t.emit(agent.Notice{Message: p.Error.Message, Retrying: p.WillRetry})
}

// requestResolved drops an approval the server settled on its own, as when
// its turn was interrupted.
func (t *thread) requestResolved(params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if !t.decode(params, &p) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, w := range t.pending {
		if w.requestID == string(p.RequestID) {
			t.resolveLocked(id, pendingReply{decision: agent.DenyAndStop})
			return
		}
	}
	if len(t.settled) >= maxSettled {
		clear(t.settled)
	}
	t.settled[string(p.RequestID)] = true
}

// maxSettled bounds the requests remembered as settled; a lagging request
// is handled within moments of its resolution.
const maxSettled = 64

// stale reports whether a request no longer needs the user: its turn ended,
// or the server settled it, before it got here.
func (t *thread) staleLocked(p approvalParams, requestID string) bool {
	if t.settled[requestID] {
		delete(t.settled, requestID)
		return true
	}
	return p.TurnID != "" && p.TurnID == t.endedTurn && p.TurnID != t.turnID
}

// awaitApproval shows a request to the user and waits for the decision.
func (t *thread) awaitApproval(ctx context.Context, kind agent.ApprovalKind, p approvalParams, requestID string) (any, error) {
	t.mu.Lock()
	if t.closed || t.staleLocked(p, requestID) {
		t.mu.Unlock()
		return approvalAnswer(kind, p, agent.DenyAndStop), nil
	}
	if kind == agent.ApprovalTool {
		if _, _, readable := p.toolCall(); readable {
			if t.activePermission == agent.PermissionAuto && !t.planMode {
				t.mu.Unlock()
				return approvalAnswer(kind, p, agent.Allow), nil
			}
			if t.activePermission == agent.PermissionEdit && !t.planMode && p.isAutoAllowedEditMCP() {
				t.mu.Unlock()
				return approvalAnswer(kind, p, agent.Allow), nil
			}
			if !t.planMode {
				if key := p.toolKey(); key != "" && t.allowedTools[key] {
					t.mu.Unlock()
					return approvalAnswer(kind, p, agent.AllowForSession), nil
				}
			}
		}
	}
	id := fmt.Sprintf("codex-%d", approvalSeq.Add(1))
	var started *agent.Item
	if it, ok := t.started[p.ItemID]; ok {
		started = &it
	}
	w := &waiting{
		kind: kind, params: p, requestID: requestID,
		approval: newApproval(kind, p, id, started),
		answer:   make(chan pendingReply, 1),
	}
	t.pending[id] = w
	t.emitLocked(agent.ApprovalRequested{Approval: w.approval})
	t.mu.Unlock()

	select {
	case r := <-w.answer:
		return approvalAnswer(kind, p, r.decision), nil
	case <-ctx.Done():
		t.mu.Lock()
		t.resolveLocked(id, pendingReply{decision: agent.DenyAndStop})
		t.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (t *thread) decode(params json.RawMessage, v any) bool {
	if err := json.Unmarshal(params, v); err != nil {
		t.client.logger().Debug("codex: bad notification", "thread", t.id, "error", err)
		return false
	}
	return true
}

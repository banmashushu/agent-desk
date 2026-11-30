package codex

import (
	"context"
	"encoding/json"
	"fmt"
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
	case "error":
		t.errorNotice(params)
	case "serverRequest/resolved":
		t.requestResolved(params)
	case "thread/tokenUsage/updated":
		t.tokenUsage(params)
	}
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
		} `json:"tokenUsage"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		t.client.logger().Debug("codex: bad token usage", "thread", t.id, "error", err)
		return
	}
	total := p.TokenUsage.Total
	t.mu.Lock()
	defer t.mu.Unlock()
	t.emitLocked(agent.UsageReported{Usage: agent.Usage{Input: total.Input, Cached: total.Cached, Output: total.Output}, Total: true})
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
	t.emitLocked(agent.TurnStarted{TurnID: p.Turn.ID})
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
	defer t.mu.Unlock()
	if t.turnID == p.Turn.ID {
		t.turnID = ""
	}
	t.endedTurn = p.Turn.ID
	clear(t.started)
	t.refuseAllLocked()
	t.emitLocked(end)
}

func (t *thread) itemStarted(params json.RawMessage) {
	it, ok := t.decodeItem(params)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.started[it.ID] = it
	t.emitLocked(agent.ItemStarted{Item: it})
}

func (t *thread) itemCompleted(params json.RawMessage) {
	it, ok := t.decodeItem(params)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.started, it.ID)
	t.emitLocked(agent.ItemCompleted{Item: it})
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
			t.resolveLocked(id, agent.DenyAndStop)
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
	id := fmt.Sprintf("codex-%d", approvalSeq.Add(1))
	var started *agent.Item
	if it, ok := t.started[p.ItemID]; ok {
		started = &it
	}
	w := &waiting{
		kind: kind, params: p, requestID: requestID,
		approval: newApproval(kind, p, id, started),
		answer:   make(chan agent.Decision, 1),
	}
	t.pending[id] = w
	t.emitLocked(agent.ApprovalRequested{Approval: w.approval})
	t.mu.Unlock()

	select {
	case d := <-w.answer:
		return approvalAnswer(kind, p, d), nil
	case <-ctx.Done():
		t.mu.Lock()
		t.resolveLocked(id, agent.DenyAndStop)
		t.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (t *thread) decodeItem(params json.RawMessage) (agent.Item, bool) {
	var p struct {
		Item wireItem `json:"item"`
	}
	if !t.decode(params, &p) {
		return agent.Item{}, false
	}
	return p.Item.toItem(t.cwd)
}

func (t *thread) decode(params json.RawMessage, v any) bool {
	if err := json.Unmarshal(params, v); err != nil {
		t.client.logger().Debug("codex: bad notification", "thread", t.id, "error", err)
		return false
	}
	return true
}

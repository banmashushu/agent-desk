package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/jsonrpc"
)

const userInputMethod = "item/tool/requestUserInput"

type userInputParams struct {
	ThreadID   string `json:"threadId"`
	TurnID     string `json:"turnId"`
	ItemID     string `json:"itemId"`
	IsBlocking *bool  `json:"isBlocking"`
	Questions  []struct {
		ID       string `json:"id"`
		Header   string `json:"header"`
		Question string `json:"question"`
		IsOther  bool   `json:"isOther"`
		IsSecret bool   `json:"isSecret"`
		Options  []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
	} `json:"questions"`
}

func (p userInputParams) toQuestions() []agent.Question {
	out := make([]agent.Question, 0, len(p.Questions))
	for _, q := range p.Questions {
		text := strings.TrimSpace(q.Question)
		if q.ID == "" || text == "" {
			continue
		}
		opts := make([]agent.QuestionOption, 0, len(q.Options))
		for _, o := range q.Options {
			if strings.TrimSpace(o.Label) != "" {
				opts = append(opts, agent.QuestionOption{Label: o.Label, Description: o.Description})
			}
		}
		out = append(out, agent.Question{
			ID:         q.ID,
			Header:     q.Header,
			Text:       text,
			Options:    opts,
			AllowOther: q.IsOther || len(opts) == 0,
			Secret:     q.IsSecret,
		})
	}
	return out
}

func questionAnswer(answers map[string][]string) map[string]any {
	out := make(map[string]any, len(answers))
	for id, vals := range answers {
		kept := make([]string, 0, len(vals))
		for _, v := range vals {
			if t := strings.TrimSpace(v); t != "" {
				kept = append(kept, t)
			}
		}
		if len(kept) > 0 {
			out[id] = map[string]any{"answers": kept}
		}
	}
	return map[string]any{"answers": out}
}

func emptyQuestionAnswer() map[string]any {
	return map[string]any{"answers": map[string]any{}}
}

// onUserInput shows Codex's request_user_input questions to the user and
// waits for their answers.
func (c *Client) onUserInput(ctx context.Context, params json.RawMessage) (any, error) {
	var p userInputParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "bad user input request"}
	}
	qs := p.toQuestions()
	if len(qs) == 0 {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "user input request has no questions"}
	}
	t := c.thread(p.ThreadID)
	if t == nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidRequest, Message: "no open session for the thread"}
	}
	requestID, _ := jsonrpc.RequestID(ctx)
	if p.IsBlocking != nil && !*p.IsBlocking {
		return t.emitNonBlockingQuestions(p.TurnID, p.ItemID, qs, requestID), nil
	}
	return t.awaitQuestion(ctx, p.TurnID, qs, requestID)
}

func (t *thread) emitNonBlockingQuestions(turnID, itemID string, qs []agent.Question, requestID string) any {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.staleLocked(approvalParams{TurnID: turnID}, requestID) {
		return emptyQuestionAnswer()
	}
	id := strings.TrimSpace(itemID)
	if id == "" {
		id = fmt.Sprintf("codex-q-%d", approvalSeq.Add(1))
	} else if _, exists := t.started[id]; exists {
		id += "-questions"
	}
	lines := make([]string, 0, len(qs))
	for _, q := range qs {
		if q.Header != "" && q.Header != q.Text {
			lines = append(lines, q.Header+": "+q.Text)
		} else {
			lines = append(lines, q.Text)
		}
	}
	t.emitLocked(agent.ItemCompleted{Item: agent.Item{
		ID:        id,
		Kind:      agent.ItemAgent,
		Title:     firstNonEmpty(qs[0].Header, qs[0].Text),
		Text:      strings.Join(lines, "\n"),
		Questions: qs,
	}})
	return emptyQuestionAnswer()
}

func (t *thread) awaitQuestion(ctx context.Context, turnID string, qs []agent.Question, requestID string) (any, error) {
	t.mu.Lock()
	if t.closed || t.staleLocked(approvalParams{TurnID: turnID}, requestID) {
		t.mu.Unlock()
		return emptyQuestionAnswer(), nil
	}
	id := fmt.Sprintf("codex-%d", approvalSeq.Add(1))
	a := agent.Approval{
		ID:        id,
		Kind:      agent.ApprovalQuestion,
		Title:     qs[0].Text,
		Questions: qs,
		Options:   []agent.Decision{agent.Deny, agent.DenyAndStop},
	}
	w := &waiting{
		kind:      agent.ApprovalQuestion,
		approval:  a,
		requestID: requestID,
		answer:    make(chan pendingReply, 1),
	}
	t.pending[id] = w
	t.emitLocked(agent.ApprovalRequested{Approval: a})
	t.mu.Unlock()

	select {
	case r := <-w.answer:
		if r.answers != nil {
			return questionAnswer(r.answers), nil
		}
		return emptyQuestionAnswer(), nil
	case <-ctx.Done():
		t.mu.Lock()
		t.resolveLocked(id, pendingReply{decision: agent.DenyAndStop})
		t.mu.Unlock()
		return nil, ctx.Err()
	}
}

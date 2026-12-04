package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"agent-desk/internal/agent"
)

type acpPendingQuestion struct {
	toolCallID string
	questions  []agent.Question
}

type acpQuestionReply struct {
	answers  map[string][]string
	decision agent.Decision
}

type acpQuestionWaiter struct {
	questions []agent.Question
	ch        chan acpQuestionReply
}

// isQuestionTool reports whether an ACP tool call represents an interactive
// multiple-choice / free-text user question (such as Antigravity's
// ask_question tool or another ACP agent's ask_user_question).
func isQuestionTool(name, title string) bool {
	for _, s := range []string{name, title} {
		n := strings.ToLower(strings.TrimSpace(s))
		if n == "" {
			continue
		}
		for _, kw := range []string{"ask_question", "ask_user_question", "askuserquestion", "request_user_input"} {
			if n == kw || strings.HasSuffix(n, " "+kw) || strings.HasSuffix(n, "_"+kw) || strings.HasSuffix(n, ":"+kw) {
				return true
			}
		}
	}
	return false
}

type acpWireQuestion struct {
	ID            string          `json:"id"`
	Header        string          `json:"header"`
	Question      string          `json:"question"`
	IsMultiSelect bool            `json:"is_multi_select"`
	MultiSelect   bool            `json:"multiSelect"`
	IsSecret      bool            `json:"isSecret"`
	Options       json.RawMessage `json:"options"`
}

// parseACPQuestions extracts structured questions from an ACP ask_question tool
// call's rawInput or args. Supports both Antigravity's string-option schema
// (`options: ["(Recommended) A", "B"]`, `is_multi_select`) and object-option
// schemas (`options: [{"label": "A", "description": "..."}]`, `multiSelect`).
func parseACPQuestions(rawInput, args json.RawMessage) ([]agent.Question, bool) {
	for _, raw := range []json.RawMessage{rawInput, args} {
		if len(raw) == 0 {
			continue
		}
		if qs, ok := parseACPQuestionsPayload(raw); ok {
			return qs, true
		}
	}
	return nil, false
}

func parseACPQuestionsPayload(raw json.RawMessage) ([]agent.Question, bool) {
	var envelope struct {
		Questions json.RawMessage `json:"questions"`
	}
	if json.Unmarshal(raw, &envelope) != nil || len(envelope.Questions) == 0 {
		return nil, false
	}
	qBytes := envelope.Questions
	// Some transcripts or wrappers double-encode `questions` as a JSON string.
	var encoded string
	if json.Unmarshal(qBytes, &encoded) == nil {
		qBytes = []byte(encoded)
	}
	var wire []acpWireQuestion
	if json.Unmarshal(qBytes, &wire) != nil || len(wire) == 0 {
		return nil, false
	}
	// Keep explicit IDs even when an earlier unnamed question would otherwise
	// take one. The card and the answer map both use these IDs as their keys.
	reservedIDs := make(map[string]bool, len(wire))
	for _, wq := range wire {
		if id := strings.TrimSpace(wq.ID); id != "" && strings.TrimSpace(wq.Question) != "" {
			reservedIDs[id] = true
		}
	}
	usedIDs := make(map[string]bool, len(wire))
	nextID := 1
	out := make([]agent.Question, 0, len(wire))
	for i, wq := range wire {
		text := strings.TrimSpace(wq.Question)
		if text == "" {
			continue
		}
		id := strings.TrimSpace(wq.ID)
		if id == "" || usedIDs[id] {
			nextID = max(nextID, i+1)
			for {
				id = fmt.Sprintf("q-%d", nextID)
				nextID++
				if !reservedIDs[id] {
					break
				}
			}
		}
		usedIDs[id] = true
		opts := parseACPQuestionOptions(wq.Options)
		out = append(out, agent.Question{
			ID:          id,
			Header:      strings.TrimSpace(wq.Header),
			Text:        text,
			Options:     opts,
			MultiSelect: wq.IsMultiSelect || wq.MultiSelect,
			AllowOther:  true,
			Secret:      wq.IsSecret,
		})
	}
	return out, len(out) > 0
}

func parseACPQuestionOptions(raw json.RawMessage) []agent.QuestionOption {
	if len(raw) == 0 {
		return nil
	}
	// Format 1: []string (Antigravity ask_question).
	var strOpts []string
	if json.Unmarshal(raw, &strOpts) == nil {
		out := make([]agent.QuestionOption, 0, len(strOpts))
		seen := make(map[string]bool, len(strOpts))
		for _, s := range strOpts {
			label := strings.TrimSpace(s)
			if label == "" || seen[label] {
				continue
			}
			seen[label] = true
			out = append(out, agent.QuestionOption{Label: label})
		}
		return out
	}
	// Format 2: []{label, description} (Claude/Codex/generic ACP style).
	var objOpts []struct {
		Label       string `json:"label"`
		Description string `json:"description"`
	}
	if json.Unmarshal(raw, &objOpts) == nil {
		out := make([]agent.QuestionOption, 0, len(objOpts))
		seen := make(map[string]bool, len(objOpts))
		for _, o := range objOpts {
			label := strings.TrimSpace(o.Label)
			if label == "" || seen[label] {
				continue
			}
			seen[label] = true
			out = append(out, agent.QuestionOption{
				Label:       label,
				Description: strings.TrimSpace(o.Description),
			})
		}
		return out
	}
	return nil
}

// formatACPQuestionAnswers turns structured questionCard selections into a
// clean prompt reply for ACP servers (such as `agy acp`) that accept the
// user's answer via the next `session/prompt`.
func formatACPQuestionAnswers(questions []agent.Question, answers map[string][]string) string {
	clean := func(vals []string) []string {
		kept := make([]string, 0, len(vals))
		for _, v := range vals {
			if t := strings.TrimSpace(v); t != "" {
				kept = append(kept, t)
			}
		}
		return kept
	}
	if len(questions) == 1 {
		vals := clean(answers[questions[0].ID])
		if len(vals) == 0 {
			for _, v := range answers {
				if c := clean(v); len(c) > 0 {
					vals = c
					break
				}
			}
		}
		return strings.Join(vals, ", ")
	}
	var lines []string
	for i, q := range questions {
		vals := clean(answers[q.ID])
		if len(vals) == 0 {
			continue
		}
		lines = append(lines, fmt.Sprintf("%d. %s: %s", i+1, q.Text, strings.Join(vals, ", ")))
	}
	return strings.Join(lines, "\n")
}

// Answer submits the user's structured selections for a waiting ACP
// ask_question card.
func (s *acpSession) Answer(approvalID string, answers map[string][]string) error {
	s.mu.Lock()
	w, ok := s.questionWaiters[approvalID]
	if !ok {
		s.mu.Unlock()
		return agent.ErrNoApproval
	}
	formatted := formatACPQuestionAnswers(w.questions, answers)
	if formatted == "" {
		s.mu.Unlock()
		return errors.New("antigravity: question answer is empty")
	}
	delete(s.questionWaiters, approvalID)
	s.mu.Unlock()

	cp := make(map[string][]string, len(answers))
	for k, vals := range answers {
		cp[k] = append([]string(nil), vals...)
	}
	w.ch <- acpQuestionReply{answers: cp}
	return nil
}

// awaitQuestion pauses an active turn after `session/prompt` ended with an
// unresolved ask_question tool call, emits an ApprovalQuestion card, and waits
// until the user submits answers, dismisses the card, interrupts, or closes.
func (s *acpSession) awaitQuestion(ctx context.Context, qs []agent.Question) (answerText string, decision agent.Decision, ok bool) {
	aid := fmt.Sprintf("acp-q-%s-%d", acpRunID, acpApprovalSeq.Add(1))
	ch := make(chan acpQuestionReply, 1)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", "", false
	}
	s.questionWaiters[aid] = &acpQuestionWaiter{questions: qs, ch: ch}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		_, still := s.questionWaiters[aid]
		delete(s.questionWaiters, aid)
		s.mu.Unlock()
		if still {
			s.emit(agent.ApprovalResolved{ID: aid})
		}
	}()

	s.emit(agent.ApprovalRequested{Approval: agent.Approval{
		ID:        aid,
		Kind:      agent.ApprovalQuestion,
		Title:     qs[0].Text,
		Questions: qs,
		Options:   []agent.Decision{agent.Deny, agent.DenyAndStop},
	}})

	select {
	case reply, open := <-ch:
		if !open {
			return "", "", false
		}
		s.emit(agent.ApprovalResolved{ID: aid})
		if reply.answers != nil {
			return formatACPQuestionAnswers(qs, reply.answers), "", true
		}
		return "", reply.decision, true
	case <-ctx.Done():
		return "", "", false
	}
}

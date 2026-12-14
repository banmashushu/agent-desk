package view

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

type (
	questionKey string
	optionKey   string
)

// questionDraft keeps the user's in-progress choices and free-text input for
// one waiting ApprovalQuestion.
type questionDraft struct {
	selected map[string]map[string]bool
	other    map[string]*string
}

func (m *Model) questionState(approvalID string) *questionDraft {
	if d, ok := m.questions[approvalID]; ok {
		return d
	}
	d := &questionDraft{selected: map[string]map[string]bool{}, other: map[string]*string{}}
	m.questions[approvalID] = d
	return d
}

func (d *questionDraft) otherText(qid string) *string {
	if s, ok := d.other[qid]; ok {
		return s
	}
	s := new(string)
	d.other[qid] = s
	return s
}

func (d *questionDraft) isSelected(qid, label string) bool {
	return d.selected[qid][label]
}

func (d *questionDraft) toggle(q agent.Question, label string) {
	cur := d.selected[q.ID]
	if cur == nil {
		cur = map[string]bool{}
		d.selected[q.ID] = cur
	}
	if q.MultiSelect {
		cur[label] = !cur[label]
		return
	}
	// Single-select: pick this option and clear any custom "Other" text.
	clear(cur)
	cur[label] = true
	if s, ok := d.other[q.ID]; ok {
		*s = ""
	}
}

// collect gathers the non-empty answers for every question in qs, and reports
// whether every question has at least one answer.
func (d *questionDraft) collect(qs []agent.Question) (answers map[string][]string, complete bool) {
	answers = make(map[string][]string, len(qs))
	complete = len(qs) > 0
	for _, q := range qs {
		var vals []string
		for _, opt := range q.Options {
			if d.isSelected(q.ID, opt.Label) {
				vals = append(vals, opt.Label)
			}
		}
		if s, ok := d.other[q.ID]; ok {
			if text := strings.TrimSpace(*s); text != "" {
				if q.MultiSelect {
					vals = append(vals, text)
				} else {
					vals = []string{text}
				}
			}
		}
		if len(vals) == 0 {
			complete = false
			continue
		}
		answers[q.ID] = vals
	}
	return answers, complete
}

const maxQuestionScrollHeight = 320

func (m *Model) questionCard(c *ui.Context, tk *theme.Tokens, sessionID string, a agent.Approval) {
	draft := m.questionState(a.ID)
	ui.Column(c).Padding(10, 12).Gap(10).Radius(tk.BorderRadiusLG).
		Border(1, tk.InfoBorder).Background(tk.InfoBg).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			display.Tag(c, locales.ApprovalQuestion(), display.TagProps{Size: theme.Small, Color: display.TagInfo})
			ui.Text(c, locales.ApprovalWaiting()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		})
		ui.Scroll(c).MaxHeight(maxQuestionScrollHeight).Gap(12).Children(func() {
			for _, q := range a.Questions {
				m.questionBlock(c.Key(questionKey(q.ID)), tk, draft, q)
			}
		})
		answers, ready := draft.collect(a.Questions)
		ui.Row(c).Gap(8).Children(func() {
			submit := action.Button(c, locales.QuestionSubmit(), action.ButtonProps{
				Size: theme.Small, Variant: action.Primary,
			}).Disabled(!ready)
			if submit.Clicked() && ready {
				m.submitAnswers(c, sessionID, a.ID, answers)
			}
			dismiss := action.Button(c, locales.QuestionDismiss(), action.ButtonProps{
				Size: theme.Small, Variant: action.Default,
			})
			if dismiss.Clicked() {
				delete(m.questions, a.ID)
				m.respond(c, sessionID, a.ID, agent.Deny)
			}
		})
	})
}

func (m *Model) questionBlock(c *ui.Context, tk *theme.Tokens, draft *questionDraft, q agent.Question) {
	ui.Column(c).Gap(6).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			if q.Header != "" {
				display.Tag(c, q.Header, display.TagProps{Size: theme.Small})
			}
			if q.MultiSelect {
				display.Tag(c, locales.QuestionMultiSelect(), display.TagProps{Size: theme.Small, Color: display.TagInfo})
			}
			ui.Text(c, q.Text).FontWeight(500).TextColor(tk.Text).Selectable()
		})
		if len(q.Options) > 0 {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				for i, opt := range q.Options {
					m.questionOption(c.Key(optionKey(fmt.Sprintf("%d:%s", i, opt.Label))), tk, draft, q, opt)
				}
			})
		}
		if q.AllowOther || len(q.Options) == 0 {
			placeholder := locales.QuestionOtherPlaceholder()
			if len(q.Options) == 0 {
				placeholder = locales.QuestionAnswerPlaceholder()
			}
			val := draft.otherText(q.ID)
			before := *val
			in := field.Input(c, val, field.InputProps{
				Size:        theme.Small,
				Placeholder: placeholder,
			}).Label(q.Text)
			if q.Secret {
				in.Password()
			}
			// Typing a custom answer in single-select clears any preset option.
			if !q.MultiSelect && *val != before && strings.TrimSpace(*val) != "" {
				clear(draft.selected[q.ID])
			}
		}
	})
}

func (m *Model) questionOption(c *ui.Context, tk *theme.Tokens, draft *questionDraft, q agent.Question, opt agent.QuestionOption) {
	chosen := draft.isSelected(q.ID, opt.Label)
	row := ui.ButtonBase(c).Label(opt.Label).Row().FillWidth().Padding(6, 8).Gap(8).AlignItems(ui.Start).
		Radius(tk.BorderRadius).Cursor(ui.CursorPointer)
	if chosen {
		row.Background(tk.FillSecondary).Border(1, tk.Primary)
	} else {
		row.Background(tk.BgContainer).Border(1, tk.BorderSecondary)
	}
	row.Children(func() {
		icon := lucide.Circle()
		if q.MultiSelect {
			icon = lucide.Square()
		}
		color := tk.TextDescription
		if chosen {
			if q.MultiSelect {
				icon = lucide.CheckSquare()
			} else {
				icon = lucide.CircleCheck()
			}
			color = tk.Primary
		}
		ui.Icon(c, icon).FontSize(14).TextColor(color).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, opt.Label).FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.Text)
			if opt.Description != "" {
				ui.Text(c, opt.Description).FontSize(12).TextColor(tk.TextDescription)
			}
		})
	})
	if row.Clicked() {
		draft.toggle(q, opt.Label)
	}
}

func (m *Model) submitAnswers(c *ui.Context, sessionID, approvalID string, answers map[string][]string) {
	err := m.core.Answer(sessionID, approvalID, answers)
	if errors.Is(err, agent.ErrNoApproval) {
		delete(m.questions, approvalID)
		m.Refresh()
		return
	}
	if err != nil {
		slog.Warn("answering a question failed", "error", err)
		feedback.ShowToast(c, feedback.ToastProps{Title: locales.QuestionFailed(), Type: feedback.ToastError})
		return
	}
	delete(m.questions, approvalID)
	m.Refresh()
}

// asyncQuestionCard renders clickable options for non-blocking follow-up
// questions on the latest completed assistant message (both Codex v2's
// structured agentMessage.questions and plain Markdown trailing choice lists).
func (m *Model) asyncQuestionCard(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	itemID, qs, ok := latestAsyncQuestions(s)
	if !ok {
		return
	}
	stateKey := "async:" + rowKey(s.ID, itemID)
	if m.dismissedAsyncQ[stateKey] {
		return
	}
	draft := m.questionState(stateKey)
	ui.Scroll(c.Key(approvalKey(stateKey))).MaxHeight(approvalsHeight).Shrink(0).Gap(8).Padding(0, 16, 8, 16).Children(func() {
		ui.Column(c).Padding(10, 12).Gap(10).Radius(tk.BorderRadiusLG).
			Border(1, tk.InfoBorder).Background(tk.InfoBg).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				display.Tag(c, locales.ApprovalQuestion(), display.TagProps{Size: theme.Small, Color: display.TagInfo})
				ui.Text(c, locales.ApprovalWaiting()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			})
			ui.Scroll(c).MaxHeight(maxQuestionScrollHeight).Gap(12).Children(func() {
				for _, q := range qs {
					m.questionBlock(c.Key(questionKey(stateKey+":"+q.ID)), tk, draft, q)
				}
			})
			answers, ready := draft.collect(qs)
			ui.Row(c).Gap(8).Children(func() {
				submit := action.Button(c.Key(questionKey(stateKey+":submit")), locales.QuestionSubmit(), action.ButtonProps{
					Size: theme.Small, Variant: action.Primary,
				}).Disabled(!ready)
				if submit.Clicked() && ready {
					reply := formatAsyncQuestionAnswers(qs, answers)
					if reply == "" {
						return
					}
					if err := m.core.Send(s.ID, reply); err != nil {
						slog.Warn("sending async question answer failed", "session", s.ID, "error", err)
						feedback.ShowToast(c, feedback.ToastProps{Title: locales.QuestionFailed(), Type: feedback.ToastError})
						return
					}
					if m.dismissedAsyncQ == nil {
						m.dismissedAsyncQ = map[string]bool{}
					}
					m.dismissedAsyncQ[stateKey] = true
					delete(m.questions, stateKey)
					m.Refresh()
				}
				dismiss := action.Button(c.Key(questionKey(stateKey+":dismiss")), locales.QuestionDismiss(), action.ButtonProps{
					Size: theme.Small, Variant: action.Default,
				})
				if dismiss.Clicked() {
					if m.dismissedAsyncQ == nil {
						m.dismissedAsyncQ = map[string]bool{}
					}
					m.dismissedAsyncQ[stateKey] = true
					delete(m.questions, stateKey)
				}
			})
		})
	})
}

func latestAsyncQuestions(s agent.Snapshot) (string, []agent.Question, bool) {
	if s.ID == "" || len(s.Approvals) > 0 {
		return "", nil, false
	}
	// Structured async questions (e.g. Codex request_user_input_async) arrive
	// mid-turn while the agent keeps running and may emit further tool calls or
	// commentary before the user answers. Keep the latest unanswered structured
	// question since the last user message visible even while s.AtWork().
	var lastAgent *agent.Item
	for i := len(s.Items) - 1; i >= 0; i-- {
		it := s.Items[i]
		if it.Kind == agent.ItemUser {
			break
		}
		if it.Kind != agent.ItemAgent {
			continue
		}
		if lastAgent == nil {
			cp := it
			lastAgent = &cp
		}
		if len(it.Questions) > 0 {
			return it.ID, it.Questions, true
		}
	}
	// Plain Markdown trailing choice detection only inspects the latest
	// assistant reply once the turn is idle to avoid matching partial streams.
	if !s.AtWork() && lastAgent != nil {
		if qs := extractTrailingChoices(lastAgent.ID, lastAgent.Text); len(qs) > 0 {
			return lastAgent.ID, qs, true
		}
	}
	return "", nil, false
}

func formatAsyncQuestionAnswers(qs []agent.Question, answers map[string][]string) string {
	if len(qs) == 1 {
		vals := answers[qs[0].ID]
		return strings.TrimSpace(strings.Join(vals, ", "))
	}
	var lines []string
	for _, q := range qs {
		vals := answers[q.ID]
		if len(vals) == 0 {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s: %s", q.Text, strings.Join(vals, ", ")))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// extractTrailingChoices conservatively detects a trailing multiple-choice
// question (a short question paragraph followed by 2..5 concise bullet options
// at the very end of an assistant reply) so plain-text questions from Codex
// can still be answered with one click.
func extractTrailingChoices(itemID, text string) []agent.Question {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	// Reject if message ends inside an unclosed fenced code block.
	fences := 0
	for _, ln := range lines {
		if strings.HasPrefix(strings.TrimSpace(ln), "```") {
			fences++
		}
	}
	if fences%2 != 0 {
		return nil
	}
	end := len(lines) - 1
	for end >= 0 && strings.TrimSpace(lines[end]) == "" {
		end--
	}
	if end < 2 {
		return nil
	}
	var revOpts []agent.QuestionOption
	idx := end
	for idx >= 0 {
		raw := lines[idx]
		if strings.TrimSpace(raw) == "" {
			break
		}
		// Require top-level bullet (at most 2 spaces indent).
		if strings.HasPrefix(raw, "   ") || strings.HasPrefix(raw, "\t") {
			return nil
		}
		opt, ok := parseShortChoiceBullet(strings.TrimSpace(raw))
		if !ok {
			break
		}
		revOpts = append(revOpts, agent.QuestionOption{Label: opt})
		idx--
	}
	if len(revOpts) < 2 || len(revOpts) > 5 {
		return nil
	}
	// Skip blank lines between the question paragraph and the option list.
	for idx >= 0 && strings.TrimSpace(lines[idx]) == "" {
		idx--
	}
	if idx < 0 {
		return nil
	}
	// Collect up to 3 contiguous non-empty lines forming the preceding question paragraph.
	var revLead []string
	for idx >= 0 && len(revLead) < 3 {
		s := strings.TrimSpace(lines[idx])
		if s == "" || strings.HasPrefix(s, "```") {
			break
		}
		if _, isBullet := parseShortChoiceBullet(s); isBullet {
			return nil
		}
		revLead = append(revLead, s)
		idx--
	}
	if len(revLead) == 0 {
		return nil
	}
	for i, j := 0, len(revLead)-1; i < j; i, j = i+1, j-1 {
		revLead[i], revLead[j] = revLead[j], revLead[i]
	}
	lead := strings.Join(revLead, " ")
	if strings.HasPrefix(lead, "#") || len([]rune(lead)) > 240 {
		return nil
	}
	if !strings.ContainsAny(lead, "?？") {
		return nil
	}
	opts := make([]agent.QuestionOption, len(revOpts))
	for i := range revOpts {
		opts[i] = revOpts[len(revOpts)-1-i]
	}
	return []agent.Question{{
		ID:         itemID + "-choices",
		Text:       lead,
		Options:    opts,
		AllowOther: true,
	}}
}

func parseShortChoiceBullet(line string) (string, bool) {
	var body string
	switch {
	case strings.HasPrefix(line, "- "):
		body = strings.TrimSpace(line[2:])
	case strings.HasPrefix(line, "* "):
		body = strings.TrimSpace(line[2:])
	case strings.HasPrefix(line, "• "):
		body = strings.TrimSpace(strings.TrimPrefix(line, "• "))
	default:
		// Support single-digit ordered choices: "1. foo" / "1) foo".
		if len(line) >= 3 && line[0] >= '1' && line[0] <= '9' && (line[1] == '.' || line[1] == ')') && line[2] == ' ' {
			body = strings.TrimSpace(line[3:])
		} else {
			return "", false
		}
	}
	if body == "" {
		return "", false
	}
	// Exclude markdown task checkboxes, links, URLs, and code fences.
	if strings.HasPrefix(body, "[ ]") || strings.HasPrefix(body, "[x]") || strings.HasPrefix(body, "[X]") {
		return "", false
	}
	if strings.Contains(body, "```") || strings.Contains(body, "http://") || strings.Contains(body, "https://") || strings.Contains(body, "](") {
		return "", false
	}
	// Strip outer bold markers if the whole option is bolded.
	if len(body) > 4 && strings.HasPrefix(body, "**") && strings.HasSuffix(body, "**") && strings.Count(body, "**") == 2 {
		body = strings.TrimSpace(body[2 : len(body)-2])
	}
	if body == "" || len([]rune(body)) > 60 {
		return "", false
	}
	return body, true
}

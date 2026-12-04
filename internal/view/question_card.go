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

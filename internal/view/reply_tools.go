package view

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

type replyToolKey string

type replyTranslation struct {
	open      bool
	loading   bool
	lang      string
	text      string
	sessionID string
	err       string
}

type replyAnnotation struct {
	id      string
	itemID  string
	excerpt string
	note    string
}

func targetTranslationLang(text string) string {
	cjk, latin := 0, 0
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			cjk++
		} else if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			latin++
		}
	}
	if cjk*3 > latin {
		return "English"
	}
	return "中文"
}

func (m *Model) toggleReplyTranslation(s agent.Snapshot, key, text string) {
	if m.replyTranslations == nil {
		m.replyTranslations = map[string]*replyTranslation{}
	}
	tr, exists := m.replyTranslations[key]
	if exists {
		tr.open = !tr.open
		return
	}
	lang := targetTranslationLang(text)
	tr = &replyTranslation{open: true, loading: true, lang: lang}
	m.replyTranslations[key] = tr

	if m.translateText != nil {
		fn := m.translateText
		apply := func(out string, err error) {
			tr.loading = false
			if err != nil {
				tr.err = err.Error()
				return
			}
			tr.text = strings.TrimSpace(out)
		}
		if m.post == nil {
			out, err := fn(text, lang)
			apply(out, err)
			return
		}
		post := m.post
		m.background(func() {
			out, err := fn(text, lang)
			post(func() { apply(out, err) })
		})
		return
	}

	// Default implementation: spawn a lightweight read-only translation session
	// using the session's provider so it requires zero extra API keys.
	prov := s.Provider
	if prov == "" {
		prov = agent.Claude
	}
	cwd := s.Cwd
	if cwd == "" {
		cwd = m.home
	}
	prompt := fmt.Sprintf(
		"Translate the following technical text faithfully into %s. Preserve Markdown formatting, code blocks, file paths, and identifiers verbatim. Output ONLY the translation:\n\n%s",
		lang, text,
	)
	run := func() (string, error) {
		id, err := m.core.NewSession(app.NewSessionRequest{
			Provider:   prov,
			Cwd:        cwd,
			Permission: discussionPermissionFor(prov),
		})
		if err != nil {
			return "", err
		}
		_ = m.core.Rename(id, "Translate · "+lang)
		if err := m.core.Send(id, prompt); err != nil {
			return id, err
		}
		return id, nil
	}
	finish := func(id string, err error) {
		if err != nil {
			tr.loading = false
			tr.err = err.Error()
			return
		}
		tr.sessionID = id
		m.Refresh()
	}
	if m.post == nil {
		id, err := run()
		finish(id, err)
		return
	}
	post := m.post
	m.background(func() {
		id, err := run()
		post(func() { finish(id, err) })
	})
}

func (m *Model) replyTranslationCard(c *ui.Context, tk *theme.Tokens, key string) {
	tr := m.replyTranslations[key]
	if tr == nil || !tr.open {
		return
	}
	// Resolve live translation text from the background translation session when applicable.
	if tr.sessionID != "" && tr.text == "" {
		if snap, ok := m.session(tr.sessionID); ok {
			for i := len(snap.Items) - 1; i >= 0; i-- {
				if snap.Items[i].Kind == agent.ItemAgent && strings.TrimSpace(snap.Items[i].Text) != "" {
					tr.text = strings.TrimSpace(snap.Items[i].Text)
					tr.loading = false
					break
				}
			}
			if !snap.AtWork() && tr.text == "" && snap.Status == agent.StatusFailed {
				tr.loading = false
				tr.err = "translation failed"
			}
		}
	}

	ui.Column(c.Key(replyToolKey("tr:"+key))).FillWidth().Padding(8, 12).Gap(5).
		Radius(tk.BorderRadius).Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Languages()).FontSize(12).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.ReplyTranslationTitle(tr.lang)).Grow(1).FontSize(11).FontWeight(600).TextColor(tk.TextSecondary)
			if action.ActionIcon(c.Key(replyToolKey("tr-close:"+key)), lucide.X(), small(locales.ScheduleCancel())).Clicked() {
				tr.open = false
			}
		})
		switch {
		case tr.err != "":
			ui.Text(c, tr.err).FontSize(12).TextColor(tk.ErrorText)
		case tr.loading && tr.text == "":
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				spinningStepIcon(c, lucide.LoaderCircle(), 12, tk.Primary)
				ui.Text(c, locales.ReplyTranslating()).FontSize(12).TextColor(tk.TextDescription)
			})
		default:
			ui.Text(c, tr.text).FontSize(tk.FontSizeSM).LineHeight(1.55).TextColor(tk.Text).Selectable()
		}
	})
}

func (m *Model) replyAnnotationEditor(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, it agent.Item, key string) {
	if !m.replyAnnotateOpen[key] {
		return
	}
	if m.replyAnnotateDraft == nil {
		m.replyAnnotateDraft = map[string]string{}
	}
	draft := m.replyAnnotateDraft[key]
	ui.Row(c.Key(replyToolKey("ann-ed:"+key))).FillWidth().Padding(6, 8).Gap(6).AlignItems(ui.Center).
		Radius(tk.BorderRadius).Background(tk.FillQuaternary).Border(1, tk.PrimaryBorder).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			field.Input(c.Key(replyToolKey("ann-in:"+key)), &draft, field.InputProps{
				Size:        theme.Small,
				Placeholder: locales.ReplyAnnotatePlaceholder(),
			}).Label(locales.ReplyAnnotatePlaceholder())
		})
		m.replyAnnotateDraft[key] = draft
		if action.Button(c.Key(replyToolKey("ann-add:"+key)), locales.ReplyAnnotateAdd(), action.ButtonProps{
			Size: theme.Small, Variant: action.Primary,
		}).Disabled(strings.TrimSpace(draft) == "").Shrink(0).Clicked() {
			m.addReplyAnnotation(s.ID, it.ID, firstLine(it.Text), strings.TrimSpace(draft))
			delete(m.replyAnnotateDraft, key)
			delete(m.replyAnnotateOpen, key)
		}
		if action.ActionIcon(c.Key(replyToolKey("ann-cancel:"+key)), lucide.X(), small(locales.ScheduleCancel())).Clicked() {
			delete(m.replyAnnotateOpen, key)
		}
	})
}

func (m *Model) addReplyAnnotation(sessionID, itemID, excerpt, note string) {
	if m.replyAnnotations == nil {
		m.replyAnnotations = map[string][]replyAnnotation{}
	}
	m.annotationSeq++
	m.replyAnnotations[sessionID] = append(m.replyAnnotations[sessionID], replyAnnotation{
		id:      "ann-" + strconv.Itoa(m.annotationSeq),
		itemID:  itemID,
		excerpt: excerpt,
		note:    note,
	})
}

// replyAnnotationsStrip shows queued plan/reply annotations right above the
// composer so the user can review and send them together in one structured prompt.
func (m *Model) replyAnnotationsStrip(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	list := m.replyAnnotations[s.ID]
	if len(list) == 0 {
		return
	}
	ui.Column(c.Key(replyToolKey("ann-strip:"+s.ID))).Margin(0, 20, 6, 20).Padding(8, 12).Gap(6).
		Radius(tk.BorderRadius).Border(1, tk.PrimaryBorder).Background(tk.BgContainerSecondary).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.MessageSquarePlus()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			display.Tag(c, locales.ReplyAnnotationsCount(strconv.Itoa(len(list))), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
			ui.Spacer(c)
			if action.Button(c.Key(replyToolKey("ann-send:"+s.ID)), locales.ReplyAnnotationsSend(), action.ButtonProps{
				Size: theme.Small, Variant: action.Primary,
			}).Shrink(0).Clicked() {
				m.flushReplyAnnotations(s.ID)
			}
		})
		for _, ann := range list {
			a := ann
			ui.Row(c.Key(replyToolKey("ann-row:"+a.id))).Gap(6).AlignItems(ui.Center).Children(func() {
				txt := a.note
				if a.excerpt != "" {
					txt = fmt.Sprintf("“%s” → %s", a.excerpt, a.note)
				}
				ui.Text(c, txt).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.TextSecondary).SingleLine()
				if action.ActionIcon(c.Key(replyToolKey("ann-rm:"+a.id)), lucide.X(), small(locales.ScheduleCancel())).Clicked() {
					var next []replyAnnotation
					for _, cur := range m.replyAnnotations[s.ID] {
						if cur.id != a.id {
							next = append(next, cur)
						}
					}
					if len(next) == 0 {
						delete(m.replyAnnotations, s.ID)
					} else {
						m.replyAnnotations[s.ID] = next
					}
				}
			})
		}
	})
}

func (m *Model) flushReplyAnnotations(sessionID string) {
	list := m.replyAnnotations[sessionID]
	if len(list) == 0 {
		return
	}
	var b strings.Builder
	b.WriteString("Please revise based on these inline annotations:\n\n")
	for i, a := range list {
		if a.excerpt != "" {
			fmt.Fprintf(&b, "%d. Regarding \"%s\": %s\n", i+1, a.excerpt, a.note)
		} else {
			fmt.Fprintf(&b, "%d. %s\n", i+1, a.note)
		}
	}
	delete(m.replyAnnotations, sessionID)
	cur := strings.TrimSpace(*m.draft(sessionID))
	if cur != "" {
		b.WriteString("\n" + cur)
	}
	m.queueDraftReplace(sessionID, strings.TrimSpace(b.String()))
	m.focusComposer = true
}

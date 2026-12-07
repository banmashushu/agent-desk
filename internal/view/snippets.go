package view

import (
	"log/slog"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

const snippetManageKey = "__manage__"

type snippetKey string

type snippetsDialogState struct {
	open    bool
	name    string
	text    string
	problem string
}

type quickSnippet struct {
	key  string
	name string
	text string
}

func builtInSnippets() []quickSnippet {
	return []quickSnippet{
		{"bi-review", locales.SnippetReview(), locales.SnippetReviewText()},
		{"bi-tests", locales.SnippetTests(), locales.SnippetTestsText()},
		{"bi-debug", locales.SnippetDebug(), locales.SnippetDebugText()},
		{"bi-refactor", locales.SnippetRefactor(), locales.SnippetRefactorText()},
		{"bi-explain", locales.SnippetExplain(), locales.SnippetExplainText()},
	}
}

func (m *Model) snippetStore() *config.Snippets {
	if m.settings.hooks == nil {
		return nil
	}
	return m.settings.hooks.Snippets
}

func (m *Model) allSnippets() []quickSnippet {
	out := builtInSnippets()
	if store := m.snippetStore(); store != nil {
		for _, sn := range store.List() {
			out = append(out, quickSnippet{key: "u:" + sn.ID, name: sn.Name, text: sn.Text})
		}
	}
	return out
}

func (m *Model) pinnedQuickSnippets() []quickSnippet {
	store := m.snippetStore()
	if store == nil {
		return nil
	}
	var out []quickSnippet
	for _, sn := range store.List() {
		if sn.Pinned {
			out = append(out, quickSnippet{key: "u:" + sn.ID, name: sn.Name, text: sn.Text})
			if len(out) >= 3 {
				break
			}
		}
	}
	return out
}

func (m *Model) snippetMenu(c *ui.Context, tk *theme.Tokens, sessionID string, handle *ui.Handle) {
	list := m.allSnippets()
	items := make([]overlay.MenuItem, 0, len(list)+1)
	for _, sn := range list {
		items = append(items, overlay.MenuItem{Key: sn.key, Label: sn.name})
	}
	if m.snippetStore() != nil {
		items = append(items, overlay.MenuItem{Key: snippetManageKey, Label: locales.SnippetsManage()})
	}
	if m.snippetOpen == nil {
		m.snippetOpen = map[string]bool{}
	}
	open := m.snippetOpen[sessionID]
	chosen := overlay.DropdownMenu(c.Key(menuKey{"snippet", sessionID}), &open, overlay.DropdownMenuProps{Items: items}, func(t ui.Element) {
		t.Label(locales.SnippetsMenu()).Row().Size(24, 24).Radius(tk.BorderRadiusSM).
			AlignItems(ui.Center).Justify(ui.Center).TextColor(tk.TextSecondary).Cursor(ui.CursorPointer)
		if t.Hovered() {
			t.Background(tk.FillQuaternary)
		}
		t.Children(func() {
			ui.Icon(c, lucide.Bookmark()).FontSize(14)
		})
	})
	m.snippetOpen[sessionID] = open
	if chosen == "" {
		return
	}
	if chosen == snippetManageKey {
		m.snippetsDlg = snippetsDialogState{open: true}
		return
	}
	for _, sn := range list {
		if sn.key == chosen {
			m.insertSnippet(sessionID, sn.text)
			if handle != nil {
				handle.Focus(c)
			}
			return
		}
	}
}

func (m *Model) insertSnippet(sessionID, text string) {
	draft := m.draft(sessionID)
	cur := strings.TrimSpace(*draft)
	if cur == "" {
		*draft = text
	} else {
		*draft = strings.TrimRight(*draft, "\n") + "\n\n" + text
	}
}

func (m *Model) addCustomSnippet() {
	store := m.snippetStore()
	if store == nil {
		return
	}
	sn, err := store.Add(config.Snippet{Name: m.snippetsDlg.name, Text: m.snippetsDlg.text})
	if err != nil {
		slog.Warn("saving prompt snippet failed", "error", err)
		m.snippetsDlg.problem = locales.SnippetsSaveFailed()
		return
	}
	m.snippetsDlg.name = ""
	m.snippetsDlg.text = ""
	m.snippetsDlg.problem = ""
	m.toast(feedback.ToastProps{Title: locales.SnippetsSaved(sn.Name), Type: feedback.ToastSuccess})
}

func (m *Model) snippetsModal(c *ui.Context, tk *theme.Tokens) {
	store := m.snippetStore()
	if store == nil {
		closedDialog(c, &m.snippetsDlg.open)
		return
	}
	feedback.Modal(c, &m.snippetsDlg.open, feedback.ModalProps{
		Title:    locales.SnippetsTitle(),
		Width:    520,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(12).Children(func() {
			saved := store.List()
			if len(saved) == 0 {
				ui.Text(c, locales.SnippetsEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			} else {
				ui.Scroll(c).MaxHeight(200).Gap(6).Children(func() {
					for _, sn := range saved {
						id := sn.ID
						ui.Row(c.Key(snippetKey(id))).Gap(8).Padding(6, 8).Radius(tk.BorderRadius).
							Border(1, tk.BorderSecondary).AlignItems(ui.Center).Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, sn.Name).FontWeight(500).TextColor(tk.Text).SingleLine()
								ui.Text(c, firstLine(sn.Text)).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).SingleLine()
							})
							pinIcon := lucide.Pin()
							pinLabel := locales.PinSession()
							if sn.Pinned {
								pinIcon = lucide.PinOff()
								pinLabel = locales.UnpinSession()
							}
							if action.ActionIcon(c.Key(snippetKey("pin:"+id)), pinIcon, small(pinLabel)).Label(pinLabel+" "+sn.Name).Clicked() {
								if _, err := store.TogglePin(id); err != nil {
									slog.Warn("toggling snippet pin failed", "error", err)
								}
							}
							if action.ActionIcon(c, lucide.Trash2(), small(locales.SnippetsDelete())).Label(locales.SnippetsDelete()+" "+sn.Name).Clicked() {
								if err := store.Delete(id); err != nil {
									slog.Warn("deleting snippet failed", "error", err)
								}
							}
						})
					}
				})
			}
			ui.Box(c).Height(1).Background(tk.BorderSecondary)
			ui.Column(c).Gap(6).Children(func() {
				formLabel(c, tk, locales.WorkflowName())
				field.Input(c, &m.snippetsDlg.name, field.InputProps{Placeholder: locales.SnippetsNamePlaceholder()}).Label(locales.WorkflowName())
				formLabel(c, tk, locales.SnippetsTextLabel())
				field.TextArea(c, &m.snippetsDlg.text, field.TextAreaProps{
					Placeholder: locales.SnippetsTextPlaceholder(),
					MinRows:     3,
					MaxRows:     6,
				}).Label(locales.SnippetsTextLabel())
				if m.snippetsDlg.problem != "" {
					ui.Text(c, m.snippetsDlg.problem).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
				}
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					if action.Button(c, locales.ChangesClose(), action.ButtonProps{}).Clicked() {
						m.snippetsDlg = snippetsDialogState{}
					}
					if action.Button(c, locales.SnippetsAdd(), action.ButtonProps{Variant: action.Primary}).Clicked() {
						m.addCustomSnippet()
					}
				})
			})
		})
	})
}

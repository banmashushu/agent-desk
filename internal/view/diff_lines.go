package view

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

// diffGutterWidth is the width of a diff line's number (with room for the
// hover "+" comment affordance).
const (
	diffGutterWidth     = 54
	diffDualGutterWidth = 84
)

// diffLineID names a diff line for its review comments, the same in the
// unified and the side-by-side view.
func diffLineID(file string, idx int, dl numberedDiffLine) string {
	return fmt.Sprintf("%s:%d:%v:%d", file, dl.lineNum, dl.oldLine, idx)
}

// diffLineLabel is the number a review comment names, "-" before an old
// line's.
func diffLineLabel(dl numberedDiffLine) string {
	label := strconv.Itoa(dl.lineNum)
	if dl.oldLine {
		label = "-" + label
	}
	return label
}

// diffGutter shows a line's number; where comments go, hovering reveals a "+"
// affordance and clicking opens or closes an inline comment on the line.
func (m *Model) diffGutter(c *ui.Context, tk *theme.Tokens, number, label, lineKey string, canComment bool) {
	if !canComment {
		ui.Box(c).Width(diffGutterWidth).Shrink(0).Children(func() {
			if number != "" {
				ui.Text(c, number).Font("monospace").FontSize(11).TextColor(tk.TextQuaternary).SingleLine().Padding(0, 4).AlignSelf(ui.End)
			}
		})
		return
	}
	btn := ui.ButtonBase(c).Label(locales.DiffAddComment(label)).Row().Width(diffGutterWidth).Shrink(0).
		AlignItems(ui.Center).Padding(0, 4).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	active := btn.Hovered() || m.diffCommentKey == lineKey
	if active {
		btn.Background(tk.FillSecondary)
	}
	btn.Children(func() {
		ui.Box(c).Width(12).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if active {
				ui.Icon(c, lucide.Plus()).FontSize(10).TextColor(tk.PrimaryText)
			}
		})
		ui.Spacer(c)
		ui.Text(c, number).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
	})
	if btn.Clicked() {
		if m.diffCommentKey == lineKey {
			m.diffCommentKey = ""
		} else {
			m.diffCommentKey = lineKey
		}
		m.diffCommentDraft = ""
	}
}

// diffDualGutter shows old and new line numbers side by side for Unified diff
// lines, with a hover "+" affordance for adding inline review comments.
func (m *Model) diffDualGutter(c *ui.Context, tk *theme.Tokens, oldNum, newNum, label, lineKey string, canComment bool) {
	renderCols := func(active bool, col ui.Color) {
		ui.Box(c).Width(12).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if active {
				ui.Icon(c, lucide.Plus()).FontSize(10).TextColor(tk.PrimaryText)
			}
		})
		ui.Box(c).Width(30).Shrink(0).AlignItems(ui.End).Children(func() {
			if oldNum != "" {
				ui.Text(c, oldNum).Font("monospace").FontSize(11).TextColor(col).SingleLine()
			}
		})
		ui.Box(c).Width(30).Shrink(0).AlignItems(ui.End).Children(func() {
			if newNum != "" {
				ui.Text(c, newNum).Font("monospace").FontSize(11).TextColor(col).SingleLine()
			}
		})
	}
	if !canComment {
		ui.Row(c).Width(diffDualGutterWidth).Shrink(0).Gap(2).AlignItems(ui.Center).Padding(0, 4).Children(func() {
			renderCols(false, tk.TextQuaternary)
		})
		return
	}
	btn := ui.ButtonBase(c).Label(locales.DiffAddComment(label)).Row().Width(diffDualGutterWidth).Shrink(0).
		Gap(2).AlignItems(ui.Center).Padding(0, 4).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	active := btn.Hovered() || m.diffCommentKey == lineKey
	if active {
		btn.Background(tk.FillSecondary)
	}
	btn.Children(func() {
		renderCols(active, tk.TextDescription)
	})
	if btn.Clicked() {
		if m.diffCommentKey == lineKey {
			m.diffCommentKey = ""
		} else {
			m.diffCommentKey = lineKey
		}
		m.diffCommentDraft = ""
	}
}

// diffLineExtras show the review comments on a line, and the box to write
// one when its number was clicked.
func (m *Model) diffLineExtras(c *ui.Context, tk *theme.Tokens, sessionID, file, lineKey string, dl numberedDiffLine) {
	for _, cm := range m.diffComments[sessionID] {
		if cm.File != file || cm.Line != dl.lineNum || cm.OldLine != dl.oldLine {
			continue
		}
		if m.diffCommentEditID == cm.ID {
			submitEdit := func(text string) {
				if strings.TrimSpace(text) == "" {
					return
				}
				m.updateDiffComment(sessionID, cm.ID, text)
				m.diffCommentEditID = ""
				m.diffCommentEditDraft = ""
			}
			ui.Row(c.Key(diffFileKey("cm-edit:"+cm.ID))).Margin(2, 0, 4, 50).Padding(6, 8).Gap(6).AlignItems(ui.Center).
				Radius(tk.BorderRadiusSM).Border(1, tk.Primary).Background(tk.BgElevated).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					inp := field.Input(c, &m.diffCommentEditDraft, field.InputProps{
						Placeholder: locales.DiffCommentPlaceholder(),
						Size:        theme.Small,
						Variant:     field.InputBorderless,
					}).Label(locales.ReviewEditComment()).OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEnter && (k.Mods == 0 || k.Mods == ui.Super || k.Mods == ui.Ctrl) {
							submitEdit(k.Text())
							return true
						}
						if k.Key == ui.KeyEscape && k.Mods == 0 {
							m.diffCommentEditID = ""
							m.diffCommentEditDraft = ""
							return true
						}
						return false
					})
					if inp.Submitted() {
						submitEdit(m.diffCommentEditDraft)
					}
				})
				canSave := strings.TrimSpace(m.diffCommentEditDraft) != ""
				if action.Button(c, locales.DiffCommentSave(), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Disabled(!canSave).Clicked() {
					submitEdit(m.diffCommentEditDraft)
				}
				if action.ActionIcon(c, lucide.X(), small(locales.QuitCancel())).Clicked() {
					m.diffCommentEditID = ""
					m.diffCommentEditDraft = ""
				}
			})
			continue
		}
		ui.Row(c.Key(diffFileKey("cm:"+cm.ID))).Margin(2, 0, 4, 50).Padding(6, 10).Gap(8).AlignItems(ui.Center).
			Radius(tk.BorderRadiusSM).Border(1, tk.Border).Background(tk.BgElevated).Children(func() {
			ui.Icon(c, lucide.MessageSquare()).FontSize(12).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, cm.Body).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.Text)
			if action.ActionIcon(c, lucide.Pencil(), small(locales.ReviewEditComment())).Label(locales.ReviewEditComment() + " " + cm.ID).Clicked() {
				m.diffCommentEditID = cm.ID
				m.diffCommentEditDraft = cm.Body
			}
			if action.ActionIcon(c, lucide.X(), small(locales.DiffCommentDelete())).Label(locales.DiffCommentDelete() + " " + cm.ID).Clicked() {
				m.removeDiffComment(sessionID, cm.ID)
			}
		})
	}
	if m.diffCommentKey != lineKey {
		return
	}
	submitDraft := func(text string) {
		if strings.TrimSpace(text) == "" {
			return
		}
		m.addDiffComment(sessionID, file, dl.lineNum, dl.oldLine, dl.text, text)
		m.diffCommentKey = ""
		m.diffCommentDraft = ""
	}
	ui.Row(c.Key(diffFileKey("draft:"+lineKey))).Margin(4, 0, 6, 50).Padding(6, 8).Gap(6).AlignItems(ui.Center).
		Radius(tk.BorderRadiusSM).Border(1, tk.Primary).Background(tk.BgElevated).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			inp := field.Input(c, &m.diffCommentDraft, field.InputProps{
				Placeholder: locales.DiffCommentPlaceholder(),
				Size:        theme.Small,
				Variant:     field.InputBorderless,
			}).Label(locales.DiffCommentPlaceholder()).OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && (k.Mods == 0 || k.Mods == ui.Super || k.Mods == ui.Ctrl) {
					submitDraft(k.Text())
					return true
				}
				if k.Key == ui.KeyEscape && k.Mods == 0 {
					m.diffCommentKey = ""
					m.diffCommentDraft = ""
					return true
				}
				return false
			})
			if inp.Submitted() {
				submitDraft(m.diffCommentDraft)
			}
		})
		canSave := strings.TrimSpace(m.diffCommentDraft) != ""
		if action.Button(c, locales.DiffCommentSave(), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Disabled(!canSave).Clicked() {
			submitDraft(m.diffCommentDraft)
		}
		if action.ActionIcon(c, lucide.X(), small(locales.QuitCancel())).Clicked() {
			m.diffCommentKey = ""
			m.diffCommentDraft = ""
		}
	})
}

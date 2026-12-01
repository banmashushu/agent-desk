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

// diffGutterWidth is the width of a diff line's number.
const diffGutterWidth = 44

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

// diffGutter shows a line's number; where comments go, a click opens or
// closes one there, on the line label names.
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
		Justify(ui.End).AlignItems(ui.Center).Padding(0, 4).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if btn.Hovered() || m.diffCommentKey == lineKey {
		btn.Background(tk.FillSecondary)
	}
	btn.Children(func() {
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

// diffLineExtras show the review comments on a line, and the box to write
// one when its number was clicked.
func (m *Model) diffLineExtras(c *ui.Context, tk *theme.Tokens, sessionID, file, lineKey string, dl numberedDiffLine) {
	for _, cm := range m.diffComments[sessionID] {
		if cm.File != file || cm.Line != dl.lineNum || cm.OldLine != dl.oldLine {
			continue
		}
		if m.diffCommentEditID == cm.ID {
			ui.Row(c.Key(diffFileKey("cm-edit:"+cm.ID))).Margin(2, 0, 4, 50).Padding(6, 8).Gap(6).AlignItems(ui.Center).
				Radius(tk.BorderRadiusSM).Border(1, tk.Primary).Background(tk.BgElevated).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					field.Input(c, &m.diffCommentEditDraft, field.InputProps{
						Placeholder: locales.DiffCommentPlaceholder(),
						Size:        theme.Small,
						Variant:     field.InputBorderless,
					}).Label(locales.ReviewEditComment())
				})
				canSave := strings.TrimSpace(m.diffCommentEditDraft) != ""
				if action.Button(c, locales.DiffCommentSave(), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Disabled(!canSave).Clicked() {
					m.updateDiffComment(sessionID, cm.ID, m.diffCommentEditDraft)
					m.diffCommentEditID = ""
					m.diffCommentEditDraft = ""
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
	ui.Row(c.Key(diffFileKey("draft:"+lineKey))).Margin(4, 0, 6, 50).Padding(6, 8).Gap(6).AlignItems(ui.Center).
		Radius(tk.BorderRadiusSM).Border(1, tk.Primary).Background(tk.BgElevated).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			field.Input(c, &m.diffCommentDraft, field.InputProps{
				Placeholder: locales.DiffCommentPlaceholder(),
				Size:        theme.Small,
				Variant:     field.InputBorderless,
			}).Label(locales.DiffCommentPlaceholder())
		})
		canSave := strings.TrimSpace(m.diffCommentDraft) != ""
		if action.Button(c, locales.DiffCommentSave(), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Disabled(!canSave).Clicked() {
			m.addDiffComment(sessionID, file, dl.lineNum, dl.oldLine, dl.text, m.diffCommentDraft)
			m.diffCommentKey = ""
			m.diffCommentDraft = ""
		}
		if action.ActionIcon(c, lucide.X(), small(locales.QuitCancel())).Clicked() {
			m.diffCommentKey = ""
			m.diffCommentDraft = ""
		}
	})
}

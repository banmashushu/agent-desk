package view

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

func (m *Model) codePreviewModal(c *ui.Context, tk *theme.Tokens) {
	if !m.codePreview.open {
		closedDialog(c, &m.codePreview.open)
		return
	}
	width, height := m.codePreview.box.resolve(c, codePreviewDefaultW, codePreviewDefaultH)
	title := m.codePreview.relPath
	if title == "" {
		title = locales.CodePreviewOpen("")
	}
	modified := m.codePreview.buf != nil && m.codePreview.buf.Modified()
	if modified {
		title = "● " + title
	}
	feedback.Modal(c, &m.codePreview.open, feedback.ModalProps{
		Title:    title,
		Width:    width,
		NoFooter: true,
	}, func() {
		m.codePreviewSaveShortcut(c)
		m.codePreview.box.resizeChrome(c, tk, width, height, func() {
			ui.Column(c).Fill().Gap(8).Children(func() {
				m.codePreviewToolbar(c, tk, modified)
				if m.codePreview.conflict {
					m.codePreviewConflictBar(c, tk)
				}
				m.codePreviewCommentBar(c, tk)
				m.codePreviewBody(c, tk)
				m.codePreviewReviewQueue(c, tk)
			})
		})
	})
	if !m.codePreview.open {
		// Escape, the close button, a click outside, or a toolbar action closed it.
		m.codePreviewClosed()
	}
}

// codePreviewSaveShortcut saves on ⌘S or Ctrl+S. It must be asked inside
// the dialog: while a dialog is open, shortcuts asked outside it never fire.
// Both are asked every frame, so the editor never takes these keys as text.
func (m *Model) codePreviewSaveShortcut(c *ui.Context) {
	cmd := c.Shortcut(ui.Super, ui.KeyS)
	ctrl := c.Shortcut(ui.Ctrl, ui.KeyS)
	if !cmd && !ctrl {
		return
	}
	if m.codePreview.editing && m.codePreview.buf != nil && m.codePreview.buf.Modified() {
		m.saveCodePreview()
		// The title's unsaved mark was drawn before the save; draw it again.
		c.Invalidate()
	}
}

// codePreviewToolbar shows the file path, Ask Selection, Edit/Save, Wrap,
// Open in IDE, @ mention, and Copy.
func (m *Model) codePreviewToolbar(c *ui.Context, tk *theme.Tokens, modified bool) {
	ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, m.codePreview.relPath).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
		if m.codePreview.ed != nil {
			m.codePreviewEditButtons(c, modified)
		}
		if m.codePreview.fullPath != "" && isHTMLFile(m.codePreview.fullPath) {
			btn := action.ActionIcon(c, lucide.Globe(), small(locales.WebPreviewHint())).Label(locales.WebPreviewHTML())
			if btn.Clicked() {
				external := btn.ClickModifiers()&ui.Super != 0
				if !external {
					m.codePreview.open = false
				}
				m.HandleWebFileClick(m.codePreview.fullPath, external)
			}
		}
		if m.codePreview.fullPath != "" {
			ed := m.activeEditor()
			if action.ActionIcon(c, lucide.CodeXml(), small(locales.OpenInEditor(ed.Name))).Label(locales.OpenInEditor(ed.Name)).Clicked() {
				m.launchEditor(m.codePreview.fullPath)
			}
		}
		if m.codePreview.sessionID != "" && m.codePreview.relPath != "" {
			if action.ActionIcon(c, lucide.AtSign(), small(locales.ChangesMention(m.codePreview.relPath))).Label(locales.ChangesMention(m.codePreview.relPath)).Clicked() {
				m.insertFileMention(m.codePreview.sessionID, m.codePreview.relPath)
				m.codePreview.open = false
				m.focusComposer = true
			}
		}
		if m.codePreview.buf != nil {
			m.copyButton(c, "code-preview:"+m.codePreview.relPath, m.codePreview.buf.String())
		}
	})
}

// codePreviewEditButtons shows the buttons that work on the editor's text.
func (m *Model) codePreviewEditButtons(c *ui.Context, modified bool) {
	hasSel := !m.codePreview.ed.Selection().Empty() && strings.TrimSpace(m.codePreview.ed.SelectedText()) != ""
	if hasSel && m.codePreview.sessionID != "" {
		if action.Button(c, locales.CodePreviewAskSelection(), action.ButtonProps{
			Size:    theme.Small,
			Variant: action.Primary,
		}).Shrink(0).Clicked() {
			m.askAgentAboutSelection()
		}
	}
	if m.codePreview.sessionID != "" {
		if action.Button(c, locales.ReviewAddComment(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
			m.beginCodePreviewComment()
		}
	}

	editLabel := locales.CodePreviewEdit()
	editVariant := action.ButtonVariant(0)
	if m.codePreview.editing {
		editLabel = locales.CodePreviewReadOnly()
		editVariant = action.Primary
	}
	if action.Button(c, editLabel, action.ButtonProps{Size: theme.Small, Variant: editVariant}).Shrink(0).Clicked() {
		m.codePreview.editing = !m.codePreview.editing
		m.codePreview.ed.ReadOnly = !m.codePreview.editing
	}
	if m.codePreview.editing {
		if action.Button(c, locales.CodePreviewSave(), action.ButtonProps{
			Size:    theme.Small,
			Variant: action.Primary,
		}).Disabled(!modified).Shrink(0).Clicked() {
			m.saveCodePreview()
		}
	}

	wrapVariant := action.ButtonVariant(0)
	if m.codePreview.wrap {
		wrapVariant = action.Primary
	}
	if action.Button(c, locales.CodePreviewWrap(), action.ButtonProps{Size: theme.Small, Variant: wrapVariant}).Shrink(0).Clicked() {
		m.codePreview.wrap = !m.codePreview.wrap
		m.codePreview.ed.SoftWrap = m.codePreview.wrap
	}
}

// codePreviewBody shows the syntax-highlighted editor, or a notice in its place.
func (m *Model) codePreviewBody(c *ui.Context, tk *theme.Tokens) {
	if m.codePreview.problem != "" {
		codePreviewNotice(c, tk, m.codePreview.problem)
		return
	}
	if m.codePreview.raw == "" && !m.codePreview.editing {
		codePreviewNotice(c, tk, locales.CodePreviewEmpty())
		return
	}
	ui.Box(c).Grow(1).Basis(0).MinHeight(0).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Clip().Children(func() {
		editor.View(c, m.codePreview.ed).Fill()
	})
}

func (m *Model) codePreviewCommentBar(c *ui.Context, tk *theme.Tokens) {
	if !m.codePreview.commenting || m.codePreview.sessionID == "" {
		return
	}
	loc := fmt.Sprintf("L%d", m.codePreview.commentStartLine)
	if m.codePreview.commentEndLine > m.codePreview.commentStartLine {
		loc = fmt.Sprintf("L%d-L%d", m.codePreview.commentStartLine, m.codePreview.commentEndLine)
	}
	ui.Row(c).Padding(6, 10).Gap(8).AlignItems(ui.Center).Shrink(0).
		Radius(tk.BorderRadius).Border(1, tk.Primary).Background(tk.BgElevated).Children(func() {
		ui.Text(c, loc).Font("monospace").FontSize(11).FontWeight(600).TextColor(tk.Primary).Shrink(0)
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			field.Input(c, &m.codePreview.commentDraft, field.InputProps{
				Placeholder: locales.DiffCommentPlaceholder(),
				Size:        theme.Small,
				Variant:     field.InputBorderless,
			}).Label(locales.DiffCommentPlaceholder())
		})
		canSave := strings.TrimSpace(m.codePreview.commentDraft) != ""
		if action.Button(c, locales.DiffCommentSave(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Disabled(!canSave).Shrink(0).Clicked() {
			m.addRangeReviewComment(
				m.codePreview.sessionID,
				m.codePreview.relPath,
				m.codePreview.commentStartLine,
				m.codePreview.commentEndLine,
				false,
				m.codePreview.commentSnippet,
				m.codePreview.commentDraft,
			)
			m.codePreview.commenting = false
			m.codePreview.commentDraft = ""
		}
		if action.ActionIcon(c, lucide.X(), small(locales.QuitCancel())).Clicked() {
			m.codePreview.commenting = false
			m.codePreview.commentDraft = ""
		}
	})
}

func (m *Model) codePreviewReviewQueue(c *ui.Context, tk *theme.Tokens) {
	sid := m.codePreview.sessionID
	if sid == "" {
		return
	}
	comments := m.diffComments[sid]
	if len(comments) == 0 {
		return
	}
	ui.Column(c).Gap(6).Padding(8, 10).Shrink(0).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		for _, cm := range comments {
			if cm.File != m.codePreview.relPath {
				continue
			}
			loc := fmt.Sprintf("L%d", cm.Line)
			if cm.EndLine > cm.Line {
				loc = fmt.Sprintf("L%d-L%d", cm.Line, cm.EndLine)
			}
			ui.Row(c.Key(diffFileKey("cp-cm:"+cm.ID))).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, lucide.MessageSquare()).FontSize(12).TextColor(tk.Primary).Shrink(0)
				ui.Text(c, loc).Font("monospace").FontSize(11).TextColor(tk.TextSecondary).Shrink(0)
				ui.Text(c, cm.Body).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.Text).SingleLine()
				if action.ActionIcon(c, lucide.X(), small(locales.DiffCommentDelete())).Label(locales.DiffCommentDelete() + " " + cm.ID).Clicked() {
					m.removeDiffComment(sid, cm.ID)
				}
			})
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.ReviewPendingBanner(strconv.Itoa(len(comments)))).FontSize(12).TextColor(tk.TextSecondary)
			ui.Spacer(c)
			if action.Button(c, locales.DiffCommentsClear(), action.ButtonProps{Size: theme.Small}).Clicked() {
				delete(m.diffComments, sid)
			}
			if action.Button(c, locales.DiffSendComments(strconv.Itoa(len(comments))), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
				m.sendDiffComments(sid)
			}
		})
	})
}

func codePreviewNotice(c *ui.Context, tk *theme.Tokens, text string) {
	ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).
		Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Text(c, text).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
	})
}

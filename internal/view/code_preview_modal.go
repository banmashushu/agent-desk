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
				m.codePreviewBody(c, tk, width, height)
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

// codePreviewToolbar shows navigation (when browsing linked docs), file path,
// Preview/Split/Source mode switcher, Edit/Save, Wrap, Open in IDE, @ mention,
// and Copy.
func (m *Model) codePreviewToolbar(c *ui.Context, tk *theme.Tokens, modified bool) {
	st := &m.codePreview
	ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		if len(st.navBack) > 0 || len(st.navForward) > 0 {
			if action.ActionIcon(c, lucide.ChevronLeft(), small(locales.CodePreviewBack())).
				Label(locales.CodePreviewBack()).Disabled(len(st.navBack) == 0).Clicked() {
				m.codePreviewGoBack()
			}
			if action.ActionIcon(c, lucide.ChevronRight(), small(locales.CodePreviewForward())).
				Label(locales.CodePreviewForward()).Disabled(len(st.navForward) == 0).Clicked() {
				m.codePreviewGoForward()
			}
		}

		ui.Text(c, st.relPath).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.TextSecondary).SingleLine()

		if st.problem == "" && st.hasRichPreview() && st.hasSourceEditor() {
			var opts []string
			if st.supportsSplit() {
				opts = []string{locales.CodePreviewModePreview(), locales.CodePreviewModeSplit(), locales.CodePreviewModeSource()}
			} else {
				opts = []string{locales.CodePreviewModePreview(), locales.CodePreviewModeSource()}
			}
			action.Segmented(c.Key(codePreviewKey("mode:"+st.fullPath)), &st.modeSeg, opts, action.SegmentedProps{
				Size: theme.Small,
			}).Shrink(0)
			st.syncModeFromSegment()
		}

		if st.problem == "" && st.kind == previewKindMarkdown && st.mode == previewModeRendered {
			_, _, headings := st.ensureMarkdownParsed()
			if len(headings) >= 2 {
				outlineVariant := action.ButtonVariant(0)
				if st.mdOutlineOpen {
					outlineVariant = action.Primary
				}
				if action.Button(c, locales.CodePreviewOutline(), action.ButtonProps{
					Size:    theme.Small,
					Variant: outlineVariant,
				}).Shrink(0).Clicked() {
					st.mdOutlineOpen = !st.mdOutlineOpen
				}
			}
		}

		if st.hasSourceEditor() {
			m.codePreviewEditButtons(c, modified)
		}
		if st.fullPath != "" && isHTMLFile(st.fullPath) {
			btn := action.ActionIcon(c, lucide.Globe(), small(locales.WebPreviewHint())).Label(locales.WebPreviewHTML())
			if btn.Clicked() {
				external := btn.ClickModifiers()&ui.Super != 0
				if !external {
					st.open = false
				}
				m.HandleWebFileClick(st.fullPath, external)
			}
		}
		if st.fullPath != "" && st.kind == previewKindImage && m.reveal != nil {
			if action.ActionIcon(c, lucide.FolderOpen(), small(locales.RevealFolder())).Label(locales.RevealFolder()).Clicked() {
				go m.reveal(st.fullPath)
			}
		}
		if st.fullPath != "" {
			ed := m.activeEditor()
			if action.ActionIcon(c, lucide.CodeXml(), small(locales.OpenInEditor(ed.Name))).Label(locales.OpenInEditor(ed.Name)).Clicked() {
				m.launchEditor(st.fullPath)
			}
		}
		if st.sessionID != "" && st.relPath != "" {
			if action.ActionIcon(c, lucide.AtSign(), small(locales.ChangesMention(st.relPath))).Label(locales.ChangesMention(st.relPath)).Clicked() {
				m.insertFileMention(st.sessionID, st.relPath)
				st.open = false
				m.focusComposer = true
			}
		}
		if st.buf != nil {
			m.copyButton(c, "code-preview:"+st.relPath, st.currentText())
		}
	})
}

// codePreviewEditButtons shows the buttons that work on the editor's text.
func (m *Model) codePreviewEditButtons(c *ui.Context, modified bool) {
	st := &m.codePreview
	if !st.showsEditor() {
		if action.Button(c, locales.CodePreviewEdit(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
			st.editing = true
			st.ed.ReadOnly = false
			if st.supportsSplit() {
				st.setMode(previewModeSplit)
			} else {
				st.setMode(previewModeSource)
			}
		}
		if st.editing && modified {
			if action.Button(c, locales.CodePreviewSave(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Shrink(0).Clicked() {
				m.saveCodePreview()
			}
		}
		return
	}

	hasSel := !st.ed.Selection().Empty() && strings.TrimSpace(st.ed.SelectedText()) != ""
	if hasSel && st.sessionID != "" {
		if action.Button(c, locales.CodePreviewAskSelection(), action.ButtonProps{
			Size:    theme.Small,
			Variant: action.Primary,
		}).Shrink(0).Clicked() {
			m.askAgentAboutSelection()
		}
	}
	if st.sessionID != "" {
		if action.Button(c, locales.ReviewAddComment(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
			m.beginCodePreviewComment()
		}
	}

	editLabel := locales.CodePreviewEdit()
	editVariant := action.ButtonVariant(0)
	if st.editing {
		editLabel = locales.CodePreviewReadOnly()
		editVariant = action.Primary
	}
	if action.Button(c, editLabel, action.ButtonProps{Size: theme.Small, Variant: editVariant}).Shrink(0).Clicked() {
		st.editing = !st.editing
		st.ed.ReadOnly = !st.editing
	}
	if st.editing {
		if action.Button(c, locales.CodePreviewSave(), action.ButtonProps{
			Size:    theme.Small,
			Variant: action.Primary,
		}).Disabled(!modified).Shrink(0).Clicked() {
			m.saveCodePreview()
		}
	}

	wrapVariant := action.ButtonVariant(0)
	if st.wrap {
		wrapVariant = action.Primary
	}
	if action.Button(c, locales.CodePreviewWrap(), action.ButtonProps{Size: theme.Small, Variant: wrapVariant}).Shrink(0).Clicked() {
		st.wrap = !st.wrap
		st.ed.SoftWrap = st.wrap
	}
}

// codePreviewBody shows the rendered preview, split view, syntax-highlighted
// editor, or a notice in its place.
func (m *Model) codePreviewBody(c *ui.Context, tk *theme.Tokens, width, height float32) {
	st := &m.codePreview
	if st.problem != "" {
		codePreviewNotice(c, tk, st.problem)
		return
	}
	if st.kind == previewKindImage {
		m.codePreviewVisualPane(c, tk, width, height)
		return
	}
	if st.currentText() == "" && !st.editing {
		codePreviewNotice(c, tk, locales.CodePreviewEmpty())
		return
	}
	switch st.mode {
	case previewModeRendered:
		switch st.kind {
		case previewKindMarkdown:
			m.codePreviewMarkdownPane(c, tk)
		case previewKindSVG:
			m.codePreviewVisualPane(c, tk, width, height)
		case previewKindCSV:
			m.codePreviewTablePane(c, tk)
		default:
			m.codePreviewEditorPane(c, tk)
		}
	case previewModeSplit:
		pct := st.splitPct
		if pct <= 0 {
			pct = 50
			st.splitPct = 50
		}
		rightW := max(width*(100-pct)/100-24, 220)
		ui.Box(c).Grow(1).Basis(0).MinHeight(0).Children(func() {
			ui.SplitPercent(c.Key(codePreviewKey("split:"+st.fullPath)), &st.splitPct,
				func() {
					ui.Column(c).Fill().Padding(0, 4, 0, 0).Children(func() {
						m.codePreviewEditorPane(c, tk)
					})
				},
				func() {
					ui.Column(c).Fill().Padding(0, 0, 0, 4).Children(func() {
						switch st.kind {
						case previewKindSVG:
							m.codePreviewVisualPane(c, tk, rightW, height)
						default:
							m.codePreviewMarkdownPane(c, tk)
						}
					})
				},
			).Fill().SplitReset(50)
		})
	default:
		m.codePreviewEditorPane(c, tk)
	}
}

func (m *Model) codePreviewEditorPane(c *ui.Context, tk *theme.Tokens) {
	ui.Box(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Radius(tk.BorderRadius).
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

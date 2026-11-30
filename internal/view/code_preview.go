package view

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

const (
	codePreviewDefaultW = 960
	codePreviewDefaultH = 620
	maxCodePreviewBytes = 512 * 1024 // 512 KB cap for instant syntax preview
)

type codePreviewState struct {
	open      bool
	sessionID string
	cwd       string
	relPath   string
	fullPath  string
	fileMode  os.FileMode
	problem   string
	wrap      bool
	editing   bool
	raw       string
	buf       *editor.Buffer
	ed        *editor.State
	box       modalBoxSize
}

// OpenCodePreview loads a workspace file into the syntax-highlighted code
// preview/editor modal. Paths escaping cwd, binary files, and files over 512 KB
// are safely rejected with a clear message.
func (m *Model) OpenCodePreview(sessionID, cwd, relPath string) {
	st := codePreviewState{
		open:      true,
		sessionID: sessionID,
		cwd:       cwd,
		relPath:   filepath.ToSlash(relPath),
		wrap:      m.codePreview.wrap,
		box:       m.codePreview.box,
	}
	if cwd == "" || strings.TrimSpace(relPath) == "" {
		st.problem = locales.CodePreviewFailed()
		m.codePreview = st
		return
	}
	cleanCwd := filepath.Clean(cwd)
	full := filepath.Clean(filepath.Join(cleanCwd, filepath.FromSlash(relPath)))
	rel, err := filepath.Rel(cleanCwd, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		st.problem = locales.CodePreviewFailed()
		m.codePreview = st
		return
	}
	st.fullPath = full
	st.relPath = filepath.ToSlash(rel)

	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		st.problem = locales.CodePreviewFailed()
		m.codePreview = st
		return
	}
	st.fileMode = info.Mode().Perm()
	if st.fileMode == 0 {
		st.fileMode = 0o644
	}
	if info.Size() > maxCodePreviewBytes {
		st.problem = locales.CodePreviewTooLarge()
		m.codePreview = st
		return
	}
	data, err := os.ReadFile(full)
	if err != nil {
		st.problem = locales.CodePreviewFailed()
		m.codePreview = st
		return
	}
	if looksBinary(data) {
		st.problem = locales.CodePreviewBinary()
		m.codePreview = st
		return
	}
	text := string(data)
	st.raw = text
	buf := editor.NewBuffer(text)
	if lang := editor.LanguageForText(st.relPath, text); lang != nil {
		buf.SetLanguage(lang)
	}
	st.buf = buf
	st.ed = &editor.State{
		Buffer:          buf,
		ReadOnly:        true,
		SoftWrap:        st.wrap,
		NoScrollPastEnd: true,
		Label:           st.relPath,
	}
	m.codePreview = st
}

// OpenCodePreviewAtLine opens a workspace file in the syntax-highlighted
// editor and jumps straight to the 1-based line number.
func (m *Model) OpenCodePreviewAtLine(sessionID, cwd, relPath string, line int) {
	m.OpenCodePreview(sessionID, cwd, relPath)
	if m.codePreview.ed == nil || m.codePreview.buf == nil || line <= 0 {
		return
	}
	zeroLine := line - 1
	if maxLine := m.codePreview.buf.LineCount() - 1; maxLine >= 0 && zeroLine > maxLine {
		zeroLine = maxLine
	}
	start := m.codePreview.buf.Offset(editor.Pos{Line: zeroLine, Col: 0})
	end := start + len(m.codePreview.buf.Line(zeroLine))
	m.codePreview.ed.Select(start, end)
	m.codePreview.ed.ScrollTo(zeroLine)
}

// saveCodePreview writes the edited buffer back to disk preserving original
// line endings and file permissions, then refreshes Git changes.
func (m *Model) saveCodePreview() bool {
	if m.codePreview.buf == nil || m.codePreview.fullPath == "" {
		return false
	}
	var out bytes.Buffer
	if _, err := m.codePreview.buf.WriteTo(&out); err != nil {
		slog.Warn("encoding code preview buffer failed", "path", m.codePreview.fullPath, "error", err)
		m.toast(feedback.ToastProps{Title: locales.CodePreviewSaveFailed(), Type: feedback.ToastError})
		return false
	}
	mode := m.codePreview.fileMode
	if mode == 0 {
		mode = 0o644
	}
	if err := os.WriteFile(m.codePreview.fullPath, out.Bytes(), mode); err != nil {
		slog.Warn("saving edited file failed", "path", m.codePreview.fullPath, "error", err)
		m.toast(feedback.ToastProps{Title: locales.CodePreviewSaveFailed(), Type: feedback.ToastError})
		return false
	}
	m.codePreview.raw = out.String()
	m.codePreview.buf.MarkSaved()
	if s, ok := m.session(m.codePreview.sessionID); ok {
		m.core.RefreshChanges(s)
	}
	m.toast(feedback.ToastProps{Title: locales.CodePreviewSaved(m.codePreview.relPath), Type: feedback.ToastSuccess})
	return true
}

// askAgentAboutSelection quotes the currently selected lines (with file path &
// line range) into the composer draft and focuses it.
func (m *Model) askAgentAboutSelection() {
	if m.codePreview.ed == nil || m.codePreview.buf == nil || m.codePreview.sessionID == "" {
		return
	}
	selText := strings.TrimSpace(m.codePreview.ed.SelectedText())
	if selText == "" {
		return
	}
	sel := m.codePreview.ed.Selection()
	startLine := m.codePreview.buf.Pos(sel.Start()).Line + 1
	endLine := m.codePreview.buf.Pos(sel.End()).Line + 1
	loc := fmt.Sprintf("`%s:L%d`", m.codePreview.relPath, startLine)
	if endLine > startLine {
		loc = fmt.Sprintf("`%s:L%d-L%d`", m.codePreview.relPath, startLine, endLine)
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(m.codePreview.relPath)), ".")
	snippet := fmt.Sprintf("%s\n```%s\n%s\n```\n", loc, ext, selText)
	draft := m.draft(m.codePreview.sessionID)
	if strings.TrimSpace(*draft) != "" {
		*draft = strings.TrimRight(*draft, "\n") + "\n\n" + snippet
	} else {
		*draft = snippet
	}
	m.codePreview.open = false
	m.focusComposer = true
}

func looksBinary(data []byte) bool {
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	return bytes.IndexByte(sample, 0) >= 0
}

func (m *Model) codePreviewModal(c *ui.Context, tk *theme.Tokens) {
	if !m.codePreview.open {
		closedDialog(c, &m.codePreview.open)
		return
	}
	if m.codePreview.editing && m.codePreview.buf != nil && (c.Shortcut(ui.Super, ui.KeyS) || c.Shortcut(ui.Ctrl, ui.KeyS)) {
		m.saveCodePreview()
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
		m.codePreview.box.resizeChrome(c, tk, width, height, func() {
			ui.Column(c).Fill().Gap(8).Children(func() {
				// Toolbar row: file path, Ask Selection, Edit/Save, Wrap, Open in IDE, @ mention, Copy.
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, m.codePreview.relPath).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.TextSecondary).SingleLine()

					if m.codePreview.ed != nil {
						hasSel := !m.codePreview.ed.Selection().Empty() && strings.TrimSpace(m.codePreview.ed.SelectedText()) != ""
						if hasSel && m.codePreview.sessionID != "" {
							if action.Button(c, locales.CodePreviewAskSelection(), action.ButtonProps{
								Size:    theme.Small,
								Variant: action.Primary,
							}).Shrink(0).Clicked() {
								m.askAgentAboutSelection()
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

				// Body: syntax-highlighted Zed-class editor or problem notice.
				if m.codePreview.problem != "" {
					ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
						ui.Text(c, m.codePreview.problem).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
					})
					return
				}
				if m.codePreview.raw == "" && !m.codePreview.editing {
					ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
						ui.Text(c, locales.CodePreviewEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
					})
					return
				}
				ui.Box(c).Grow(1).Basis(0).MinHeight(0).Radius(tk.BorderRadius).
					Border(1, tk.BorderSecondary).Clip().Children(func() {
					editor.View(c, m.codePreview.ed).Fill()
				})
			})
		})
	})
}

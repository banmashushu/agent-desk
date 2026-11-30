package view

import (
	"bytes"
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
	problem   string
	wrap      bool
	raw       string
	buf       *editor.Buffer
	ed        *editor.State
	box       modalBoxSize
}

// OpenCodePreview loads a workspace file into the syntax-highlighted read-only
// code preview modal. Paths escaping cwd, binary files, and files over 512 KB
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
	width, height := m.codePreview.box.resolve(c, codePreviewDefaultW, codePreviewDefaultH)
	title := m.codePreview.relPath
	if title == "" {
		title = locales.CodePreviewOpen("")
	}
	feedback.Modal(c, &m.codePreview.open, feedback.ModalProps{
		Title:    title,
		Width:    width,
		NoFooter: true,
	}, func() {
		m.codePreview.box.resizeChrome(c, tk, width, height, func() {
			ui.Column(c).Fill().Gap(8).Children(func() {
				// Toolbar row: file path, Wrap toggle, Open in IDE, @ mention, Copy.
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, m.codePreview.relPath).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
					if m.codePreview.ed != nil {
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
					if m.codePreview.raw != "" {
						m.copyButton(c, "code-preview:"+m.codePreview.relPath, m.codePreview.raw)
					}
				})

				// Body: syntax-highlighted read-only Zed-class editor or problem notice.
				if m.codePreview.problem != "" {
					ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
						ui.Text(c, m.codePreview.problem).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
					})
					return
				}
				if m.codePreview.raw == "" {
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

package view

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui/editor"
	"github.com/lobehub/lobe-mygo/pkg/feedback"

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
	wrap             bool
	editing          bool
	commenting       bool
	commentDraft     string
	commentStartLine int
	commentEndLine   int
	commentSnippet   string
	raw              string // the file's text as loaded or last saved
	base      string // the file's text the edits started from; saving checks the disk still holds it
	conflict  bool   // a save found the file changed on disk; the user chooses what to do
	buf       *editor.Buffer
	ed        *editor.State
	box       modalBoxSize
}

// OpenCodePreview loads a workspace file into the syntax-highlighted code
// preview/editor modal. Paths whose real place is outside cwd, binary files,
// and files over 512 KB are safely rejected with a clear message. Unsaved
// edits of the file shown before are kept, and the file's own come back.
func (m *Model) OpenCodePreview(sessionID, cwd, relPath string) {
	m.keepCodePreviewDraft()
	st := codePreviewState{
		open:      true,
		sessionID: sessionID,
		cwd:       cwd,
		relPath:   filepath.ToSlash(relPath),
		wrap:      m.codePreview.wrap,
		box:       m.codePreview.box,
	}
	st.problem = st.load()
	if st.problem == "" {
		m.restoreCodePreviewDraft(&st)
	}
	m.codePreview = st
}

// load reads the file into the editor, or returns the problem to show
// instead. The user sees no path or error detail; the log has them.
func (st *codePreviewState) load() string {
	if st.cwd == "" || strings.TrimSpace(st.relPath) == "" {
		return locales.CodePreviewFailed()
	}
	full, rel, err := previewPath(st.cwd, st.relPath)
	if err != nil {
		slog.Warn("code preview refused a path", "path", st.relPath, "error", err)
		return locales.CodePreviewFailed()
	}
	st.fullPath, st.relPath = full, rel
	data, mode, err := readPreviewFile(full, maxCodePreviewBytes)
	switch {
	case errors.Is(err, errPreviewTooLarge):
		return locales.CodePreviewTooLarge()
	case err != nil:
		slog.Warn("code preview could not read a file", "path", st.relPath, "error", err)
		return locales.CodePreviewFailed()
	case looksBinary(data):
		return locales.CodePreviewBinary()
	}
	st.fileMode = mode
	if st.fileMode == 0 {
		st.fileMode = 0o644
	}
	text := string(data)
	st.raw, st.base = text, text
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
	return ""
}

// write saves data to the file. Unless force, it refuses with
// errPreviewChanged when the file no longer holds the text the edits
// started from, so a save never silently wipes changes made outside.
func (st *codePreviewState) write(data []byte, force bool) error {
	if err := st.checkPath(); err != nil {
		return err
	}
	if !force {
		same, err := unchangedOnDisk(st.fullPath, st.base)
		if err != nil {
			return err
		}
		if !same {
			return errPreviewChanged
		}
	}
	mode := st.fileMode
	if mode == 0 {
		mode = 0o644
	}
	return writePreviewFile(st.fullPath, data, mode, st.checkPath)
}

// checkPath fails when the file no longer resolves to where it did when it
// was opened: it or a folder above it may have become a link since.
func (st *codePreviewState) checkPath() error {
	resolved, _, err := previewPath(st.cwd, st.relPath)
	if err != nil {
		return err
	}
	if resolved != st.fullPath {
		return errPreviewMoved
	}
	return nil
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
// line endings and file permissions, then refreshes Git changes. When the
// file changed on disk since the edits started, it writes nothing and asks.
func (m *Model) saveCodePreview() bool { return m.writeCodePreview(false) }

// writeCodePreview saves the buffer; force replaces changes made outside.
func (m *Model) writeCodePreview(force bool) bool {
	if m.codePreview.buf == nil || m.codePreview.fullPath == "" {
		return false
	}
	var out bytes.Buffer
	if _, err := m.codePreview.buf.WriteTo(&out); err != nil {
		slog.Warn("encoding code preview buffer failed", "path", m.codePreview.fullPath, "error", err)
		m.toast(feedback.ToastProps{Title: locales.CodePreviewSaveFailed(), Type: feedback.ToastError})
		return false
	}
	err := m.codePreview.write(out.Bytes(), force)
	if errors.Is(err, errPreviewChanged) {
		// The edits stay in the editor; codePreviewConflictBar asks what to do.
		m.codePreview.conflict = true
		return false
	}
	if err != nil {
		slog.Warn("saving edited file failed", "path", m.codePreview.fullPath, "error", err)
		m.toast(feedback.ToastProps{Title: locales.CodePreviewSaveFailed(), Type: feedback.ToastError})
		return false
	}
	text := out.String()
	m.codePreview.raw, m.codePreview.base, m.codePreview.conflict = text, text, false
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

// beginCodePreviewComment opens the inline review comment composer for the
// selected lines (or current cursor line when nothing is selected).
func (m *Model) beginCodePreviewComment() {
	if m.codePreview.ed == nil || m.codePreview.buf == nil || m.codePreview.sessionID == "" {
		return
	}
	sel := m.codePreview.ed.Selection()
	startLine := m.codePreview.buf.Pos(sel.Start()).Line + 1
	endLine := m.codePreview.buf.Pos(sel.End()).Line + 1
	if startLine <= 0 {
		startLine = 1
	}
	if endLine < startLine {
		endLine = startLine
	}
	snippet := strings.TrimSpace(m.codePreview.ed.SelectedText())
	if snippet == "" && startLine-1 < m.codePreview.buf.LineCount() {
		snippet = strings.TrimSpace(m.codePreview.buf.Line(startLine - 1))
	}
	if idx := strings.IndexByte(snippet, '\n'); idx >= 0 {
		snippet = strings.TrimSpace(snippet[:idx]) + " …"
	}
	m.codePreview.commenting = true
	m.codePreview.commentDraft = ""
	m.codePreview.commentStartLine = startLine
	m.codePreview.commentEndLine = endLine
	m.codePreview.commentSnippet = snippet
}

func looksBinary(data []byte) bool {
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	return bytes.IndexByte(sample, 0) >= 0
}

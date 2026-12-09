package view

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/locales"
)

const (
	codePreviewDefaultW = 960
	codePreviewDefaultH = 620
	maxCodePreviewBytes = 512 * 1024 // 512 KB cap for instant syntax preview
)

type filePreviewKind int

const (
	previewKindCode filePreviewKind = iota
	previewKindMarkdown
	previewKindSVG
	previewKindImage
	previewKindCSV
)

type previewMode int

const (
	previewModeSource previewMode = iota
	previewModeRendered
	previewModeSplit
)

type previewCanvasBg int

const (
	previewBgGrid previewCanvasBg = iota
	previewBgLight
	previewBgDark
)

type previewNavEntry struct {
	cwd     string
	relPath string
	anchor  string
	line    int
}

type frontmatterField struct {
	key   string
	value string
}

type mdHeading struct {
	level    int
	text     string
	slug     string
	blockIdx int
}

type codePreviewState struct {
	open             bool
	sessionID        string
	cwd              string
	relPath          string
	fullPath         string
	fileMode         os.FileMode
	fileSize         int64
	problem          string
	kind             filePreviewKind
	mode             previewMode
	modeSeg          int
	splitPct         float32
	wrap             bool
	editing          bool
	commenting       bool
	commentDraft     string
	commentStartLine int
	commentEndLine   int
	commentSnippet   string
	raw              string // the file's text as loaded or last saved
	base             string // the file's text the edits started from; saving checks the disk still holds it
	conflict         bool   // a save found the file changed on disk; the user chooses what to do
	buf              *editor.Buffer
	ed               *editor.State
	textCacheVer     uint64
	textCache        string
	textCacheValid   bool
	box              modalBoxSize

	// In-modal link navigation history (for relative Markdown/file links).
	navBack    []previewNavEntry
	navForward []previewNavEntry

	// Markdown preview state & parsed cache.
	mdScrollAnchor     string
	mdScrollAnchorVer  uint64
	mdActiveHeadingIdx int
	mdOutlineOpen      bool
	mdScroll           ui.ScrollState
	mdOutlineScroll    ui.ScrollState
	mdCacheSrc         string
	mdCacheValid       bool
	mdFrontmatter      []frontmatterField
	mdBody             string
	mdHeadings         []mdHeading

	// Raster image & SVG visual preview state.
	imgSrc       ui.ImageSource
	imgW, imgH   float32
	imgFormat    string
	visualZoom   float32 // 0 = auto-fit, >0 = explicit zoom factor (e.g. 1.0 = 100%)
	visualBg     previewCanvasBg
	visualScroll ui.ScrollState
	svgCacheSrc  string
	svgCacheDone bool
	svgCache     *ui.SVG
	svgCacheErr  string

	// CSV/TSV tabular preview state & caches.
	csvCacheSrc     string
	csvCacheDone    bool
	csvParseSeq     uint64
	csvHeaders      []string
	csvRows         [][]string
	csvErr          string
	csvFilter       string
	csvSort         ui.SortOrder
	csvViewCacheKey string
	csvViewRows     []int
	csvTable        ui.ListState
}

func previewKindForPath(p string) filePreviewKind {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(p))) {
	case ".md", ".markdown", ".mdown", ".mkd", ".mkdn", ".mdx":
		return previewKindMarkdown
	case ".svg":
		return previewKindSVG
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		return previewKindImage
	case ".csv", ".tsv":
		return previewKindCSV
	default:
		return previewKindCode
	}
}

func isMarkdownFile(p string) bool    { return previewKindForPath(p) == previewKindMarkdown }
func isSVGFile(p string) bool         { return previewKindForPath(p) == previewKindSVG }
func isRasterImageFile(p string) bool { return previewKindForPath(p) == previewKindImage }
func isTableFile(p string) bool       { return previewKindForPath(p) == previewKindCSV }

func (st *codePreviewState) hasRichPreview() bool  { return st.kind != previewKindCode }
func (st *codePreviewState) hasSourceEditor() bool { return st.buf != nil && st.ed != nil }
func (st *codePreviewState) supportsSplit() bool {
	return st.kind == previewKindMarkdown || st.kind == previewKindSVG
}
func (st *codePreviewState) showsEditor() bool {
	return st.hasSourceEditor() && (st.mode == previewModeSource || st.mode == previewModeSplit)
}
func (st *codePreviewState) showsPreview() bool {
	return st.hasRichPreview() && (st.mode == previewModeRendered || st.mode == previewModeSplit)
}

func (st *codePreviewState) setMode(mode previewMode) {
	prev := st.mode
	if !st.hasRichPreview() {
		st.mode = previewModeSource
		st.modeSeg = 0
		return
	}
	if !st.hasSourceEditor() {
		st.mode = previewModeRendered
		st.modeSeg = 0
		return
	}
	if mode == previewModeSplit && !st.supportsSplit() {
		mode = previewModeSource
	}
	st.mode = mode
	if st.mode != prev {
		// Switching modes must not replay an old one-shot anchor jump when the
		// Markdown view remounts or enters Split editing.
		st.mdScrollAnchor = ""
	}
	switch mode {
	case previewModeRendered:
		st.modeSeg = 0
	case previewModeSplit:
		st.modeSeg = 1
	case previewModeSource:
		if st.supportsSplit() {
			st.modeSeg = 2
		} else {
			st.modeSeg = 1
		}
	}
}

func (st *codePreviewState) syncModeFromSegment() {
	if !st.hasRichPreview() || !st.hasSourceEditor() {
		return
	}
	prev := st.mode
	if st.supportsSplit() {
		switch st.modeSeg {
		case 0:
			st.mode = previewModeRendered
		case 1:
			st.mode = previewModeSplit
		default:
			st.mode = previewModeSource
		}
	} else if st.modeSeg == 0 {
		st.mode = previewModeRendered
	} else {
		st.mode = previewModeSource
	}
	if st.mode != prev {
		st.mdScrollAnchor = ""
	}
}

func (st *codePreviewState) currentNavEntry() previewNavEntry {
	entry := previewNavEntry{
		cwd:     st.cwd,
		relPath: st.relPath,
	}
	if st.kind == previewKindMarkdown && st.mdActiveHeadingIdx >= 0 && st.mdActiveHeadingIdx < len(st.mdHeadings) {
		entry.anchor = st.mdHeadings[st.mdActiveHeadingIdx].slug
	}
	if st.ed != nil && st.buf != nil && st.mode == previewModeSource {
		line := st.buf.Pos(st.ed.Selection().Start()).Line + 1
		if line > 0 {
			entry.line = line
		}
	}
	return entry
}

func (st *codePreviewState) currentText() string {
	if st.buf == nil {
		return st.raw
	}
	ver := st.buf.Version()
	if st.textCacheValid && st.textCacheVer == ver {
		return st.textCache
	}
	st.textCache = st.buf.String()
	st.textCacheVer = ver
	st.textCacheValid = true
	return st.textCache
}

// OpenCodePreview loads a workspace file into the file preview/editor modal.
// Markdown, SVG, image, and CSV/TSV files open in rendered preview by default
// (with Source / Split toggles where applicable). Paths whose real place is
// outside cwd, unsupported binary files, and oversized files are safely
// rejected with a clear message. Unsaved edits of the file shown before are
// kept, and the file's own come back.
func (m *Model) OpenCodePreview(sessionID, cwd, relPath string) {
	m.openCodePreviewInternal(sessionID, cwd, relPath, 0, "", false)
}

// OpenCodePreviewAtAnchor opens a workspace file in preview mode and, for
// Markdown documents, scrolls to the named heading anchor.
func (m *Model) OpenCodePreviewAtAnchor(sessionID, cwd, relPath, anchor string) {
	m.openCodePreviewInternal(sessionID, cwd, relPath, 0, anchor, false)
}

func (m *Model) openCodePreviewInternal(sessionID, cwd, relPath string, line int, anchor string, keepHistory bool) {
	m.keepCodePreviewDraft()
	splitPct := m.codePreview.splitPct
	if splitPct <= 0 {
		splitPct = 50
	}
	var navBack, navForward []previewNavEntry
	if keepHistory {
		navBack = m.codePreview.navBack
		navForward = m.codePreview.navForward
	}
	st := codePreviewState{
		open:               true,
		sessionID:          sessionID,
		cwd:                cwd,
		relPath:            filepath.ToSlash(relPath),
		wrap:               m.codePreview.wrap,
		box:                m.codePreview.box,
		splitPct:           splitPct,
		visualBg:           m.codePreview.visualBg,
		mdOutlineOpen:      m.codePreview.mdOutlineOpen,
		mdActiveHeadingIdx: -1,
		navBack:            navBack,
		navForward:         navForward,
	}
	st.problem = st.load()
	if st.problem == "" {
		m.restoreCodePreviewDraft(&st)
		if line > 0 && st.ed != nil && st.buf != nil {
			st.setMode(previewModeSource)
			selectAndScrollLine(st.buf, st.ed, line)
		} else if anchor != "" && st.kind == previewKindMarkdown {
			if !st.editing {
				st.setMode(previewModeRendered)
			}
			st.requestMarkdownAnchor(anchor)
		}
	}
	m.codePreview = st
}

func selectAndScrollLine(buf *editor.Buffer, ed *editor.State, line int) {
	if buf == nil || ed == nil || line <= 0 {
		return
	}
	zeroLine := line - 1
	if maxLine := buf.LineCount() - 1; maxLine >= 0 && zeroLine > maxLine {
		zeroLine = maxLine
	}
	start := buf.Offset(editor.Pos{Line: zeroLine, Col: 0})
	end := start + len(buf.Line(zeroLine))
	ed.Select(start, end)
	ed.ScrollTo(zeroLine)
}

func (m *Model) navigateCodePreviewTo(relPath, anchor string, line int) {
	if m.codePreview.cwd == "" || relPath == "" {
		return
	}
	if m.codePreview.relPath != "" {
		m.codePreview.navBack = append(m.codePreview.navBack, m.codePreview.currentNavEntry())
		if len(m.codePreview.navBack) > 32 {
			m.codePreview.navBack = m.codePreview.navBack[len(m.codePreview.navBack)-32:]
		}
		m.codePreview.navForward = nil
	}
	m.openCodePreviewInternal(m.codePreview.sessionID, m.codePreview.cwd, relPath, line, anchor, true)
}

func (m *Model) codePreviewGoBack() {
	n := len(m.codePreview.navBack)
	if n == 0 {
		return
	}
	target := m.codePreview.navBack[n-1]
	m.codePreview.navBack = m.codePreview.navBack[:n-1]
	if m.codePreview.relPath != "" {
		m.codePreview.navForward = append(m.codePreview.navForward, m.codePreview.currentNavEntry())
	}
	m.openCodePreviewInternal(m.codePreview.sessionID, target.cwd, target.relPath, target.line, target.anchor, true)
}

func (m *Model) codePreviewGoForward() {
	n := len(m.codePreview.navForward)
	if n == 0 {
		return
	}
	target := m.codePreview.navForward[n-1]
	m.codePreview.navForward = m.codePreview.navForward[:n-1]
	if m.codePreview.relPath != "" {
		m.codePreview.navBack = append(m.codePreview.navBack, m.codePreview.currentNavEntry())
	}
	m.openCodePreviewInternal(m.codePreview.sessionID, target.cwd, target.relPath, target.line, target.anchor, true)
}

// load reads the file into the preview/editor, or returns the problem to show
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
	st.kind = previewKindForPath(rel)

	if st.kind == previewKindImage {
		return st.loadImage(full)
	}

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
	st.fileSize = int64(len(data))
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
	if st.hasRichPreview() {
		st.setMode(previewModeRendered)
	} else {
		st.setMode(previewModeSource)
	}
	return ""
}

func (st *codePreviewState) loadImage(full string) string {
	data, mode, err := readPreviewFile(full, maxPreviewImageBytes)
	switch {
	case errors.Is(err, errPreviewTooLarge):
		return locales.CodePreviewTooLarge()
	case err != nil:
		slog.Warn("image file preview could not read file", "path", st.relPath, "error", err)
		return locales.CodePreviewFailed()
	}
	st.fileSize = int64(len(data))
	st.fileMode = mode
	if st.fileMode == 0 {
		st.fileMode = 0o644
	}
	src, w, h, format, err := decodePreviewBitmap(data, st.relPath)
	if err != nil {
		slog.Warn("image file preview could not decode image", "path", st.relPath, "error", err)
		return locales.CodePreviewImageFailed()
	}
	st.imgSrc = src
	st.imgW = w
	st.imgH = h
	st.imgFormat = format
	st.setMode(previewModeRendered)
	return ""
}

func decodePreviewBitmap(data []byte, path string) (ui.ImageSource, float32, float32, string, error) {
	if len(data) == 0 {
		return nil, 0, 0, "", errors.New("empty image")
	}
	bmp, err := ui.DecodeBitmapScaled(data, previewMaxSide)
	if err != nil {
		return nil, 0, 0, "", err
	}
	bw, bh := bmp.Size()
	w, h := float32(bw), float32(bh)
	format := strings.ToUpper(strings.TrimPrefix(filepath.Ext(path), "."))
	if format == "JPG" {
		format = "JPEG"
	}
	if cfg, fmtName, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
		cw, ch := cfg.Width, cfg.Height
		if bw != bh && (bw > bh) != (cw > ch) {
			cw, ch = ch, cw
		}
		w, h = float32(cw), float32(ch)
		if fmtName != "" {
			format = strings.ToUpper(fmtName)
		}
	}
	return bmp, w, h, format, nil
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
	m.openCodePreviewInternal(sessionID, cwd, relPath, line, "", false)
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

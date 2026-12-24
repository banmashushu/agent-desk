package view

import (
	"crypto/sha256"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

const (
	diffModalWidth            = 980
	diffModalHeight           = 560
	diffSidebarWidth          = 250
	maxModalPatchLines        = 2000
	diffRenderCacheMaxEntries = 24
)

type diffThemeSig struct {
	purple          ui.Color
	primaryText     ui.Color
	successText     ui.Color
	successBorder   ui.Color
	errorText       ui.Color
	errorBorder     ui.Color
	textDescription ui.Color
	warningText     ui.Color
	cyan            ui.Color
	infoText        ui.Color
	text            ui.Color
}

func diffThemeSigOf(tk *theme.Tokens) diffThemeSig {
	if tk == nil {
		return diffThemeSig{}
	}
	return diffThemeSig{
		purple:          tk.Purple,
		primaryText:     tk.PrimaryText,
		successText:     tk.SuccessText,
		successBorder:   tk.SuccessBorder,
		errorText:       tk.ErrorText,
		errorBorder:     tk.ErrorBorder,
		textDescription: tk.TextDescription,
		warningText:     tk.WarningText,
		cyan:            tk.Cyan,
		infoText:        tk.InfoText,
		text:            tk.Text,
	}
}

type diffRenderCacheKey struct {
	file           string
	patchHash      [32]byte
	theme          diffThemeSig
	unified        bool
	patchTruncated bool
	fileTruncated  bool
	splitChanges   bool
	inStaged       bool
	inUnstaged     bool
}

const (
	diffRowNeutral uint8 = iota
	diffRowAdded
	diffRowDeleted
)

type cachedUnifiedLine struct {
	dl        numberedDiffLine
	hunk      hunkAction
	lineKey   string
	oldNumStr string
	newNumStr string
	label     string
	code      string
	isMeta    bool
	rowKind   uint8
	spans     []ui.Span
}

type cachedSplitCell struct {
	cell    splitCell
	numStr  string
	label   string
	lineKey string
	spans   []ui.Span
}

type cachedSplitRow struct {
	banner     string
	hunkKeyIdx int
	hunk       hunkAction
	left       cachedSplitCell
	right      cachedSplitCell
}

type cachedDiffRender struct {
	hasLines bool
	copyText string
	more     int
	unified  []cachedUnifiedLine
	split    []cachedSplitRow
	lastUsed uint64
}

var (
	diffRenderMu        sync.Mutex
	diffRenderEntries   map[diffRenderCacheKey]*cachedDiffRender
	diffRenderSeq       uint64
	diffPatchLastRaw    string
	diffPatchLastStaged string
	diffPatchLastUnst   string
	diffPatchLastHash   [32]byte
	diffPatchLastValid  bool
	diffRenderBuilds    atomic.Int64
)

func clearDiffPatchLast() {
	diffRenderMu.Lock()
	if diffPatchLastValid || diffPatchLastRaw != "" || diffPatchLastStaged != "" || diffPatchLastUnst != "" {
		diffPatchLastRaw = ""
		diffPatchLastStaged = ""
		diffPatchLastUnst = ""
		diffPatchLastHash = [32]byte{}
		diffPatchLastValid = false
	}
	diffRenderMu.Unlock()
}

// invalidateDiffRenderCache clears the diff modal syntax/intraline cache.
func invalidateDiffRenderCache() {
	diffRenderMu.Lock()
	diffRenderEntries = nil
	diffRenderSeq = 0
	diffPatchLastRaw = ""
	diffPatchLastStaged = ""
	diffPatchLastUnst = ""
	diffPatchLastHash = [32]byte{}
	diffPatchLastValid = false
	diffRenderMu.Unlock()
}

func diffPatchHash(raw, staged, unstaged string) [32]byte {
	diffRenderMu.Lock()
	if diffPatchLastValid && diffPatchLastRaw == raw && diffPatchLastStaged == staged && diffPatchLastUnst == unstaged {
		h := diffPatchLastHash
		diffRenderMu.Unlock()
		return h
	}
	diffRenderMu.Unlock()

	h := sha256.New()
	var lenBuf [8]byte
	writePart := func(s string) {
		n := uint64(len(s))
		lenBuf[0], lenBuf[1], lenBuf[2], lenBuf[3] = byte(n>>56), byte(n>>48), byte(n>>40), byte(n>>32)
		lenBuf[4], lenBuf[5], lenBuf[6], lenBuf[7] = byte(n>>24), byte(n>>16), byte(n>>8), byte(n)
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write([]byte(s))
	}
	writePart(raw)
	writePart(staged)
	writePart(unstaged)
	var sum [32]byte
	h.Sum(sum[:0])

	diffRenderMu.Lock()
	diffPatchLastRaw = raw
	diffPatchLastStaged = staged
	diffPatchLastUnst = unstaged
	diffPatchLastHash = sum
	diffPatchLastValid = true
	diffRenderMu.Unlock()
	return sum
}

func (m *Model) cachedDiffView(sessionID string, ch gitx.Changes, fc gitx.FileChange, tk *theme.Tokens, unified bool) *cachedDiffRender {
	file := fc.Path
	inStaged := false
	inUnstaged := false
	if ch.Split {
		inStaged = slices.ContainsFunc(ch.Staged, func(f gitx.FileChange) bool { return f.Path == file })
		inUnstaged = slices.ContainsFunc(ch.Unstaged, func(f gitx.FileChange) bool { return f.Path == file })
	}
	key := diffRenderCacheKey{
		file:           file,
		patchHash:      diffPatchHash(ch.Patch, ch.StagedPatch, ch.UnstagedPatch),
		theme:          diffThemeSigOf(tk),
		unified:        unified,
		patchTruncated: ch.Truncated,
		fileTruncated:  fc.PatchTruncated,
		splitChanges:   ch.Split,
		inStaged:       inStaged,
		inUnstaged:     inUnstaged,
	}

	diffRenderMu.Lock()
	if ent, ok := diffRenderEntries[key]; ok {
		diffRenderSeq++
		ent.lastUsed = diffRenderSeq
		diffRenderMu.Unlock()
		return ent
	}
	diffRenderMu.Unlock()

	diffRenderBuilds.Add(1)
	parsed := m.parsedPatch(sessionID, ch.Patch)
	lines, more := linesOfLimit(parsed, file, maxModalPatchLines)
	var rawHunks []string
	if !fc.PatchTruncated {
		rawHunks = extractRawHunkPatches(ch.Patch, file, ch.Truncated)
	}
	hunkActions := buildHunkActions(ch, file, rawHunks)
	lang := diffLangForFile(file)

	ent := &cachedDiffRender{
		hasLines: len(lines) > 0,
		more:     more,
	}
	if len(lines) > 0 {
		ent.copyText = strings.Join(lines, "\n")
	}
	if unified {
		ent.unified = buildCachedUnifiedLines(tk, file, lang, lines, hunkActions)
	} else {
		ent.split = buildCachedSplitRows(tk, file, lang, lines, hunkActions)
	}

	diffRenderMu.Lock()
	if diffRenderEntries == nil {
		diffRenderEntries = make(map[diffRenderCacheKey]*cachedDiffRender, diffRenderCacheMaxEntries)
	}
	if _, exists := diffRenderEntries[key]; !exists && len(diffRenderEntries) >= diffRenderCacheMaxEntries {
		var oldestKey diffRenderCacheKey
		var oldestSeq uint64
		first := true
		for k, v := range diffRenderEntries {
			if first || v.lastUsed < oldestSeq {
				oldestKey = k
				oldestSeq = v.lastUsed
				first = false
			}
		}
		if !first {
			delete(diffRenderEntries, oldestKey)
		}
	}
	diffRenderSeq++
	ent.lastUsed = diffRenderSeq
	diffRenderEntries[key] = ent
	diffRenderMu.Unlock()
	return ent
}

func buildCachedUnifiedLines(tk *theme.Tokens, file string, lang diffLang, lines []string, hunkActions []hunkAction) []cachedUnifiedLine {
	numbered := numberDiffLines(lines)
	intraline := computeUnifiedIntraline(lines)
	out := make([]cachedUnifiedLine, len(numbered))
	hunkPos := 0
	for i, dl := range numbered {
		cl := cachedUnifiedLine{dl: dl}
		if dl.isHunk {
			if strings.HasPrefix(dl.text, "@@") {
				if hunkPos < len(hunkActions) {
					cl.hunk = hunkActions[hunkPos]
				}
				hunkPos++
			}
			out[i] = cl
			continue
		}
		cl.lineKey = diffLineID(file, i, dl)
		var (
			mark        ui.Color
			prefix      string
			prefixColor ui.Color
			code        string
		)
		switch {
		case strings.HasPrefix(dl.text, "+") && !strings.HasPrefix(dl.text, "+++"):
			cl.rowKind = diffRowAdded
			if tk != nil {
				mark = tk.SuccessBorder
				prefixColor = tk.SuccessText
			}
			prefix = "+"
			code = dl.text[1:]
		case strings.HasPrefix(dl.text, "-") && !strings.HasPrefix(dl.text, "---"):
			cl.rowKind = diffRowDeleted
			if tk != nil {
				mark = tk.ErrorBorder
				prefixColor = tk.ErrorText
			}
			prefix = "-"
			code = dl.text[1:]
		case strings.HasPrefix(dl.text, " "):
			prefix = " "
			if tk != nil {
				prefixColor = tk.TextDescription
			}
			code = dl.text[1:]
		default:
			cl.isMeta = true
			code = dl.text
		}
		cl.code = code
		if dl.oldNum > 0 {
			cl.oldNumStr = strconv.Itoa(dl.oldNum)
		}
		if dl.newNum > 0 {
			cl.newNumStr = strconv.Itoa(dl.newNum)
		}
		if dl.lineNum > 0 {
			cl.label = diffLineLabel(dl)
		}
		if !cl.isMeta {
			hl := intraline[i]
			cl.spans = buildDiffSpans(tk, lang, prefix, prefixColor, code, hl[0], hl[1], mark)
		}
		out[i] = cl
	}
	return out
}

func buildCachedSplitCell(tk *theme.Tokens, file string, lang diffLang, cell splitCell) cachedSplitCell {
	cc := cachedSplitCell{cell: cell}
	if cell.kind == cellEmpty {
		return cc
	}
	var mark ui.Color
	if tk != nil {
		switch cell.kind {
		case cellDeleted:
			mark = tk.ErrorBorder
		case cellAdded:
			mark = tk.SuccessBorder
		}
	}
	cc.numStr = strconv.Itoa(cell.num)
	cc.label = diffLineLabel(cell.dl)
	cc.lineKey = diffLineID(file, cell.idx, cell.dl)
	cc.spans = cellSyntaxSpans(tk, lang, cell, mark)
	return cc
}

func buildCachedSplitRows(tk *theme.Tokens, file string, lang diffLang, lines []string, hunks []hunkAction) []cachedSplitRow {
	rows := splitRows(lines)
	out := make([]cachedSplitRow, len(rows))
	hunkPos := 0
	for i, r := range rows {
		if r.banner != "" {
			cr := cachedSplitRow{
				banner:     r.banner,
				hunkKeyIdx: -1,
			}
			if strings.HasPrefix(r.banner, "@@") {
				cr.hunkKeyIdx = hunkPos
				if hunkPos < len(hunks) {
					cr.hunk = hunks[hunkPos]
				}
				hunkPos++
			}
			out[i] = cr
			continue
		}
		out[i] = cachedSplitRow{
			hunkKeyIdx: -1,
			left:       buildCachedSplitCell(tk, file, lang, r.left),
			right:      buildCachedSplitCell(tk, file, lang, r.right),
		}
	}
	return out
}

type diffFileKey string
type diffLineKey struct {
	file string
	idx  int
}

// diffCommentSeq numbers review comments. It only counts up, so an ID is
// never given twice, not even after the comment holding it is gone.
var diffCommentSeq atomic.Uint64

type diffComment struct {
	ID       string
	File     string
	Line     int
	EndLine  int
	OldLine  bool
	LineText string
	Body     string
}

type numberedDiffLine struct {
	text    string
	lineNum int
	oldNum  int
	newNum  int
	oldLine bool
	isHunk  bool
}

type hunkAction struct {
	revertPatch string
	stagePatch  string
	staged      bool
}

func (m *Model) openDiffModal(files []gitx.FileChange) {
	m.diffOpen = true
	files = m.diffFileOrder(files)
	if !slices.ContainsFunc(files, func(f gitx.FileChange) bool { return f.Path == m.diffFile }) && len(files) > 0 {
		m.diffFile = files[0].Path
	}
}

// diffModal renders a wide two-pane diff viewer for the selected session's
// changes: changed files on the left, full patch with line-level review
// comments, open-in-IDE, copy, revert, and @-reference actions on the right.
func (m *Model) diffModal(c *ui.Context, tk *theme.Tokens) {
	if !m.diffOpen {
		clearDiffPatchLast()
	}
	s, ok := m.Selected()
	if !ok {
		clearDiffPatchLast()
		closedDialog(c, &m.diffOpen)
		return
	}
	res := m.core.Changes(s)
	title := locales.PanelChanges()
	if s.Branch != "" {
		title += " · " + s.Branch
	}
	width, height := m.diffModalBox.resolve(c, diffSplitWidth, diffModalHeight)
	if m.diffUnified && m.diffModalBox.customW <= 0 && width > 1180 {
		width = 1180
	}
	if m.diffSidebarW <= 0 {
		m.diffSidebarW = diffSidebarWidth
	}
	feedback.Modal(c, &m.diffOpen, feedback.ModalProps{
		Title:    title,
		Width:    width,
		NoFooter: true,
	}, func() {
		if res.State != changes.Ready || len(res.Changes.Files) == 0 {
			ui.Text(c, locales.PanelChangesEmpty()).TextColor(tk.TextDescription)
			return
		}
		files := m.diffFileOrder(res.Changes.Files)
		curIdx := slices.IndexFunc(files, func(f gitx.FileChange) bool { return f.Path == m.diffFile })
		if curIdx < 0 {
			curIdx = 0
			m.diffFile = files[0].Path
		}
		rendered := m.cachedDiffView(s.ID, res.Changes, files[curIdx], tk, m.diffUnified)
		comments := m.diffComments[s.ID]

		m.diffModalBox.resizeChrome(c, tk, width, height, func() {
			ui.Split(c, &m.diffSidebarW,
				func() { m.diffFileList(c, tk, s.ID, files, comments) },
				func() {
					// Right patch pane.
					ui.Column(c).Fill().Padding(0, 0, 0, 6).Gap(8).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, m.diffFile).Grow(1).MinWidth(0).Font("monospace").FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.Text).SingleLine()
							m.diffReviewedToggle(c, tk, s.ID, m.diffFile)
							if len(files) > 1 {
								ui.Text(c, fmt.Sprintf("%d / %d", curIdx+1, len(files))).Font("monospace").FontSize(11).TextColor(tk.TextDescription).Shrink(0)
								if action.ActionIcon(c, lucide.ChevronUp(), small(locales.DiffPrevFile())).Label(locales.DiffPrevFile()).Clicked() {
									m.diffFile = files[(curIdx-1+len(files))%len(files)].Path
								}
								if action.ActionIcon(c, lucide.ChevronDown(), small(locales.DiffNextFile())).Label(locales.DiffNextFile()).Clicked() {
									m.diffFile = files[(curIdx+1)%len(files)].Path
								}
							}
							if s.Cwd != "" {
								if action.ActionIcon(c, lucide.Eye(), small(locales.CodePreviewOpen(m.diffFile))).Label(locales.CodePreviewOpen(m.diffFile)).Clicked() {
									m.OpenCodePreview(s.ID, m.repoRoot(s), m.diffFile)
								}
								ed := m.activeEditor()
								if action.ActionIcon(c, lucide.CodeXml(), small(locales.OpenInEditor(ed.Name))).Label(locales.OpenInEditor(ed.Name)).Clicked() {
									m.launchEditor(filepath.Join(m.repoRoot(s), filepath.FromSlash(m.diffFile)))
								}
							}
							if action.ActionIcon(c, lucide.AtSign(), small(locales.ChangesMention(m.diffFile))).Label(locales.ChangesMention(m.diffFile)).Clicked() {
								m.insertFileMention(s.ID, m.diffFile)
								m.diffOpen = false
								m.composerInput.Focus(c)
							}
							if action.ActionIcon(c, lucide.Undo2(), small(locales.ChangesRevertFile(m.diffFile))).Label(locales.ChangesRevertFile(m.diffFile)).Clicked() {
								m.requestRevert(s.ID, m.diffFile)
							}
							if rendered.hasLines {
								m.copyButton(c, "diff:"+s.ID+":"+m.diffFile, rendered.copyText)
							}
							m.diffViewToggle(c)
						})
						if !m.diffUnified {
							splitDiffHeader(c, tk)
						}
						ui.Scroll(c).Grow(1).Basis(0).Padding(8, 10).Gap(1).Radius(tk.BorderRadius).
							Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
							if m.diffUnified {
								for i, cl := range rendered.unified {
									m.diffCachedUnifiedLine(c, tk, s.ID, m.diffFile, i, cl)
								}
							} else {
								m.renderCachedSplitDiff(c, tk, s.ID, m.diffFile, rendered.split)
							}
							if rendered.more > 0 {
								ui.Text(c, locales.ChangesMore(strconv.Itoa(rendered.more))).FontSize(12).TextColor(tk.TextDescription)
							}
						})
						m.diffReviewBar(c, tk, s.ID)
					})
				},
			).Fill().SplitReset(diffSidebarWidth)
		})
	})
	if !m.diffOpen {
		clearDiffPatchLast()
	}
}

func (m *Model) diffCachedUnifiedLine(c *ui.Context, tk *theme.Tokens, sessionID, file string, idx int, cl cachedUnifiedLine) {
	dl := cl.dl
	if dl.isHunk {
		ui.Row(c.Key(diffLineKey{file, idx})).Margin(4, 0).Padding(2, 8).Gap(6).AlignItems(ui.Center).
			Background(tk.FillTertiary).Radius(tk.BorderRadiusSM).Children(func() {
			ui.Text(c, dl.text).Grow(1).MinWidth(0).Font("monospace").FontSize(11).
				TextColor(tk.TextDescription).SingleLine()
			m.diffHunkActions(c, tk, sessionID, file+":hunk", idx, cl.hunk)
		})
		return
	}

	canComment := dl.lineNum > 0
	var rowBg ui.Color
	switch cl.rowKind {
	case diffRowAdded:
		rowBg = tk.SuccessBg
	case diffRowDeleted:
		rowBg = tk.ErrorBg
	}

	row := ui.Row(c.Key(diffLineKey{file, idx})).Gap(6).AlignItems(ui.Start).Padding(1, 6, 1, 0)
	if rowBg != (ui.Color{}) {
		row.Background(rowBg)
	}
	row.Children(func() {
		m.diffDualGutter(c, tk, cl.oldNumStr, cl.newNumStr, cl.label, cl.lineKey, canComment)
		if cl.isMeta {
			ui.Text(c, cl.code).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.TextDescription).Selectable()
			return
		}
		ui.RichText(c, cl.spans...).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.Text).Selectable()
	})
	if canComment {
		m.diffLineExtras(c, tk, sessionID, file, cl.lineKey, dl)
	}
}

func (m *Model) renderCachedSplitDiff(c *ui.Context, tk *theme.Tokens, sessionID, file string, rows []cachedSplitRow) {
	for i, r := range rows {
		if r.banner != "" {
			ui.Row(c.Key(diffLineKey{file, -1 - i})).Margin(4, 0).Padding(2, 8).Gap(6).AlignItems(ui.Center).
				Background(tk.FillTertiary).Radius(tk.BorderRadiusSM).Children(func() {
				ui.Text(c, r.banner).Grow(1).MinWidth(0).Font("monospace").FontSize(11).
					TextColor(tk.TextDescription).SingleLine()
				if r.hunkKeyIdx >= 0 {
					m.diffHunkActions(c, tk, sessionID, file+":shunk", r.hunkKeyIdx, r.hunk)
				}
			})
			continue
		}
		ui.Row(c.Key(diffLineKey{file, -1 - i})).AlignItems(ui.Stretch).Gap(1).Children(func() {
			m.renderCachedSplitCell(c, tk, r.left)
			m.renderCachedSplitCell(c, tk, r.right)
		})
		for _, cc := range []cachedSplitCell{r.left, r.right} {
			if cc.cell.comment {
				m.diffLineExtras(c, tk, sessionID, file, cc.lineKey, cc.cell.dl)
			}
		}
	}
}

func (m *Model) renderCachedSplitCell(c *ui.Context, tk *theme.Tokens, cc cachedSplitCell) {
	half := ui.Row(c).Grow(1).Basis(0).MinWidth(0).Gap(6).AlignItems(ui.Start).Padding(1, 6, 1, 0)
	line := tk.FillQuaternary
	switch cc.cell.kind {
	case cellDeleted:
		line = tk.ErrorBgHover
	case cellAdded:
		line = tk.SuccessBgHover
	case cellContext:
		line = ui.Color{}
	}
	if line != (ui.Color{}) {
		half.Background(line)
	}
	half.Children(func() {
		if cc.cell.kind == cellEmpty {
			return
		}
		m.diffGutter(c, tk, cc.numStr, cc.label, cc.lineKey, cc.cell.comment)
		ui.RichText(c, cc.spans...).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.Text).Selectable()
	})
}

// diffHunkActions renders Stage/Unstage Hunk (when core supports HunkStaging)
// alongside Revert Hunk on each @@ hunk header.
func (m *Model) diffHunkActions(c *ui.Context, tk *theme.Tokens, sessionID, keyPrefix string, idx int, ha hunkAction) {
	if ha.revertPatch == "" {
		return
	}
	if _, ok := m.core.(app.HunkStaging); ok && ha.stagePatch != "" {
		label := locales.DiffStageHunk()
		icon := lucide.Plus()
		accent := tk.SuccessText
		hoverBg := tk.SuccessBg
		border := tk.SuccessBorder
		if ha.staged {
			label = locales.DiffUnstageHunk()
			icon = lucide.Minus()
			accent = tk.WarningText
			hoverBg = tk.WarningBg
			border = tk.WarningBorder
		}
		btn := ui.ButtonBase(c.Key(diffLineKey{keyPrefix + ":stage", idx})).Label(label).Row().
			Gap(4).AlignItems(ui.Center).Padding(2, 6).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer).Shrink(0)
		if btn.Hovered() {
			btn.Background(hoverBg).Border(1, border)
		} else {
			btn.Background(tk.BgElevated).Border(1, tk.BorderSecondary)
		}
		btn.Children(func() {
			ui.Icon(c, icon).FontSize(11).TextColor(accent).Shrink(0)
			ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(accent).SingleLine()
		})
		if btn.Clicked() {
			m.stageHunk(sessionID, ha.stagePatch, ha.staged)
		}
	}
	if action.ActionIcon(c.Key(diffLineKey{keyPrefix, idx}), lucide.Undo2(), small(locales.DiffRevertHunk())).
		Label(locales.DiffRevertHunk()).Clicked() {
		m.revertHunk(sessionID, ha.revertPatch)
	}
}

func (m *Model) stageHunk(sessionID, patch string, unstage bool) {
	hs, ok := m.core.(app.HunkStaging)
	if !ok {
		return
	}
	op := hs.StagePatch
	okTitle, failTitle := locales.DiffHunkStaged(), locales.DiffHunkStageFailed()
	if unstage {
		op = hs.UnstagePatch
		okTitle, failTitle = locales.DiffHunkUnstaged(), locales.DiffHunkUnstageFailed()
	}
	done := func(err error) {
		if err != nil {
			slog.Warn("staging diff hunk failed", "unstage", unstage, "error", err)
			m.toast(feedback.ToastProps{Title: failTitle, Description: err.Error(), Type: feedback.ToastError})
			return
		}
		m.toast(feedback.ToastProps{Title: okTitle, Type: feedback.ToastSuccess})
		if s, ok := m.session(sessionID); ok {
			m.core.RefreshChanges(s)
		}
		m.Refresh()
	}
	if m.post == nil || m.background == nil {
		done(op(sessionID, patch))
		return
	}
	post := m.post
	m.background(func() {
		err := op(sessionID, patch)
		post(func() { done(err) })
	})
}

func (m *Model) diffReviewedToggle(c *ui.Context, tk *theme.Tokens, sessionID, file string) {
	reviewed := m.isDiffFileReviewed(sessionID, file)
	label := locales.DiffMarkReviewed()
	if reviewed {
		label = locales.DiffReviewed()
	}
	btn := ui.ButtonBase(c.Key(diffFileKey("reviewed:"+sessionID+":"+file))).Label(label).Row().
		Gap(4).AlignItems(ui.Center).Padding(3, 8).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer).Shrink(0)
	if reviewed {
		btn.Background(tk.SuccessBg).Border(1, tk.SuccessBorder)
	} else if btn.Hovered() {
		btn.Background(tk.FillTertiary).Border(1, tk.Border)
	} else {
		btn.Background(tk.FillQuaternary).Border(1, tk.BorderSecondary)
	}
	btn.Children(func() {
		col := tk.TextSecondary
		if reviewed {
			col = tk.SuccessText
		}
		ui.Icon(c, lucide.Check()).FontSize(11).TextColor(col).Shrink(0)
		ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(col).SingleLine()
	})
	if btn.Clicked() {
		m.toggleDiffFileReviewed(sessionID, file)
	}
}

func (m *Model) isDiffFileReviewed(sessionID, file string) bool {
	return m.diffReviewed[sessionID][file]
}

func (m *Model) toggleDiffFileReviewed(sessionID, file string) {
	if file == "" {
		return
	}
	if m.diffReviewed == nil {
		m.diffReviewed = map[string]map[string]bool{}
	}
	if m.diffReviewed[sessionID] == nil {
		m.diffReviewed[sessionID] = map[string]bool{}
	}
	if m.diffReviewed[sessionID][file] {
		delete(m.diffReviewed[sessionID], file)
	} else {
		m.diffReviewed[sessionID][file] = true
	}
}

func (m *Model) countReviewedFiles(sessionID string, files []gitx.FileChange) int {
	reviewed := m.diffReviewed[sessionID]
	if len(reviewed) == 0 {
		return 0
	}
	n := 0
	for _, f := range files {
		if reviewed[f.Path] {
			n++
		}
	}
	return n
}

func buildHunkActions(ch gitx.Changes, file string, rawHunks []string) []hunkAction {
	if len(rawHunks) == 0 {
		return nil
	}
	out := make([]hunkAction, len(rawHunks))
	if !ch.Split {
		for i, raw := range rawHunks {
			out[i] = hunkAction{revertPatch: raw, stagePatch: raw}
		}
		return out
	}

	stagedBySig := map[string]string{}
	for _, p := range extractRawHunkPatches(ch.StagedPatch, file, ch.Truncated) {
		if sig := hunkBodySignature(p); sig != "" {
			stagedBySig[sig] = p
		}
	}
	unstagedBySig := map[string]string{}
	for _, p := range extractRawHunkPatches(ch.UnstagedPatch, file, ch.Truncated) {
		if sig := hunkBodySignature(p); sig != "" {
			unstagedBySig[sig] = p
		}
	}
	inStaged := slices.ContainsFunc(ch.Staged, func(f gitx.FileChange) bool { return f.Path == file })
	inUnstaged := slices.ContainsFunc(ch.Unstaged, func(f gitx.FileChange) bool { return f.Path == file })

	for i, raw := range rawHunks {
		if raw == "" {
			continue
		}
		sig := hunkBodySignature(raw)
		switch {
		case stagedBySig[sig] != "":
			out[i] = hunkAction{revertPatch: raw, stagePatch: stagedBySig[sig], staged: true}
		case unstagedBySig[sig] != "":
			out[i] = hunkAction{revertPatch: raw, stagePatch: unstagedBySig[sig], staged: false}
		case inStaged && !inUnstaged:
			out[i] = hunkAction{revertPatch: raw, stagePatch: raw, staged: true}
		default:
			out[i] = hunkAction{revertPatch: raw, stagePatch: raw, staged: false}
		}
	}
	return out
}

// hunkBodySignature returns the diff lines after the @@ header so matching a
// combined hunk against StagedPatch/UnstagedPatch is resilient to line offsets.
func hunkBodySignature(patch string) string {
	if patch == "" {
		return ""
	}
	idx := strings.Index(patch, "\n@@ ")
	if idx < 0 {
		if strings.HasPrefix(patch, "@@ ") {
			idx = 0
		} else {
			return ""
		}
	} else {
		idx++
	}
	nl := strings.IndexByte(patch[idx:], '\n')
	if nl < 0 {
		return ""
	}
	return strings.TrimRight(patch[idx+nl+1:], "\n")
}

// computeUnifiedIntraline pairs consecutive removed and added line blocks in a
// unified diff and computes intraline changed byte ranges within each line's
// code body (after the leading '-' or '+'), reusing changedSpans.
func computeUnifiedIntraline(lines []string) [][2]int {
	spans := make([][2]int, len(lines))
	var dels, adds []int
	flush := func() {
		n := min(len(dels), len(adds))
		for k := range n {
			di, ai := dels[k], adds[k]
			a, b := changedSpans(lines[di][1:], lines[ai][1:])
			spans[di] = a
			spans[ai] = b
		}
		dels, adds = nil, nil
	}
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---"):
			if len(adds) > 0 {
				flush()
			}
			dels = append(dels, i)
		case strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++"):
			adds = append(adds, i)
		default:
			flush()
		}
	}
	flush()
	return spans
}

// extractRawHunkPatches extracts standalone, lossless single-hunk unified
// patches for file directly from the complete rawPatch without display-layer
// whitespace trimming or line truncation. Each entry corresponds to the
// matching hunk in display order ("" if that hunk was truncated mid-patch).
func extractRawHunkPatches(rawPatch, file string, patchTruncated bool) []string {
	if rawPatch == "" || file == "" {
		return nil
	}
	rawLines := strings.Split(rawPatch, "\n")
	if len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}
	var out []string
	i := 0
	for i < len(rawLines) {
		if !strings.HasPrefix(rawLines[i], "diff --git ") {
			i++
			continue
		}
		secStart := i
		i++
		for i < len(rawLines) && !strings.HasPrefix(rawLines[i], "diff --git ") {
			i++
		}
		section := rawLines[secStart:i]
		isFinalSection := i == len(rawLines)
		var headers []string
		var oldName, newName string
		firstHunk := -1
		for idx, ln := range section {
			if strings.HasPrefix(ln, "@@") {
				firstHunk = idx
				break
			}
			switch {
			case strings.HasPrefix(ln, "--- "):
				oldName = cleanPatchHeaderPath(strings.TrimPrefix(ln, "--- "), "a/")
				headers = append(headers, ln)
			case strings.HasPrefix(ln, "+++ "):
				newName = cleanPatchHeaderPath(strings.TrimPrefix(ln, "+++ "), "b/")
				headers = append(headers, ln)
			case strings.HasPrefix(ln, "index "):
				// Omit index blob hashes so single-hunk reverse apply does not depend on full-file blob state.
			default:
				headers = append(headers, ln)
			}
		}
		if firstHunk < 0 || (oldName != file && newName != file) {
			continue
		}
		h := firstHunk
		for h < len(section) {
			if !strings.HasPrefix(section[h], "@@") {
				h++
				continue
			}
			end := h + 1
			for end < len(section) && !strings.HasPrefix(section[end], "@@") {
				end++
			}
			hunkLines := section[h:end]
			// If the raw patch hit its byte cap, the final hunk at EOF may have
			// been cut mid-line or before EOF metadata; withhold it rather than
			// exposing an enabled button with a corrupt patch.
			cutAtEOF := patchTruncated && isFinalSection && end == len(section)
			if !cutAtEOF && hunkComplete(hunkLines) {
				var b strings.Builder
				for _, hdr := range headers {
					b.WriteString(hdr)
					b.WriteByte('\n')
				}
				for _, hl := range hunkLines {
					b.WriteString(hl)
					b.WriteByte('\n')
				}
				out = append(out, b.String())
			} else {
				out = append(out, "")
			}
			h = end
		}
	}
	return out
}

func cleanPatchHeaderPath(raw, prefix string) string {
	// Strip optional timestamp after tab.
	if tab := strings.IndexByte(raw, '\t'); tab >= 0 {
		raw = raw[:tab]
	}
	if raw == "/dev/null" {
		return ""
	}
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		if unq, err := strconv.Unquote(raw); err == nil {
			raw = unq
		}
	}
	return strings.TrimPrefix(raw, prefix)
}

func hunkComplete(hunkLines []string) bool {
	if len(hunkLines) < 2 || !strings.HasPrefix(hunkLines[0], "@@") {
		return false
	}
	oldCount, newCount, ok := parseHunkCounts(hunkLines[0])
	if !ok {
		return false
	}
	var oldSeen, newSeen int
	for _, ln := range hunkLines[1:] {
		if ln == "" {
			return false
		}
		switch ln[0] {
		case ' ':
			oldSeen++
			newSeen++
		case '-':
			oldSeen++
		case '+':
			newSeen++
		case '\\':
			// "\ No newline at end of file" does not add to either count.
		default:
			return false
		}
	}
	return oldSeen == oldCount && newSeen == newCount
}

func parseHunkCounts(hunk string) (oldCount, newCount int, ok bool) {
	rest := strings.TrimPrefix(hunk, "@@ ")
	before, _, found := strings.Cut(rest, " @@")
	if !found {
		return 0, 0, false
	}
	fields := strings.Fields(before)
	if len(fields) < 2 {
		return 0, 0, false
	}
	parseCount := func(s string, prefix byte) (int, bool) {
		if len(s) < 2 || s[0] != prefix {
			return 0, false
		}
		_, cntStr, hasComma := strings.Cut(s[1:], ",")
		if !hasComma {
			return 1, true
		}
		n, err := strconv.Atoi(cntStr)
		return n, err == nil && n >= 0
	}
	oc, ok1 := parseCount(fields[0], '-')
	nc, ok2 := parseCount(fields[1], '+')
	return oc, nc, ok1 && ok2
}

func (m *Model) revertHunk(sessionID, patch string) {
	if err := m.core.RevertPatch(sessionID, patch); err != nil {
		slog.Warn("reverting diff hunk failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.DiffHunkRevertFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	m.toast(feedback.ToastProps{Title: locales.DiffHunkReverted(), Type: feedback.ToastSuccess})
	if s, ok := m.session(sessionID); ok {
		m.core.RefreshChanges(s)
	}
	m.Refresh()
}

func (m *Model) diffReviewBar(c *ui.Context, tk *theme.Tokens, sessionID string) {
	comments := m.diffComments[sessionID]
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if len(comments) == 0 {
			ui.Text(c, locales.DiffCommentHint()).FontSize(12).TextColor(tk.TextDescription)
			return
		}
		ui.Spacer(c)
		if action.Button(c, locales.DiffCommentsClear(), action.ButtonProps{Size: theme.Small}).Clicked() {
			delete(m.diffComments, sessionID)
		}
		if action.Button(c, locales.DiffSendComments(strconv.Itoa(len(comments))), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Clicked() {
			m.sendDiffComments(sessionID)
		}
	})
}

// reviewCommentsStrip surfaces queued inline review comments directly above
// the composer pill so users can send or manage them even after closing Diff
// or Code Preview.
func (m *Model) reviewCommentsStrip(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	comments := m.diffComments[s.ID]
	if len(comments) == 0 {
		return
	}
	ui.Row(c.Key(diffFileKey("strip:"+s.ID))).Margin(0, 16, 6, 16).Padding(6, 10).Gap(8).AlignItems(ui.Center).
		Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Icon(c, lucide.MessageSquare()).FontSize(13).TextColor(tk.Primary).Shrink(0)
		ui.Text(c, locales.ReviewPendingBanner(strconv.Itoa(len(comments)))).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.Text).SingleLine()
		if res := m.core.Changes(s); res.State == changes.Ready && len(res.Changes.Files) > 0 {
			if action.Button(c, locales.ReviewOpenDiff(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
				m.openDiffModal(res.Changes.Files)
			}
		}
		if action.Button(c, locales.DiffCommentsClear(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
			delete(m.diffComments, s.ID)
		}
		if action.Button(c, locales.DiffSendComments(strconv.Itoa(len(comments))), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Shrink(0).Clicked() {
			m.sendDiffComments(s.ID)
		}
	})
}

func (m *Model) addDiffComment(sessionID, file string, line int, oldLine bool, lineText, body string) {
	m.addRangeReviewComment(sessionID, file, line, line, oldLine, lineText, body)
}

func (m *Model) addRangeReviewComment(sessionID, file string, startLine, endLine int, oldLine bool, lineText, body string) {
	body = strings.TrimSpace(body)
	if body == "" {
		return
	}
	if m.diffComments == nil {
		m.diffComments = map[string][]diffComment{}
	}
	if endLine < startLine {
		endLine = startLine
	}
	id := fmt.Sprintf("c%d", diffCommentSeq.Add(1))
	m.diffComments[sessionID] = append(m.diffComments[sessionID], diffComment{
		ID:       id,
		File:     file,
		Line:     startLine,
		EndLine:  endLine,
		OldLine:  oldLine,
		LineText: strings.TrimSpace(lineText),
		Body:     body,
	})
}

func (m *Model) updateDiffComment(sessionID, id, body string) {
	body = strings.TrimSpace(body)
	if body == "" {
		return
	}
	list := m.diffComments[sessionID]
	for i := range list {
		if list[i].ID == id {
			list[i].Body = body
			break
		}
	}
}

func (m *Model) removeDiffComment(sessionID, id string) {
	list := m.diffComments[sessionID]
	m.diffComments[sessionID] = slices.DeleteFunc(list, func(cm diffComment) bool { return cm.ID == id })
	if m.diffCommentEditID == id {
		m.diffCommentEditID = ""
		m.diffCommentEditDraft = ""
	}
}

func (m *Model) sendDiffComments(sessionID string) {
	comments := m.diffComments[sessionID]
	if len(comments) == 0 {
		return
	}
	prompt := formatReviewComments(comments)
	if err := m.core.Send(sessionID, prompt); err != nil {
		slog.Warn("sending review comments failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Type: feedback.ToastError})
		return
	}
	n := len(comments)
	delete(m.diffComments, sessionID)
	m.diffCommentKey = ""
	m.diffCommentDraft = ""
	m.diffCommentEditID = ""
	m.diffCommentEditDraft = ""
	m.diffOpen = false
	m.codePreview.open = false
	m.Refresh()
	m.toast(feedback.ToastProps{Title: locales.DiffCommentsSent(strconv.Itoa(n)), Type: feedback.ToastSuccess})
}

func formatReviewComments(comments []diffComment) string {
	var b strings.Builder
	b.WriteString("Please address the following code review comments:\n")
	for i, cm := range comments {
		loc := fmt.Sprintf("%s:%d", cm.File, cm.Line)
		if cm.EndLine > cm.Line {
			loc = fmt.Sprintf("%s:%d-%d", cm.File, cm.Line, cm.EndLine)
		}
		if cm.OldLine {
			loc = fmt.Sprintf("%s (removed line %d)", cm.File, cm.Line)
		}
		fmt.Fprintf(&b, "\n%d. `%s`\n", i+1, loc)
		if cm.LineText != "" {
			fmt.Fprintf(&b, "   > `%s`\n", cm.LineText)
		}
		fmt.Fprintf(&b, "   %s\n", cm.Body)
	}
	return b.String()
}

func countFileComments(comments []diffComment, file string) int {
	n := 0
	for _, cm := range comments {
		if cm.File == file {
			n++
		}
	}
	return n
}

// numberDiffLines parses unified diff hunk headers ("@@ -a,b +c,d @@") so each
// diff line carries its real file line number for inline review comments.
func numberDiffLines(lines []string) []numberedDiffLine {
	out := make([]numberedDiffLine, len(lines))
	oldLine, newLine := 0, 0
	for i, l := range lines {
		if strings.HasPrefix(l, "@@") {
			out[i] = numberedDiffLine{text: l, isHunk: true}
			if o, n, ok := parseHunkStart(l); ok {
				oldLine, newLine = o, n
			}
			continue
		}
		switch {
		case strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++"):
			out[i] = numberedDiffLine{text: l, lineNum: newLine, newNum: newLine}
			if newLine > 0 {
				newLine++
			}
		case strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---"):
			out[i] = numberedDiffLine{text: l, lineNum: oldLine, oldNum: oldLine, oldLine: true}
			if oldLine > 0 {
				oldLine++
			}
		case strings.HasPrefix(l, " ") || l == "":
			out[i] = numberedDiffLine{text: l, lineNum: newLine, oldNum: oldLine, newNum: newLine}
			if oldLine > 0 {
				oldLine++
			}
			if newLine > 0 {
				newLine++
			}
		default:
			out[i] = numberedDiffLine{text: l}
		}
	}
	return out
}

func parseHunkStart(hunk string) (oldStart, newStart int, ok bool) {
	// Format: "@@ -10,5 +12,7 @@ optional context"
	rest := strings.TrimPrefix(hunk, "@@ ")
	before, _, found := strings.Cut(rest, " @@")
	if !found {
		return 0, 0, false
	}
	fields := strings.Fields(before)
	if len(fields) < 2 {
		return 0, 0, false
	}
	parseRange := func(s string, prefix byte) (int, bool) {
		if len(s) < 2 || s[0] != prefix {
			return 0, false
		}
		numStr, _, _ := strings.Cut(s[1:], ",")
		n, err := strconv.Atoi(numStr)
		return n, err == nil && n >= 0
	}
	o, ok1 := parseRange(fields[0], '-')
	n, ok2 := parseRange(fields[1], '+')
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	return o, n, true
}

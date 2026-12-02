package view

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

const (
	diffModalWidth     = 980
	diffModalHeight    = 560
	diffSidebarWidth   = 250
	maxModalPatchLines = 2000
)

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
	oldLine bool
	isHunk  bool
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
	s, ok := m.Selected()
	if !ok {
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
		parsed := m.parsedPatch(s.ID, res.Changes.Patch)
		lines, more := linesOfLimit(parsed, m.diffFile, maxModalPatchLines)
		var rawHunks []string
		if !files[curIdx].PatchTruncated {
			rawHunks = extractRawHunkPatches(res.Changes.Patch, m.diffFile, res.Changes.Truncated)
		}
		numbered := numberDiffLines(lines)
		comments := m.diffComments[s.ID]

		m.diffModalBox.resizeChrome(c, tk, width, height, func() {
			ui.Split(c, &m.diffSidebarW,
				func() { m.diffFileList(c, tk, s.ID, files, comments) },
				func() {
					// Right patch pane.
					ui.Column(c).Fill().Padding(0, 0, 0, 6).Gap(8).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, m.diffFile).Grow(1).MinWidth(0).Font("monospace").FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.Text).SingleLine()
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
							if len(lines) > 0 {
								m.copyButton(c, "diff:"+s.ID+":"+m.diffFile, strings.Join(lines, "\n"))
							}
							m.diffViewToggle(c)
						})
						if !m.diffUnified {
							splitDiffHeader(c, tk)
						}
						ui.Scroll(c).Grow(1).Basis(0).Padding(8, 10).Gap(1).Radius(tk.BorderRadius).
							Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
							if m.diffUnified {
								hunkPos := 0
								for i, dl := range numbered {
									hunkPatch := ""
									if dl.isHunk && strings.HasPrefix(dl.text, "@@") {
										if hunkPos < len(rawHunks) {
											hunkPatch = rawHunks[hunkPos]
										}
										hunkPos++
									}
									m.diffPatchLine(c, tk, s.ID, m.diffFile, i, dl, hunkPatch)
								}
							} else {
								m.splitDiffView(c, tk, s.ID, m.diffFile, lines, rawHunks)
							}
							if more > 0 {
								ui.Text(c, locales.ChangesMore(strconv.Itoa(more))).FontSize(12).TextColor(tk.TextDescription)
							}
						})
						m.diffReviewBar(c, tk, s.ID)
					})
				},
			).Fill().SplitReset(diffSidebarWidth)
		})
	})
}

func (m *Model) diffPatchLine(c *ui.Context, tk *theme.Tokens, sessionID, file string, idx int, dl numberedDiffLine, hunkPatch string) {
	color := tk.TextSecondary
	switch {
	case strings.HasPrefix(dl.text, "+"):
		color = tk.SuccessText
	case strings.HasPrefix(dl.text, "-"):
		color = tk.ErrorText
	case dl.isHunk:
		color = tk.TextDescription
	}
	lineKey := diffLineID(file, idx, dl)
	canComment := !dl.isHunk && dl.lineNum > 0
	ui.Row(c.Key(diffLineKey{file, idx})).Gap(6).AlignItems(ui.Center).Children(func() {
		number := ""
		if canComment {
			number = diffLineLabel(dl)
		}
		m.diffGutter(c, tk, number, number, lineKey, canComment)
		ui.Text(c, dl.text).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(color).Selectable()
		if dl.isHunk && hunkPatch != "" {
			if action.ActionIcon(c.Key(diffLineKey{file + ":hunk", idx}), lucide.Undo2(), small(locales.DiffRevertHunk())).
				Label(locales.DiffRevertHunk()).Clicked() {
				m.revertHunk(sessionID, hunkPatch)
			}
		}
	})
	if canComment {
		m.diffLineExtras(c, tk, sessionID, file, lineKey, dl)
	}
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
			out[i] = numberedDiffLine{text: l, lineNum: newLine}
			if newLine > 0 {
				newLine++
			}
		case strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---"):
			out[i] = numberedDiffLine{text: l, lineNum: oldLine, oldLine: true}
			if oldLine > 0 {
				oldLine++
			}
		default:
			out[i] = numberedDiffLine{text: l, lineNum: newLine}
			if oldLine > 0 {
				oldLine++
			}
			if newLine > 0 {
				newLine++
			}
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

package view

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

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

type diffComment struct {
	ID       string
	File     string
	Line     int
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
	if !slices.ContainsFunc(files, func(f gitx.FileChange) bool { return f.Path == m.diffFile }) && len(files) > 0 {
		m.diffFile = files[0].Path
	}
}

// diffModal renders a wide two-pane diff viewer for the selected session's
// changes: changed files on the left, full patch with line-level review
// comments, open-in-IDE, copy, revert, and @-reference actions on the right.
func (m *Model) diffModal(c *ui.Context, tk *theme.Tokens) {
	if !m.diffOpen {
		return
	}
	s, ok := m.Selected()
	if !ok {
		m.diffOpen = false
		return
	}
	res := m.core.Changes(s)
	title := locales.PanelChanges()
	if s.Branch != "" {
		title += " · " + s.Branch
	}
	feedback.Modal(c, &m.diffOpen, feedback.ModalProps{
		Title:    title,
		Width:    diffModalWidth,
		NoFooter: true,
	}, func() {
		if res.State != changes.Ready || len(res.Changes.Files) == 0 {
			ui.Text(c, locales.PanelChangesEmpty()).TextColor(tk.TextDescription)
			return
		}
		files := res.Changes.Files
		curIdx := slices.IndexFunc(files, func(f gitx.FileChange) bool { return f.Path == m.diffFile })
		if curIdx < 0 {
			curIdx = 0
			m.diffFile = files[0].Path
		}
		parsed := m.parsedPatch(s.ID, res.Changes.Patch)
		lines, more := linesOfLimit(parsed, m.diffFile, maxModalPatchLines)
		numbered := numberDiffLines(lines)
		comments := m.diffComments[s.ID]

		ui.Row(c).Height(diffModalHeight).Gap(12).AlignItems(ui.Stretch).Children(func() {
			// Left file list.
			ui.Scroll(c).Width(diffSidebarWidth).Shrink(0).Padding(4).Gap(2).
				Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
				for _, f := range files {
					active := f.Path == m.diffFile
					fileCommentCount := countFileComments(comments, f.Path)
					row := ui.ButtonBase(c.Key(diffFileKey(f.Path))).Label(f.Path).Row().Padding(6, 8).Gap(6).
						AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
					if active {
						row.Background(tk.FillSecondary)
					} else if row.Hovered() {
						row.Background(tk.FillTertiary)
					}
					row.Children(func() {
						ui.Text(c, statusMark(f.Status)).Font("monospace").FontSize(12).TextColor(tk.TextDescription)
						ui.Text(c, f.Path).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.Text).SingleLine()
						if fileCommentCount > 0 {
							display.Tag(c, strconv.Itoa(fileCommentCount), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
						}
						if f.Added > 0 {
							ui.Text(c, fmt.Sprintf("+%d", f.Added)).FontSize(11).TextColor(tk.SuccessText).Shrink(0)
						}
						if f.Deleted > 0 {
							ui.Text(c, fmt.Sprintf("−%d", f.Deleted)).FontSize(11).TextColor(tk.ErrorText).Shrink(0)
						}
					})
					if row.Clicked() {
						m.diffFile = f.Path
					}
				}
			})

			// Right patch pane.
			ui.Column(c).Grow(1).MinWidth(0).Gap(8).Children(func() {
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
						ed := m.activeEditor()
						if action.ActionIcon(c, lucide.CodeXml(), small(locales.OpenInEditor(ed.Name))).Label(locales.OpenInEditor(ed.Name)).Clicked() {
							m.launchEditor(filepath.Join(s.Cwd, filepath.FromSlash(m.diffFile)))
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
				})
				ui.Scroll(c).Grow(1).Basis(0).Padding(8, 10).Gap(1).Radius(tk.BorderRadius).
					Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
					for i, dl := range numbered {
						m.diffPatchLine(c, tk, s.ID, m.diffFile, i, dl)
					}
					if more > 0 {
						ui.Text(c, locales.ChangesMore(strconv.Itoa(more))).FontSize(12).TextColor(tk.TextDescription)
					}
				})
				m.diffReviewBar(c, tk, s.ID)
			})
		})
	})
}

func (m *Model) diffPatchLine(c *ui.Context, tk *theme.Tokens, sessionID, file string, idx int, dl numberedDiffLine) {
	color := tk.TextSecondary
	switch {
	case strings.HasPrefix(dl.text, "+"):
		color = tk.SuccessText
	case strings.HasPrefix(dl.text, "-"):
		color = tk.ErrorText
	case dl.isHunk:
		color = tk.TextDescription
	}
	lineKey := fmt.Sprintf("%s:%d:%v:%d", file, dl.lineNum, dl.oldLine, idx)
	canComment := !dl.isHunk && dl.lineNum > 0
	lineLabel := strconv.Itoa(dl.lineNum)
	if dl.oldLine {
		lineLabel = "-" + lineLabel
	}

	ui.Row(c.Key(diffLineKey{file, idx})).Gap(6).AlignItems(ui.Start).Children(func() {
		if canComment {
			btn := ui.ButtonBase(c).Label(locales.DiffAddComment(lineLabel)).Row().Width(44).Shrink(0).
				Justify(ui.End).AlignItems(ui.Center).Padding(0, 4).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
			if btn.Hovered() || m.diffCommentKey == lineKey {
				btn.Background(tk.FillSecondary)
			}
			btn.Children(func() {
				ui.Text(c, lineLabel).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
			})
			if btn.Clicked() {
				if m.diffCommentKey == lineKey {
					m.diffCommentKey = ""
					m.diffCommentDraft = ""
				} else {
					m.diffCommentKey = lineKey
					m.diffCommentDraft = ""
				}
			}
		} else {
			ui.Box(c).Width(44).Shrink(0)
		}
		ui.Text(c, dl.text).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(color).Selectable()
	})

	// Existing comments attached to this line.
	for _, cm := range m.diffComments[sessionID] {
		if cm.File != file || cm.Line != dl.lineNum || cm.OldLine != dl.oldLine || !canComment {
			continue
		}
		ui.Row(c.Key(diffFileKey("cm:"+cm.ID))).Margin(2, 0, 4, 50).Padding(6, 10).Gap(8).AlignItems(ui.Center).
			Radius(tk.BorderRadiusSM).Border(1, tk.Border).Background(tk.BgElevated).Children(func() {
			ui.Icon(c, lucide.MessageSquare()).FontSize(12).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, cm.Body).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.Text)
			if action.ActionIcon(c, lucide.X(), small(locales.DiffCommentDelete())).Label(locales.DiffCommentDelete()+" "+cm.ID).Clicked() {
				m.removeDiffComment(sessionID, cm.ID)
			}
		})
	}

	// Inline composer when this line is selected for commenting.
	if canComment && m.diffCommentKey == lineKey {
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

func (m *Model) addDiffComment(sessionID, file string, line int, oldLine bool, lineText, body string) {
	body = strings.TrimSpace(body)
	if body == "" {
		return
	}
	if m.diffComments == nil {
		m.diffComments = map[string][]diffComment{}
	}
	id := fmt.Sprintf("c%d", len(m.diffComments[sessionID])+1)
	m.diffComments[sessionID] = append(m.diffComments[sessionID], diffComment{
		ID:       id,
		File:     file,
		Line:     line,
		OldLine:  oldLine,
		LineText: strings.TrimSpace(lineText),
		Body:     body,
	})
}

func (m *Model) removeDiffComment(sessionID, id string) {
	list := m.diffComments[sessionID]
	m.diffComments[sessionID] = slices.DeleteFunc(list, func(cm diffComment) bool { return cm.ID == id })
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
	m.diffOpen = false
	m.Refresh()
	m.toast(feedback.ToastProps{Title: locales.DiffCommentsSent(strconv.Itoa(n)), Type: feedback.ToastSuccess})
}

func formatReviewComments(comments []diffComment) string {
	var b strings.Builder
	b.WriteString("Please address the following code review comments:\n")
	for i, cm := range comments {
		loc := fmt.Sprintf("%s:%d", cm.File, cm.Line)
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

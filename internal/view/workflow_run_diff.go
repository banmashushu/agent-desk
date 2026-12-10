package view

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/gitx"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

const wfRunGitTimeout = 30 * time.Second

type wfDiffKey string

func (m *Model) canInspectWorkflowDiff() bool {
	return m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.Changes != nil
}

func (m *Model) canMergeWorkflowRun() bool {
	return m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.Merge != nil
}

func (m *Model) canCreateWorkflowPR() bool {
	return m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.CreatePR != nil
}

func (m *Model) createWorkflowRunPR(r wfengine.RunRecord) {
	if !m.canCreateWorkflowPR() || m.wfCanvas.creatingPRRunID != "" {
		return
	}
	createFn := m.settings.hooks.WorkflowsRun.CreatePR
	runID := r.ID
	m.wfCanvas.creatingPRRunID = runID
	req := gitx.CreatePRRequest{
		Title: r.DisplayTitle(),
		Body:  buildWorkflowRunSummary(r),
	}
	finish := func(url string, err error) {
		if m.wfCanvas.creatingPRRunID == runID {
			m.wfCanvas.creatingPRRunID = ""
		}
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.WfRunsCreatePRFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		for i := range m.wfCanvas.runs {
			if m.wfCanvas.runs[i].ID == runID {
				m.wfCanvas.runs[i].PRURL = url
				break
			}
		}
		m.syncWorkflowRuns()
		m.toast(feedback.ToastProps{Title: locales.WfRunsCreatedPRToast(), Description: url, Type: feedback.ToastSuccess})
	}
	if m.background == nil || m.post == nil {
		ctx, cancel := context.WithTimeout(context.Background(), wfRunGitTimeout)
		url, err := createFn(ctx, runID, req)
		cancel()
		finish(url, err)
		return
	}
	post := m.post
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), wfRunGitTimeout)
		url, err := createFn(ctx, runID, req)
		cancel()
		m.toMain(post, func() { finish(url, err) })
	})
}

func buildWorkflowRunSummary(r wfengine.RunRecord) string {
	var b strings.Builder
	b.WriteString("## Workflow Run: ")
	b.WriteString(r.DisplayTitle())
	b.WriteByte('\n')
	if t := strings.TrimSpace(r.Task); t != "" {
		b.WriteString("\n### Task\n")
		b.WriteString(t)
		b.WriteByte('\n')
	}
	ordered := workflowRunOrderedNodes(r.Graph)
	for _, n := range ordered {
		st := r.Nodes[n.ID]
		if st == nil || st.Status == wfengine.NodeIdle || st.Status == wfengine.NodeSkipped {
			continue
		}
		txt := strings.TrimSpace(st.Output)
		if txt == "" {
			txt = strings.TrimSpace(st.ErrText)
		}
		if txt == "" {
			continue
		}
		if runes := []rune(txt); len(runes) > 1200 {
			txt = string(runes[:1200]) + "…"
		}
		b.WriteString("\n### ")
		b.WriteString(n.Title)
		b.WriteString(" (")
		b.WriteString(string(st.Status))
		b.WriteString(")\n")
		b.WriteString(txt)
		b.WriteByte('\n')
	}
	return b.String()
}

func (m *Model) openWorkflowRunDiff(r wfengine.RunRecord) {
	if !m.canInspectWorkflowDiff() {
		return
	}
	m.wfCanvas.diffOpen = true
	m.wfCanvas.diffRunID = r.ID
	m.wfCanvas.diffFile = ""
	m.wfCanvas.diffErr = ""
	m.wfCanvas.diffChanges = gitx.Changes{}
	m.reloadWorkflowRunDiff(r.ID)
}

func (m *Model) reloadWorkflowRunDiff(runID string) {
	if !m.canInspectWorkflowDiff() || runID == "" {
		return
	}
	changesFn := m.settings.hooks.WorkflowsRun.Changes
	m.wfCanvas.diffLoading = true
	m.wfCanvas.diffErr = ""
	finish := func(ch gitx.Changes, err error) {
		if m.wfCanvas.diffRunID != runID {
			return
		}
		m.wfCanvas.diffLoading = false
		if err != nil {
			m.wfCanvas.diffErr = err.Error()
			return
		}
		m.wfCanvas.diffChanges = ch
		if len(ch.Files) > 0 && !slices.ContainsFunc(ch.Files, func(f gitx.FileChange) bool { return f.Path == m.wfCanvas.diffFile }) {
			m.wfCanvas.diffFile = ch.Files[0].Path
		}
	}
	if m.background == nil || m.post == nil {
		ctx, cancel := context.WithTimeout(context.Background(), wfRunGitTimeout)
		ch, err := changesFn(ctx, runID)
		cancel()
		finish(ch, err)
		return
	}
	post := m.post
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), wfRunGitTimeout)
		ch, err := changesFn(ctx, runID)
		cancel()
		post(func() { finish(ch, err) })
	})
}

func (m *Model) mergeWorkflowRun(r wfengine.RunRecord) {
	if !m.canMergeWorkflowRun() || m.wfCanvas.mergingRunID != "" {
		return
	}
	mergeFn := m.settings.hooks.WorkflowsRun.Merge
	runID := r.ID
	m.wfCanvas.mergingRunID = runID
	finish := func(nFiles int, err error) {
		if m.wfCanvas.mergingRunID == runID {
			m.wfCanvas.mergingRunID = ""
		}
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.WfRunsMergeFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		for i := range m.wfCanvas.runs {
			if m.wfCanvas.runs[i].ID == runID {
				m.wfCanvas.runs[i].WorktreeMerged = true
				m.wfCanvas.runs[i].WorktreeMergeFiles = nFiles
				break
			}
		}
		m.syncWorkflowRuns()
		if nFiles == 0 {
			m.toast(feedback.ToastProps{Title: locales.WfRunsMergeNothingToast(), Type: feedback.ToastInfo})
		} else {
			m.toast(feedback.ToastProps{Title: locales.WfRunsMergedToast(strconv.Itoa(nFiles)), Type: feedback.ToastSuccess})
		}
	}
	if m.background == nil || m.post == nil {
		ctx, cancel := context.WithTimeout(context.Background(), wfRunGitTimeout)
		n, err := mergeFn(ctx, runID)
		cancel()
		finish(n, err)
		return
	}
	post := m.post
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), wfRunGitTimeout)
		n, err := mergeFn(ctx, runID)
		cancel()
		post(func() { finish(n, err) })
	})
}

func (m *Model) wfRunDiffModal(c *ui.Context, tk *theme.Tokens) {
	if !m.wfCanvas.diffOpen {
		closedDialog(c, &m.wfCanvas.diffOpen)
		return
	}
	r, ok := m.workflowRunByID(m.wfCanvas.diffRunID)
	if !ok {
		closedDialog(c, &m.wfCanvas.diffOpen)
		return
	}
	title := locales.WfRunsDiffModalTitle(r.DisplayTitle())
	if r.WorktreeRef != "" {
		title += " · " + r.WorktreeRef
	}
	feedback.Modal(c, &m.wfCanvas.diffOpen, feedback.ModalProps{
		Title:    title,
		Width:    980,
		NoFooter: true,
	}, func() {
		ui.Column(c).Height(540).Gap(10).Children(func() {
			// Top action strip: file count, refresh, and 1-click Merge into main.
			ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
				if r.Cwd != "" {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, lucide.Folder()).FontSize(12).TextColor(tk.TextTertiary)
						ui.Text(c, filepath.Base(r.Cwd)).FontSize(12).TextColor(tk.TextSecondary).SingleLine()
					})
				}
				if len(m.wfCanvas.diffChanges.Files) > 0 {
					display.Tag(c, locales.WfRunsDiffFileCount(strconv.Itoa(len(m.wfCanvas.diffChanges.Files))), display.TagProps{
						Size: theme.Small,
					}).Shrink(0)
				}
				if r.WorktreeMerged {
					display.Tag(c, locales.WfRunsMergedMainBadge(), display.TagProps{
						Size:  theme.Small,
						Color: display.TagSuccess,
					}).Shrink(0)
				}
				ui.Spacer(c)
				if action.Button(c.Key(wfDiffKey("refresh")), locales.ChangesRefresh(), action.ButtonProps{
					Size: theme.Small,
				}).Shrink(0).Clicked() {
					m.reloadWorkflowRunDiff(r.ID)
				}
				if r.Status.Terminal() && (r.WorktreePath != "" || r.WorktreeDir != "") && m.canCreateWorkflowPR() {
					if r.PRURL != "" {
						if action.Button(c.Key(wfDiffKey("open-pr")), locales.WfRunsOpenPR(), action.ButtonProps{
							Size: theme.Small,
						}).Shrink(0).Clicked() && m.openExternal != nil {
							_ = m.openExternal(r.PRURL)
						}
					} else {
						lbl := locales.WfRunsCreatePR()
						disabled := false
						if m.wfCanvas.creatingPRRunID == r.ID {
							lbl = locales.WfRunsCreatingPR()
							disabled = true
						}
						if action.Button(c.Key(wfDiffKey("create-pr")), lbl, action.ButtonProps{
							Size: theme.Small,
						}).Disabled(disabled).Shrink(0).Clicked() {
							m.createWorkflowRunPR(r)
						}
					}
				}
				if r.Status.Terminal() && !r.WorktreeMerged && (r.WorktreePath != "" || r.WorktreeDir != "") && m.canMergeWorkflowRun() {
					lbl := locales.WfRunsMergeToMain()
					disabled := false
					if m.wfCanvas.mergingRunID == r.ID {
						lbl = locales.WfRunsMerging()
						disabled = true
					}
					if action.Button(c.Key(wfDiffKey("merge")), lbl, action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Disabled(disabled).Shrink(0).Clicked() {
						m.mergeWorkflowRun(r)
					}
				}
			})

			ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)

			if m.wfCanvas.diffLoading {
				ui.Column(c).Grow(1).Basis(0).MinHeight(0).Center().Gap(8).Children(func() {
					spinningStepIcon(c, lucide.LoaderCircle(), 18, tk.Primary)
					ui.Text(c, locales.WfRunsDiffLoading()).FontSize(13).TextColor(tk.TextDescription)
				})
				return
			}
			if m.wfCanvas.diffErr != "" {
				ui.Column(c).Grow(1).Basis(0).MinHeight(0).Center().Padding(24).Gap(8).Children(func() {
					ui.Icon(c, lucide.CircleX()).FontSize(22).TextColor(tk.ErrorText)
					ui.Text(c, m.wfCanvas.diffErr).FontSize(13).TextColor(tk.ErrorText).Selectable()
				})
				return
			}
			files := m.wfCanvas.diffChanges.Files
			if len(files) == 0 {
				ui.Column(c).Grow(1).Basis(0).MinHeight(0).Center().Gap(8).Children(func() {
					ui.Icon(c, lucide.CircleCheck()).FontSize(22).TextColor(tk.TextTertiary)
					ui.Text(c, locales.PanelChangesEmpty()).FontSize(13).TextColor(tk.TextDescription)
				})
				return
			}

			curIdx := slices.IndexFunc(files, func(f gitx.FileChange) bool { return f.Path == m.wfCanvas.diffFile })
			if curIdx < 0 {
				curIdx = 0
				m.wfCanvas.diffFile = files[0].Path
			}
			parsed := m.parsedPatch("wf-run:"+r.ID, m.wfCanvas.diffChanges.Patch)
			lines, more := linesOfLimit(parsed, m.wfCanvas.diffFile, maxModalPatchLines)
			numbered := numberDiffLines(lines)
			intraline := computeUnifiedIntraline(lines)
			lang := diffLangForFile(m.wfCanvas.diffFile)

			ui.Row(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Gap(10).AlignItems(ui.Stretch).Children(func() {
				// Left file list pane.
				ui.Scroll(c.Key(wfDiffKey("files:"+r.ID))).Width(240).Shrink(0).MinHeight(0).Gap(3).
					Padding(6).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.BgContainerSecondary).Children(func() {
					for _, f := range files {
						sel := f.Path == m.wfCanvas.diffFile
						row := ui.ButtonBase(c.Key(wfDiffKey("file:"+f.Path))).Label(f.Path).
							Row().Padding(5, 8).Gap(6).Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if sel {
							row.Background(tk.PrimaryBg)
						} else if row.Hovered() {
							row.Background(tk.FillQuaternary)
						}
						row.Children(func() {
							col := tk.TextSecondary
							if sel {
								col = tk.Primary
							}
							ui.Text(c, filepath.Base(f.Path)).Grow(1).MinWidth(0).Font("monospace").FontSize(11.5).TextColor(col).SingleLine()
							if f.Added > 0 {
								ui.Text(c, fmt.Sprintf("+%d", f.Added)).Font("monospace").FontSize(10.5).TextColor(tk.SuccessText).Shrink(0)
							}
							if f.Deleted > 0 {
								ui.Text(c, fmt.Sprintf("-%d", f.Deleted)).Font("monospace").FontSize(10.5).TextColor(tk.ErrorText).Shrink(0)
							}
						})
						if row.Clicked() {
							m.wfCanvas.diffFile = f.Path
						}
					}
				})

				// Right syntax-highlighted unified diff pane.
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Gap(6).Children(func() {
					ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, m.wfCanvas.diffFile).Grow(1).MinWidth(0).Font("monospace").FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
						if f := files[curIdx]; f.Added > 0 || f.Deleted > 0 {
							ui.Text(c, fmt.Sprintf("+%d -%d", f.Added, f.Deleted)).Font("monospace").FontSize(11).TextColor(tk.TextDescription).Shrink(0)
						}
					})
					ui.Scroll(c.Key(wfDiffKey("patch:"+r.ID+":"+m.wfCanvas.diffFile))).Grow(1).Basis(0).MinHeight(0).
						Padding(8, 10).Gap(1).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
						for i, dl := range numbered {
							wfRunDiffLine(c, tk, m.wfCanvas.diffFile, lang, i, dl, intraline[i])
						}
						if more > 0 {
							ui.Text(c, locales.ChangesMore(strconv.Itoa(more))).FontSize(12).TextColor(tk.TextDescription)
						}
					})
				})
			})
		})
	})
}

func wfRunDiffLine(c *ui.Context, tk *theme.Tokens, file string, lang diffLang, idx int, dl numberedDiffLine, hl [2]int) {
	if dl.isHunk {
		ui.Row(c.Key(diffLineKey{file: "wf:" + file, idx: idx})).Margin(4, 0).Padding(2, 8).
			Background(tk.FillTertiary).Radius(tk.BorderRadiusSM).Children(func() {
			ui.Text(c, dl.text).Grow(1).MinWidth(0).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
		})
		return
	}
	var (
		rowBg       ui.Color
		mark        ui.Color
		prefix      string
		prefixColor ui.Color
		code        string
		isMeta      bool
	)
	switch {
	case strings.HasPrefix(dl.text, "+") && !strings.HasPrefix(dl.text, "+++"):
		rowBg = tk.SuccessBg
		mark = tk.SuccessBorder
		prefix = "+"
		prefixColor = tk.SuccessText
		code = dl.text[1:]
	case strings.HasPrefix(dl.text, "-") && !strings.HasPrefix(dl.text, "---"):
		rowBg = tk.ErrorBg
		mark = tk.ErrorBorder
		prefix = "-"
		prefixColor = tk.ErrorText
		code = dl.text[1:]
	case strings.HasPrefix(dl.text, " "):
		prefix = " "
		prefixColor = tk.TextDescription
		code = dl.text[1:]
	default:
		isMeta = true
		code = dl.text
	}

	oldNum, newNum := "", ""
	if dl.oldNum > 0 {
		oldNum = strconv.Itoa(dl.oldNum)
	}
	if dl.newNum > 0 {
		newNum = strconv.Itoa(dl.newNum)
	}
	row := ui.Row(c.Key(diffLineKey{file: "wf:" + file, idx: idx})).Gap(6).AlignItems(ui.Start).Padding(1, 6, 1, 4)
	if rowBg != (ui.Color{}) {
		row.Background(rowBg)
	}
	row.Children(func() {
		ui.Text(c, oldNum).Width(34).Font("monospace").FontSize(11).TextColor(tk.TextQuaternary).SingleLine().Shrink(0)
		ui.Text(c, newNum).Width(34).Font("monospace").FontSize(11).TextColor(tk.TextQuaternary).SingleLine().Shrink(0)
		if isMeta {
			ui.Text(c, code).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.TextDescription).Selectable()
			return
		}
		spans := buildDiffSpans(tk, lang, prefix, prefixColor, code, hl[0], hl[1], mark)
		ui.RichText(c, spans...).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.Text).Selectable()
	})
}

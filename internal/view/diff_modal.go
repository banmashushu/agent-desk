package view

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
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

func (m *Model) openDiffModal(files []gitx.FileChange) {
	m.diffOpen = true
	if !slices.ContainsFunc(files, func(f gitx.FileChange) bool { return f.Path == m.diffFile }) && len(files) > 0 {
		m.diffFile = files[0].Path
	}
}

// diffModal renders a wide two-pane diff viewer for the selected session's
// changes: changed files on the left, full patch with copy and @-reference
// actions on the right.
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

		ui.Row(c).Height(diffModalHeight).Gap(12).AlignItems(ui.Stretch).Children(func() {
			// Left file list.
			ui.Scroll(c).Width(diffSidebarWidth).Shrink(0).Padding(4).Gap(2).
				Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
				for _, f := range files {
					active := f.Path == m.diffFile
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
						if f.Added > 0 {
							ui.Text(c, fmt.Sprintf("+%d", f.Added)).FontSize(11).TextColor(tk.SuccessText)
						}
						if f.Deleted > 0 {
							ui.Text(c, fmt.Sprintf("−%d", f.Deleted)).FontSize(11).TextColor(tk.ErrorText)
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
				ui.Scroll(c).Grow(1).Basis(0).Padding(8, 10).Radius(tk.BorderRadius).
					Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
					for _, l := range lines {
						color := tk.TextSecondary
						switch {
						case strings.HasPrefix(l, "+"):
							color = tk.SuccessText
						case strings.HasPrefix(l, "-"):
							color = tk.ErrorText
						case strings.HasPrefix(l, "@@"):
							color = tk.TextDescription
						}
						ui.Text(c, l).Font("monospace").FontSize(12).TextColor(color).Selectable()
					}
					if more > 0 {
						ui.Text(c, locales.ChangesMore(strconv.Itoa(more))).FontSize(12).TextColor(tk.TextDescription)
					}
				})
			})
		})
	})
}

package view

import (
	"path"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

type (
	gitPushCommitKey string
	gitPushFileKey   string
)

// gitTreePushPreviewCard renders an inline confirmation panel above the Git
// Tree split view showing outgoing commits and aggregated changed files before
// pushing to the remote.
func (m *Model) gitTreePushPreviewCard(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	pp := m.gitTree.pushPreview
	p := pp.data
	branch := p.Branch
	if branch == "" {
		branch = m.gitTree.tree.Branch
	}
	target := p.Target
	if target == "" && branch != "" {
		target = "origin/" + branch
	}
	nothingToPush := !pp.loading && pp.err == "" && !p.NewBranch && len(p.Commits) == 0 && len(p.Files) == 0
	confirmDisabled := m.gitTree.busy || pp.loading || pp.err != "" || nothingToPush

	ui.Column(c).Padding(10, 12).Gap(8).Radius(tk.BorderRadius).
		Background(tk.BgElevated).Border(1, tk.PrimaryBorder).Children(func() {
		// Header row: title, badges, summary, Confirm Push, Cancel.
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Upload()).FontSize(14).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.GitTreePushPreviewTitle(branch, target)).
				FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine().Shrink(1).MinWidth(0)
			if !pp.loading && pp.err == "" && p.NewBranch {
				display.Tag(c, locales.GitTreePushPreviewNewBranch(), display.TagProps{
					Size:  theme.Small,
					Color: display.TagProcessing,
				}).Shrink(0)
			}
			if !pp.loading && pp.err == "" && (len(p.Commits) > 0 || len(p.Files) > 0) {
				ui.Text(c, locales.GitTreePushPreviewSummary(strconv.Itoa(len(p.Commits)), strconv.Itoa(len(p.Files)))).
					FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
			}
			ui.Spacer(c)
			if action.Button(c, locales.GitTreePushConfirm(), action.ButtonProps{
				Variant: action.Primary,
				Size:    theme.Small,
			}).Disabled(confirmDisabled).Shrink(0).Clicked() {
				m.gitTree.pushPreview = gitPushPreviewState{}
				m.runGitBranchOp(s.ID, locales.GitTreePushed(), func() error {
					return m.core.PushGit(s.ID)
				})
			}
			if action.ActionIcon(c, lucide.X(), small(locales.QuitCancel())).Clicked() {
				m.gitTree.pushPreview = gitPushPreviewState{}
			}
		})

		// Body: loading / error / empty / two-column commits + files list.
		switch {
		case pp.loading:
			ui.Text(c, locales.GitTreePushPreviewLoading()).FontSize(12).TextColor(tk.TextDescription)
		case pp.err != "":
			ui.Text(c, pp.err).FontSize(12).TextColor(tk.ErrorText).Selectable()
		case len(p.Commits) == 0 && len(p.Files) == 0:
			ui.Text(c, locales.GitTreePushPreviewEmpty()).FontSize(12).TextColor(tk.TextDescription)
		default:
			ui.Row(c).Gap(8).AlignItems(ui.Stretch).Children(func() {
				// Left column: Outgoing commits (clickable to inspect diff below).
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Padding(6, 8).Gap(4).
					Radius(tk.BorderRadiusSM).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
					ui.Text(c, locales.GitTreePushPreviewCommits()+" ("+strconv.Itoa(len(p.Commits))+")").
						FontSize(11).FontWeight(600).TextColor(tk.TextSecondary).SingleLine()
					ui.Scroll(c).MaxHeight(136).Gap(2).Children(func() {
						for _, cm := range p.Commits {
							m.gitPushCommitRow(c, tk, s.ID, cm)
						}
					})
				})

				// Right column: Aggregated files to be pushed.
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Padding(6, 8).Gap(4).
					Radius(tk.BorderRadiusSM).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
					ui.Text(c, locales.GitTreePushPreviewFiles()+" ("+strconv.Itoa(len(p.Files))+")").
						FontSize(11).FontWeight(600).TextColor(tk.TextSecondary).SingleLine()
					ui.Scroll(c).MaxHeight(136).Gap(2).Children(func() {
						for _, f := range p.Files {
							gitPushFileRow(c, tk, f)
						}
					})
				})
			})
		}
	})
}

func (m *Model) gitPushCommitRow(c *ui.Context, tk *theme.Tokens, sessionID string, cm gitx.PushCommit) {
	selected := cm.Hash == m.gitTree.selectedCommit
	btn := ui.ButtonBase(c.Key(gitPushCommitKey(cm.Hash))).Label(cm.Hash+" "+cm.Subject).
		Row().Padding(3, 6).Gap(6).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if selected {
		btn.Background(tk.FillSecondary)
	} else if btn.Hovered() {
		btn.Background(tk.FillTertiary)
	}
	btn.Children(func() {
		ui.Text(c, cm.Hash).Font("monospace").FontSize(11).TextColor(tk.WarningText).SingleLine().Shrink(0)
		ui.Text(c, cm.Subject).Grow(1).MinWidth(0).FontSize(11).TextColor(tk.Text).SingleLine()
		if cm.RelDate != "" {
			ui.Text(c, cm.RelDate).FontSize(10).TextColor(tk.TextDescription).SingleLine().Shrink(0)
		}
	})
	if btn.Clicked() {
		m.selectGitCommit(sessionID, cm.Hash)
	}
}

func gitPushFileRow(c *ui.Context, tk *theme.Tokens, f gitx.FileChange) {
	badge, badgeColor := "M", tk.Primary
	switch f.Status {
	case "added":
		badge, badgeColor = "A", tk.SuccessText
	case "deleted":
		badge, badgeColor = "D", tk.ErrorText
	}
	row := ui.Row(c.Key(gitPushFileKey(f.Path))).Padding(2, 4).Gap(6).AlignItems(ui.Center).Radius(tk.BorderRadiusSM)
	row.Children(func() {
		ui.Text(c, badge).Font("monospace").FontSize(11).FontWeight(600).TextColor(badgeColor).SingleLine().Shrink(0)
		base := path.Base(f.Path)
		dir := path.Dir(f.Path)
		ui.Text(c, base).Font("monospace").FontSize(11).TextColor(tk.Text).SingleLine().Shrink(1).MinWidth(24)
		if dir != "" && dir != "." {
			ui.Text(c, dir).Font("monospace").FontSize(10).TextColor(tk.TextQuaternary).SingleLine().Grow(1).Shrink(100).MinWidth(0)
		} else {
			ui.Spacer(c)
		}
		if f.Binary {
			ui.Text(c, "bin").Font("monospace").FontSize(10).TextColor(tk.TextDescription).SingleLine().Shrink(0)
		} else {
			if f.Added > 0 {
				ui.Text(c, "+"+strconv.Itoa(f.Added)).Font("monospace").FontSize(10).TextColor(tk.SuccessText).SingleLine().Shrink(0)
			}
			if f.Deleted > 0 {
				ui.Text(c, "-"+strconv.Itoa(f.Deleted)).Font("monospace").FontSize(10).TextColor(tk.ErrorText).SingleLine().Shrink(0)
			}
		}
	})
	overlay.Tooltip(c, row, f.Path, overlay.TooltipProps{})
}

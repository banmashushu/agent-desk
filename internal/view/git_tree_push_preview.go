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
	unpushedTags := m.unpushedLocalTags()
	// Branch work is whatever the push plan would update: the plan the
	// preview was computed from, and the only thing confirming it sends.
	hasBranchWork := len(p.Plan.Refs) > 0
	hasUnpushedTags := len(unpushedTags) > 0
	// When the branch itself has no outgoing commits but unpushed tags exist,
	// default to pushing tags so the user can ship their tags in one click.
	includeTags := pp.includeTags || (!hasBranchWork && hasUnpushedTags)
	nothingToPush := !pp.loading && pp.err == "" && !hasBranchWork && !hasUnpushedTags
	// A preview of another session's repository is never confirmed here.
	foreign := pp.sessionID != s.ID
	confirmDisabled := m.gitTree.busy || pp.loading || pp.err != "" || foreign || nothingToPush || (!hasBranchWork && !includeTags)

	confirmLabel := locales.GitTreePushConfirm()
	if hasUnpushedTags && includeTags {
		if hasBranchWork {
			confirmLabel = locales.GitTreePushConfirmWithTags()
		} else {
			confirmLabel = locales.GitTreeTagPushAll()
		}
	}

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
			if action.Button(c, confirmLabel, action.ButtonProps{
				Variant: action.Primary,
				Size:    theme.Small,
			}).Disabled(confirmDisabled).Shrink(0).Clicked() {
				// Exactly what the card shows goes: the previewed plan of
				// the previewed session, and the tags listed here, each as
				// the object listed, to the remote listed.
				sid, plan := pp.sessionID, p.Plan
				pushBranch := hasBranchWork
				pushTags := hasUnpushedTags && includeTags
				var tagRefs []gitx.TagRef
				if pushTags {
					tagRefs = m.tagRefs(unpushedTags)
				}
				m.gitTree.pushPreview = gitPushPreviewState{}
				msg := locales.GitTreePushed()
				if !pushBranch && pushTags {
					msg = locales.GitTreeTagPushedAll()
				}
				m.runGitTagOp(sid, msg, func() error {
					if pushBranch {
						if err := m.core.PushGit(sid, plan); err != nil {
							return err
						}
					}
					if pushTags {
						return m.core.PushTags(sid, tagRefs)
					}
					return nil
				})
			}
			if action.ActionIcon(c, lucide.X(), small(locales.QuitCancel())).Clicked() {
				m.gitTree.pushPreview = gitPushPreviewState{}
			}
		})

		// Unpushed local tags strip (with opt-in toggle to push tags alongside branch).
		if !pp.loading && pp.err == "" && hasUnpushedTags {
			ui.Row(c).Padding(6, 8).Gap(6).AlignItems(ui.Center).Wrap().Radius(tk.BorderRadiusSM).
				Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
				ui.Icon(c, lucide.Tag()).FontSize(12).TextColor(tk.WarningText).Shrink(0)
				ui.Text(c, locales.GitTreePushPreviewTags()+":").FontSize(11).FontWeight(600).TextColor(tk.TextSecondary).Shrink(0)
				for _, t := range unpushedTags {
					display.Tag(c.Key(gitTagKey("preview:"+t.Name)), t.Name, display.TagProps{
						Size:  theme.Small,
						Color: display.TagWarning,
					}).Shrink(0)
				}
				ui.Spacer(c)
				if hasBranchWork {
					toggle := ui.ButtonBase(c).Label(locales.GitTreePushIncludeTags(strconv.Itoa(len(unpushedTags)))).
						Row().Gap(5).Padding(2, 8).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer).Shrink(0)
					if includeTags {
						toggle.Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder)
					} else {
						toggle.Background(tk.BgElevated).Border(1, tk.BorderSecondary)
					}
					toggle.Children(func() {
						if includeTags {
							ui.Icon(c, lucide.Check()).FontSize(11).TextColor(tk.Primary).Shrink(0)
						}
						col := tk.TextSecondary
						if includeTags {
							col = tk.Primary
						}
						ui.Text(c, locales.GitTreePushIncludeTags(strconv.Itoa(len(unpushedTags)))).
							FontSize(11).FontWeight(500).TextColor(col).SingleLine()
					})
					if toggle.Clicked() {
						m.gitTree.pushPreview.includeTags = !m.gitTree.pushPreview.includeTags
					}
				}
			})
		}

		// Other refs the push plan updates besides the branch (a matching
		// push or remote.<name>.push), listed so the confirmation covers
		// everything that goes.
		if !pp.loading && pp.err == "" {
			for _, r := range p.Plan.Refs {
				if r.Src == "refs/heads/"+p.Plan.Branch {
					continue
				}
				ui.Text(c, r.Src+" → "+p.Plan.Remote+" "+r.Dst).Font("monospace").FontSize(11).
					TextColor(tk.TextSecondary).SingleLine().Selectable()
			}
		}

		// Body: loading / error / empty / two-column commits + files list.
		switch {
		case pp.loading:
			ui.Text(c, locales.GitTreePushPreviewLoading()).FontSize(12).TextColor(tk.TextDescription)
		case pp.err != "":
			ui.Text(c, pp.err).FontSize(12).TextColor(tk.ErrorText).Selectable()
		case len(p.Commits) == 0 && len(p.Files) == 0:
			if !hasUnpushedTags {
				ui.Text(c, locales.GitTreePushPreviewEmpty()).FontSize(12).TextColor(tk.TextDescription)
			}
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

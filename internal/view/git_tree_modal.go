package view

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

const (
	gitTreeModalWidth   = 1040
	gitTreeModalHeight  = 580
	gitTreeLeftWidth    = 320
	maxCommitPatchLines = 400
)

type (
	gitBranchKey   string
	gitWorktreeKey string
	gitCommitKey   string
)

type gitTreeState struct {
	open           bool
	sessionID      string
	loading        bool
	busy           bool
	notRepo        bool
	problem        string
	tree           gitx.GitTree
	query          string
	newBranch      string
	selectedCommit string
	detailLoading  bool
	detail         *gitx.CommitDetail
}

func liveBranchOf(s agent.Snapshot, res changes.Result) (branch string, ahead, behind int) {
	if res.State == changes.Ready && res.Changes.Branch != "" {
		return res.Changes.Branch, res.Changes.Ahead, res.Changes.Behind
	}
	return s.Branch, 0, 0
}

func (m *Model) liveBranchInfo(s agent.Snapshot) (branch string, ahead, behind int) {
	if m.core == nil {
		return s.Branch, 0, 0
	}
	return liveBranchOf(s, m.core.Changes(s))
}

// OpenGitTree opens the lazygit-style Git Branches, Worktrees & Commit Graph
// modal for the selected session.
func (m *Model) OpenGitTree() {
	s, ok := m.Selected()
	if !ok {
		return
	}
	m.gitTree = gitTreeState{
		open:      true,
		sessionID: s.ID,
		loading:   true,
	}
	m.reloadGitTree(s.ID)
}

func (m *Model) reloadGitTree(sessionID string) {
	m.gitTree.loading = true
	m.gitTree.problem = ""
	apply := func(tree gitx.GitTree, err error) {
		if !m.gitTree.open || m.gitTree.sessionID != sessionID {
			return
		}
		m.gitTree.loading = false
		if err != nil {
			if errors.Is(err, gitx.ErrNotRepo) {
				m.gitTree.notRepo = true
				return
			}
			m.gitTree.problem = err.Error()
			return
		}
		m.gitTree.notRepo = false
		m.gitTree.tree = tree
		// Auto-select the first commit row for immediate lazygit-style preview.
		if m.gitTree.selectedCommit == "" {
			for _, row := range tree.Graph {
				if row.Hash != "" {
					m.selectGitCommit(sessionID, row.Hash)
					break
				}
			}
		}
	}
	if m.post == nil {
		tree, err := m.core.LoadGitTree(sessionID)
		apply(tree, err)
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		tree, err := core.LoadGitTree(sessionID)
		post(func() { apply(tree, err) })
	})
}

func (m *Model) selectGitCommit(sessionID, hash string) {
	if hash == "" {
		return
	}
	m.gitTree.selectedCommit = hash
	m.gitTree.detailLoading = true
	m.gitTree.detail = nil
	apply := func(d gitx.CommitDetail, err error) {
		if !m.gitTree.open || m.gitTree.sessionID != sessionID || m.gitTree.selectedCommit != hash {
			return
		}
		m.gitTree.detailLoading = false
		if err != nil {
			slog.Warn("loading commit detail failed", "hash", hash, "error", err)
			return
		}
		m.gitTree.detail = &d
	}
	if m.post == nil {
		d, err := m.core.CommitDetail(sessionID, hash)
		apply(d, err)
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		d, err := core.CommitDetail(sessionID, hash)
		post(func() { apply(d, err) })
	})
}

func (m *Model) runGitBranchOp(sessionID, successMsg string, op func() error) {
	if m.gitTree.busy {
		return
	}
	m.gitTree.busy = true
	m.gitTree.problem = ""
	finish := func(err error) {
		m.gitTree.busy = false
		if err != nil {
			slog.Warn("git branch operation failed", "error", err)
			m.gitTree.problem = err.Error()
			m.toast(feedback.ToastProps{Title: locales.GitTreeActionFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		m.gitTree.selectedCommit = ""
		m.gitTree.detail = nil
		m.toast(feedback.ToastProps{Title: successMsg, Type: feedback.ToastSuccess})
		if s, ok := m.session(sessionID); ok {
			m.core.RefreshChanges(s)
		}
		m.reloadGitTree(sessionID)
	}
	if m.post == nil {
		finish(op())
		return
	}
	post := m.post
	m.background(func() {
		err := op()
		post(func() { finish(err) })
	})
}

func (m *Model) gitTreeModal(c *ui.Context, tk *theme.Tokens) {
	if !m.gitTree.open {
		return
	}
	s, ok := m.Selected()
	if !ok {
		m.gitTree.open = false
		return
	}
	title := locales.GitTreeTitle()
	if m.gitTree.tree.Branch != "" {
		title += " · " + m.gitTree.tree.Branch
	}
	feedback.Modal(c, &m.gitTree.open, feedback.ModalProps{
		Title:    title,
		Width:    gitTreeModalWidth,
		NoFooter: true,
	}, func() {
		if m.gitTree.notRepo {
			ui.Text(c, locales.GitTreeNotRepo()).TextColor(tk.TextDescription)
			return
		}
		if m.gitTree.loading && len(m.gitTree.tree.Branches) == 0 && len(m.gitTree.tree.Graph) == 0 {
			ui.Text(c, locales.GitTreeLoading()).TextColor(tk.TextDescription)
			return
		}
		ui.Column(c).Height(gitTreeModalHeight).Gap(10).Children(func() {
			if m.gitTree.problem != "" {
				ui.Row(c).Padding(6, 10).Gap(8).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).
					Background(tk.ErrorBg).Border(1, tk.ErrorBorder).Children(func() {
					ui.Text(c, m.gitTree.problem).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.ErrorText)
					if action.ActionIcon(c, lucide.X(), small(locales.QuitCancel())).Clicked() {
						m.gitTree.problem = ""
					}
				})
			}
			ui.Row(c).Grow(1).Basis(0).MinHeight(0).Gap(12).AlignItems(ui.Stretch).Children(func() {
				m.gitTreeLeftColumn(c, tk, s)
				m.gitTreeRightColumn(c, tk, s)
			})
		})
	})
}

func (m *Model) gitTreeLeftColumn(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	ui.Column(c).Width(gitTreeLeftWidth).Shrink(0).Gap(10).Children(func() {
		// Create new branch bar.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				field.Input(c, &m.gitTree.newBranch, field.InputProps{
					Placeholder: locales.GitTreeNewBranch(),
					Size:        theme.Small,
					Variant:     field.InputFilled,
				}).Label(locales.GitTreeNewBranch())
			})
			name := strings.TrimSpace(m.gitTree.newBranch)
			canCreate := name != "" && !m.gitTree.busy
			if action.Button(c, locales.GitTreeCreateBranch(), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Disabled(!canCreate).Clicked() {
				m.gitTree.newBranch = ""
				m.runGitBranchOp(s.ID, locales.GitTreeCreated(name), func() error {
					return m.core.CreateBranch(s.ID, name)
				})
			}
		})

		// Local branches card.
		ui.Column(c).Grow(1).Basis(0).MinHeight(0).Padding(8).Gap(6).
			Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.GitTreeBranches()).Grow(1).FontSize(12).FontWeight(600).TextColor(tk.Text)
				ui.Text(c, strconv.Itoa(len(m.gitTree.tree.Branches))).FontSize(11).TextColor(tk.TextDescription)
			})
			field.Input(c, &m.gitTree.query, field.InputProps{
				Placeholder: locales.GitTreeSearch(),
				Size:        theme.Small,
				Variant:     field.InputFilled,
			}).Label(locales.GitTreeSearch())

			q := strings.ToLower(strings.TrimSpace(m.gitTree.query))
			curBranch := m.gitTree.tree.Branch
			ui.Scroll(c).Grow(1).Basis(0).Gap(2).Children(func() {
				for _, b := range m.gitTree.tree.Branches {
					if q != "" && !strings.Contains(strings.ToLower(b.Name), q) && !strings.Contains(strings.ToLower(b.Subject), q) {
						continue
					}
					m.gitBranchRow(c, tk, s.ID, curBranch, b)
				}
			})
		})

		// Worktrees card (when repo has worktrees).
		if len(m.gitTree.tree.Worktrees) > 0 {
			ui.Column(c).MaxHeight(150).Shrink(0).Padding(8).Gap(4).
				Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.GitTreeWorktrees()).Grow(1).FontSize(12).FontWeight(600).TextColor(tk.Text)
					ui.Text(c, strconv.Itoa(len(m.gitTree.tree.Worktrees))).FontSize(11).TextColor(tk.TextDescription)
				})
				ui.Scroll(c).Grow(1).Basis(0).Gap(4).Children(func() {
					for _, wt := range m.gitTree.tree.Worktrees {
						m.gitWorktreeRow(c, tk, wt)
					}
				})
			})
		}
	})
}

func (m *Model) gitBranchRow(c *ui.Context, tk *theme.Tokens, sessionID, curBranch string, b gitx.BranchInfo) {
	ui.Row(c.Key(gitBranchKey(b.Name))).Padding(5, 6).Gap(6).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Children(func() {
		row := ui.ButtonBase(c).Label(locales.GitTreeSwitch() + " " + b.Name).Row().Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		if b.Current {
			row.Background(tk.FillSecondary).Padding(3, 6).Radius(tk.BorderRadiusSM)
		} else if row.Hovered() {
			row.Background(tk.FillTertiary).Padding(3, 6).Radius(tk.BorderRadiusSM)
		} else {
			row.Padding(3, 6)
		}
		row.Children(func() {
			iconColor := tk.TextDescription
			if b.Current {
				iconColor = tk.Primary
			}
			ui.Icon(c, lucide.GitBranch()).FontSize(12).TextColor(iconColor).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					nameText := ui.Text(c, b.Name).Font("monospace").FontSize(12).TextColor(tk.Text).SingleLine().Shrink(1).MinWidth(0)
					if b.Current {
						nameText.FontWeight(600)
					}
					if b.Current {
						display.Tag(c, locales.GitTreeCurrent(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
					} else if b.WorktreePath != "" {
						display.Tag(c, "wt", display.TagProps{Size: theme.Small}).Shrink(0)
					}
					if b.Ahead > 0 {
						ui.Text(c, "↑"+strconv.Itoa(b.Ahead)).Font("monospace").FontSize(10).TextColor(tk.SuccessText).Shrink(0)
					}
					if b.Behind > 0 {
						ui.Text(c, "↓"+strconv.Itoa(b.Behind)).Font("monospace").FontSize(10).TextColor(tk.WarningText).Shrink(0)
					}
				})
				if b.RelDate != "" || b.Subject != "" {
					sub := b.RelDate
					if b.Subject != "" {
						if sub != "" {
							sub += " · "
						}
						sub += b.Subject
					}
					ui.Text(c, sub).FontSize(10).TextColor(tk.TextDescription).SingleLine()
				}
			})
		})
		if row.Clicked() && !b.Current && b.WorktreePath == "" && !m.gitTree.busy {
			branch := b.Name
			m.runGitBranchOp(sessionID, locales.GitTreeSwitched(branch), func() error {
				return m.core.SwitchBranch(sessionID, branch)
			})
		}
		if !b.Current {
			if curBranch != "" {
				if action.ActionIcon(c, lucide.GitMerge(), small(locales.GitTreeMerge(curBranch))).
					Label(locales.GitTreeMerge(curBranch) + " " + b.Name).Disabled(m.gitTree.busy).Clicked() {
					branch := b.Name
					m.runGitBranchOp(sessionID, locales.GitTreeMerged(branch, curBranch), func() error {
						return m.core.MergeBranch(sessionID, branch)
					})
				}
			}
			if b.WorktreePath == "" {
				if action.ActionIcon(c, lucide.Trash2(), small(locales.GitTreeDelete(b.Name))).
					Label(locales.GitTreeDelete(b.Name)).Disabled(m.gitTree.busy).Clicked() {
					branch := b.Name
					m.runGitBranchOp(sessionID, locales.GitTreeDeleted(branch), func() error {
						return m.core.DeleteBranch(sessionID, branch)
					})
				}
			}
		}
	})
}

func (m *Model) gitWorktreeRow(c *ui.Context, tk *theme.Tokens, wt gitx.RepoWorktree) {
	ui.Row(c.Key(gitWorktreeKey(wt.Path))).Padding(4, 6).Gap(6).AlignItems(ui.Center).
		Radius(tk.BorderRadiusSM).Background(tk.BgElevated).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				label := wt.Branch
				if label == "" {
					label = wt.Head
				}
				ui.Text(c, label).Font("monospace").FontSize(11).FontWeight(500).TextColor(tk.Text).SingleLine()
				if wt.Current {
					display.Tag(c, locales.GitTreeCurrent(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
				}
			})
			ui.Text(c, filepath.Base(wt.Path)).Font("monospace").FontSize(10).TextColor(tk.TextDescription).SingleLine()
		})
		if action.ActionIcon(c, lucide.FolderOpen(), small(locales.RevealFolder())).Clicked() {
			m.reveal(wt.Path)
		}
		ed := m.activeEditor()
		if action.ActionIcon(c, lucide.CodeXml(), small(locales.OpenInEditor(ed.Name))).Clicked() {
			m.launchEditor(wt.Path)
		}
	})
}

func (m *Model) gitTreeRightColumn(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	ui.Column(c).Grow(1).MinWidth(0).Gap(10).Children(func() {
		// Top half: Commit Graph (lazygit Commits panel).
		ui.Column(c).Grow(1).Basis(0).MinHeight(0).Padding(8).Gap(6).
			Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.GitTreeCommits()).Grow(1).FontSize(12).FontWeight(600).TextColor(tk.Text)
				if m.gitTree.tree.Branch != "" {
					m.copyButton(c, "git-branch:"+s.ID+":"+m.gitTree.tree.Branch, m.gitTree.tree.Branch)
				}
				if action.ActionIcon(c, lucide.RefreshCw(), small(locales.ChangesRefresh())).Disabled(m.gitTree.loading).Clicked() {
					m.reloadGitTree(s.ID)
				}
			})
			ui.Scroll(c).Grow(1).Basis(0).Gap(1).Children(func() {
				for i, row := range m.gitTree.tree.Graph {
					m.gitGraphRow(c, tk, s.ID, i, row)
				}
			})
		})

		// Bottom half: Selected Commit Inspector (lazygit Main Diff panel).
		ui.Column(c).Grow(1).Basis(0).MinHeight(0).Padding(8).Gap(6).
			Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
			m.gitCommitInspector(c, tk, s)
		})
	})
}

func (m *Model) gitGraphRow(c *ui.Context, tk *theme.Tokens, sessionID string, idx int, row gitx.GraphRow) {
	if row.Hash == "" {
		ui.Text(c.Key(gitCommitKey("g:"+strconv.Itoa(idx))), row.Graph).
			Font("monospace").FontSize(12).TextColor(tk.Primary).SingleLine().Padding(0, 6)
		return
	}
	selected := row.Hash == m.gitTree.selectedCommit
	btn := ui.ButtonBase(c.Key(gitCommitKey(row.Hash))).Label(row.Hash + " " + row.Subject).
		Row().Padding(3, 6).Gap(6).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if selected {
		btn.Background(tk.FillSecondary)
	} else if btn.Hovered() {
		btn.Background(tk.FillTertiary)
	}
	btn.Children(func() {
		ui.Text(c, row.Graph).Font("monospace").FontSize(12).TextColor(tk.Primary).SingleLine().Shrink(0)
		ui.Text(c, row.Hash).Font("monospace").FontSize(11).TextColor(tk.WarningText).SingleLine().Shrink(0)
		for _, r := range row.Refs {
			var color display.TagColor
			if strings.HasPrefix(r, "HEAD") {
				color = display.TagSuccess
			} else if strings.HasPrefix(r, "tag:") {
				color = display.TagWarning
			}
			display.Tag(c, r, display.TagProps{Size: theme.Small, Color: color}).Shrink(0)
		}
		ui.Text(c, row.Subject).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.Text).SingleLine()
		ui.Text(c, row.RelDate).FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
	})
	if btn.Clicked() {
		m.selectGitCommit(sessionID, row.Hash)
	}
}

func (m *Model) gitCommitInspector(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if m.gitTree.detailLoading {
		ui.Text(c, locales.GitTreeLoading()).FontSize(12).TextColor(tk.TextDescription)
		return
	}
	d := m.gitTree.detail
	if d == nil {
		ui.Text(c, locales.GitTreeSelectCommit()).FontSize(12).TextColor(tk.TextDescription)
		return
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, d.Hash).Font("monospace").FontSize(12).FontWeight(600).TextColor(tk.WarningText).Shrink(0)
		ui.Text(c, d.Subject).Grow(1).MinWidth(0).FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
		m.copyButton(c, "commit-sha:"+d.Hash, d.Hash)
		if action.Button(c, locales.GitTreeAskAgent(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
			draft := m.draft(s.ID)
			*draft = fmt.Sprintf("Inspect commit `%s` (%s) and explain the key changes and any potential issues.", d.Hash, d.Subject)
			m.gitTree.open = false
			m.focusComposer = true
		}
	})
	if d.Author != "" || d.Date != "" {
		ui.Text(c, strings.TrimSpace(d.Author+" · "+d.Date)).FontSize(11).TextColor(tk.TextDescription).SingleLine()
	}
	ui.Scroll(c).Grow(1).Basis(0).Padding(6, 8).Gap(1).Radius(tk.BorderRadiusSM).Background(tk.BgElevated).Children(func() {
		if d.Body != "" {
			ui.Text(c, d.Body).FontSize(12).TextColor(tk.TextSecondary).Selectable()
		}
		if d.Stat != "" {
			ui.Text(c, d.Stat).Font("monospace").FontSize(11).TextColor(tk.TextDescription).Selectable()
		}
		lines := strings.Split(d.Patch, "\n")
		more := 0
		if len(lines) > maxCommitPatchLines {
			more = len(lines) - maxCommitPatchLines
			lines = lines[:maxCommitPatchLines]
		}
		for _, l := range lines {
			if l == "" {
				continue
			}
			color := tk.TextSecondary
			switch {
			case strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++"):
				color = tk.SuccessText
			case strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---"):
				color = tk.ErrorText
			case strings.HasPrefix(l, "@@") || strings.HasPrefix(l, "diff --git"):
				color = tk.TextDescription
			}
			ui.Text(c, l).Font("monospace").FontSize(11).TextColor(color).Selectable()
		}
		if more > 0 {
			ui.Text(c, locales.ChangesMore(strconv.Itoa(more))).FontSize(11).TextColor(tk.TextDescription)
		}
	})
}

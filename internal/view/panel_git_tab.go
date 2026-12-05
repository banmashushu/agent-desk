package view

import (
	"errors"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

const (
	panelGitMaxBranches = 8
	panelGitMaxCommits  = 30
)

type panelGitKey string

// panelGitState caches the compact branch & commit graph shown directly inside
// the right inspector's Branch tab without interfering with the full Git Tree modal.
type panelGitState struct {
	sessionID string
	cwd       string
	loading   bool
	busy      bool
	loaded    bool
	notRepo   bool
	err       string
	tree      gitx.GitTree
}

func (m *Model) ensurePanelGit(s agent.Snapshot) {
	if s.ID == "" || s.Cwd == "" {
		return
	}
	if m.panelGit.sessionID == s.ID && m.panelGit.cwd == s.Cwd && (m.panelGit.loaded || m.panelGit.loading) {
		return
	}
	m.reloadPanelGit(s.ID, s.Cwd)
}

func (m *Model) reloadPanelGit(sessionID, cwd string) {
	m.panelGit = panelGitState{
		sessionID: sessionID,
		cwd:       cwd,
		loading:   true,
	}
	apply := func(tree gitx.GitTree, err error) {
		if m.panelGit.sessionID != sessionID || m.panelGit.cwd != cwd {
			return
		}
		m.panelGit.loading = false
		m.panelGit.loaded = true
		if err != nil {
			if errors.Is(err, gitx.ErrNotRepo) {
				m.panelGit.notRepo = true
				return
			}
			m.panelGit.err = err.Error()
			return
		}
		m.panelGit.notRepo = false
		m.panelGit.err = ""
		m.panelGit.tree = tree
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

func (m *Model) runPanelGitOp(s agent.Snapshot, okToast string, op func() error) {
	if m.panelGit.busy {
		return
	}
	m.panelGit.busy = true
	finish := func(err error) {
		m.panelGit.busy = false
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.GitTreeActionFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		if okToast != "" {
			m.toast(feedback.ToastProps{Title: okToast, Type: feedback.ToastSuccess})
		}
		m.core.RefreshChanges(s)
		m.reloadPanelGit(s.ID, s.Cwd)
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

// panelBranchSection renders the embedded Branch & Commit Graph view inside
// the right inspector panel, with quick Fetch/Pull/Push actions, local branch
// switcher, compact live commit graph, and 1-click jump to the full Git Tree modal.
func (m *Model) panelBranchSection(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if s.ID == "" || s.Cwd == "" {
		panelSection(c, tk, locales.PanelTabBranch(), locales.GitTreeNotRepo())
		return
	}
	m.ensurePanelGit(s)

	if m.panelGit.notRepo {
		panelSection(c, tk, locales.PanelTabBranch(), locales.GitTreeNotRepo())
		return
	}
	if m.panelGit.loading && !m.panelGit.loaded {
		panelSection(c, tk, locales.PanelTabBranch(), locales.GitTreeLoading())
		return
	}
	if m.panelGit.err != "" {
		panelSection(c, tk, locales.PanelTabBranch(), m.panelGit.err)
		return
	}

	tree := m.panelGit.tree
	branch, ahead, behind := m.liveBranchInfo(s)
	if tree.Branch != "" {
		branch = tree.Branch
	}

	ui.Column(c).Padding(10).Gap(10).Children(func() {
		// Current branch header + quick Fetch / Pull / Push / Full Graph toolbar.
		ui.Column(c).Padding(10).Gap(8).Radius(tk.BorderRadius).
			Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, lucide.GitBranch()).FontSize(13).TextColor(tk.Primary).Shrink(0)
				ui.Text(c, branch).Grow(1).MinWidth(0).Font("monospace").FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
				if ahead > 0 {
					ui.Text(c, "↑"+strconv.Itoa(ahead)).Font("monospace").FontSize(11).TextColor(tk.SuccessText).Shrink(0)
				}
				if behind > 0 {
					ui.Text(c, "↓"+strconv.Itoa(behind)).Font("monospace").FontSize(11).TextColor(tk.WarningText).Shrink(0)
				}
			})
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				if action.ActionIcon(c.Key(panelGitKey("fetch")), lucide.CloudDownload(), small(locales.GitTreeFetch())).
					Label(locales.GitTreeFetch()).Disabled(m.panelGit.busy).Clicked() {
					m.runPanelGitOp(s, locales.GitTreeFetched(), func() error { return m.core.FetchGit(s.ID) })
				}
				if action.ActionIcon(c.Key(panelGitKey("pull")), lucide.ArrowDown(), small(locales.GitTreePull())).
					Label(locales.GitTreePull()).Disabled(m.panelGit.busy).Clicked() {
					m.runPanelGitOp(s, locales.GitTreePulled(), func() error { return m.core.PullGit(s.ID) })
				}
				if action.ActionIcon(c.Key(panelGitKey("push")), lucide.ArrowUp(), small(locales.GitTreePush())).
					Label(locales.GitTreePush()).Disabled(m.panelGit.busy).Clicked() {
					m.OpenGitTree()
					m.openPushPreview(s.ID)
				}
				if action.ActionIcon(c.Key(panelGitKey("refresh")), lucide.RefreshCw(), small(locales.ChangesRefresh())).
					Label(locales.ChangesRefresh()).Disabled(m.panelGit.loading).Clicked() {
					m.reloadPanelGit(s.ID, s.Cwd)
				}
				ui.Spacer(c)
				if action.Button(c.Key(panelGitKey("full-graph")), locales.PanelBranchFullGraph(), action.ButtonProps{
					Size: theme.Small, Variant: action.Text,
				}).Shrink(0).Clicked() {
					m.OpenGitTree()
				}
			})
		})

		// Local branches quick list.
		if len(tree.Branches) > 0 {
			ui.Column(c).Gap(4).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.GitTreeBranches()).Grow(1).FontSize(11).FontWeight(600).TextColor(tk.TextSecondary)
					ui.Text(c, strconv.Itoa(len(tree.Branches))).FontSize(11).TextColor(tk.TextTertiary)
				})
				limit := min(len(tree.Branches), panelGitMaxBranches)
				for _, b := range tree.Branches[:limit] {
					btn := ui.ButtonBase(c.Key(panelGitKey("br:"+b.Name))).Label(locales.GitTreeSwitch()+" "+b.Name).
						Row().FillWidth().Padding(4, 6).Gap(6).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
					if b.Current {
						btn.Background(tk.FillSecondary)
					} else if btn.Hovered() {
						btn.Background(tk.FillQuaternary)
					}
					btn.Children(func() {
						col := tk.TextDescription
						if b.Current {
							col = tk.Primary
						}
						ui.Icon(c, lucide.GitBranch()).FontSize(11).TextColor(col).Shrink(0)
						t := ui.Text(c, b.Name).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.Text).SingleLine()
						if b.Current {
							t.FontWeight(600)
						}
						if b.Ahead > 0 {
							ui.Text(c, "↑"+strconv.Itoa(b.Ahead)).Font("monospace").FontSize(10).TextColor(tk.SuccessText).Shrink(0)
						}
						if b.Behind > 0 {
							ui.Text(c, "↓"+strconv.Itoa(b.Behind)).Font("monospace").FontSize(10).TextColor(tk.WarningText).Shrink(0)
						}
					})
					if btn.Clicked() && !b.Current && b.WorktreePath == "" && !m.panelGit.busy {
						target := b.Name
						m.runPanelGitOp(s, locales.GitTreeSwitched(target), func() error {
							return m.core.SwitchBranch(s.ID, target)
						})
					}
				}
			})
		}

		// Recent commits compact graph (clicking opens full Git Tree focused on that commit).
		if len(tree.Graph) > 0 {
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, locales.PanelBranchRecentCommits()).FontSize(11).FontWeight(600).TextColor(tk.TextSecondary)
				shown := 0
				for i, row := range tree.Graph {
					if shown >= panelGitMaxCommits {
						break
					}
					if row.Hash == "" {
						ui.Text(c.Key(panelGitKey("g:"+strconv.Itoa(i))), row.Graph).
							Font("monospace").FontSize(11).TextColor(tk.Primary).SingleLine().Padding(0, 4)
						continue
					}
					shown++
					btn := ui.ButtonBase(c.Key(panelGitKey("c:"+row.Hash))).Label(row.Hash+" "+row.Subject).
						Row().FillWidth().Padding(3, 4).Gap(5).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
					if btn.Hovered() {
						btn.Background(tk.FillQuaternary)
					}
					btn.Children(func() {
						ui.Text(c, row.Graph).Font("monospace").FontSize(11).TextColor(tk.Primary).SingleLine().Shrink(0)
						ui.Text(c, row.Hash).Font("monospace").FontSize(10).TextColor(tk.WarningText).SingleLine().Shrink(0)
						for _, r := range row.Refs {
							var col display.TagColor
							if strings.HasPrefix(r, "HEAD") {
								col = display.TagSuccess
							} else if strings.HasPrefix(r, "tag:") {
								col = display.TagWarning
							}
							display.Tag(c, r, display.TagProps{Size: theme.Small, Color: col}).Shrink(0)
						}
						ui.Text(c, row.Subject).Grow(1).MinWidth(0).FontSize(11).TextColor(tk.Text).SingleLine()
						if row.RelDate != "" {
							ui.Text(c, row.RelDate).FontSize(10).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
						}
					})
					if btn.Clicked() {
						hash := row.Hash
						m.OpenGitTree()
						m.selectGitCommit(s.ID, hash)
					}
				}
			})
		}
	})
}

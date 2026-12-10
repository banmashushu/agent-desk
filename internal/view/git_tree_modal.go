package view

import (
	"errors"
	"fmt"
	"log/slog"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

const (
	gitTreeModalWidth      = 1240
	gitTreeModalHeight     = 610
	gitTreeLeftWidth       = 305
	maxCommitPatchLines    = 500
	commitSplitGutterWidth = 36
	gitAutoFetchInitial    = 200 * time.Millisecond
	gitAutoFetchInterval   = 45 * time.Second
	// gitTreeMaxLeftShare caps the branches column's share of the modal so
	// the commit graph and diff keep most of a narrow modal.
	gitTreeMaxLeftShare = 0.4
	// gitTreeChromeWidth is the modal's padding, the split divider and the
	// inspector's padding and borders: the modal width the inspector loses.
	gitTreeChromeWidth = 80
	// The inspector's changed-files sidebar takes this share of it, within
	// these bounds; the side-by-side diff needs minSplitDiffWidth, below
	// which the diff is shown unified.
	commitFilesShare    = 0.28
	commitFilesMinWidth = 120
	commitFilesMaxWidth = 220
	minSplitDiffWidth   = 440
)

type (
	gitBranchKey     string
	gitWorktreeKey   string
	gitStashKey      string
	gitCommitKey     string
	gitCommitFileKey string
)

type gitDangerConfirm struct {
	kind   string // "hard-reset" or "force-delete"
	target string // commit SHA or branch name
}

// gitPushPreviewState is the push preview open in the Git Tree: of
// sessionID's repository, with data.Plan pinning what confirming it sends.
type gitPushPreviewState struct {
	open        bool
	loading     bool
	err         string
	sessionID   string
	data        gitx.PushPreview
	includeTags bool
}

// gitTagDeleteConfirm is a tag deletion awaiting confirmation, bound to
// the session, the remote and the objects shown in the dialog: remote is
// the remote tag (Remote, Name, Object on that remote) and local, when
// deleteBoth, the local tag as listed.
type gitTagDeleteConfirm struct {
	open       bool
	sessionID  string
	tag        string
	deleteBoth bool
	remote     gitx.TagRef
	local      gitx.TagRef
}

type gitTreeState struct {
	open             bool
	sessionID        string
	loading          bool
	busy             bool
	autoFetching     bool
	lastFetchedAt    time.Time
	autoFetchStop    chan struct{}
	notRepo          bool
	problem          string
	dirtyBranch      string // non-empty when SwitchBranch hit ErrDirtyCheckout
	conflictKind     string // "pop", "merge", "rebase", "cherry-pick", "revert"
	conflictTarget   string
	danger           gitDangerConfirm
	tagDeleteConfirm gitTagDeleteConfirm
	pushPreview      gitPushPreviewState
	tree             gitx.GitTree
	remoteName       string
	remoteTags       map[string]gitx.RemoteTag
	remoteTagsLoaded bool
	remoteTagsGen    int // bumped when the listed remote tags stop applying
	newTagOpen       bool
	newTagName       string
	newTagMsg        string
	newTagTarget     string
	newTagSubject    string
	newTagPush       bool
	tagQuery         string
	query            string
	newBranch        string
	branchBase       string // optional start point (branch or commit SHA) for new branch
	selectedCommit   string
	selectedFile     string
	fileQuery        string
	detailLoading    bool
	detail           *gitx.CommitDetail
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

// OpenGitTree opens the lazygit-style Git Branches, Worktrees, Stashes &
// Commit Graph modal for the selected session.
func (m *Model) OpenGitTree() {
	s, ok := m.Selected()
	if !ok {
		return
	}
	m.stopGitAutoFetch()
	m.gitTree = gitTreeState{
		open:      true,
		sessionID: s.ID,
		loading:   true,
	}
	m.reloadGitTree(s.ID)
	m.startGitAutoFetch(s.ID)
}

func (m *Model) stopGitAutoFetch() {
	if ch := m.gitTree.autoFetchStop; ch != nil {
		close(ch)
		m.gitTree.autoFetchStop = nil
	}
	m.gitTree.autoFetching = false
}

// startGitAutoFetch runs a silent background fetch shortly after opening the
// Git Tree modal and periodically thereafter while open so remote branch
// updates (↓N) appear live without blocking initial render.
func (m *Model) startGitAutoFetch(sessionID string) {
	// Skip timer goroutine in headless/synchronous tests that do not attach a relay.
	if !m.relay.isFollowed() {
		return
	}
	stop := make(chan struct{})
	m.gitTree.autoFetchStop = stop
	go func() {
		timer := time.NewTimer(gitAutoFetchInitial)
		defer timer.Stop()
		for {
			select {
			case <-stop:
				return
			case <-timer.C:
			}
			m.relay.run(func() {
				if !m.gitTree.open || m.gitTree.sessionID != sessionID || m.gitTree.autoFetchStop != stop {
					return
				}
				m.autoFetchOnce(sessionID)
			})
			timer.Reset(gitAutoFetchInterval)
		}
	}()
}

// autoFetchOnce triggers one silent background `git fetch --all --prune` and
// reloads branches/graph + live session branch badges when complete.
func (m *Model) autoFetchOnce(sessionID string) {
	if !m.gitTree.open || m.gitTree.sessionID != sessionID || m.gitTree.autoFetching || m.gitTree.busy || m.gitTree.notRepo {
		return
	}
	m.gitTree.autoFetching = true
	finish := func(err error) {
		if !m.gitTree.open || m.gitTree.sessionID != sessionID {
			return
		}
		m.gitTree.autoFetching = false
		if err != nil {
			slog.Debug("background git auto-fetch failed", "session", sessionID, "error", err)
			return
		}
		nowFn := m.now
		if nowFn == nil {
			nowFn = time.Now
		}
		m.gitTree.lastFetchedAt = nowFn()
		if s, ok := m.session(sessionID); ok {
			m.core.RefreshChanges(s)
		}
		m.reloadGitTree(sessionID)
		m.loadRemoteTags(sessionID)
		if m.gitTree.pushPreview.open && !m.gitTree.pushPreview.loading {
			m.openPushPreview(sessionID)
		}
	}
	if m.post == nil {
		finish(m.core.FetchGit(sessionID))
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		err := core.FetchGit(sessionID)
		post(func() { finish(err) })
	})
}

func (m *Model) openPushPreview(sessionID string) {
	if m.gitTree.busy {
		return
	}
	m.gitTree.pushPreview = gitPushPreviewState{open: true, loading: true, sessionID: sessionID, includeTags: m.gitTree.pushPreview.includeTags}
	m.loadRemoteTags(sessionID)
	apply := func(p gitx.PushPreview, err error) {
		if !m.gitTree.open || m.gitTree.sessionID != sessionID || !m.gitTree.pushPreview.open || m.gitTree.pushPreview.sessionID != sessionID {
			return
		}
		m.gitTree.pushPreview.loading = false
		if err != nil {
			m.gitTree.pushPreview.err = err.Error()
			return
		}
		m.gitTree.pushPreview.err = ""
		m.gitTree.pushPreview.data = p
	}
	if m.post == nil {
		p, err := m.core.PushPreview(sessionID)
		apply(p, err)
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		p, err := core.PushPreview(sessionID)
		post(func() { apply(p, err) })
	})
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
		prevBranch := m.gitTree.tree.Branch
		m.gitTree.tree = tree
		if prevBranch != "" && tree.Branch != prevBranch {
			// The tag remote follows the checked-out branch: what was
			// listed for the old one no longer says where a tag goes.
			m.invalidateRemoteTags()
			m.loadRemoteTags(sessionID)
		}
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
	m.gitTree.selectedFile = ""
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

func (m *Model) switchBranch(sessionID, branch string) {
	if m.gitTree.busy {
		return
	}
	m.gitTree.busy = true
	m.gitTree.problem = ""
	m.gitTree.dirtyBranch = ""
	m.gitTree.conflictKind = ""
	m.gitTree.danger = gitDangerConfirm{}
	m.gitTree.pushPreview = gitPushPreviewState{}
	finish := func(err error) {
		m.gitTree.busy = false
		if errors.Is(err, gitx.ErrDirtyCheckout) {
			m.gitTree.dirtyBranch = branch
			return
		}
		if err != nil {
			slog.Warn("switching branch failed", "branch", branch, "error", err)
			m.gitTree.problem = err.Error()
			m.toast(feedback.ToastProps{Title: locales.GitTreeActionFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		m.gitTree.selectedCommit = ""
		m.gitTree.detail = nil
		m.toast(feedback.ToastProps{Title: locales.GitTreeSwitched(branch), Type: feedback.ToastSuccess})
		if s, ok := m.session(sessionID); ok {
			m.core.RefreshChanges(s)
		}
		m.reloadGitTree(sessionID)
	}
	if m.post == nil {
		finish(m.core.SwitchBranch(sessionID, branch))
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		err := core.SwitchBranch(sessionID, branch)
		post(func() { finish(err) })
	})
}

func (m *Model) smartSwitchBranch(sessionID, branch string, restoreStash bool) {
	if m.gitTree.busy {
		return
	}
	m.gitTree.busy = true
	m.gitTree.problem = ""
	m.gitTree.dirtyBranch = ""
	m.gitTree.conflictKind = ""
	m.gitTree.danger = gitDangerConfirm{}
	m.gitTree.pushPreview = gitPushPreviewState{}
	finish := func(res gitx.SmartSwitchResult, err error) {
		m.gitTree.busy = false
		if err != nil {
			slog.Warn("smart switch branch failed", "branch", branch, "error", err)
			m.gitTree.problem = err.Error()
			m.toast(feedback.ToastProps{Title: locales.GitTreeActionFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		m.gitTree.selectedCommit = ""
		m.gitTree.detail = nil
		if s, ok := m.session(sessionID); ok {
			m.core.RefreshChanges(s)
		}
		if res.PopConflict {
			m.gitTree.conflictKind = "pop"
			m.gitTree.conflictTarget = branch
			m.reloadGitTree(sessionID)
			return
		}
		msg := locales.GitTreeSwitched(branch)
		if res.Stashed && !restoreStash {
			msg = locales.GitTreeStashedSwitched(branch)
		}
		m.toast(feedback.ToastProps{Title: msg, Type: feedback.ToastSuccess})
		m.reloadGitTree(sessionID)
	}
	if m.post == nil {
		res, err := m.core.SmartSwitchBranch(sessionID, branch, restoreStash)
		finish(res, err)
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		res, err := core.SmartSwitchBranch(sessionID, branch, restoreStash)
		post(func() { finish(res, err) })
	})
}

func (m *Model) runConflictCapableOp(sessionID, kind, target, successMsg string, op func() error) {
	if m.gitTree.busy {
		return
	}
	m.gitTree.busy = true
	m.gitTree.problem = ""
	m.gitTree.dirtyBranch = ""
	m.gitTree.conflictKind = ""
	m.gitTree.danger = gitDangerConfirm{}
	m.gitTree.pushPreview = gitPushPreviewState{}
	finish := func(err error) {
		m.gitTree.busy = false
		if errors.Is(err, gitx.ErrMergeConflict) {
			m.gitTree.conflictKind = kind
			m.gitTree.conflictTarget = target
			if s, ok := m.session(sessionID); ok {
				m.core.RefreshChanges(s)
			}
			m.reloadGitTree(sessionID)
			return
		}
		if err != nil {
			slog.Warn("git operation failed", "kind", kind, "target", target, "error", err)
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
		m.toMain(post, func() { finish(err) })
	})
}

func (m *Model) runGitBranchOp(sessionID, successMsg string, op func() error) {
	m.runConflictCapableOp(sessionID, "", "", successMsg, op)
}

func (m *Model) askAgentToResolveGitConflict(sessionID string) {
	var prompt string
	switch m.gitTree.conflictKind {
	case "merge":
		prompt = fmt.Sprintf("Merging branch `%s` produced Git merge conflicts in the working tree. Please inspect `git status` and the conflict markers, resolve the conflicts cleanly while preserving intent from both sides, and verify tests pass.", m.gitTree.conflictTarget)
	case "rebase":
		prompt = fmt.Sprintf("Rebasing onto `%s` hit Git conflicts. Please inspect `git status` and the conflict markers, resolve them cleanly, and continue the rebase.", m.gitTree.conflictTarget)
	case "cherry-pick":
		prompt = fmt.Sprintf("Cherry-picking commit `%s` hit Git conflicts. Please inspect `git status` and the conflict markers, resolve them cleanly, and finish the cherry-pick.", m.gitTree.conflictTarget)
	case "revert":
		prompt = fmt.Sprintf("Reverting commit `%s` hit Git conflicts. Please inspect `git status` and the conflict markers, resolve them cleanly, and finish the revert.", m.gitTree.conflictTarget)
	default:
		prompt = fmt.Sprintf("Smart Checkout switched to branch `%s`, and restoring stashed local changes caused Git conflicts (the original stash is still kept). Please inspect `git status` and conflict markers, resolve the conflicts cleanly, and verify tests pass.", m.gitTree.conflictTarget)
	}
	m.gitTree.open = false
	m.gitTree.conflictKind = ""
	m.gitTree.conflictTarget = ""
	if err := m.core.Send(sessionID, prompt); err != nil {
		slog.Warn("sending conflict resolution prompt failed", "error", err)
		*m.draft(sessionID) = prompt
		m.focusComposer = true
		return
	}
	m.Refresh()
}

func responsiveModalSize(c *ui.Context, fallbackW, fallbackH float32) (w, h float32) {
	winW, winH := c.Size()
	if winW <= 0 {
		w = fallbackW
	} else {
		w = max(float32(680), winW-48)
	}
	if winH <= 0 {
		h = fallbackH
	} else {
		h = max(float32(380), winH-140)
	}
	return w, h
}

func clampF32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (m *Model) gitTreeModal(c *ui.Context, tk *theme.Tokens) {
	// The modal belongs to the session it was opened for: selecting another
	// session meanwhile (from a notification, say) must not point its
	// actions, previews or confirmations at that one.
	s, ok := m.session(m.gitTree.sessionID)
	if !ok || m.gitTree.sessionID == "" {
		closedDialog(c, &m.gitTree.open)
		if m.gitTree.autoFetchStop != nil {
			m.stopGitAutoFetch()
		}
		return
	}
	title := locales.GitTreeTitle()
	if m.gitTree.tree.Branch != "" {
		title += " · " + m.gitTree.tree.Branch
	}
	modalW, modalH := m.gitTreeBox.resolve(c, gitTreeModalWidth, gitTreeModalHeight)
	maxLeftW := modalW * gitTreeMaxLeftShare
	defaultLeftW := min(clampF32(modalW*0.24, 280, 380), maxLeftW)
	if m.gitTreeLeftW <= 0 {
		m.gitTreeLeftW = defaultLeftW
	}
	// A narrow modal caps the branches column without forgetting the width
	// the user chose, which comes back when the modal is wide again.
	cappedLeftW := min(m.gitTreeLeftW, maxLeftW)
	leftW := cappedLeftW
	defaultGraphH := clampF32(modalH*0.35, 180, 340)
	if m.gitTreeGraphH <= 0 {
		m.gitTreeGraphH = defaultGraphH
	}
	subListMaxH := clampF32(modalH*0.16, 92, 160)

	feedback.Modal(c, &m.gitTree.open, feedback.ModalProps{
		Title:    title,
		Width:    modalW,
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
		m.gitTreeBox.resizeChrome(c, tk, modalW, modalH, func() {
			ui.Column(c).Fill().Gap(10).Children(func() {
				m.gitTreeBanners(c, tk, s)
				ui.Split(c, &leftW,
					func() { m.gitTreeLeftColumn(c, tk, s, subListMaxH) },
					func() { m.gitTreeRightColumn(c, tk, s, defaultGraphH, modalW-leftW-gitTreeChromeWidth) },
				).Grow(1).Basis(0).MinHeight(0).SplitReset(defaultLeftW)
				if leftW != cappedLeftW {
					m.gitTreeLeftW = leftW
				}
			})
		})
	})
	if !m.gitTree.open && m.gitTree.autoFetchStop != nil {
		m.stopGitAutoFetch()
	}
}

func (m *Model) gitTreeBanners(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	// Smart Checkout banner when uncommitted changes block branch switching.
	if branch := m.gitTree.dirtyBranch; branch != "" {
		ui.Row(c).Padding(10, 12).Gap(10).AlignItems(ui.Center).Radius(tk.BorderRadius).
			Background(tk.WarningBg).Border(1, tk.WarningBorder).Children(func() {
			ui.Icon(c, lucide.TriangleAlert()).FontSize(16).TextColor(tk.WarningText).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, locales.GitTreeDirtyTitle(branch)).FontSize(13).FontWeight(600).TextColor(tk.Text)
				ui.Text(c, locales.GitTreeDirtyDesc()).FontSize(12).TextColor(tk.TextSecondary)
			})
			if action.Button(c, locales.GitTreeSmartSwitch(), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Disabled(m.gitTree.busy).Shrink(0).Clicked() {
				m.smartSwitchBranch(s.ID, branch, true)
			}
			if action.Button(c, locales.GitTreeStashSwitch(), action.ButtonProps{Size: theme.Small}).Disabled(m.gitTree.busy).Shrink(0).Clicked() {
				m.smartSwitchBranch(s.ID, branch, false)
			}
			if action.ActionIcon(c, lucide.X(), small(locales.QuitCancel())).Clicked() {
				m.gitTree.dirtyBranch = ""
			}
		})
	}

	// Destructive Git action confirmation banner (Reset --hard / Force Delete -D).
	if m.gitTree.danger.kind != "" {
		desc := locales.GitTreeConfirmHardReset(m.gitTree.danger.target)
		if m.gitTree.danger.kind == "force-delete" {
			desc = locales.GitTreeConfirmForceDelete(m.gitTree.danger.target)
		}
		ui.Row(c).Padding(10, 12).Gap(10).AlignItems(ui.Center).Radius(tk.BorderRadius).
			Background(tk.ErrorBg).Border(1, tk.ErrorBorder).Children(func() {
			ui.Icon(c, lucide.TriangleAlert()).FontSize(16).TextColor(tk.ErrorText).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, locales.GitTreeConfirmDangerTitle()).FontSize(13).FontWeight(600).TextColor(tk.ErrorText)
				ui.Text(c, desc).FontSize(12).TextColor(tk.TextSecondary)
			})
			if action.Button(c, locales.GitTreeConfirmRun(), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Disabled(m.gitTree.busy).Shrink(0).Clicked() {
				d := m.gitTree.danger
				m.gitTree.danger = gitDangerConfirm{}
				switch d.kind {
				case "hard-reset":
					m.runGitBranchOp(s.ID, locales.GitTreeResetDone(d.target, "hard"), func() error {
						return m.core.ResetToCommit(s.ID, d.target, gitx.ResetHard)
					})
				case "force-delete":
					m.runGitBranchOp(s.ID, locales.GitTreeDeleted(d.target), func() error {
						return m.core.ForceDeleteBranch(s.ID, d.target)
					})
				}
			}
			if action.Button(c, locales.QuitCancel(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
				m.gitTree.danger = gitDangerConfirm{}
			}
		})
	}

	// Conflict resolution banner for stash pop, merge, rebase, cherry-pick, or revert conflicts.
	if m.gitTree.conflictKind != "" {
		desc := locales.GitTreePopConflictDesc(m.gitTree.conflictTarget)
		if m.gitTree.conflictKind != "pop" {
			desc = locales.GitTreeMergeConflictDesc(m.gitTree.conflictTarget)
		}
		ui.Row(c).Padding(10, 12).Gap(10).AlignItems(ui.Center).Radius(tk.BorderRadius).
			Background(tk.ErrorBg).Border(1, tk.ErrorBorder).Children(func() {
			ui.Icon(c, lucide.GitMerge()).FontSize(16).TextColor(tk.ErrorText).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, locales.GitTreeConflictTitle()).FontSize(13).FontWeight(600).TextColor(tk.ErrorText)
				ui.Text(c, desc).FontSize(12).TextColor(tk.TextSecondary)
			})
			if action.Button(c, locales.GitTreeResolveWithAgent(), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Shrink(0).Clicked() {
				m.askAgentToResolveGitConflict(s.ID)
			}
			if m.gitTree.conflictKind != "pop" {
				if action.Button(c, locales.GitTreeAbortOp(), action.ButtonProps{Size: theme.Small}).Disabled(m.gitTree.busy).Shrink(0).Clicked() {
					m.runGitBranchOp(s.ID, locales.GitTreeMergeAborted(), func() error {
						return m.core.AbortMerge(s.ID)
					})
				}
			}
			if action.ActionIcon(c, lucide.X(), small(locales.QuitCancel())).Clicked() {
				m.gitTree.conflictKind = ""
				m.gitTree.conflictTarget = ""
			}
		})
	}

	if m.gitTree.newTagOpen {
		m.gitTreeCreateTagCard(c, tk, s)
	}

	if m.gitTree.pushPreview.open {
		m.gitTreePushPreviewCard(c, tk, s)
	}

	if m.gitTree.problem != "" {
		ui.Row(c).Padding(6, 10).Gap(8).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).
			Background(tk.ErrorBg).Border(1, tk.ErrorBorder).Children(func() {
			ui.Text(c, m.gitTree.problem).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.ErrorText)
			if action.ActionIcon(c, lucide.X(), small(locales.QuitCancel())).Clicked() {
				m.gitTree.problem = ""
			}
		})
	}
}

func (m *Model) gitTreeLeftColumn(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, subListMaxH float32) {
	ui.Column(c).Fill().Padding(0, 6, 0, 0).Gap(8).Children(func() {
		// Create branch input (optionally from a right-clicked branch or commit).
		placeholder := locales.GitTreeNewBranch()
		if m.gitTree.branchBase != "" {
			placeholder = locales.GitTreeNewBranchFromHint(m.gitTree.branchBase)
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				field.Input(c, &m.gitTree.newBranch, field.InputProps{
					Placeholder: placeholder,
					Size:        theme.Small,
					Variant:     field.InputFilled,
				}).Label(locales.GitTreeNewBranch())
			})
			if m.gitTree.branchBase != "" {
				if action.ActionIcon(c, lucide.X(), small(locales.QuitCancel())).Clicked() {
					m.gitTree.branchBase = ""
				}
			}
			name := strings.TrimSpace(m.gitTree.newBranch)
			canCreate := name != "" && !m.gitTree.busy
			if action.Button(c, locales.GitTreeCreateBranch(), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Disabled(!canCreate).Clicked() {
				base := m.gitTree.branchBase
				m.gitTree.newBranch = ""
				m.gitTree.branchBase = ""
				m.runGitBranchOp(s.ID, locales.GitTreeCreated(name), func() error {
					if base != "" {
						return m.core.CreateBranchAt(s.ID, name, base)
					}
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

		// Tags card (local + remote tags, with Push Tag / Create Tag / Delete actions).
		m.gitTreeTagsSection(c, tk, s, subListMaxH)

		// Stashes card (when repository has stashes — right-click or click Apply/Pop/Drop).
		if len(m.gitTree.tree.Stashes) > 0 {
			ui.Column(c).Shrink(0).Padding(8).Gap(4).
				Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.GitTreeStashes()).Grow(1).FontSize(12).FontWeight(600).TextColor(tk.Text)
					ui.Text(c, strconv.Itoa(len(m.gitTree.tree.Stashes))).FontSize(11).TextColor(tk.TextDescription)
				})
				ui.Scroll(c).MaxHeight(subListMaxH).Gap(3).Children(func() {
					for _, st := range m.gitTree.tree.Stashes {
						m.gitStashRow(c, tk, s.ID, st)
					}
				})
			})
		}

		// Worktrees card (with right-click context menu).
		if len(m.gitTree.tree.Worktrees) > 0 {
			ui.Column(c).Shrink(0).Padding(8).Gap(4).
				Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.GitTreeWorktrees()).Grow(1).FontSize(12).FontWeight(600).TextColor(tk.Text)
					ui.Text(c, strconv.Itoa(len(m.gitTree.tree.Worktrees))).FontSize(11).TextColor(tk.TextDescription)
				})
				ui.Scroll(c).MaxHeight(subListMaxH).Gap(4).Children(func() {
					for _, wt := range m.gitTree.tree.Worktrees {
						m.gitWorktreeRow(c, tk, wt)
					}
				})
			})
		}
	})
}

func (m *Model) gitBranchRow(c *ui.Context, tk *theme.Tokens, sessionID, curBranch string, b gitx.BranchInfo) {
	wrapper := ui.Row(c.Key(gitBranchKey(b.Name))).Padding(3, 4).Gap(4).AlignItems(ui.Center).Radius(tk.BorderRadiusSM)
	wrapper.Children(func() {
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
			m.switchBranch(sessionID, b.Name)
		}
	})

	// Right-click Context Menu on branch (IDEA / lazygit style).
	var items []overlay.MenuItem
	if !b.Current {
		items = append(items,
			overlay.MenuItem{Key: "switch", Label: locales.GitTreeSwitch(), Icon: lucide.GitBranch(), Disabled: b.WorktreePath != "" || m.gitTree.busy},
			overlay.MenuItem{Key: "smart-switch", Label: locales.GitTreeSmartSwitch(), Icon: lucide.ArchiveRestore(), Disabled: b.WorktreePath != "" || m.gitTree.busy},
		)
	}
	items = append(items, overlay.MenuItem{Key: "new-from", Label: locales.GitTreeNewBranchFrom(), Icon: lucide.GitBranchPlus()})
	if !b.Current && curBranch != "" {
		items = append(items,
			overlay.MenuItem{Divider: true},
			overlay.MenuItem{Key: "merge", Label: locales.GitTreeMerge(curBranch), Icon: lucide.GitMerge(), Disabled: m.gitTree.busy},
			overlay.MenuItem{Key: "rebase", Label: locales.GitTreeRebase(curBranch, b.Name), Icon: lucide.GitCommitHorizontal(), Disabled: m.gitTree.busy},
		)
	}
	if b.Current {
		items = append(items,
			overlay.MenuItem{Divider: true},
			overlay.MenuItem{Key: "pull", Label: locales.GitTreePull(), Icon: lucide.ArrowDown(), Disabled: m.gitTree.busy},
			overlay.MenuItem{Key: "push", Label: locales.GitTreePush(), Icon: lucide.ArrowUp(), Disabled: m.gitTree.busy},
		)
	}
	items = append(items,
		overlay.MenuItem{Divider: true},
		overlay.MenuItem{Key: "copy", Label: locales.CopyBranch(b.Name), Icon: lucide.Copy()},
	)
	if !b.Current && b.WorktreePath == "" {
		items = append(items,
			overlay.MenuItem{Divider: true},
			overlay.MenuItem{Key: "delete", Label: locales.GitTreeDelete(b.Name), Icon: lucide.Trash2(), Danger: true, Disabled: m.gitTree.busy},
			overlay.MenuItem{Key: "force-delete", Label: locales.GitTreeForceDelete(), Icon: lucide.Trash2(), Danger: true, Disabled: m.gitTree.busy},
		)
	}
	switch overlay.ContextMenu(c.Key(gitBranchKey("ctx:"+b.Name)), wrapper, overlay.DropdownMenuProps{Items: items}) {
	case "switch":
		m.switchBranch(sessionID, b.Name)
	case "smart-switch":
		m.smartSwitchBranch(sessionID, b.Name, true)
	case "new-from":
		m.gitTree.branchBase = b.Name
	case "merge":
		m.runConflictCapableOp(sessionID, "merge", b.Name, locales.GitTreeMerged(b.Name, curBranch), func() error {
			return m.core.MergeBranch(sessionID, b.Name)
		})
	case "rebase":
		m.runConflictCapableOp(sessionID, "rebase", b.Name, locales.GitTreeRebased(curBranch, b.Name), func() error {
			return m.core.RebaseBranch(sessionID, b.Name)
		})
	case "pull":
		m.runGitBranchOp(sessionID, locales.GitTreePulled(), func() error { return m.core.PullGit(sessionID) })
	case "push":
		m.openPushPreview(sessionID)
	case "copy":
		c.WriteClipboard(b.Name)
	case "delete":
		branch := b.Name
		m.runGitBranchOp(sessionID, locales.GitTreeDeleted(branch), func() error {
			return m.core.DeleteBranch(sessionID, branch)
		})
	case "force-delete":
		m.gitTree.danger = gitDangerConfirm{kind: "force-delete", target: b.Name}
	}
}

func (m *Model) gitStashRow(c *ui.Context, tk *theme.Tokens, sessionID string, st gitx.StashEntry) {
	row := ui.Row(c.Key(gitStashKey(st.Ref))).Padding(4, 6).Gap(6).AlignItems(ui.Center).
		Radius(tk.BorderRadiusSM).Background(tk.BgElevated)
	row.Children(func() {
		ui.Icon(c, lucide.Package()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, st.Message).FontSize(11).TextColor(tk.Text).SingleLine()
			ui.Text(c, st.Ref+" · "+st.RelDate).Font("monospace").FontSize(10).TextColor(tk.TextDescription).SingleLine()
		})
		if action.ActionIcon(c, lucide.ArchiveRestore(), small(locales.GitTreeStashPop())).Label(locales.GitTreeStashPop() + " " + st.Ref).Disabled(m.gitTree.busy).Clicked() {
			ref, id := st.Ref, st.ID()
			m.runGitBranchOp(sessionID, locales.GitTreeStashPopped(ref), func() error { return m.core.StashPop(sessionID, id) })
		}
		if action.ActionIcon(c, lucide.Trash2(), small(locales.GitTreeStashDrop())).Label(locales.GitTreeStashDrop() + " " + st.Ref).Disabled(m.gitTree.busy).Clicked() {
			ref, id := st.Ref, st.ID()
			m.runGitBranchOp(sessionID, locales.GitTreeStashDropped(ref), func() error { return m.core.StashDrop(sessionID, id) })
		}
	})
	items := []overlay.MenuItem{
		{Key: "apply", Label: locales.GitTreeStashApply(), Icon: lucide.ArchiveRestore(), Disabled: m.gitTree.busy},
		{Key: "pop", Label: locales.GitTreeStashPop(), Icon: lucide.ArchiveRestore(), Disabled: m.gitTree.busy},
		{Divider: true},
		{Key: "drop", Label: locales.GitTreeStashDrop(), Icon: lucide.Trash2(), Danger: true, Disabled: m.gitTree.busy},
	}
	switch overlay.ContextMenu(c.Key(gitStashKey("ctx:"+st.Ref)), row, overlay.DropdownMenuProps{Items: items}) {
	case "apply":
		ref, id := st.Ref, st.ID()
		m.runGitBranchOp(sessionID, locales.GitTreeStashApplied(ref), func() error { return m.core.StashApply(sessionID, id) })
	case "pop":
		ref, id := st.Ref, st.ID()
		m.runGitBranchOp(sessionID, locales.GitTreeStashPopped(ref), func() error { return m.core.StashPop(sessionID, id) })
	case "drop":
		ref, id := st.Ref, st.ID()
		m.runGitBranchOp(sessionID, locales.GitTreeStashDropped(ref), func() error { return m.core.StashDrop(sessionID, id) })
	}
}

func (m *Model) gitWorktreeRow(c *ui.Context, tk *theme.Tokens, wt gitx.RepoWorktree) {
	ed := m.activeEditor()
	row := ui.Row(c.Key(gitWorktreeKey(wt.Path))).Padding(4, 6).Gap(6).AlignItems(ui.Center).
		Radius(tk.BorderRadiusSM).Background(tk.BgElevated)
	row.Children(func() {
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
		if action.ActionIcon(c, lucide.CodeXml(), small(locales.OpenInEditor(ed.Name))).Clicked() {
			m.launchEditor(wt.Path)
		}
	})
	items := []overlay.MenuItem{
		{Key: "ide", Label: locales.OpenInEditor(ed.Name), Icon: lucide.CodeXml()},
		{Key: "finder", Label: locales.RevealFolder(), Icon: lucide.FolderOpen()},
		{Key: "term", Label: locales.OpenTerminal(), Icon: lucide.SquareTerminal()},
		{Divider: true},
		{Key: "copy", Label: locales.GitTreeCopyPath(), Icon: lucide.Copy()},
	}
	switch overlay.ContextMenu(c.Key(gitWorktreeKey("ctx:"+wt.Path)), row, overlay.DropdownMenuProps{Items: items}) {
	case "ide":
		m.launchEditor(wt.Path)
	case "finder":
		m.reveal(wt.Path)
	case "term":
		m.openExternalTerminal(wt.Path)
	case "copy":
		c.WriteClipboard(wt.Path)
	}
}

func (m *Model) gitTreeRightColumn(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, defaultGraphH, inspectorW float32) {
	ui.SplitVertical(c, &m.gitTreeGraphH,
		func() {
			// Top pane: Commit Graph + Fetch/Pull/Push toolbar.
			ui.Column(c).Fill().Padding(0, 0, 6, 6).Children(func() {
				ui.Column(c).Fill().Padding(8).Gap(6).
					Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Text(c, locales.GitTreeCommits()).Grow(1).FontSize(12).FontWeight(600).TextColor(tk.Text)
						if m.gitTree.autoFetching {
							ui.Text(c, locales.GitTreeAutoFetching()).FontSize(11).TextColor(tk.Primary).SingleLine().Shrink(0)
						} else if !m.gitTree.lastFetchedAt.IsZero() {
							ui.Text(c, locales.GitTreeAutoFetchedAt(m.gitTree.lastFetchedAt.Format("15:04"))).FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
						}
						if action.ActionIcon(c, lucide.CloudDownload(), small(locales.GitTreeFetch())).Label(locales.GitTreeFetch()).Disabled(m.gitTree.busy).Clicked() {
							core, post, nowFn := m.core, m.post, m.now
							if nowFn == nil {
								nowFn = time.Now
							}
							sid := s.ID
							m.runGitBranchOp(sid, locales.GitTreeFetched(), func() error {
								err := core.FetchGit(sid)
								if err == nil {
									m.toMain(post, func() {
										m.gitTree.lastFetchedAt = nowFn()
										m.loadRemoteTags(sid)
									})
								}
								return err
							})
						}
						if action.ActionIcon(c, lucide.ArrowDown(), small(locales.GitTreePull())).Label(locales.GitTreePull()).Disabled(m.gitTree.busy).Clicked() {
							m.runGitBranchOp(s.ID, locales.GitTreePulled(), func() error { return m.core.PullGit(s.ID) })
						}
						if action.ActionIcon(c, lucide.ArrowUp(), small(locales.GitTreePush())).Label(locales.GitTreePush()).Disabled(m.gitTree.busy).Clicked() {
							m.openPushPreview(s.ID)
						}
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
			})
		},
		func() {
			// Bottom pane: Selected Commit IDEA-style Side-by-Side Diff Inspector.
			ui.Column(c).Fill().Padding(6, 0, 0, 6).Children(func() {
				ui.Column(c).Fill().Padding(8).Gap(6).
					Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
					m.gitCommitInspector(c, tk, s, inspectorW)
				})
			})
		},
	).Fill().SplitReset(defaultGraphH)
}

func (m *Model) gitGraphRow(c *ui.Context, tk *theme.Tokens, sessionID string, idx int, row gitx.GraphRow) {
	if row.Hash == "" {
		ui.Text(c.Key(gitCommitKey("g:"+strconv.Itoa(idx))), row.Graph).
			Font("monospace").FontSize(12).TextColor(tk.Primary).SingleLine().Padding(0, 6)
		return
	}
	selected := row.Hash == m.gitTree.selectedCommit
	btn := ui.ButtonBase(c.Key(gitCommitKey(row.Hash))).Label(row.Hash+" "+row.Subject).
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

	// Right-click Context Menu on commit (IDEA / lazygit style).
	var commitTags []string
	for _, r := range row.Refs {
		if tag, ok := strings.CutPrefix(r, "tag: "); ok && strings.TrimSpace(tag) != "" {
			commitTags = append(commitTags, strings.TrimSpace(tag))
		}
	}
	items := []overlay.MenuItem{
		{Key: "cherry-pick", Label: locales.GitTreeCherryPick(), Icon: lucide.GitCommitHorizontal(), Disabled: m.gitTree.busy},
		{Key: "revert", Label: locales.GitTreeRevertCommit(), Icon: lucide.Undo2(), Disabled: m.gitTree.busy},
		{Key: "new-branch", Label: locales.GitTreeNewBranchFrom(), Icon: lucide.GitBranchPlus()},
		{Key: "new-tag", Label: locales.GitTreeTagFromCommit(), Icon: lucide.Tag()},
	}
	if len(commitTags) > 0 {
		items = append(items, overlay.MenuItem{Divider: true})
		for _, tag := range commitTags {
			_, listed := m.gitTree.remoteTags[tag]
			offRemote := !m.gitTree.remoteTagsLoaded || !listed
			items = append(items,
				overlay.MenuItem{Key: "tag-push:" + tag, Label: locales.GitTreeTagPushNamed(tag), Icon: lucide.ArrowUp(), Disabled: m.gitTree.busy},
				overlay.MenuItem{Key: "tag-del-local:" + tag, Label: locales.GitTreeTagDeleteLocalNamed(tag), Icon: lucide.Trash2(), Danger: true, Disabled: m.gitTree.busy},
				overlay.MenuItem{Key: "tag-del-remote:" + tag, Label: locales.GitTreeTagDeleteRemoteNamed(tag), Icon: lucide.Trash2(), Danger: true, Disabled: m.gitTree.busy || offRemote},
				overlay.MenuItem{Key: "tag-del-both:" + tag, Label: locales.GitTreeTagDeleteBothNamed(tag), Icon: lucide.Trash2(), Danger: true, Disabled: m.gitTree.busy || offRemote},
			)
		}
	}
	items = append(items,
		overlay.MenuItem{Divider: true},
		overlay.MenuItem{Key: "reset-soft", Label: locales.GitTreeResetSoft(), Icon: lucide.RotateCcw(), Disabled: m.gitTree.busy},
		overlay.MenuItem{Key: "reset-mixed", Label: locales.GitTreeResetMixed(), Icon: lucide.RotateCcw(), Disabled: m.gitTree.busy},
		overlay.MenuItem{Key: "reset-hard", Label: locales.GitTreeResetHard(), Icon: lucide.RotateCcw(), Danger: true, Disabled: m.gitTree.busy},
		overlay.MenuItem{Divider: true},
		overlay.MenuItem{Key: "copy-sha", Label: locales.GitTreeCopySha(), Icon: lucide.Copy()},
		overlay.MenuItem{Key: "copy-msg", Label: locales.GitTreeCopyMsg(), Icon: lucide.Copy()},
		overlay.MenuItem{Key: "ask-agent", Label: locales.GitTreeAskAgent(), Icon: lucide.Sparkles()},
	)
	chosen := overlay.ContextMenu(c.Key(gitCommitKey("ctx:"+row.Hash)), btn, overlay.DropdownMenuProps{Items: items})
	switch {
	case chosen == "cherry-pick":
		hash := row.Hash
		m.runConflictCapableOp(sessionID, "cherry-pick", hash, locales.GitTreeCherryPicked(hash), func() error {
			return m.core.CherryPick(sessionID, hash)
		})
	case chosen == "revert":
		hash := row.Hash
		m.runConflictCapableOp(sessionID, "revert", hash, locales.GitTreeRevertedCommit(hash), func() error {
			return m.core.RevertCommit(sessionID, hash)
		})
	case chosen == "new-branch":
		m.gitTree.branchBase = row.Hash
	case chosen == "new-tag":
		m.openCreateTag(row.Hash, row.Subject)
	case strings.HasPrefix(chosen, "tag-push:"):
		ref := m.localTagRef(strings.TrimPrefix(chosen, "tag-push:"))
		m.runGitTagOp(sessionID, locales.GitTreeTagPushed(ref.Name), func() error {
			return m.core.PushTag(sessionID, ref)
		})
	case strings.HasPrefix(chosen, "tag-del-local:"):
		ref := m.localTagRef(strings.TrimPrefix(chosen, "tag-del-local:"))
		m.runGitTagOp(sessionID, locales.GitTreeTagDeleted(ref.Name), func() error {
			return m.core.DeleteTag(sessionID, ref, false)
		})
	case strings.HasPrefix(chosen, "tag-del-remote:"):
		tag := strings.TrimPrefix(chosen, "tag-del-remote:")
		m.confirmDeleteRemoteTag(sessionID, tag, false)
	case strings.HasPrefix(chosen, "tag-del-both:"):
		tag := strings.TrimPrefix(chosen, "tag-del-both:")
		m.confirmDeleteRemoteTag(sessionID, tag, true)
	case chosen == "reset-soft":
		hash := row.Hash
		m.runGitBranchOp(sessionID, locales.GitTreeResetDone(hash, "soft"), func() error {
			return m.core.ResetToCommit(sessionID, hash, gitx.ResetSoft)
		})
	case chosen == "reset-mixed":
		hash := row.Hash
		m.runGitBranchOp(sessionID, locales.GitTreeResetDone(hash, "mixed"), func() error {
			return m.core.ResetToCommit(sessionID, hash, gitx.ResetMixed)
		})
	case chosen == "reset-hard":
		m.gitTree.danger = gitDangerConfirm{kind: "hard-reset", target: row.Hash}
	case chosen == "copy-sha":
		c.WriteClipboard(row.Hash)
	case chosen == "copy-msg":
		c.WriteClipboard(row.Subject)
	case chosen == "ask-agent":
		draft := m.draft(sessionID)
		*draft = fmt.Sprintf("Inspect commit `%s` (%s) and explain the key changes and any potential issues.", row.Hash, row.Subject)
		m.gitTree.open = false
		m.focusComposer = true
	}
}

// gitCommitInspector shows the selected commit in about width DIPs.
func (m *Model) gitCommitInspector(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, width float32) {
	if m.gitTree.detailLoading {
		ui.Text(c, locales.GitTreeLoading()).FontSize(12).TextColor(tk.TextDescription)
		return
	}
	d := m.gitTree.detail
	if d == nil {
		ui.Text(c, locales.GitTreeSelectCommit()).FontSize(12).TextColor(tk.TextDescription)
		return
	}
	ui.Row(c).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, d.Hash).Font("monospace").FontSize(12).FontWeight(600).TextColor(tk.WarningText).Shrink(0)
		ui.Text(c, d.Subject).Grow(1).MinWidth(0).FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
		m.copyButton(c, "commit-sha:"+d.Hash, d.Hash)
		m.diffViewToggle(c)
		if action.Button(c, locales.GitTreeAskAgent(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
			draft := m.draft(s.ID)
			*draft = fmt.Sprintf("Inspect commit `%s` (%s) and explain the key changes and any potential issues.", d.Hash, d.Subject)
			m.gitTree.open = false
			m.focusComposer = true
		}
	})

	parsed := m.parsedPatch("commit:"+d.Hash, d.Patch)
	var fileNames, patchNames []string
	for _, fp := range parsed {
		name := fp.NewName
		if name == "" || name == "/dev/null" {
			name = fp.OldName
		}
		if name != "" {
			patchNames = append(patchNames, name)
		}
	}
	// The file list comes from git apart from the patch, which is capped:
	// a file whose diff was cut off is still listed.
	for _, f := range d.Files {
		fileNames = append(fileNames, f.Path)
	}
	if len(fileNames) == 0 {
		fileNames = patchNames
	}
	if len(fileNames) > 0 && !slices.Contains(fileNames, m.gitTree.selectedFile) {
		m.gitTree.selectedFile = fileNames[0]
		m.gitTree.fileQuery = ""
	}

	if d.Author != "" || d.Date != "" || len(fileNames) > 0 {
		ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
			if meta := strings.TrimSpace(d.Author + " · " + d.Date); meta != "·" && meta != "" {
				ui.Text(c, meta).FontSize(11).TextColor(tk.TextDescription).SingleLine().Grow(1).MinWidth(0)
			} else {
				ui.Spacer(c)
			}
			if len(fileNames) > 0 {
				ui.Text(c, locales.PanelTabFiles()+" ("+strconv.Itoa(len(fileNames))+")").
					FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
			}
		})
	}

	var lines []string
	var more int
	// The selected file's diff is missing or may be cut short when the
	// patch was truncated before it or inside it (the last file in it).
	cutShort := false
	if len(fileNames) > 0 {
		lines, more = linesOfLimit(parsed, m.gitTree.selectedFile, maxCommitPatchLines)
		i := slices.Index(patchNames, m.gitTree.selectedFile)
		cutShort = d.Truncated && (i < 0 || i == len(patchNames)-1)
	} else if d.Patch != "" {
		cutShort = d.Truncated
		all := strings.Split(strings.TrimRight(d.Patch, "\n"), "\n")
		if len(all) > maxCommitPatchLines {
			more = len(all) - maxCommitPatchLines
			lines = all[:maxCommitPatchLines]
		} else {
			lines = all
		}
	}

	// 2-column Commit Inspector: scrollable changed-files sidebar on the left
	// (bounded width so 50+ file commits never crush the diff), full-height diff
	// viewer on the right, unified when too narrow for two sides.
	filesW := float32(0)
	if len(fileNames) > 0 {
		filesW = clampF32(width*commitFilesShare, commitFilesMinWidth, commitFilesMaxWidth)
	}
	splitDiff := !m.diffUnified && len(lines) > 0 && width-filesW >= minSplitDiffWidth
	ui.Row(c).Grow(1).Basis(0).MinHeight(0).Gap(8).AlignItems(ui.Stretch).Children(func() {
		if len(fileNames) > 0 {
			ui.Column(c).Width(filesW).Shrink(0).Padding(6).Gap(6).
				Radius(tk.BorderRadiusSM).Border(1, tk.BorderSecondary).Background(tk.BgElevated).Children(func() {
				if len(fileNames) >= 8 {
					field.Input(c, &m.gitTree.fileQuery, field.InputProps{
						Size:        theme.Small,
						Variant:     field.InputFilled,
						Placeholder: locales.FileTreeSearch(),
					}).Label(locales.FileTreeSearch())
				}
				fq := strings.ToLower(strings.TrimSpace(m.gitTree.fileQuery))
				ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Gap(2).Children(func() {
					for _, name := range fileNames {
						if fq != "" && !strings.Contains(strings.ToLower(name), fq) {
							continue
						}
						active := name == m.gitTree.selectedFile
						row := ui.ButtonBase(c.Key(gitCommitFileKey(name))).Label(name).
							Row().Padding(4, 6).Gap(5).AlignItems(ui.Center).
							Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
						if active {
							row.Background(tk.FillSecondary)
						} else if row.Hovered() {
							row.Background(tk.FillTertiary)
						}
						row.Children(func() {
							icon := lucide.FileText()
							if isCodeExt(name) {
								icon = lucide.FileCode()
							}
							ui.Icon(c, icon).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
							base := path.Base(name)
							dir := path.Dir(name)
							t := ui.Text(c, base).Font("monospace").FontSize(11).TextColor(tk.TextSecondary).SingleLine().Shrink(1).MinWidth(24)
							if active {
								t.TextColor(tk.Text).FontWeight(600)
							}
							if dir != "" && dir != "." {
								ui.Text(c, dir).Font("monospace").FontSize(10).TextColor(tk.TextQuaternary).SingleLine().Grow(1).Shrink(100).MinWidth(0)
							}
						})
						overlay.Tooltip(c, row, name, overlay.TooltipProps{})
						if row.Clicked() {
							m.gitTree.selectedFile = name
						}
					}
				})
			})
		}

		ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Gap(4).Children(func() {
			if splitDiff {
				splitDiffHeader(c, tk)
			}
			ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Padding(6, 8).Gap(1).Radius(tk.BorderRadiusSM).Background(tk.BgElevated).Children(func() {
				if d.Body != "" {
					ui.Text(c, d.Body).FontSize(12).TextColor(tk.TextSecondary).Selectable()
				}
				if splitDiff {
					commitSplitDiffView(c, tk, d.Hash+":"+m.gitTree.selectedFile, lines)
				} else {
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
				}
				if more > 0 {
					ui.Text(c, locales.ChangesMore(strconv.Itoa(more))).FontSize(11).TextColor(tk.TextDescription)
				}
				if cutShort {
					ui.Text(c, locales.ChangesTruncated()).FontSize(11).TextColor(tk.WarningText)
				}
			})
		})
	})
}

func commitSplitDiffView(c *ui.Context, tk *theme.Tokens, keyPrefix string, lines []string) {
	for i, r := range splitRows(lines) {
		if r.banner != "" {
			ui.Text(c.Key(gitCommitFileKey(keyPrefix+":b:"+strconv.Itoa(i))), r.banner).
				Margin(3, 0).Padding(2, 8).Font("monospace").FontSize(11).
				TextColor(tk.TextDescription).Background(tk.FillTertiary).Radius(tk.BorderRadiusSM).SingleLine()
			continue
		}
		ui.Row(c.Key(gitCommitFileKey(keyPrefix + ":r:" + strconv.Itoa(i)))).AlignItems(ui.Stretch).Gap(1).Children(func() {
			commitSplitCell(c, tk, r.left)
			commitSplitCell(c, tk, r.right)
		})
	}
}

func commitSplitCell(c *ui.Context, tk *theme.Tokens, cell splitCell) {
	half := ui.Row(c).Grow(1).Basis(0).MinWidth(0).Gap(6).AlignItems(ui.Start).Padding(1, 6, 1, 0)
	line, mark := tk.FillQuaternary, ui.Color{}
	switch cell.kind {
	case cellDeleted:
		line, mark = tk.ErrorBgHover, tk.ErrorBorder
	case cellAdded:
		line, mark = tk.SuccessBgHover, tk.SuccessBorder
	case cellContext:
		line = ui.Color{}
	}
	if line != (ui.Color{}) {
		half.Background(line)
	}
	half.Children(func() {
		if cell.kind == cellEmpty {
			return
		}
		ui.Row(c).Width(commitSplitGutterWidth).Shrink(0).Justify(ui.End).Padding(0, 4).Children(func() {
			ui.Text(c, strconv.Itoa(cell.num)).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
		})
		ui.RichText(c, cellSpans(cell, mark)...).Grow(1).MinWidth(0).Font("monospace").FontSize(11).TextColor(tk.Text).Selectable()
	})
}

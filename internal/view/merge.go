package view

import (
	"errors"
	"log/slog"
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/locales"
)

type mergeCheckState struct {
	childID   string
	loading   bool
	checked   bool
	conflicts []string
	empty     bool
}

func (m *Model) startMergeCheck(childID string) {
	m.mergeCheck = mergeCheckState{childID: childID, loading: true}
	if m.post == nil {
		conflicts, err := m.core.CheckMergeChild(childID)
		m.finishMergeCheck(childID, conflicts, err)
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		conflicts, err := core.CheckMergeChild(childID)
		post(func() { m.finishMergeCheck(childID, conflicts, err) })
	})
}

func (m *Model) finishMergeCheck(childID string, conflicts []string, err error) {
	if m.mergeCheck.childID != childID {
		return
	}
	m.mergeCheck.loading = false
	m.mergeCheck.checked = true
	if errors.Is(err, app.ErrNothingToMerge) {
		m.mergeCheck.empty = true
		m.mergeCheck.conflicts = nil
		return
	}
	if err != nil {
		return
	}
	m.mergeCheck.conflicts = conflicts
}

// mergeButton offers to bring an agent's changes, from its own worktree,
// into this session's folder, once the agent is done.
func (m *Model) mergeButton(c *ui.Context, k agent.Snapshot) {
	if k.Worktree == "" || k.AtWork() {
		return
	}
	b := action.ActionIcon(c, lucide.GitMerge(), small(locales.MergeChild())).Label(locales.MergeChild() + " " + sessionTitle(k)).
		Disabled(m.merging != "")
	if b.Clicked() {
		m.core.RefreshChanges(k)
		m.confirmMerge = k.ID
		m.startMergeCheck(k.ID)
	}
}

// mergeDialog asks before merging, previewing the child's changed files and
// line counts before applying them to the parent's working tree.
func (m *Model) mergeDialog(c *ui.Context, tk *theme.Tokens) {
	k, ok := m.session(m.confirmMerge)
	if !ok {
		m.confirmMerge = "" // the agent went away
	}
	open := ok
	k = linger(m, "merge", k, open)
	var res changes.Result
	if open && k.ID != "" {
		res = m.core.Changes(k)
	}
	yes := feedback.Modal(c, &open, feedback.ModalProps{
		Title: locales.MergeTitle(sessionTitle(k)), Width: 560, OkText: locales.MergeConfirm(), CancelText: locales.QuitCancel(),
	}, func() {
		ui.Column(c).Gap(10).Children(func() {
			ui.Text(c, locales.MergeBody()).TextColor(tk.TextSecondary)
			if k.ID != "" {
				m.mergePreviewList(c, tk, k, res)
			}
		})
	})
	if !open || yes {
		m.confirmMerge = ""
	}
	if yes && k.ID != "" {
		m.merge(k)
	}
}

func (m *Model) mergePreviewList(c *ui.Context, tk *theme.Tokens, k agent.Snapshot, res changes.Result) {
	files := res.Changes.Files
	ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		if (res.State == changes.Loading || res.State == changes.Unknown) && len(files) == 0 {
			ui.Text(c, locales.MergePreviewLoading()).FontSize(12).TextColor(tk.TextDescription)
			return
		}
		if len(files) == 0 {
			ui.Text(c, locales.MergePreviewEmpty()).FontSize(12).TextColor(tk.TextDescription)
			return
		}
		var totalAdd, totalDel int
		for _, f := range files {
			totalAdd += f.Added
			totalDel += f.Deleted
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.MergePreviewSummary(strconv.Itoa(len(files)))).FontSize(12).FontWeight(500).TextColor(tk.TextSecondary)
			if totalAdd > 0 {
				ui.Text(c, "+"+strconv.Itoa(totalAdd)).Font("monospace").FontSize(11).TextColor(tk.SuccessText)
			}
			if totalDel > 0 {
				ui.Text(c, "-"+strconv.Itoa(totalDel)).Font("monospace").FontSize(11).TextColor(tk.ErrorText)
			}
			ui.Spacer(c)
			if m.mergeCheck.childID == k.ID {
				switch {
				case m.mergeCheck.loading:
					ui.Text(c, locales.MergeCheckLoading()).FontSize(11).TextColor(tk.TextDescription)
				case m.mergeCheck.checked && len(m.mergeCheck.conflicts) > 0:
					display.Tag(c, locales.MergeCheckConflictCount(strconv.Itoa(len(m.mergeCheck.conflicts))), display.TagProps{Size: theme.Small, Color: display.TagError})
				case m.mergeCheck.checked && !m.mergeCheck.empty:
					display.Tag(c, locales.MergeCheckClean(), display.TagProps{Size: theme.Small, Color: display.TagSuccess})
				}
			}
		})
		if m.mergeCheck.childID == k.ID && m.mergeCheck.checked && len(m.mergeCheck.conflicts) > 0 {
			ui.Box(c).FillWidth().Padding(6, 8).Radius(tk.BorderRadiusSM).
				Border(1, tk.WarningBorder).Background(tk.WarningBg).Children(func() {
				ui.Text(c, locales.MergeCheckConflictHint()).FontSize(11).TextColor(tk.WarningText)
			})
		}
		ui.Scroll(c).MaxHeight(200).Gap(2).Children(func() {
			for _, f := range files {
				isConflict := m.mergeCheck.childID == k.ID && slices.Contains(m.mergeCheck.conflicts, f.Path)
				row := ui.ButtonBase(c.Key(itemKey("mp:"+f.Path))).Label(f.Path).Row().FillWidth().
					Padding(3, 6).Gap(6).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
				if row.Hovered() {
					row.Background(tk.FillTertiary)
				}
				row.Children(func() {
					tag, color := "M", display.TagWarning
					switch f.Status {
					case "added":
						tag, color = "A", display.TagSuccess
					case "deleted":
						tag, color = "D", display.TagError
					}
					display.Tag(c, tag, display.TagProps{Size: theme.Small, Color: color}).Shrink(0)
					ui.Text(c, f.Path).Font("monospace").FontSize(12).TextColor(tk.Text).SingleLine().Grow(1).MinWidth(0)
					if isConflict {
						display.Tag(c, locales.MergeCheckConflictBadge(), display.TagProps{Size: theme.Small, Color: display.TagError}).Shrink(0)
					}
					if f.Added > 0 {
						ui.Text(c, "+"+strconv.Itoa(f.Added)).Font("monospace").FontSize(11).TextColor(tk.SuccessText).Shrink(0)
					}
					if f.Deleted > 0 {
						ui.Text(c, "-"+strconv.Itoa(f.Deleted)).Font("monospace").FontSize(11).TextColor(tk.ErrorText).Shrink(0)
					}
				})
				if row.Clicked() {
					m.confirmMerge = ""
					m.OpenSession(k.ID)
					m.diffFile = f.Path
					m.openDiffModal(files)
				}
			}
		})
	})
}

// merge runs git off the main thread, then says how it went.
func (m *Model) merge(k agent.Snapshot) {
	if m.post == nil {
		n, err := m.core.MergeChild(k.ID)
		m.merged(k, n, err)
		return
	}
	m.merging = k.ID
	core, post := m.core, m.post
	m.background(func() {
		n, err := core.MergeChild(k.ID)
		post(func() { m.merged(k, n, err) })
	})
}

func (m *Model) merged(k agent.Snapshot, n int, err error) {
	m.merging = ""
	switch {
	case err == nil:
		m.toast(feedback.ToastProps{Title: locales.Merged(strconv.Itoa(n)), Type: feedback.ToastSuccess})
		m.Refresh()
	case errors.Is(err, app.ErrMergeConflict):
		m.toast(feedback.ToastProps{Title: locales.MergeFailed(), Description: locales.MergeConflict(), Type: feedback.ToastWarning})
		if k.ParentID != "" && k.Branch != "" {
			m.mergeConflict = k.ID
		}
	case errors.Is(err, app.ErrNothingToMerge):
		m.toast(feedback.ToastProps{Title: locales.MergeNothing(), Type: feedback.ToastInfo})
	default:
		slog.Warn("merging an agent's changes failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.MergeFailed(), Type: feedback.ToastError})
	}
}

// mergeConflictDialog offers to hand a conflicting branch merge to the parent
// session's agent so it can merge and resolve conflicts cleanly.
func (m *Model) mergeConflictDialog(c *ui.Context, tk *theme.Tokens) {
	k, ok := m.session(m.mergeConflict)
	if !ok || k.ParentID == "" {
		m.mergeConflict = "" // the agent went away
	}
	open := ok && k.ParentID != ""
	k = linger(m, "mergeConflict", k, open)
	yes := feedback.Modal(c, &open, feedback.ModalProps{
		Title:      locales.MergeConflictTitle(),
		OkText:     locales.MergeResolveWithAgent(),
		CancelText: locales.QuitCancel(),
	}, func() {
		ui.Text(c, locales.MergeConflictBody(k.Branch)).TextColor(tk.TextSecondary)
	})
	if !open || yes {
		m.mergeConflict = ""
	}
	if yes && k.ParentID != "" {
		prompt := locales.MergeResolvePrompt(k.Branch, k.Worktree)
		if err := m.core.Send(k.ParentID, prompt); err != nil {
			slog.Warn("sending conflict resolution prompt failed", "error", err)
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Type: feedback.ToastError})
			return
		}
		m.Select(k.ParentID)
		m.Refresh()
	}
}

// session finds a session by its ID.
func (m *Model) session(id string) (agent.Snapshot, bool) {
	for _, s := range m.sessions {
		if s.ID == id {
			return s, true
		}
	}
	return agent.Snapshot{}, false
}

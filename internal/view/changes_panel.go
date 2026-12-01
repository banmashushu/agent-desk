package view

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

// maxPatchLines bounds the lines of one file's patch shown in the panel.
const maxPatchLines = 400

type fileKey string

// changesSection shows what the selected session changed in its folder.
func (m *Model) changesSection(c *ui.Context, tk *theme.Tokens) {
	s, ok := m.Selected()
	var res changes.Result
	if ok {
		res = m.core.Changes(s)
	}
	ui.Column(c).Padding(12).Gap(8).Radius(tk.BorderRadiusLG).Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).Children(func() {
		ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.PanelChanges()).Grow(1).FontWeight(600).TextColor(tk.Text)
			if ok && res.State != changes.NotRepo {
				if action.ActionIcon(c, lucide.GitBranch(), small(locales.GitTreeOpen())).Label(locales.GitTreeOpen()).Clicked() {
					m.OpenGitTree()
				}
				if action.ActionIcon(c, lucide.GitPullRequest(), small(locales.GhOpen())).Label(locales.GhOpen()).Clicked() {
					m.OpenGitHub()
				}
			}
			if ok && res.State == changes.Ready && len(res.Changes.Files) > 0 {
				m.crossReviewMenu(c, tk, s, res.Changes.Files)
				m.byFolderToggle(c)
				if action.ActionIcon(c, lucide.Maximize2(), small(locales.ChangesExpand())).Label(locales.ChangesExpand()).Clicked() {
					m.openDiffModal(res.Changes.Files)
				}
			}
			if ok && action.ActionIcon(c, lucide.RefreshCw(), small(locales.ChangesRefresh())).Clicked() {
				m.core.RefreshChanges(s)
			}
		})
		if !ok {
			panelNote(c, tk, locales.PanelChangesEmpty())
			return
		}
		if branch, ahead, behind := liveBranchOf(s, res); branch != "" {
			label := locales.ChangesBranch(branch)
			if ahead > 0 {
				label += " ↑" + strconv.Itoa(ahead)
			}
			if behind > 0 {
				label += " ↓" + strconv.Itoa(behind)
			}
			row := ui.ButtonBase(c).Label(locales.GitTreeOpen()+" "+branch).Row().Gap(6).Padding(3, 6).
				Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if row.Hovered() {
				row.Background(tk.FillQuaternary)
			}
			row.Children(func() {
				ui.Icon(c, lucide.GitBranch()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
				ui.Text(c, label).Grow(1).MinWidth(0).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary).SingleLine()
			})
			if row.Clicked() {
				m.OpenGitTree()
			}
		}
		m.changesBody(c, tk, s, res)
	})
}

func (m *Model) changesBody(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, res changes.Result) {
	switch {
	case res.State == changes.NotRepo:
		panelNote(c, tk, locales.ChangesNotRepo())
	case res.State == changes.Failed:
		panelNote(c, tk, locales.ChangesFailed())
	case res.State != changes.Ready:
		panelNote(c, tk, locales.ChangesLoading())
	case len(res.Changes.Files) == 0:
		panelNote(c, tk, locales.PanelChangesEmpty())
	default:
		if res.Changes.Split {
			m.changeGroups(c, tk, s, res.Changes)
		} else {
			m.groupFiles(c, tk, s, changeGroup{id: groupAll, files: res.Changes.Files, patch: res.Changes.Patch})
		}
		if res.Changes.Truncated {
			panelNote(c, tk, locales.ChangesTruncated())
		}
		if n := len(res.Changes.Staged); res.Changes.Split && n > 0 {
			panelNote(c, tk, locales.ChangesCommitStagedOnly(strconv.Itoa(n)))
		}
		m.commitBar(c, tk, s)
	}
}

func (m *Model) crossReviewMenu(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, files []gitx.FileChange) {
	var items []overlay.MenuItem
	for _, p := range m.core.Providers() {
		if p == s.Provider {
			continue
		}
		items = append(items, overlay.MenuItem{
			Key:   string(p),
			Label: locales.ChangesCrossReview() + ": " + providerName(p),
			Icon:  lucide.ShieldCheck(),
		})
	}
	if len(items) == 0 {
		return
	}
	if m.crossReviewOpen == nil {
		m.crossReviewOpen = map[string]bool{}
	}
	open := m.crossReviewOpen[s.ID]
	chosen := overlay.DropdownMenu(c.Key(menuKey{"cross-review", s.ID}), &open, overlay.DropdownMenuProps{Items: items}, func(t ui.Element) {
		t.Label(locales.ChangesCrossReview()).Row().Size(24, 24).Radius(tk.BorderRadiusSM).
			AlignItems(ui.Center).Justify(ui.Center).TextColor(tk.TextSecondary).Cursor(ui.CursorPointer).Shrink(0)
		if t.Hovered() || open {
			t.Background(tk.FillQuaternary).TextColor(tk.Text)
		}
		t.Children(func() {
			ui.Icon(c, lucide.ShieldCheck()).FontSize(14)
		})
	})
	m.crossReviewOpen[s.ID] = open
	if chosen != "" {
		m.launchCrossEngineReview(s, agent.Provider(chosen), files)
	}
}

func (m *Model) launchCrossEngineReview(s agent.Snapshot, reviewer agent.Provider, files []gitx.FileChange) {
	var list []string
	for i, f := range files {
		if i >= 25 {
			list = append(list, fmt.Sprintf("... (+%d more files)", len(files)-i))
			break
		}
		list = append(list, fmt.Sprintf("- %s (%s, +%d/-%d)", f.Path, f.Status, f.Added, f.Deleted))
	}
	prompt := "Please perform an independent, thorough code review of the current git diff in this repository.\n\n" +
		"Changed files:\n" + strings.Join(list, "\n") + "\n\n" +
		"Run `git diff` to inspect all changes carefully. Report any bugs, edge cases, race conditions, security issues, or regressions with exact `file:line` references, severity (P0/P1/P2), and concise fix recommendations. Do not modify files."
	if _, err := m.core.Delegate(s.ID, []agent.Provider{reviewer}, prompt); err != nil {
		slog.Warn("cross-engine review delegation failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.DelegateFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	m.toast(feedback.ToastProps{Title: locales.ChangesCrossReviewStarted(providerName(reviewer)), Type: feedback.ToastSuccess})
	m.Refresh()
}

func patchView(c *ui.Context, tk *theme.Tokens, lines []string, more int) {
	ui.Column(c).Padding(6, 8).Radius(tk.BorderRadius).Background(tk.FillQuaternary).Children(func() {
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
			ui.Text(c, l).Font("monospace").FontSize(11).TextColor(color).Selectable()
		}
		if more > 0 {
			ui.Text(c, locales.ChangesMore(strconv.Itoa(more))).FontSize(11).TextColor(tk.TextDescription)
		}
	})
}

func panelNote(c *ui.Context, tk *theme.Tokens, text string) {
	ui.Text(c, text).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
}

func statusMark(status string) string {
	switch status {
	case "added":
		return "A"
	case "deleted":
		return "D"
	default:
		return "M"
	}
}

// parsedPatch parses a session's patch once, not each frame.
func (m *Model) parsedPatch(sessionID, patch string) []editor.FilePatch {
	if p, ok := m.patches[sessionID]; ok && p.text == patch {
		return p.files
	}
	files, _ := editor.ParsePatch(patch)
	if m.patches == nil {
		m.patches = map[string]parsed{}
	}
	m.patches[sessionID] = parsed{text: patch, files: files}
	return files
}

type parsed struct {
	text  string
	files []editor.FilePatch
}

// patchLines are the lines of one file's patch, and how many were left out.
func patchLines(patch, path string) ([]string, int) {
	files, _ := editor.ParsePatch(patch)
	return linesOf(files, path)
}

func linesOf(files []editor.FilePatch, path string) ([]string, int) {
	return linesOfLimit(files, path, maxPatchLines)
}

func linesOfLimit(files []editor.FilePatch, path string, limit int) ([]string, int) {
	var out []string
	total := 0
	for _, f := range files {
		if f.NewName != path && f.OldName != path {
			continue
		}
		for _, h := range f.Hunks {
			lines := append([]string{fmt.Sprintf("@@ -%d,%d +%d,%d @@ %s", h.OldStart, h.OldLines, h.NewStart, h.NewLines, h.Section)}, h.Lines...)
			for _, l := range lines {
				total++
				if len(out) < limit {
					out = append(out, strings.TrimRight(l, " "))
				}
			}
		}
	}
	return out, total - len(out)
}

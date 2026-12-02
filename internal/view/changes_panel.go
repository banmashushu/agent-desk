package view

import (
	"fmt"
	"log/slog"
	"os"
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

// maxCrossReviewPromptBytes stays strictly within orchestrator's 32 KiB task
// prompt limit; inline diff excerpts are budgeted inside this ceiling while
// oversized diffs are additionally written to a fixed read-only snapshot file.
const (
	maxCrossReviewPromptBytes = 28 << 10
	maxCrossReviewInlineBytes = 22 << 10
)

func (m *Model) launchCrossEngineReview(s agent.Snapshot, reviewer agent.Provider, files []gitx.FileChange) {
	var list []string
	for i, f := range files {
		if i >= 25 {
			list = append(list, fmt.Sprintf("... (+%d more files)", len(files)-i))
			break
		}
		list = append(list, fmt.Sprintf("- %s (%s, +%d/-%d)", f.Path, f.Status, f.Added, f.Deleted))
	}
	res := m.core.Changes(s)
	fullPatch := strings.TrimSpace(res.Changes.Patch)
	truncated := res.Changes.Truncated
	inlinePatch := fullPatch
	snapshotPath := ""
	if len(fullPatch) > maxCrossReviewInlineBytes {
		snapshotPath = writeReadOnlyDiffSnapshot(fullPatch)
		inlinePatch = fairSharePatchExcerpt(fullPatch, maxCrossReviewInlineBytes)
		truncated = true
	}
	var b strings.Builder
	b.WriteString("Please perform an independent, thorough code review of the fixed diff snapshot captured below.\n")
	b.WriteString("Note: your git worktree was cut from HEAD and does not contain the parent workspace's uncommitted edits or untracked files. Review the diff snapshot below directly rather than running `git diff` in your worktree.\n\n")
	b.WriteString("Changed files:\n")
	b.WriteString(strings.Join(list, "\n"))
	b.WriteString("\n\n")
	if snapshotPath != "" {
		fmt.Fprintf(&b, "Full read-only diff snapshot file: %s (%d bytes)\n\n", snapshotPath, len(fullPatch))
	}
	if inlinePatch != "" {
		b.WriteString("Diff snapshot:\n```diff\n")
		b.WriteString(inlinePatch)
		b.WriteString("\n```\n")
		if truncated {
			if snapshotPath != "" {
				fmt.Fprintf(&b, "\n(Note: inline diff excerpt was truncated to fit the task prompt budget; read %s for the complete diff.)\n", snapshotPath)
			} else {
				b.WriteString("\n(Note: the diff snapshot was truncated due to size; mention any parts that could not be inspected in full.)\n")
			}
		}
		b.WriteString("\n")
	} else {
		b.WriteString("(No inline diff text was available; inspect only the changed files listed above if present.)\n\n")
	}
	b.WriteString("Report any bugs, edge cases, race conditions, security issues, or regressions with exact `file:line` references, severity (P0/P1/P2), and concise fix recommendations. Do not modify files.")
	prompt := b.String()
	if len(prompt) > maxCrossReviewPromptBytes {
		prompt = prompt[:maxCrossReviewPromptBytes]
	}
	if _, err := m.core.Delegate(s.ID, []agent.Provider{reviewer}, prompt); err != nil {
		slog.Warn("cross-engine review delegation failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.DelegateFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	m.toast(feedback.ToastProps{Title: locales.ChangesCrossReviewStarted(providerName(reviewer)), Type: feedback.ToastSuccess})
	m.Refresh()
}

func writeReadOnlyDiffSnapshot(patch string) string {
	f, err := os.CreateTemp("", "agent-desk-review-*.diff")
	if err != nil {
		return ""
	}
	path := f.Name()
	if _, err := f.WriteString(patch + "\n"); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return ""
	}
	if err := f.Chmod(0o400); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return ""
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return ""
	}
	return path
}

// fairSharePatchExcerpt keeps every file section represented inside budget so
// one very large file cannot crowd out subsequent changed or untracked files.
func fairSharePatchExcerpt(patch string, budget int) string {
	if len(patch) <= budget {
		return patch
	}
	var sections []string
	lines := strings.Split(patch, "\n")
	start := 0
	for i := 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "diff --git ") {
			sections = append(sections, strings.Join(lines[start:i], "\n"))
			start = i
		}
	}
	sections = append(sections, strings.Join(lines[start:], "\n"))
	if len(sections) == 1 {
		return patch[:budget] + "\n... [truncated]"
	}
	// Allocate budget fairly: smaller sections keep their full content first,
	// and remaining budget is split evenly among oversized sections.
	taken := make([]string, len(sections))
	remaining := budget
	oversized := make([]int, 0, len(sections))
	for i, sec := range sections {
		share := remaining / max(len(sections)-i, 1)
		if len(sec) <= share {
			taken[i] = sec
			remaining -= len(sec) + 1
		} else {
			oversized = append(oversized, i)
		}
	}
	if len(oversized) > 0 {
		marker := "\n... [file diff truncated]"
		per := max((remaining/len(oversized))-len(marker)-1, 128)
		for _, idx := range oversized {
			sec := sections[idx]
			if len(sec) <= per {
				taken[idx] = sec
			} else {
				taken[idx] = sec[:per] + marker
			}
		}
	}
	out := strings.Join(taken, "\n")
	if len(out) > budget {
		return out[:budget]
	}
	return out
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

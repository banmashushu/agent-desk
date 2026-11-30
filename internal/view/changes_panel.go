package view

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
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
			}
			if ok && res.State == changes.Ready && len(res.Changes.Files) > 0 {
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
			for _, f := range res.Changes.Files {
				m.fileRow(c.Key(fileKey(f.Path)), tk, s, f, res.Changes.Patch, rowOf(groupAll))
			}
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

// fileRow is a changed file: click it to see its patch, open it in the
// preferred IDE, reference it with @, stage or unstage it, or revert it.
func (m *Model) fileRow(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, f gitx.FileChange, patch string, g groupRow) {
	sessionID := s.ID
	key := sessionID + "\x00" + g.group + "\x00" + f.Path
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		row := ui.ButtonBase(c).Label(f.Path).Row().Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		row.Children(func() {
			ui.Text(c, fileMark(f)).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			ui.Text(c, f.Path).Grow(1).MinWidth(0).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.Text).SingleLine()
			if f.Added > 0 {
				ui.Text(c, fmt.Sprintf("+%d", f.Added)).FontSize(tk.FontSizeSM).TextColor(tk.SuccessText)
			}
			if f.Deleted > 0 {
				ui.Text(c, fmt.Sprintf("−%d", f.Deleted)).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
			}
		})
		if row.Clicked() {
			if m.openFiles == nil {
				m.openFiles = map[string]bool{}
			}
			m.openFiles[key] = !m.openFiles[key]
		}
		if s.Cwd != "" {
			ed := m.activeEditor()
			openBtn := action.ActionIcon(c, lucide.CodeXml(), small(locales.OpenInEditor(ed.Name))).Label(locales.OpenInEditor(ed.Name) + " " + f.Path)
			if openBtn.Clicked() {
				m.launchEditor(filepath.Join(s.Cwd, filepath.FromSlash(f.Path)))
			}
		}
		mention := action.ActionIcon(c, lucide.AtSign(), small(locales.ChangesMention(f.Path))).Label(locales.ChangesMention(f.Path))
		if mention.Clicked() {
			m.insertFileMention(sessionID, f.Path)
			m.composerInput.Focus(c)
		}
		if g.revert {
			revert := action.ActionIcon(c, lucide.Undo2(), small(locales.ChangesRevertFile(f.Path))).Label(locales.ChangesRevertFile(f.Path))
			if revert.Clicked() {
				m.requestRevert(sessionID, f.Path)
			}
		}
		m.indexButton(c, sessionID, f.Path, g.index)
	})
	if m.openFiles[key] {
		lines, more := linesOf(m.parsedPatch(sessionID+"\x00"+g.group, patch), f.Path)
		patchView(c, tk, lines, more)
	}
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

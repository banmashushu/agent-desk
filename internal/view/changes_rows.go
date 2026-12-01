package view

import (
	"fmt"
	"path"
	"path/filepath"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

// fileRow is a changed file as IntelliJ lists one: a box that stages it,
// its name colored by what happened to it, its folder dimmed after it, and
// how many lines it adds and takes away. A click shows its patch; open,
// @-reference and revert show while the pointer is over it.
func (m *Model) fileRow(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, f gitx.FileChange, patch string, g groupRow, depth int) {
	key := s.ID + "\x00" + g.group + "\x00" + f.Path
	line := ui.Row(c).Gap(4).AlignItems(ui.Center).Padding(1, 2, 1, float32(depth*diffTreeIndent)).Radius(tk.BorderRadiusSM)
	hovered := line.Hovered()
	if hovered {
		line.Background(tk.FillQuaternary)
	}
	line.Children(func() {
		m.fileBox(c, s.ID, f.Path, g.index)
		row := ui.ButtonBase(c).Label(f.Path).Row().Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		row.Children(func() { changeLabel(c, tk, f, !m.changesByFolder) })
		if row.Clicked() {
			if m.openFiles == nil {
				m.openFiles = map[string]bool{}
			}
			m.openFiles[key] = !m.openFiles[key]
		}
		// Over the row's end, so hidden they take no room from the name; on
		// the card's color under the hovered row's, as the fill lets through.
		ui.Box(c).Absolute().Right(0).Top(0).Bottom(0).Background(tk.BgContainer).Opacity(hoverOpacity(hovered)).Children(func() {
			ui.Row(c).Grow(1).AlignItems(ui.Center).Padding(0, 2, 0, 6).Background(tk.FillQuaternary).
				Children(func() { m.fileActions(c, s, f, g) })
		})
	})
	if m.openFiles[key] {
		lines, more := linesOf(m.parsedPatch(s.ID+"\x00"+g.group, patch), f.Path)
		patchView(c, tk, lines, more)
	}
}

// hoverOpacity shows a row's actions only while the pointer is over it.
func hoverOpacity(hovered bool) float32 {
	if hovered {
		return 1
	}
	return 0
}

// fileBox is the box that stages a file, checked when it is staged.
func (m *Model) fileBox(c *ui.Context, sessionID, path string, a indexAction) {
	if _, ok := m.core.(app.Staging); !ok || a == indexNone {
		return
	}
	checked := a == indexUnstage
	label := locales.ChangesStageFile(path)
	if checked {
		label = locales.ChangesUnstageFile(path)
	}
	choice.Checkbox(c, &checked, "", choice.CheckboxProps{Size: 14}).Label(label)
	if checked != (a == indexUnstage) {
		m.changeIndex(sessionID, []string{path}, a)
	}
}

// changeLabel is a changed file's icon, name and, when withFolder, folder.
func changeLabel(c *ui.Context, tk *theme.Tokens, f gitx.FileChange, withFolder bool) {
	icon := lucide.FileCode()
	if f.Untracked {
		icon = lucide.FilePlus()
	}
	ui.Icon(c, icon).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
	name := ui.Text(c, path.Base(f.Path)).FontSize(tk.FontSizeSM).TextColor(statusColor(tk, f)).SingleLine().Shrink(1).MinWidth(24)
	if f.Status == "deleted" {
		name.Strikethrough()
	}
	if dir := path.Dir(f.Path); withFolder && dir != "." {
		ui.Text(c, dir).FontSize(11).TextColor(tk.TextQuaternary).SingleLine().Grow(1).Shrink(100).MinWidth(0)
	} else {
		ui.Box(c).Grow(1)
	}
	if f.Added > 0 {
		ui.Text(c, fmt.Sprintf("+%d", f.Added)).FontSize(11).TextColor(tk.SuccessText).Shrink(0)
	}
	if f.Deleted > 0 {
		ui.Text(c, fmt.Sprintf("−%d", f.Deleted)).FontSize(11).TextColor(tk.ErrorText).Shrink(0)
	}
}

// statusColor is the color IntelliJ gives a file for what happened to it:
// blue changed, green added, red untracked, grey deleted.
func statusColor(tk *theme.Tokens, f gitx.FileChange) ui.Color {
	switch {
	case f.Untracked:
		return tk.ErrorText
	case f.Status == "added":
		return tk.SuccessText
	case f.Status == "deleted":
		return tk.TextQuaternary
	}
	return tk.InfoText
}

// fileActions preview a file, open it in the IDE, reference it with @, or revert it.
func (m *Model) fileActions(c *ui.Context, s agent.Snapshot, f gitx.FileChange, g groupRow) {
	if s.Cwd != "" && f.Status != "deleted" && isHTMLFile(f.Path) {
		btn := action.ActionIcon(c, lucide.Globe(), small(locales.WebPreviewHint())).Label(locales.WebPreviewHTML() + " " + f.Path)
		if btn.Clicked() {
			full := filepath.Join(m.repoRoot(s), filepath.FromSlash(f.Path))
			m.HandleWebFileClick(full, btn.ClickModifiers()&ui.Super != 0)
		}
	}
	if s.Cwd != "" && f.Status != "deleted" {
		if action.ActionIcon(c, lucide.Eye(), small(locales.CodePreviewOpen(f.Path))).Label(locales.CodePreviewOpen(f.Path)).Clicked() {
			m.OpenCodePreview(s.ID, m.repoRoot(s), f.Path)
		}
	}
	if s.Cwd != "" {
		ed := m.activeEditor()
		if action.ActionIcon(c, lucide.CodeXml(), small(locales.OpenInEditor(ed.Name))).Label(locales.OpenInEditor(ed.Name) + " " + f.Path).Clicked() {
			m.launchEditor(filepath.Join(m.repoRoot(s), filepath.FromSlash(f.Path)))
		}
	}
	if action.ActionIcon(c, lucide.AtSign(), small(locales.ChangesMention(f.Path))).Label(locales.ChangesMention(f.Path)).Clicked() {
		m.insertFileMention(s.ID, f.Path)
		m.focusComposer = true
	}
	if g.revert && action.ActionIcon(c, lucide.Undo2(), small(locales.ChangesRevertFile(f.Path))).Label(locales.ChangesRevertFile(f.Path)).Clicked() {
		m.requestRevert(s.ID, f.Path)
	}
}

// repoRoot is the top of a session's repository, which changed files are
// named from; the session may work in a folder under it.
func (m *Model) repoRoot(s agent.Snapshot) string {
	if root := m.core.Changes(s).Changes.Root; root != "" {
		return root
	}
	return s.Cwd
}

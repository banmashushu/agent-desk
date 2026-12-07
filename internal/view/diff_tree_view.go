package view

import (
	"fmt"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

// diffTreeIndent is how far each folder level steps in.
const diffTreeIndent = 14

// diffFileList shows the changed files beside the diff, as a tree of
// folders or a flat list, with a reviewed counter and a button to switch views.
func (m *Model) diffFileList(c *ui.Context, tk *theme.Tokens, sessionID string, files []gitx.FileChange, comments []diffComment) {
	m.revealDiffFile(sessionID)
	reviewedCount := m.countReviewedFiles(sessionID, files)
	ui.Column(c).Fill().Gap(4).Padding(0, 6, 0, 0).Children(func() {
		ui.Row(c).Padding(0, 4).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.DiffFileCount(strconv.Itoa(len(files)))).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
			revColor := tk.TextDescription
			if len(files) > 0 && reviewedCount == len(files) {
				revColor = tk.SuccessText
			} else if reviewedCount > 0 {
				revColor = tk.PrimaryText
			}
			ui.Text(c, locales.DiffReviewedProgress(strconv.Itoa(reviewedCount), strconv.Itoa(len(files)))).Grow(1).MinWidth(0).FontSize(11).TextColor(revColor).SingleLine()
			icon, label := lucide.List(), locales.DiffShowFlat()
			if m.diffFlat {
				icon, label = lucide.ListTree(), locales.DiffShowTree()
			}
			if action.ActionIcon(c, icon, small(label)).Label(label).Clicked() {
				m.diffFlat = !m.diffFlat
			}
		})
		ui.Scroll(c).Grow(1).Basis(0).Padding(4).Gap(2).
			Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
			if m.diffFlat {
				for _, f := range files {
					m.diffFileRow(c, tk, f, f.Path, 0, comments, m.isDiffFileReviewed(sessionID, f.Path))
				}
				return
			}
			for _, n := range fileTreeRows(files, m.diffFolded[sessionID]) {
				if n.file != nil {
					m.diffFileRow(c, tk, *n.file, n.name, n.depth, comments, m.isDiffFileReviewed(sessionID, n.file.Path))
				} else {
					m.diffFolderRow(c, tk, sessionID, n)
				}
			}
		})
	})
}

// diffFileOrder is the order the files show in, which the arrows follow:
// as the tree lists them, folders and all, or as they came.
func (m *Model) diffFileOrder(files []gitx.FileChange) []gitx.FileChange {
	if m.diffFlat {
		return files
	}
	out := make([]gitx.FileChange, 0, len(files))
	for _, n := range fileTreeRows(files, nil) {
		if n.file != nil {
			out = append(out, *n.file)
		}
	}
	return out
}

// revealDiffFile unfolds the folders of the file shown, once each time
// another file is shown, as when the arrows move on.
func (m *Model) revealDiffFile(sessionID string) {
	if m.diffFile == m.diffRevealed {
		return
	}
	m.diffRevealed = m.diffFile
	folded := m.diffFolded[sessionID]
	if len(folded) == 0 {
		return
	}
	next := make(map[string]bool, len(folded))
	for k, v := range folded {
		next[k] = v
	}
	for _, dir := range folderChain(m.diffFile) {
		delete(next, dir)
	}
	m.diffFolded[sessionID] = next
}

func (m *Model) diffFolderRow(c *ui.Context, tk *theme.Tokens, sessionID string, n fileNode) {
	row := ui.ButtonBase(c.Key(diffFileKey("dir:"+n.path))).Label(locales.DiffFolderToggle(n.path)).Row().
		Padding(5, 8, 5, float32(8+n.depth*diffTreeIndent)).Gap(4).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(tk.FillTertiary)
	}
	row.Children(func() {
		chevron, folder := lucide.ChevronDown(), lucide.FolderOpen()
		if n.folded {
			chevron, folder = lucide.ChevronRight(), lucide.Folder()
		}
		ui.Icon(c, chevron).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
		ui.Icon(c, folder).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
		ui.Text(c, n.name).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
	})
	if row.Clicked() {
		m.toggleDiffFolder(sessionID, n.path)
	}
}

// toggleDiffFolder folds or unfolds a folder of a session's tree.
func (m *Model) toggleDiffFolder(sessionID, dir string) {
	next := map[string]bool{}
	for k, v := range m.diffFolded[sessionID] {
		next[k] = v
	}
	if next[dir] {
		delete(next, dir)
	} else {
		next[dir] = true
	}
	if m.diffFolded == nil {
		m.diffFolded = map[string]map[string]bool{}
	}
	m.diffFolded[sessionID] = next
}

// diffFileRow is a changed file: its status, its name, optional reviewed badge,
// its review comments and how many lines it adds and takes away.
func (m *Model) diffFileRow(c *ui.Context, tk *theme.Tokens, f gitx.FileChange, name string, depth int, comments []diffComment, reviewed bool) {
	row := ui.ButtonBase(c.Key(diffFileKey(f.Path))).Label(f.Path).Row().
		Padding(6, 8, 6, float32(8+depth*diffTreeIndent)).Gap(6).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if f.Path == m.diffFile {
		row.Background(tk.FillSecondary)
	} else if row.Hovered() {
		row.Background(tk.FillTertiary)
	}
	row.Children(func() {
		ui.Text(c, statusMark(f.Status)).Font("monospace").FontSize(12).TextColor(tk.TextDescription)
		nameCol := tk.Text
		if reviewed {
			nameCol = tk.TextSecondary
		}
		ui.Text(c, name).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(nameCol).SingleLine()
		if reviewed {
			ui.Box(c).Padding(1, 3).Radius(tk.BorderRadiusXS).Background(tk.SuccessBg).Shrink(0).Children(func() {
				ui.Icon(c, lucide.Check()).FontSize(10).TextColor(tk.SuccessText)
			})
		}
		if n := countFileComments(comments, f.Path); n > 0 {
			display.Tag(c, strconv.Itoa(n), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
		}
		if f.Added > 0 {
			ui.Text(c, fmt.Sprintf("+%d", f.Added)).FontSize(11).TextColor(tk.SuccessText).Shrink(0)
		}
		if f.Deleted > 0 {
			ui.Text(c, fmt.Sprintf("−%d", f.Deleted)).FontSize(11).TextColor(tk.ErrorText).Shrink(0)
		}
	})
	if row.Clicked() {
		m.diffFile = f.Path
	}
}

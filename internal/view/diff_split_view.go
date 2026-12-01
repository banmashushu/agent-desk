package view

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

// diffSplitWidth is the diff window's width side by side: each side needs
// room of its own.
const diffSplitWidth = 1320

// diffViewToggle switches the diff between side by side, the default, and
// unified.
func (m *Model) diffViewToggle(c *ui.Context) {
	icon, label := lucide.Rows2(), locales.DiffUnified()
	if m.diffUnified {
		icon, label = lucide.Columns2(), locales.DiffSideBySide()
	}
	if action.ActionIcon(c, icon, small(label)).Label(label).Clicked() {
		m.diffUnified = !m.diffUnified
	}
}

// splitDiffHeader names the two sides above them.
func splitDiffHeader(c *ui.Context, tk *theme.Tokens) {
	ui.Row(c).Gap(1).Children(func() {
		for _, name := range []string{locales.DiffBefore(), locales.DiffAfter()} {
			ui.Text(c, name).Grow(1).Basis(0).Padding(0, 0, 0, diffGutterWidth+6).FontSize(11).FontWeight(500).TextColor(tk.TextDescription)
		}
	})
}

// splitDiffView shows a file's diff lines side by side.
func (m *Model) splitDiffView(c *ui.Context, tk *theme.Tokens, sessionID, file string, lines []string) {
	hunkIndices := make([]int, 0, 8)
	for idx, ln := range lines {
		if strings.HasPrefix(ln, "@@") {
			hunkIndices = append(hunkIndices, idx)
		}
	}
	hunkPos := 0
	for i, r := range splitRows(lines) {
		if r.banner != "" {
			hunkIdx := -1
			if strings.HasPrefix(r.banner, "@@") && hunkPos < len(hunkIndices) {
				hunkIdx = hunkIndices[hunkPos]
				hunkPos++
			}
			ui.Row(c.Key(diffLineKey{file, -1 - i})).Margin(4, 0).Padding(2, 8).Gap(6).AlignItems(ui.Center).
				Background(tk.FillTertiary).Radius(tk.BorderRadiusSM).Children(func() {
				ui.Text(c, r.banner).Grow(1).MinWidth(0).Font("monospace").FontSize(11).
					TextColor(tk.TextDescription).SingleLine()
				if hunkIdx >= 0 {
					if patch := buildSingleHunkPatch(file, lines, hunkIdx); patch != "" {
						if action.ActionIcon(c.Key(diffLineKey{file + ":shunk", hunkIdx}), lucide.Undo2(), small(locales.DiffRevertHunk())).
							Label(locales.DiffRevertHunk()).Clicked() {
							m.revertHunk(sessionID, patch)
						}
					}
				}
			})
			continue
		}
		ui.Row(c.Key(diffLineKey{file, -1 - i})).AlignItems(ui.Stretch).Gap(1).Children(func() {
			m.splitCellView(c, tk, file, r.left)
			m.splitCellView(c, tk, file, r.right)
		})
		for _, cell := range []splitCell{r.left, r.right} {
			if cell.comment {
				m.diffLineExtras(c, tk, sessionID, file, diffLineID(file, cell.idx, cell.dl), cell.dl)
			}
		}
	}
}

// splitCellView is one side of a row: its number and its text, colored as
// IntelliJ colors them, with what changed within the line marked.
func (m *Model) splitCellView(c *ui.Context, tk *theme.Tokens, file string, cell splitCell) {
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
		number := strconv.Itoa(cell.num)
		m.diffGutter(c, tk, number, diffLineLabel(cell.dl), diffLineID(file, cell.idx, cell.dl), cell.comment)
		ui.RichText(c, cellSpans(cell, mark)...).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.Text).Selectable()
	})
}

// cellSpans are a cell's text, with the part that changed marked.
func cellSpans(cell splitCell, mark ui.Color) []ui.Span {
	if cell.to <= cell.from || mark == (ui.Color{}) {
		return []ui.Span{{Text: cell.text}}
	}
	return []ui.Span{
		{Text: cell.text[:cell.from]},
		{Text: cell.text[cell.from:cell.to], Background: mark, Radius: 2},
		{Text: cell.text[cell.to:]},
	}
}

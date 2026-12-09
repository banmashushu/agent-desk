package view

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

func (st *codePreviewState) ensureCSVParsed() ([]string, [][]string, string) {
	src := st.currentText()
	if st.csvCacheDone && st.csvCacheSrc == src {
		return st.csvHeaders, st.csvRows, st.csvErr
	}
	st.csvCacheSrc = src
	st.csvCacheDone = true
	st.csvParseSeq++
	st.csvViewCacheKey = ""
	st.csvViewRows = nil

	delim := ','
	if strings.EqualFold(filepath.Ext(st.relPath), ".tsv") {
		delim = '\t'
	}
	headers, rows, err := parseDelimitedTable(src, delim)
	if err != nil {
		st.csvHeaders = nil
		st.csvRows = nil
		st.csvErr = err.Error()
		return nil, nil, st.csvErr
	}
	st.csvHeaders = headers
	st.csvRows = rows
	st.csvErr = ""
	return headers, rows, ""
}

func parseDelimitedTable(src string, delim rune) ([]string, [][]string, error) {
	clean := strings.TrimPrefix(src, "\uFEFF")
	if strings.TrimSpace(clean) == "" {
		return nil, nil, nil
	}
	r := csv.NewReader(strings.NewReader(clean))
	r.Comma = delim
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	records, err := r.ReadAll()
	if err != nil {
		return nil, nil, err
	}
	if len(records) == 0 {
		return nil, nil, nil
	}
	maxCols := 0
	for _, rec := range records {
		if len(rec) > maxCols {
			maxCols = len(rec)
		}
	}
	if maxCols == 0 {
		return nil, nil, nil
	}
	headers := make([]string, maxCols)
	for i := 0; i < maxCols; i++ {
		if i < len(records[0]) {
			headers[i] = strings.TrimSpace(records[0][i])
		}
		if headers[i] == "" {
			headers[i] = fmt.Sprintf("Col %d", i+1)
		}
	}
	rows := make([][]string, 0, max(len(records)-1, 0))
	for _, rec := range records[1:] {
		row := make([]string, maxCols)
		copy(row, rec)
		rows = append(rows, row)
	}
	return headers, rows, nil
}

func (st *codePreviewState) ensureCSVViewRows(rows [][]string) []int {
	key := fmt.Sprintf("%d\x00%s\x00%s\x00%v", st.csvParseSeq, st.csvFilter, st.csvSort.Column, st.csvSort.Descending)
	if st.csvViewCacheKey == key && st.csvViewRows != nil {
		return st.csvViewRows
	}
	q := strings.ToLower(strings.TrimSpace(st.csvFilter))
	idx := make([]int, 0, len(rows))
	for i, row := range rows {
		if q == "" || rowMatchesFilter(row, q) {
			idx = append(idx, i)
		}
	}
	if sortCol, ok := parseCSVColID(st.csvSort.Column); ok {
		desc := st.csvSort.Descending
		slices.SortStableFunc(idx, func(a, b int) int {
			va, vb := "", ""
			if sortCol < len(rows[a]) {
				va = strings.TrimSpace(rows[a][sortCol])
			}
			if sortCol < len(rows[b]) {
				vb = strings.TrimSpace(rows[b][sortCol])
			}
			c := compareTableCell(va, vb)
			if desc {
				return -c
			}
			return c
		})
	}
	st.csvViewCacheKey = key
	st.csvViewRows = idx
	return idx
}

func rowMatchesFilter(row []string, lowerQuery string) bool {
	for _, cell := range row {
		if strings.Contains(strings.ToLower(cell), lowerQuery) {
			return true
		}
	}
	return false
}

func parseCSVColID(id string) (int, bool) {
	if !strings.HasPrefix(id, "col-") {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(id, "col-"))
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func compareTableCell(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}
	fa, errA := strconv.ParseFloat(a, 64)
	fb, errB := strconv.ParseFloat(b, 64)
	if errA == nil && errB == nil {
		return cmp.Compare(fa, fb)
	}
	return cmp.Compare(strings.ToLower(a), strings.ToLower(b))
}

func estimateCSVColWidth(header string, rows [][]string, col int) float32 {
	maxRunes := utf8.RuneCountInString(header)
	sample := min(len(rows), 40)
	for i := 0; i < sample; i++ {
		if col < len(rows[i]) {
			if n := utf8.RuneCountInString(rows[i][col]); n > maxRunes {
				maxRunes = n
			}
		}
	}
	w := float32(maxRunes)*8.0 + 28.0
	return clampF32(w, 96, 260)
}

func (m *Model) codePreviewTablePane(c *ui.Context, tk *theme.Tokens) {
	st := &m.codePreview
	headers, rows, parseErr := st.ensureCSVParsed()

	ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.BgContainer).Clip().Children(func() {
		if parseErr != "" {
			ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).Gap(6).Padding(20).Children(func() {
				ui.Icon(c, lucide.Table2()).FontSize(20).TextColor(tk.TextDescription)
				ui.Text(c, locales.CodePreviewTableParseFailed()).FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary)
				ui.Text(c, parseErr).Font("monospace").FontSize(11).TextColor(tk.TextDescription)
			})
			return
		}
		if len(headers) == 0 {
			ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).Padding(20).Children(func() {
				ui.Text(c, locales.CodePreviewTableEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			})
			return
		}

		viewRows := st.ensureCSVViewRows(rows)

		// Top bar: format tag + filter input + row/col counts.
		ui.Row(c).Padding(6, 10).Gap(8).AlignItems(ui.Center).Shrink(0).Background(tk.FillQuaternary).Children(func() {
			tag := "CSV"
			if strings.EqualFold(filepath.Ext(st.relPath), ".tsv") {
				tag = "TSV"
			}
			display.Tag(c, tag, display.TagProps{Size: theme.Small}).Shrink(0)
			ui.Box(c).Width(240).Shrink(1).MinWidth(120).Children(func() {
				field.Input(c.Key(codePreviewKey("csv-filter:"+st.fullPath)), &st.csvFilter, field.InputProps{
					Size:        theme.Small,
					Placeholder: locales.CodePreviewTableFilter(),
				}).Label(locales.CodePreviewTableFilter())
			})
			ui.Spacer(c)
			summary := locales.CodePreviewTableRows(strconv.Itoa(len(rows)), strconv.Itoa(len(headers)))
			if strings.TrimSpace(st.csvFilter) != "" {
				summary = locales.CodePreviewTableFiltered(strconv.Itoa(len(viewRows)), strconv.Itoa(len(rows)), strconv.Itoa(len(headers)))
			}
			ui.Text(c, summary).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
		})
		ui.Box(c).Height(1).FillWidth().Background(tk.BorderSecondary).Shrink(0)

		if len(viewRows) == 0 {
			ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).Padding(20).Children(func() {
				ui.Text(c, locales.CodePreviewTableEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			})
			return
		}

		cols := make([]ui.TableColumn, 0, len(headers)+1)
		cols = append(cols, ui.TableColumn{
			Title:     "#",
			ID:        "row-num",
			Width:     48,
			MinWidth:  44,
			Align:     ui.End,
			Fixed:     true,
			RowHeader: true,
		})
		for i, h := range headers {
			cols = append(cols, ui.TableColumn{
				Title:    h,
				ID:       "col-" + strconv.Itoa(i),
				Width:    estimateCSVColWidth(h, rows, i),
				MinWidth: 72,
				Sortable: true,
			})
		}

		st.csvTable.RowHeight = 28
		st.csvTable.Sort = &st.csvSort
		ui.Table(c.Key(codePreviewKey("csv-table:"+st.fullPath)), &st.csvTable, cols, len(viewRows), func(rowIdx, colIdx int) {
			origRow := viewRows[rowIdx]
			if colIdx == 0 {
				ui.Text(c, strconv.Itoa(origRow+1)).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
				return
			}
			val := ""
			if dataCol := colIdx - 1; dataCol < len(rows[origRow]) {
				val = rows[origRow][dataCol]
			}
			ui.Text(c, val).FontSize(12).TextColor(tk.Text).SingleLine().Selectable()
		}).Grow(1).Basis(0).MinHeight(0)
	})
}

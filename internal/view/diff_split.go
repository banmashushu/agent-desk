package view

import (
	"strings"
	"unicode/utf8"
)

// The side-by-side diff, as IntelliJ shows one: the old text on the left,
// the new on the right, a changed line across from what replaced it, and
// blank filler across from a line only one side has.

type cellKind int

const (
	cellEmpty cellKind = iota
	cellContext
	cellDeleted
	cellAdded
)

// splitCell is one side of a row.
type splitCell struct {
	kind cellKind
	// num is the line's number on its side; text is it without its +, -
	// or space.
	num  int
	text string
	// from and to are the bytes of text that changed, when the line has a
	// partner across that it partly shares; to is 0 otherwise.
	from, to int
	// comment marks the side review comments go on, for the unified line
	// at idx, dl.
	comment bool
	idx     int
	dl      numberedDiffLine
}

// splitRow is one row: a banner across both sides, as a hunk's header, or
// a cell on each.
type splitRow struct {
	banner      string
	left, right splitCell
}

// splitRows lays a file's unified diff lines out side by side.
func splitRows(lines []string) []splitRow {
	numbered := numberDiffLines(lines)
	var rows []splitRow
	var dels, adds []splitCell
	flush := func() {
		rows = append(rows, pairCells(dels, adds)...)
		dels, adds = nil, nil
	}
	oldNum, newNum := 0, 0
	for i, l := range lines {
		dl := numbered[i]
		switch {
		case dl.isHunk:
			flush()
			oldNum, newNum, _ = parseHunkStart(l)
			rows = append(rows, splitRow{banner: l})
		case strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---"):
			dels = append(dels, splitCell{kind: cellDeleted, num: oldNum, text: l[1:], comment: dl.lineNum > 0, idx: i, dl: dl})
			oldNum++
		case strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++"):
			adds = append(adds, splitCell{kind: cellAdded, num: newNum, text: l[1:], comment: dl.lineNum > 0, idx: i, dl: dl})
			newNum++
		case strings.HasPrefix(l, " ") || l == "":
			flush()
			text := strings.TrimPrefix(l, " ")
			rows = append(rows, splitRow{
				left:  splitCell{kind: cellContext, num: oldNum, text: text, idx: i, dl: dl},
				right: splitCell{kind: cellContext, num: newNum, text: text, comment: dl.lineNum > 0, idx: i, dl: dl},
			})
			oldNum++
			newNum++
		default: // "\ No newline at end of file", and headers
			flush()
			rows = append(rows, splitRow{banner: l})
		}
	}
	flush()
	return rows
}

// pairCells puts a run of deleted lines across from the added lines that
// replaced them, marking what changed within each pair.
func pairCells(dels, adds []splitCell) []splitRow {
	n := max(len(dels), len(adds))
	rows := make([]splitRow, n)
	for i := range n {
		var r splitRow
		if i < len(dels) {
			r.left = dels[i]
		}
		if i < len(adds) {
			r.right = adds[i]
		}
		if i < len(dels) && i < len(adds) {
			a, b := changedSpans(r.left.text, r.right.text)
			r.left.from, r.left.to = a[0], a[1]
			r.right.from, r.right.to = b[0], b[1]
		}
		rows[i] = r
	}
	return rows
}

// changedSpans are the bytes of a and of b between what they share at
// their start and at their end. Lines that share nothing but blanks, as
// their indent, get no span: the whole line changed.
func changedSpans(a, b string) (sa, sb [2]int) {
	pre := 0
	for pre < len(a) && pre < len(b) {
		ra, na := utf8.DecodeRuneInString(a[pre:])
		rb, _ := utf8.DecodeRuneInString(b[pre:])
		if ra != rb {
			break
		}
		pre += na
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre {
		ra, na := utf8.DecodeLastRuneInString(a[:len(a)-suf])
		rb, _ := utf8.DecodeLastRuneInString(b[:len(b)-suf])
		if ra != rb {
			break
		}
		suf += na
	}
	if strings.TrimSpace(a[:pre]+a[len(a)-suf:]) == "" {
		return sa, sb
	}
	return [2]int{pre, len(a) - suf}, [2]int{pre, len(b) - suf}
}

package view

import (
	"testing"

	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestSplitRowsPairChangesSideBySide(t *testing.T) {
	lines := []string{
		"@@ -10,4 +10,5 @@ func f()",
		" keep",
		"-old one",
		"-old two",
		"+new one",
		" between",
		"+only added",
		"\\ No newline at end of file",
	}
	rows := splitRows(lines)
	if len(rows) != 7 {
		t.Fatalf("rows = %d: %+v", len(rows), rows)
	}
	if rows[0].banner != lines[0] {
		t.Fatalf("hunk banner = %+v", rows[0])
	}
	keep := rows[1]
	if keep.left.kind != cellContext || keep.left.num != 10 || keep.right.num != 10 || keep.left.text != "keep" || keep.left.comment || !keep.right.comment {
		t.Fatalf("context row = %+v", keep)
	}
	pair := rows[2]
	if pair.left.kind != cellDeleted || pair.left.num != 11 || pair.right.kind != cellAdded || pair.right.num != 11 {
		t.Fatalf("paired row = %+v", pair)
	}
	if pair.left.text[pair.left.from:pair.left.to] != "old" || pair.right.text[pair.right.from:pair.right.to] != "new" {
		t.Fatalf("changed spans = %+v / %+v", pair.left, pair.right)
	}
	if rows[3].left.kind != cellDeleted || rows[3].right.kind != cellEmpty || rows[3].left.num != 12 {
		t.Fatalf("unpaired deletion = %+v", rows[3])
	}
	if b := rows[4]; b.left.num != 13 || b.right.num != 12 {
		t.Fatalf("context after = %+v", b)
	}
	if a := rows[5]; a.left.kind != cellEmpty || a.right.kind != cellAdded || a.right.num != 13 {
		t.Fatalf("unpaired addition = %+v", a)
	}
	if rows[6].banner == "" {
		t.Fatalf("no-newline marker = %+v", rows[6])
	}
}

func TestChangedSpanMarksTheMiddle(t *testing.T) {
	a, b := changedSpans("return x + 1", "return y + 1")
	if a != [2]int{7, 8} || b != [2]int{7, 8} {
		t.Fatalf("spans = %v %v", a, b)
	}
	if a, b := changedSpans("\treturn v, nil", "\tif !ok {"); a != [2]int{} || b != [2]int{} {
		t.Fatalf("a shared indent alone marks: %v %v", a, b)
	}
	a, b = changedSpans("abc", "xyz")
	if a != [2]int{} || b != [2]int{} {
		t.Fatalf("all changed still marks: %v %v", a, b)
	}
	a, b = changedSpans("héllo wörld", "héllo world")
	if a != [2]int{8, 10} || b != [2]int{8, 9} {
		t.Fatalf("multibyte spans = %v %v", a, b)
	}
}

func TestTheDiffWindowShowsBothSidesAndSwitchesToUnified(t *testing.T) {
	core := newFakeCore()
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{{Path: "cache.go", Status: "modified", Added: 2, Deleted: 1}},
				Patch: "diff --git a/cache.go b/cache.go\n--- a/cache.go\n+++ b/cache.go\n@@ -10,2 +10,3 @@ func get() {\n-\treturn old(x)\n+\treturn fresh(x)\n+\textra()\n \tcontext()\n",
			},
		},
	}
	m := NewModel(core)
	tt := newTester(t, m)
	if err := tt.Click(locales.ChangesExpand()); err != nil {
		t.Fatalf("open the diff: %v", err)
	}
	tt.Frame()
	for _, want := range []string{locales.DiffBefore(), locales.DiffAfter(), "\treturn old(x)", "\treturn fresh(x)", "\textra()"} {
		if !tt.HasText(want) {
			t.Fatalf("side by side lacks %q: %q", want, tt.Texts())
		}
	}
	before, _ := tt.Find("\treturn old(x)")
	after, _ := tt.Find("\treturn fresh(x)")
	if after.X <= before.X || abs32(after.Y-before.Y) > 1 {
		t.Fatalf("the changed line is not across from its old text: before %+v, after %+v", before, after)
	}
	// Comments still go on a line, by its number.
	if err := tt.Click(locales.DiffAddComment("-10")); err != nil {
		t.Fatalf("comment on the old line: %v", err)
	}
	tt.Frame()
	m.diffCommentDraft = "why rename?"
	tt.Frame()
	if err := tt.Click(locales.DiffCommentSave()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if cs := m.diffComments["s-claude"]; len(cs) != 1 || cs[0].Line != 10 || !cs[0].OldLine {
		t.Fatalf("comments = %+v", cs)
	}
	if err := tt.Click(locales.DiffUnified()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("-\treturn old(x)") || tt.HasText(locales.DiffBefore()) || !tt.HasText("why rename?") {
		t.Fatalf("unified view = %q", tt.Texts())
	}
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

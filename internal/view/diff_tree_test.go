package view

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func treeShape(rows []fileNode) string {
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(strings.Repeat("  ", r.depth))
		if r.file == nil {
			b.WriteString(r.name + "/")
		} else {
			b.WriteString(r.name)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func TestFileTreeRowsGroupByFolder(t *testing.T) {
	files := []gitx.FileChange{
		{Path: "internal/view/diff_modal.go"},
		{Path: "internal/view/slash_hints.go"},
		{Path: "go.mod"},
		{Path: "internal/view/diff/split.go"},
		{Path: "locales/en.json"},
		{Path: "internal/agent/attach.go"},
	}
	want := "" +
		"internal/\n" +
		"  agent/\n" +
		"    attach.go\n" +
		"  view/\n" +
		"    diff/\n" +
		"      split.go\n" +
		"    diff_modal.go\n" +
		"    slash_hints.go\n" +
		"locales/\n" +
		"  en.json\n" +
		"go.mod\n"
	if got := treeShape(fileTreeRows(files, nil)); got != want {
		t.Fatalf("tree =\n%s\nwant\n%s", got, want)
	}
}

func TestAChainOfLoneFoldersShowsAsOne(t *testing.T) {
	files := []gitx.FileChange{{Path: "internal/view/a.go"}, {Path: "internal/view/b.go"}}
	rows := fileTreeRows(files, nil)
	if got := treeShape(rows); got != "internal/view/\n  a.go\n  b.go\n" {
		t.Fatalf("tree =\n%s", got)
	}
	if rows[0].path != "internal/view" || rows[1].path != "internal/view/a.go" {
		t.Fatalf("paths = %q, %q", rows[0].path, rows[1].path)
	}
}

func TestAFoldedFolderHidesWhatIsUnderIt(t *testing.T) {
	files := []gitx.FileChange{{Path: "a/x/1.go"}, {Path: "a/y.go"}, {Path: "b.go"}}
	rows := fileTreeRows(files, map[string]bool{"a/x": true})
	if got := treeShape(rows); got != "a/\n  x/\n  y.go\nb.go\n" {
		t.Fatalf("tree =\n%s", got)
	}
	if !rows[1].folded {
		t.Fatal("the folded folder does not say so")
	}
	if got := treeShape(fileTreeRows(files, map[string]bool{"a": true})); got != "a/\nb.go\n" {
		t.Fatalf("tree =\n%s", got)
	}
}

func TestFoldersAboveAFile(t *testing.T) {
	if got := folderChain("internal/view/diff_modal.go"); strings.Join(got, ",") != "internal,internal/view" {
		t.Fatalf("chain = %v", got)
	}
	if got := folderChain("go.mod"); len(got) != 0 {
		t.Fatalf("chain = %v", got)
	}
}

func TestTheDiffFileListFoldsAndSwitchesToFlat(t *testing.T) {
	core := newFakeCore()
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{
					{Path: "internal/view/diff_modal.go", Status: "modified", Added: 1, Deleted: 1},
					{Path: "internal/view/slash_hints.go", Status: "modified", Added: 1},
					{Path: "go.mod", Status: "modified", Added: 1},
				},
				Patch: "diff --git a/internal/view/diff_modal.go b/internal/view/diff_modal.go\n--- a/internal/view/diff_modal.go\n+++ b/internal/view/diff_modal.go\n@@ -1,1 +1,1 @@\n-a\n+b\n" +
					"diff --git a/internal/view/slash_hints.go b/internal/view/slash_hints.go\n--- a/internal/view/slash_hints.go\n+++ b/internal/view/slash_hints.go\n@@ -1,0 +1,1 @@\n+c\n" +
					"diff --git a/go.mod b/go.mod\n--- a/go.mod\n+++ b/go.mod\n@@ -1,0 +1,1 @@\n+d\n",
			},
		},
	}
	m := NewModel(core)
	tt := newTester(t, m)
	// The side panel names the files too: the window's list adds one each.
	inPanel, inPanelModal := countText(tt, "slash_hints.go"), countText(tt, "diff_modal.go")
	if err := tt.Click(locales.ChangesExpand()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	folder := locales.DiffFolderToggle("internal/view")
	for _, want := range []string{locales.DiffFileCount("3"), folder} {
		if !shows(tt, want) {
			t.Fatalf("the tree lacks %q: %q", want, tt.Texts())
		}
	}
	if countText(tt, "slash_hints.go") != inPanel+1 || countText(tt, "diff_modal.go") != inPanelModal+1 {
		t.Fatalf("the tree does not name its files: %q", tt.Texts())
	}
	if err := tt.Click(folder); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if countText(tt, "slash_hints.go") != inPanel {
		t.Fatal("a folded folder still shows its files")
	}
	// The arrows follow the tree; moving on to a file in a folded folder
	// unfolds it.
	m.diffFile = "internal/view/slash_hints.go"
	tt.Frame()
	clickLastNamed(t, tt, locales.DiffNextFile())
	tt.Frame()
	if m.diffFile != "go.mod" {
		t.Fatalf("next after the folder's last file = %q", m.diffFile)
	}
	clickLastNamed(t, tt, locales.DiffNextFile())
	tt.Frame()
	if m.diffFile != "internal/view/diff_modal.go" || countText(tt, "slash_hints.go") != inPanel+1 {
		t.Fatalf("file %q, texts %q", m.diffFile, tt.Texts())
	}
	if err := tt.Click(locales.DiffShowFlat()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if shows(tt, folder) || countText(tt, "diff_modal.go") != inPanelModal || !shows(tt, locales.DiffShowTree()) {
		t.Fatalf("the flat list = %q", tt.Texts())
	}
}

// countText is how many times the last frame shows exactly s.
func countText(tt *ui.Tester, s string) int {
	n := 0
	for _, t := range tt.Texts() {
		if t == s {
			n++
		}
	}
	return n
}

// shows reports whether an element shows or is labeled exactly s.
func shows(tt *ui.Tester, s string) bool {
	_, ok := tt.Find(s)
	return ok
}

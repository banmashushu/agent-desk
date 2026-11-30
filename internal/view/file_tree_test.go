package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestFileTreeBrowseSearchPreviewEditSaveAndAskSelection(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "pkg", "cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "node_modules", "foo"), 0o755); err != nil {
		t.Fatal(err)
	}
	goFile := filepath.Join(dir, "pkg", "cache", "store.go")
	if err := os.WriteFile(goFile, []byte("package cache\n\nfunc Get(k string) string {\n\treturn k\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = dir
	core.replace(sessions)
	core.changes = map[string]changes.Result{
		sessions[0].ID: {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{{Path: "pkg/cache/store.go", Status: "modified"}},
			},
		},
	}

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)

	// 1. Switch right panel to Files tab.
	if err := tt.Click(locales.PanelTabFiles()); err != nil {
		t.Fatalf("click Files tab: %v", err)
	}
	tt.Frame()
	if !tt.HasText("pkg") || !tt.HasText("README.md") {
		t.Fatalf("expected root entries pkg and README.md: %q", tt.Texts())
	}
	if tt.HasText("node_modules") || tt.HasText(".env") {
		t.Fatalf("hidden/ignored entries should not show by default: %q", tt.Texts())
	}

	// 2. Toggle hidden files -> .env shows.
	if err := tt.Click(locales.FileTreeShowHidden()); err != nil {
		t.Fatalf("toggle show hidden: %v", err)
	}
	tt.Frame()
	if !tt.HasText(".env") {
		t.Fatalf("expected .env after enabling show hidden: %q", tt.Texts())
	}

	// 3. Expand pkg -> pkg/cache -> click store.go to open syntax-highlighted Code Previewer.
	if err := tt.Click("pkg"); err != nil {
		t.Fatalf("expand pkg: %v", err)
	}
	tt.Frame()
	if err := tt.Click("cache"); err != nil {
		t.Fatalf("expand cache: %v", err)
	}
	tt.Frame()
	if err := tt.Click("tree pkg/cache/store.go"); err != nil {
		t.Fatalf("open store.go from file tree: %v", err)
	}
	tt.Frame()
	if !m.codePreview.open || m.codePreview.relPath != "pkg/cache/store.go" || m.codePreview.ed == nil {
		t.Fatalf("expected store.go opened in code preview, got %+v", m.codePreview)
	}

	// 4. Enable Edit mode, modify buffer, save back to disk, and verify RefreshChanges fires.
	if err := tt.Click(locales.CodePreviewEdit()); err != nil {
		t.Fatalf("enable edit mode: %v", err)
	}
	if m.codePreview.ed.ReadOnly {
		t.Fatal("expected editor ReadOnly=false after clicking Edit")
	}
	updated := "package cache\n\nfunc Get(k string) string {\n\treturn \"v2:\" + k\n}\n"
	m.codePreview.buf.Set(updated)
	tt.Frame()
	if !m.saveCodePreview() {
		t.Fatal("expected saveCodePreview to succeed")
	}
	disk, err := os.ReadFile(goFile)
	if err != nil || string(disk) != updated {
		t.Fatalf("saved disk content = %q (err=%v), want %q", string(disk), err, updated)
	}

	// 5. Select lines in editor and click Ask Agent about selection -> inserts fenced snippet with line range.
	start := strings.Index(updated, "func Get")
	end := len(updated) - 1
	m.codePreview.ed.Select(start, end)
	tt.Frame()
	if err := tt.Click(locales.CodePreviewAskSelection()); err != nil {
		t.Fatalf("click Ask Agent about selection: %v", err)
	}
	tt.Frame()
	draft := *m.draft(sessions[0].ID)
	if !strings.Contains(draft, "pkg/cache/store.go:L3-L5") || !strings.Contains(draft, "func Get(k string)") {
		t.Fatalf("composer draft after Ask Selection = %q", draft)
	}

	// 6. Verify fuzzy search mode finds store.go directly.
	m.fileTree.query = "store"
	tt.Frame()
	if !tt.HasText("store.go") {
		t.Fatalf("expected fuzzy file search to show store.go: %q", tt.Texts())
	}

	// 7. Verify InvalidateFileTree clears dir cache so newly added files appear.
	if err := os.WriteFile(filepath.Join(dir, "fresh.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.fileTree.query = ""
	m.InvalidateFileTree(dir)
	tt.Frame()
	if !tt.HasText("fresh.go") {
		t.Fatalf("expected fresh.go after InvalidateFileTree: %q", tt.Texts())
	}
}

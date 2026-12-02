package view

import (
	"path/filepath"
	"testing"

	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

// TestFilesOfASessionInASubfolderOpenFromTheRepositoryTop finds a changed
// file under the repository's top, which git names it from, not under the
// folder the session works in.
func TestFilesOfASessionInASubfolderOpenFromTheRepositoryTop(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = "/repo/pkg"
	core.replace(sessions)
	core.changes = map[string]changes.Result{"s-claude": {State: changes.Ready, Changes: gitx.Changes{
		Root:  "/repo",
		Files: []gitx.FileChange{{Path: "pkg/main.go", Status: "modified", Added: 1}},
	}}}
	m := NewModel(core)
	var opened []string
	m.openEditor = func(_, target string) error { opened = append(opened, target); return nil }
	tt := newTester(t, m)
	if err := tt.Click(locales.CodePreviewOpen("pkg/main.go")); err != nil {
		t.Fatal(err)
	}
	if m.codePreview.cwd != "/repo" || m.codePreview.relPath != "pkg/main.go" {
		t.Fatalf("preview of %q in %q", m.codePreview.relPath, m.codePreview.cwd)
	}
	m.codePreview.open = false
	tt.Frame()
	ed := m.activeEditor()
	if err := tt.Click(locales.OpenInEditor(ed.Name) + " pkg/main.go"); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || filepath.ToSlash(opened[0]) != "/repo/pkg/main.go" {
		t.Fatalf("opened = %v", opened)
	}
}

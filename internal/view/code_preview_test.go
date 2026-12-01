package view

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func writeTestFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func newPreviewModel(dir string) *Model {
	core := &fakeCore{sessions: []agent.Snapshot{
		{ID: "s1", Provider: agent.Claude, Cwd: dir, Status: agent.StatusIdle},
	}}
	m := NewModel(core)
	m.Refresh()
	return m
}

// focusPreviewEditor clicks into the editor's text, below the toolbar, so
// keys go to the editor as they do when the user types in it.
func focusPreviewEditor(t *testing.T, tt *ui.Tester, m *Model) {
	t.Helper()
	bar, ok := tt.Find(locales.CodePreviewWrap())
	if !ok {
		t.Fatalf("no toolbar in %q", tt.Texts())
	}
	tt.ClickAt(bar.X, bar.Y+bar.H+60)
	tt.Frame()
	if !m.codePreview.ed.Focused() {
		t.Fatal("the editor did not take the focus")
	}
}

func TestCodePreviewRefusesLinksOutOfTheFolder(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	writeTestFile(t, secret, "top secret\n")
	if err := os.Symlink(secret, filepath.Join(root, "leak.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	m := newPreviewModel(root)
	for _, rel := range []string{"leak.txt", "out/secret.txt"} {
		m.OpenCodePreview("s1", root, rel)
		if m.codePreview.problem != locales.CodePreviewFailed() || m.codePreview.buf != nil {
			t.Fatalf("%s: problem %q, read %v", rel, m.codePreview.problem, m.codePreview.buf != nil)
		}
	}
}

func TestCodePreviewSaveRefusesALinkSwappedIn(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	writeTestFile(t, secret, "top secret\n")
	file := filepath.Join(root, "main.go")
	writeTestFile(t, file, "package main\n")
	m := newPreviewModel(root)
	m.OpenCodePreview("s1", root, "main.go")
	if m.codePreview.problem != "" || m.codePreview.buf == nil {
		t.Fatalf("open: problem %q", m.codePreview.problem)
	}
	// The file turns into a link out of the folder after it was opened.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, file); err != nil {
		t.Fatal(err)
	}
	m.codePreview.buf.Set("overwritten\n")
	if m.saveCodePreview() {
		t.Fatal("save reported success through a link out of the folder")
	}
	if got := readTestFile(t, secret); got != "top secret\n" {
		t.Fatalf("file outside the folder = %q", got)
	}
	// A link to a file not made yet must not create it outside either.
	planted := filepath.Join(outside, "planted.txt")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(planted, file); err != nil {
		t.Fatal(err)
	}
	if m.saveCodePreview() {
		t.Fatal("save reported success through a dangling link")
	}
	if _, err := os.Lstat(planted); !os.IsNotExist(err) {
		t.Fatalf("save created a file outside the folder: %v", err)
	}
}

func TestCodePreviewSaveRecreatesADeletedFile(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "main.go")
	writeTestFile(t, file, "package main\n")
	m := newPreviewModel(root)
	m.OpenCodePreview("s1", root, "main.go")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	m.codePreview.buf.Set("package again\n")
	if !m.saveCodePreview() || readTestFile(t, file) != "package again\n" {
		t.Fatal("save did not write the file back")
	}
}

func TestCodePreviewOpensAndSavesPlainFilesAndInnerLinks(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "main.go")
	writeTestFile(t, file, "package main\n")
	if err := os.Symlink("main.go", filepath.Join(root, "alias.go")); err != nil {
		t.Fatal(err)
	}
	m := newPreviewModel(root)
	m.OpenCodePreview("s1", root, "main.go")
	if m.codePreview.problem != "" || m.codePreview.buf == nil {
		t.Fatalf("open: problem %q", m.codePreview.problem)
	}
	m.codePreview.buf.Set("package main\n\nfunc main() {}\n")
	if !m.saveCodePreview() {
		t.Fatal("save of a plain file failed")
	}
	if got := readTestFile(t, file); got != "package main\n\nfunc main() {}\n" {
		t.Fatalf("saved %q", got)
	}
	// A link that stays inside the folder still opens.
	m.OpenCodePreview("s1", root, "alias.go")
	if m.codePreview.problem != "" || m.codePreview.raw != "package main\n\nfunc main() {}\n" {
		t.Fatalf("inner link: problem %q, raw %q", m.codePreview.problem, m.codePreview.raw)
	}
}

func TestCodePreviewSaveShortcutWritesTheFile(t *testing.T) {
	for _, mods := range []ui.Modifiers{ui.Super, ui.Ctrl} {
		root := t.TempDir()
		file := filepath.Join(root, "main.go")
		writeTestFile(t, file, "package main\n")
		m := newPreviewModel(root)
		m.OpenCodePreview("s1", root, "main.go")
		tt := newTester(t, m)
		if err := tt.Click(locales.CodePreviewEdit()); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		focusPreviewEditor(t, tt, m)
		tt.Type("// note\n")
		tt.Frame()
		if !m.codePreview.buf.Modified() {
			t.Fatalf("typing did not edit the buffer: %q", m.codePreview.buf.String())
		}
		want := m.codePreview.buf.String()
		tt.Key(mods, ui.KeyS)
		tt.Frame()
		if got := readTestFile(t, file); got != want {
			t.Fatalf("mods %v: disk = %q, want %q", mods, got, want)
		}
		if m.codePreview.buf.Modified() {
			t.Fatalf("mods %v: buffer still modified after the shortcut", mods)
		}
	}
}

func TestCodePreviewCloseKeepsUnsavedEdits(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "main.go")
	writeTestFile(t, file, "package main\n")
	m := newPreviewModel(root)
	m.OpenCodePreview("s1", root, "main.go")
	tt := newTester(t, m)
	if err := tt.Click(locales.CodePreviewEdit()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	focusPreviewEditor(t, tt, m)
	tt.Type("// draft\n")
	tt.Frame()
	edited := m.codePreview.buf.String()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if m.codePreview.open {
		t.Fatal("Escape did not close the preview")
	}
	tt.Frame()
	if !tt.HasText(locales.CodePreviewDraftKept()) {
		t.Fatalf("no note that the edits were kept in %q", tt.Texts())
	}
	if got := readTestFile(t, file); got != "package main\n" {
		t.Fatalf("closing wrote the file: %q", got)
	}
	// Another file opened in between must not drop the draft either.
	writeTestFile(t, filepath.Join(root, "other.go"), "package other\n")
	m.OpenCodePreview("s1", root, "other.go")
	m.OpenCodePreview("s1", root, "main.go")
	tt.Frame()
	if m.codePreview.buf == nil || m.codePreview.buf.String() != edited {
		t.Fatalf("reopened without the unsaved edits: %+v", m.codePreview)
	}
	if !m.codePreview.buf.Modified() || !m.codePreview.editing || m.codePreview.ed.ReadOnly {
		t.Fatal("the restored draft should be modified and editable")
	}
	if !m.saveCodePreview() || readTestFile(t, file) != edited {
		t.Fatal("saving the restored draft failed")
	}
	m.OpenCodePreview("s1", root, "main.go")
	if m.codePreview.buf.Modified() {
		t.Fatal("a saved draft came back again")
	}
}

func TestCodePreviewDraftOfAFileChangedSinceWarns(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "main.go")
	writeTestFile(t, file, "package main\n")
	m := newPreviewModel(root)
	m.OpenCodePreview("s1", root, "main.go")
	m.codePreview.buf.Set("package mine\n")
	m.codePreview.open = false
	// An agent changes the file while the edits wait.
	writeTestFile(t, file, "package agent\n")
	m.OpenCodePreview("s1", root, "main.go")
	if m.codePreview.buf.String() != "package mine\n" || !m.codePreview.buf.Modified() {
		t.Fatalf("draft not restored: %q", m.codePreview.buf.String())
	}
	if len(m.toasts) != 1 || m.toasts[0].Title != locales.CodePreviewDraftStale() {
		t.Fatalf("toasts = %+v", m.toasts)
	}
}

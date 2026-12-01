package view

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/locales"
)

func TestCodePreviewOverwritesOutsideChangesOnlyOnceChosen(t *testing.T) {
	m, file := editAndChangeOutside(t)
	if m.saveCodePreview() || !m.codePreview.conflict {
		t.Fatal("save did not stop to ask about the outside change")
	}
	if !m.overwriteCodePreview() {
		t.Fatal("overwrite failed")
	}
	if got := readTestFile(t, file); got != "package mine\n" {
		t.Fatalf("disk = %q after choosing to overwrite", got)
	}
	if m.codePreview.conflict || m.codePreview.buf.Modified() {
		t.Fatal("the question or the unsaved mark stayed after overwriting")
	}
	// The saved text is now what the file holds: the next save does not ask.
	m.codePreview.buf.Set("package mine2\n")
	if !m.saveCodePreview() || readTestFile(t, file) != "package mine2\n" {
		t.Fatal("a save after overwriting asked again or failed")
	}
}

func TestCodePreviewReloadShowsTheNewerTextAndUndoBringsEditsBack(t *testing.T) {
	m, file := editAndChangeOutside(t)
	if m.saveCodePreview() {
		t.Fatal("save overwrote the outside change")
	}
	m.reloadCodePreview()
	if got := m.codePreview.buf.String(); got != "package agent\n" || m.codePreview.buf.Modified() {
		t.Fatalf("reload shows %q, modified %v", got, m.codePreview.buf.Modified())
	}
	if m.codePreview.conflict || readTestFile(t, file) != "package agent\n" {
		t.Fatal("reload left the question up or wrote the file")
	}
	if !m.codePreview.buf.Undo() || m.codePreview.buf.String() != "package mine\n" {
		t.Fatalf("undo did not bring the edits back: %q", m.codePreview.buf.String())
	}
	// Saving them now replaces the text the user has seen, so it does not ask.
	if !m.saveCodePreview() || readTestFile(t, file) != "package mine\n" {
		t.Fatal("saving the edits brought back failed")
	}
}

func TestCodePreviewStaleDraftAsksBeforeSaving(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "main.go")
	writeTestFile(t, file, "package main\n")
	m := newPreviewModel(root)
	m.OpenCodePreview("s1", root, "main.go")
	m.codePreview.buf.Set("package mine\n")
	m.codePreview.open = false
	m.codePreviewClosed()
	writeTestFile(t, file, "package agent\n")
	m.OpenCodePreview("s1", root, "main.go")
	if m.codePreview.buf.String() != "package mine\n" {
		t.Fatalf("draft not restored: %q", m.codePreview.buf.String())
	}
	if m.saveCodePreview() || !m.codePreview.conflict {
		t.Fatal("saving a draft over a newer file did not ask")
	}
	if got := readTestFile(t, file); got != "package agent\n" {
		t.Fatalf("disk = %q", got)
	}
}

func TestCodePreviewConflictBarOffersTheChoice(t *testing.T) {
	for _, choice := range []string{locales.CodePreviewOverwrite(), locales.CodePreviewReload(), locales.QuitCancel()} {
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
		edited := m.codePreview.buf.String()
		writeTestFile(t, file, "package agent\n")
		tt.Key(ui.Super, ui.KeyS)
		tt.Frame()
		if !tt.HasText(locales.CodePreviewConflictTitle()) {
			t.Fatalf("no question about the outside change in %q", tt.Texts())
		}
		if got := readTestFile(t, file); got != "package agent\n" {
			t.Fatalf("save overwrote the outside change: %q", got)
		}
		if err := tt.Click(choice); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if tt.HasText(locales.CodePreviewConflictTitle()) {
			t.Fatalf("%s: the question stayed up", choice)
		}
		disk, shown := "package agent\n", edited
		switch choice {
		case locales.CodePreviewOverwrite():
			disk = edited
		case locales.CodePreviewReload():
			shown = "package agent\n"
		}
		if got := readTestFile(t, file); got != disk {
			t.Fatalf("%s: disk = %q, want %q", choice, got, disk)
		}
		if got := m.codePreview.buf.String(); got != shown {
			t.Fatalf("%s: editor shows %q, want %q", choice, got, shown)
		}
	}
}

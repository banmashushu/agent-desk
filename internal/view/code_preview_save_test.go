package view

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// editAndChangeOutside opens main.go, edits it in the preview, then has
// something else write the file, as an agent or a git checkout would.
func editAndChangeOutside(t *testing.T) (*Model, string) {
	t.Helper()
	root := t.TempDir()
	file := filepath.Join(root, "main.go")
	writeTestFile(t, file, "package main\n")
	m := newPreviewModel(root)
	m.OpenCodePreview("s1", root, "main.go")
	if m.codePreview.problem != "" || m.codePreview.buf == nil {
		t.Fatalf("open: problem %q", m.codePreview.problem)
	}
	m.codePreview.editing = true
	m.codePreview.buf.Set("package mine\n")
	writeTestFile(t, file, "package agent\n")
	return m, file
}

// failPreviewWrites makes every save write half its bytes, then fail, as
// when the disk fills up.
func failPreviewWrites(t *testing.T) {
	t.Helper()
	orig := writePreviewData
	t.Cleanup(func() { writePreviewData = orig })
	writePreviewData = func(w io.Writer, data []byte) error {
		if _, err := w.Write(data[:len(data)/2]); err != nil {
			return err
		}
		return errors.New("no space left on device")
	}
}

// assertNoTempFiles fails when a save left a file of its own in dir.
func assertNoTempFiles(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("folder holds %q, want %q", names, want)
	}
}

func TestCodePreviewSaveDoesNotOverwriteChangesMadeOutside(t *testing.T) {
	m, file := editAndChangeOutside(t)
	if m.saveCodePreview() {
		t.Fatal("save reported success over changes made outside the preview")
	}
	if got := readTestFile(t, file); got != "package agent\n" {
		t.Fatalf("disk = %q: the outside change was overwritten", got)
	}
	if got := m.codePreview.buf.String(); got != "package mine\n" || !m.codePreview.buf.Modified() {
		t.Fatalf("the edits were lost: %q", got)
	}
}

func TestCodePreviewFailedWriteLeavesTheFileIntact(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "main.go")
	const orig = "package main\n\nfunc main() {}\n"
	writeTestFile(t, file, orig)
	m := newPreviewModel(root)
	m.OpenCodePreview("s1", root, "main.go")
	failPreviewWrites(t)
	m.codePreview.buf.Set("package edited\n\nfunc main() { println() }\n")
	if m.saveCodePreview() {
		t.Fatal("save reported success though the write failed")
	}
	if got := readTestFile(t, file); got != orig {
		t.Fatalf("a failed write changed the file: %q", got)
	}
	if !m.codePreview.buf.Modified() {
		t.Fatal("a failed save marked the edits saved")
	}
	assertNoTempFiles(t, root, "main.go")
}

func TestCodePreviewSaveInAReadOnlyFolderLeavesTheFileIntact(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("POSIX read-only directory mode is not enforced here")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "pkg")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "main.go")
	writeTestFile(t, file, "package main\n")
	m := newPreviewModel(root)
	m.OpenCodePreview("s1", root, "pkg/main.go")
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	m.codePreview.buf.Set("package edited\n")
	if m.saveCodePreview() {
		t.Fatal("save reported success though no file could be written beside the old one")
	}
	if got := readTestFile(t, file); got != "package main\n" {
		t.Fatalf("a failed save changed the file: %q", got)
	}
	assertNoTempFiles(t, dir, "main.go")
}

func TestCodePreviewSaveRefusesALinkSwappedInWhileWriting(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	writeTestFile(t, secret, "top secret\n")
	file := filepath.Join(root, "main.go")
	writeTestFile(t, file, "package main\n")
	m := newPreviewModel(root)
	m.OpenCodePreview("s1", root, "main.go")
	// The file turns into a link out of the folder while the new text is written.
	orig := writePreviewData
	t.Cleanup(func() { writePreviewData = orig })
	writePreviewData = func(w io.Writer, data []byte) error {
		if err := os.Remove(file); err != nil {
			return err
		}
		if err := os.Symlink(secret, file); err != nil {
			return err
		}
		return orig(w, data)
	}
	m.codePreview.buf.Set("overwritten\n")
	if m.saveCodePreview() {
		t.Fatal("save reported success though the file became a link out of the folder")
	}
	if got := readTestFile(t, secret); got != "top secret\n" {
		t.Fatalf("file outside the folder = %q", got)
	}
	if target, err := os.Readlink(file); err != nil || target != secret {
		t.Fatalf("the link was replaced: %q, %v", target, err)
	}
	assertNoTempFiles(t, root, "main.go")
}

func TestCodePreviewSaveKeepsTheFileMode(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "run.sh")
	writeTestFile(t, file, "#!/bin/sh\n")
	if err := os.Chmod(file, 0o750); err != nil {
		t.Fatal(err)
	}
	m := newPreviewModel(root)
	m.OpenCodePreview("s1", root, "run.sh")
	m.codePreview.buf.Set("#!/bin/sh\necho hi\n")
	if !m.saveCodePreview() {
		t.Fatal("save failed")
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if (runtime.GOOS != "windows" && info.Mode().Perm() != 0o750) || readTestFile(t, file) != "#!/bin/sh\necho hi\n" {
		t.Fatalf("mode %v, text %q", info.Mode().Perm(), readTestFile(t, file))
	}
	assertNoTempFiles(t, root, "run.sh")
}

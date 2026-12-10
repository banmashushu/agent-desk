package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir %s: %v", dir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("leftover temporary file in %s: %s", dir, e.Name())
		}
	}
}

func TestWriteFileAtomicCleansTempOnWriteError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := WriteFileAtomic(path, []byte("original")); err != nil {
		t.Fatal(err)
	}

	wantErr := errors.New("simulated write failure")
	committed, err := writeFileAtomic(path, func(f *os.File) error {
		_, _ = f.Write([]byte("partial"))
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("err = %v, want %v", err, wantErr)
	}
	if committed {
		t.Fatal("committed = true on write error")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "original" {
		t.Fatalf("target content = %q (err=%v), want original", got, err)
	}
	assertNoTempFiles(t, dir)
}

func TestWriteFileAtomicCleansTempOnRenameError(t *testing.T) {
	dir := t.TempDir()
	// Make target path a non-empty directory so os.Rename fails on every platform.
	targetDir := filepath.Join(dir, "state.json")
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	committed, err := writeFileAtomic(targetDir, func(f *os.File) error {
		_, err := f.Write([]byte("new"))
		return err
	})
	if err == nil {
		t.Fatal("expected rename error when target is a directory")
	}
	if committed {
		t.Fatal("committed = true on rename error")
	}
	assertNoTempFiles(t, dir)
}

func TestWriteFileAtomicCommittedPreservedOnSyncDirError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := WriteFileAtomic(path, []byte("before")); err != nil {
		t.Fatal(err)
	}

	syncErr := errors.New("simulated dir sync error")
	origSync := syncDirFn
	syncDirFn = func(string) error { return syncErr }
	t.Cleanup(func() { syncDirFn = origSync })

	committed, err := writeFileAtomic(path, func(f *os.File) error {
		_, err := f.Write([]byte("after"))
		return err
	})
	if !errors.Is(err, syncErr) {
		t.Fatalf("err = %v, want %v", err, syncErr)
	}
	if !committed {
		t.Fatal("committed = false when rename already succeeded")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "after" {
		t.Fatalf("target content = %q (err=%v), want after (must not unlink after commit)", got, err)
	}
	assertNoTempFiles(t, dir)
}

func TestWriteFileAtomicCleansTempOnWritePanic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := WriteFileAtomic(path, []byte("stable")); err != nil {
		t.Fatal(err)
	}

	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		_, _ = writeFileAtomic(path, func(f *os.File) error {
			_, _ = f.Write([]byte("boom"))
			panic("write panic")
		})
	}()
	if !panicked {
		t.Fatal("expected panic to propagate")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "stable" {
		t.Fatalf("target content = %q (err=%v), want stable", got, err)
	}
	assertNoTempFiles(t, dir)
}

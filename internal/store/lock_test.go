package store

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOneAgentDeskAtATimeUsesAFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	release, err := LockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LockDir(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock = %v", err)
	}
	release()
	again, err := LockDir(dir)
	if err != nil {
		t.Fatalf("after release = %v", err)
	}
	again()
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(filepath.Join(dir, "lock"))
		if info.Mode().Perm() != filePerm {
			t.Fatalf("lock mode = %o", info.Mode().Perm())
		}
	}
}

func TestLockDirFailsUnderAFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, nil, 0o600)
	if _, err := LockDir(filepath.Join(file, "state")); err == nil || errors.Is(err, ErrLocked) {
		t.Fatalf("err = %v", err)
	}
}

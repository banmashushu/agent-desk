// Package store keeps agent-desk's own state on disk, under a private
// directory: files are written whole and atomically, readable only by the
// user, since they can hold what agents printed.
package store

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

const (
	dirPerm  = 0o700
	filePerm = 0o600
)

// WriteFileAtomic writes data to path: to a temporary file in the same
// directory, synced, then renamed over path, so a crash leaves either the
// old content or the new. Missing directories are made private.
func WriteFileAtomic(path string, data []byte) error {
	_, err := writeFileAtomic(path, func(f *os.File) error {
		_, err := f.Write(data)
		return err
	})
	return err
}

// syncDirFn is overridden in unit tests to simulate post-rename directory sync failures.
var syncDirFn = syncDir

// writeFileAtomic also reports whether the rename committed the new file.
// A subsequent directory sync can fail after the new file is already visible.
func writeFileAtomic(path string, write func(*os.File) error) (bool, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return false, fmt.Errorf("store: make %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return false, fmt.Errorf("store: temp file in %s: %w", dir, err)
	}
	name := tmp.Name()
	closed := false
	committed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if !committed {
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(filePerm); err != nil {
		return false, fmt.Errorf("store: chmod %s: %w", name, err)
	}
	if err := write(tmp); err != nil {
		return false, fmt.Errorf("store: write %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		return false, fmt.Errorf("store: sync %s: %w", name, err)
	}
	closeErr := tmp.Close()
	closed = true
	if closeErr != nil {
		return false, fmt.Errorf("store: close %s: %w", name, closeErr)
	}
	if err := os.Rename(name, path); err != nil {
		return false, fmt.Errorf("store: rename to %s: %w", path, err)
	}
	committed = true
	return true, syncDirFn(dir)
}

// syncDir makes a rename in dir durable: without it a crash can undo the
// rename even though the file's own content was synced.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		// Windows rejects FlushFileBuffers on directory handles with
		// ERROR_ACCESS_DENIED; NTFS metadata updates are journaled.
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("store: open %s: %w", dir, err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("store: sync %s: %w", dir, err)
	}
	return nil
}

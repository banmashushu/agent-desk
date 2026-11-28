package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// ErrLocked is returned when another agent-desk uses the directory.
var ErrLocked = errors.New("store: another agent-desk is using this folder")

// LockDir takes the lock of dir, so only one agent-desk at a time keeps its
// state there, whatever its build is named. The system lets go of it when
// the process ends, also when it crashes; release lets go sooner.
func LockDir(dir string) (release func(), err error) {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return nil, fmt.Errorf("store: make %s: %w", dir, err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, filePerm)
	if err != nil {
		return nil, fmt.Errorf("store: open the lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("store: take the lock: %w", err)
	}
	return func() { f.Close() }, nil
}

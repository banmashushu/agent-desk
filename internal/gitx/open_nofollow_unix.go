//go:build !windows

package gitx

import (
	"os"
	"syscall"
)

// openNoFollow opens path for reading without following a symlink swapped
// in after it was checked, nor blocking on a FIFO.
func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

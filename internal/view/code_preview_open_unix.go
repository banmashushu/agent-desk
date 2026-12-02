//go:build !windows

package view

import (
	"os"
	"syscall"
)

func openPreviewNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

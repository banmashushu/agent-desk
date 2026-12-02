//go:build windows

package view

import "os"

func openPreviewNoFollow(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errPreviewNotFile
	}
	return os.Open(path)
}

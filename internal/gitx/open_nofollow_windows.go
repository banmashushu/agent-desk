//go:build windows

package gitx

import "os"

// openNoFollow opens path for reading. Windows has no O_NOFOLLOW; the caller
// has already refused anything but a regular file via Lstat.
func openNoFollow(path string) (*os.File, error) {
	return os.Open(path)
}

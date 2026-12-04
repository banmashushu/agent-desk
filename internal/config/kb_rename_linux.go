//go:build linux

package config

import "golang.org/x/sys/unix"

// renameNoReplace atomically renames src to dst, failing with EEXIST when dst
// exists (renameat2 with RENAME_NOREPLACE; file systems without support
// return an error and nothing is renamed).
func renameNoReplace(src, dst string) error {
	return unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE)
}

//go:build darwin

package config

import "golang.org/x/sys/unix"

// renameNoReplace atomically renames src to dst, failing with EEXIST when dst
// exists (renamex_np with RENAME_EXCL).
func renameNoReplace(src, dst string) error {
	return unix.RenameatxNp(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_EXCL)
}

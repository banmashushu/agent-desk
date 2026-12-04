//go:build windows

package config

import "golang.org/x/sys/windows"

// renameNoReplace renames src to dst with MoveFileEx without
// MOVEFILE_REPLACE_EXISTING, which fails (ERROR_ALREADY_EXISTS) when dst
// exists.
func renameNoReplace(src, dst string) error {
	from, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
}

//go:build linux

package view

import "golang.org/x/sys/unix"

const supportsAtomicFileSwap = true

func swapSkillFiles(a, b string) error {
	return unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE)
}

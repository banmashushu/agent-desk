//go:build !darwin && !linux

package view

import "os"

const supportsAtomicFileSwap = false

func swapSkillFiles(a, b string) error {
	return os.Rename(a, b)
}

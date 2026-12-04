//go:build !darwin && !linux && !windows

package config

import "errors"

// renameNoReplace has no atomic no-replace primitive on this platform; the
// caller reports ErrKBNoSafePublish instead of risking an overwrite.
func renameNoReplace(src, dst string) error {
	return errors.ErrUnsupported
}

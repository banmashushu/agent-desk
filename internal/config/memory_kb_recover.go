package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// kbAsideSuffix marks a KB file that an export moved aside while replacing
// it ("<.base>.<n>.kbprev"). One that still exists after an export returned
// is a previous version that must be restored, never discarded.
const kbAsideSuffix = ".kbprev"

// ErrKBRecoveredConflict reports that a previous file left aside by an
// interrupted export could not go back to its path because a newer file is
// there now; it was kept next to it as a conflict copy.
var ErrKBRecoveredConflict = errors.New("memory: recovered a previous knowledge base file as a conflict copy")

// kbAsideTarget maps an aside file name back to the base name of the file it
// was moved from. ok is false for any other name.
func kbAsideTarget(name string) (string, bool) {
	if !strings.HasPrefix(name, ".") || !strings.HasSuffix(name, kbAsideSuffix) {
		return "", false
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(name, "."), kbAsideSuffix)
	i := strings.LastIndex(inner, ".")
	if i <= 0 {
		return "", false
	}
	base := inner[:i]
	if !strings.HasSuffix(strings.ToLower(base), ".md") || strings.ContainsAny(base, `/\`) {
		return "", false
	}
	return base, true
}

// recoverKBAsides restores previous versions left aside under root by an
// export that failed or was interrupted mid-replacement:
//   - original path free: the file is linked back into place;
//   - original path holds identical bytes: the aside copy is redundant;
//   - original path holds a different (newer) file: that file stays and the
//     previous version is kept next to it as "<name>.conflict-N.md".
//
// Nothing is overwritten, and an aside file is removed only after its bytes
// are at the original path or in a conflict copy. Files that cannot be
// handled stay where they are for a later retry, and the error is returned.
func recoverKBAsides(root string) error {
	var asides []string
	walkErr := filepath.WalkDir(root, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.Type().IsRegular() {
			if _, ok := kbAsideTarget(d.Name()); ok {
				asides = append(asides, full)
			}
		}
		return nil
	})
	if walkErr != nil {
		return walkErr
	}
	var copies []string
	for _, aside := range asides {
		kept, err := recoverKBAside(aside)
		if err != nil {
			return fmt.Errorf("memory: restore %s: %w", aside, err)
		}
		if kept != "" {
			copies = append(copies, kept)
		}
	}
	if len(copies) > 0 {
		return fmt.Errorf("%w: %s", ErrKBRecoveredConflict, strings.Join(copies, ", "))
	}
	return nil
}

// recoverKBAside handles one aside file and returns the conflict copy name it
// created, if any.
func recoverKBAside(aside string) (string, error) {
	base, _ := kbAsideTarget(filepath.Base(aside))
	full := filepath.Join(filepath.Dir(aside), base)
	moved, err := publishNoClobber(aside, full)
	if err == nil {
		if moved {
			return "", nil
		}
		return "", os.Remove(aside) // the same file is now linked at full
	}
	if !errors.Is(err, errKBTargetExists) {
		return "", err
	}
	prev, err := os.ReadFile(aside)
	if err != nil {
		return "", err
	}
	if cur, err := os.ReadFile(full); err == nil && bytes.Equal(cur, prev) {
		return "", os.Remove(aside)
	}
	copyPath, moved, err := publishKBConflictCopy(aside, full)
	if err != nil {
		return "", err
	}
	if moved {
		return filepath.Base(copyPath), nil
	}
	return filepath.Base(copyPath), os.Remove(aside)
}

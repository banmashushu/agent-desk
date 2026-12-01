package view

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var (
	errPreviewOutside  = errors.New("view: path is outside the folder")
	errPreviewNotFile  = errors.New("view: not a regular file")
	errPreviewTooLarge = errors.New("view: file is too large to preview")
	errPreviewMoved    = errors.New("view: file now resolves to another place")
)

// previewPath returns where rel under root really is, and rel cleaned.
// Comparing names is not enough: a link inside the folder can point
// anywhere, and reading or writing follows it. So both root and target are
// resolved, and the target must stay inside the real root.
func previewPath(root, rel string) (resolved, cleanRel string, err error) {
	cleanRoot := filepath.Clean(root)
	full := filepath.Join(cleanRoot, filepath.FromSlash(rel))
	cleanRel, ok := relWithin(cleanRoot, full)
	if !ok {
		return "", "", errPreviewOutside
	}
	realRoot, err := filepath.EvalSymlinks(cleanRoot)
	if err != nil {
		return "", "", err
	}
	if resolved, err = realPathOf(full); err != nil {
		return "", "", err
	}
	if _, ok := relWithin(realRoot, resolved); !ok {
		return "", "", errPreviewOutside
	}
	return resolved, filepath.ToSlash(cleanRel), nil
}

// relWithin returns path relative to dir, and whether path is dir or below it.
func relWithin(dir, path string) (string, bool) {
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// realPathOf resolves every link in path. A file that is gone, as one
// deleted since it was opened, resolves through its folder so a save can
// create it again. A link to nothing is refused, as writing would follow it.
func realPathOf(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	if _, lerr := os.Lstat(path); lerr == nil {
		return "", errPreviewNotFile
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.Base(path)), nil
}

// readPreviewFile reads a regular file of at most limit bytes. O_NOFOLLOW
// refuses a link put at the path after it was resolved, and O_NONBLOCK
// keeps a pipe put there from hanging the UI.
func readPreviewFile(path string, limit int64) ([]byte, os.FileMode, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, errPreviewNotFile
	}
	if info.Size() > limit {
		return nil, 0, errPreviewTooLarge
	}
	// The file may grow while it is read: read one byte past the limit to see it.
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, 0, err
	}
	if int64(len(data)) > limit {
		return nil, 0, errPreviewTooLarge
	}
	return data, info.Mode().Perm(), nil
}

// writePreviewFile replaces a regular file's text, or creates the file.
// It does not follow a link at the path, so a link swapped in after the
// check cannot send the write out of the folder. It truncates only once
// it knows it opened a regular file.
func writePreviewFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, mode)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errPreviewNotFile
	}
	if err == nil {
		err = f.Truncate(0)
	}
	if err == nil {
		_, err = f.Write(data)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

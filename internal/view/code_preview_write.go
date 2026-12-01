package view

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
)

// errPreviewChanged means the file on disk is no longer the text the edits
// started from: an agent, a git command or another editor changed it.
var errPreviewChanged = errors.New("view: file changed on disk since it was opened")

// writePreviewData writes a saved file's bytes. Tests swap it to make a
// write fail partway.
var writePreviewData = func(w io.Writer, data []byte) error {
	_, err := w.Write(data)
	return err
}

// unchangedOnDisk reports whether the file at path still holds base, the
// text the edits started from. A file gone since counts as unchanged, so
// saving makes it again. One grown past the preview's limit has changed.
func unchangedOnDisk(path, base string) (bool, error) {
	data, _, err := readPreviewFile(path, maxCodePreviewBytes)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return true, nil
	case errors.Is(err, errPreviewTooLarge):
		return false, nil
	case err != nil:
		return false, err
	}
	return string(data) == base, nil
}

// writePreviewFile replaces the file at path with data, or creates it.
// The data goes to a new file beside it and is synced before a rename puts
// it in place, so a write that fails or is cut short leaves the old text
// whole. Rename replaces a link at path instead of following it, and
// verify runs just before it to refuse a path that left the folder since.
func writePreviewFile(path string, data []byte, mode os.FileMode, verify func() error) error {
	perm, err := replacedPerm(path, mode)
	if err != nil {
		return err
	}
	tmp, err := writeTempBeside(path, data, perm)
	if err != nil {
		return err
	}
	if err = verify(); err == nil {
		// Something may have been put at path while the data was written.
		_, err = replacedPerm(path, mode)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		removeTemp(tmp)
		return err
	}
	syncDir(filepath.Dir(path))
	return nil
}

// replacedPerm returns the permission bits of the regular file at path,
// or mode when there is no file yet. Anything else at path is refused.
func replacedPerm(path string, mode os.FileMode) (os.FileMode, error) {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return mode.Perm(), nil
	case err != nil:
		return 0, err
	case !info.Mode().IsRegular():
		return 0, errPreviewNotFile
	}
	return info.Mode().Perm(), nil
}

// writeTempBeside writes data to a new file in path's folder and syncs it.
// CreateTemp opens with O_EXCL, so it never reuses a file or link already
// there. It returns the new file's path, and leaves none behind on error.
func writeTempBeside(path string, data []byte, perm os.FileMode) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return "", err
	}
	name := f.Name()
	// CreateTemp makes the file 0600; the saved file keeps the old bits.
	err = f.Chmod(perm)
	if err == nil {
		err = writePreviewData(f, data)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		removeTemp(name)
		return "", err
	}
	return name, nil
}

// removeTemp deletes a temporary file a save gave up on.
func removeTemp(name string) {
	if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("code preview could not remove a temporary file", "path", name, "error", err)
	}
}

// syncDir asks the folder to keep the rename through a crash. It is best
// effort: the new text is already in place, and some file systems refuse.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

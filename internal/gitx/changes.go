package gitx

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// maxPatch bounds the patch shown; the files are all listed.
	maxPatch = 512 << 10
	// maxUntracked bounds the untracked files read, and maxNewFile each one.
	maxUntracked = 200
	maxNewFile   = 256 << 10
)

// Changes is what a checkout changed since a commit.
type Changes struct {
	// Root is the repository's top, which the paths are from.
	Root  string
	Files []FileChange
	// Patch is the unified diff, untracked files included; Truncated when
	// it was cut short.
	Patch     string
	Truncated bool
	// ContentDigest is a SHA-256 fingerprint over the complete tracked diff
	// against base and the full bytes of every untracked file (including
	// binaries and files exceeding the display patch cap).
	ContentDigest string
	// Branch is the checked-out branch name (or short SHA if detached).
	Branch        string
	Ahead, Behind int
	// Split is set when Staged and Unstaged hold the changes not yet
	// committed apart: those in the index, against HEAD, and those in the
	// working tree not staged, untracked files among them, each with its
	// patch. Files and Patch are all the changes since the base.
	Split                      bool
	Staged, Unstaged           []FileChange
	StagedPatch, UnstagedPatch string
}

// FileChange is one changed file.
type FileChange struct {
	Path string
	// Status is "modified", "added" or "deleted".
	Status         string
	Added, Deleted int
	Binary         bool
	// Untracked marks a new file git does not track yet.
	Untracked bool
	// PatchTruncated marks an untracked file whose body exceeded maxNewFile
	// or maxUntracked so its inline diff in Patch is incomplete.
	PatchTruncated bool
}

var diffArgs = []string{"--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--ignore-submodules=all"}

// Changes lists what dir's repository changed since base, committed or
// not; "" is HEAD. Paths are from the top of the repository.
func (g Git) Changes(ctx context.Context, dir, base string) (Changes, error) {
	if base == "" {
		base = "HEAD"
	}
	if !revRE.MatchString(base) {
		return Changes{}, fmt.Errorf("gitx: bad base %q", base)
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return Changes{}, err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return Changes{}, err
	}
	files, err := s.fileChanges(ctx, root, base)
	if err != nil {
		return Changes{}, err
	}
	patch, truncated, err := s.runCapped(ctx, root, maxPatch, append(append([]string{"diff"}, diffArgs...), base, "--")...)
	if err != nil {
		return Changes{}, err
	}
	extra, extraPatch, extraTrunc, untrackedNames, err := s.untracked(ctx, root)
	if err != nil {
		return Changes{}, err
	}
	digest, _ := s.computeContentDigest(ctx, root, base, len(files) > 0, untrackedNames)
	branch, ahead, behind, _ := s.CurrentBranch(ctx, root)
	out := Changes{
		Root:  root,
		Files: append(files, extra...), Patch: patch + extraPatch, Truncated: truncated || extraTrunc,
		ContentDigest: digest,
		Branch:        branch, Ahead: ahead, Behind: behind,
	}
	if out, err = s.split(ctx, root, out, extra, extraPatch); err != nil {
		return Changes{}, err
	}
	if len(out.Patch) > maxPatch {
		out.Patch, out.Truncated = strings.Clone(out.Patch[:maxPatch]), true
	}
	return out, nil
}

// fileChanges lists the tracked files a diff with revs changes, with line
// counts: since a commit, or --cached for the index, or none for the
// working tree against the index.
func (g Git) fileChanges(ctx context.Context, root string, revs ...string) ([]FileChange, error) {
	status, err := g.run(ctx, root, diffCommand("--name-status", revs)...)
	if err != nil {
		return nil, err
	}
	counts, err := g.run(ctx, root, diffCommand("--numstat", revs)...)
	if err != nil {
		return nil, err
	}
	return parseFileChanges(status, counts), nil
}

// parseFileChanges reads the -z output of a diff's --name-status and
// --numstat into the files it changes.
func parseFileChanges(status, counts string) []FileChange {
	stats := map[string][3]int{} // added, deleted, binary
	for _, rec := range strings.Split(counts, "\x00") {
		parts := strings.SplitN(rec, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		a, errA := strconv.Atoi(parts[0])
		d, errD := strconv.Atoi(parts[1])
		bin := 0
		if errA != nil || errD != nil {
			bin = 1
		}
		stats[parts[2]] = [3]int{a, d, bin}
	}
	// -z gives each file as its status, then its path.
	fields := strings.Split(strings.TrimSuffix(status, "\x00"), "\x00")
	var out []FileChange
	for i := 0; i+1 < len(fields); i += 2 {
		code, path := fields[i], fields[i+1]
		s := stats[path]
		out = append(out, FileChange{Path: path, Status: statusOf(code), Added: s[0], Deleted: s[1], Binary: s[2] == 1})
	}
	return out
}

func statusOf(code string) string {
	switch {
	case strings.HasPrefix(code, "A"):
		return "added"
	case strings.HasPrefix(code, "D"):
		return "deleted"
	default:
		return "modified"
	}
}

// untracked lists new files git does not track yet, as added files.
// Every untracked file is listed; only reading file contents into the patch
// is bounded by maxUntracked, with truncated reporting when bodies were omitted.
func (g Git) untracked(ctx context.Context, root string) ([]FileChange, string, bool, []string, error) {
	out, err := g.run(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, "", false, nil, err
	}
	var files []FileChange
	var names []string
	var patch strings.Builder
	truncated := false
	readCount := 0
	for _, path := range strings.Split(strings.TrimRight(out, "\x00"), "\x00") {
		if path == "" || strings.HasSuffix(path, "/") {
			continue
		}
		names = append(names, path)
		if readCount >= maxUntracked || patch.Len() >= maxPatch {
			truncated = true
			files = append(files, FileChange{Path: path, Status: "added", Untracked: true, PatchTruncated: true})
			continue
		}
		readCount++
		fc, text, fileTrunc := newFile(root, path)
		if fileTrunc {
			truncated = true
			fc.PatchTruncated = true
		}
		if remaining := maxPatch - patch.Len(); len(text) > remaining {
			patch.WriteString(TrimPartialRune(text[:remaining]))
			truncated = true
			fc.PatchTruncated = true
		} else {
			patch.WriteString(text)
		}
		files = append(files, fc)
	}
	return files, patch.String(), truncated, names, nil
}

// newFile shows an untracked file as an added one. Only a regular file is
// read: a link could point outside the repository, and a pipe never ends.
func newFile(root, path string) (FileChange, string, bool) {
	return newFileLimited(root, path, maxNewFile)
}

// newFileLimited is newFile reading at most limit bytes of the file.
func newFileLimited(root, path string, limit int) (FileChange, string, bool) {
	data, mode, fileTrunc, err := readHeadLimit(filepath.Join(root, path), limit)
	return newFilePatch(path, data, mode, fileTrunc, err, false)
}

// newFilePatch shows data, the head of the new file path, as an added file.
// When the read was cut short and atCut is set, the text ends where the
// last whole character read ends, and nothing is said of how the file
// itself ends: only that much of it is shown.
func newFilePatch(path string, data []byte, mode os.FileMode, fileTrunc bool, err error, atCut bool) (FileChange, string, bool) {
	fc := FileChange{Path: path, Status: "added", Untracked: true}
	cutKnown := atCut && fileTrunc && err == nil
	if cutKnown {
		data = []byte(TrimPartialRune(string(data)))
	}
	modeStr := "100644"
	if mode&0o111 != 0 {
		modeStr = "100755"
	}
	header := fmt.Sprintf("diff --git a/%s b/%s\nnew file mode %s\n", path, path, modeStr)
	if err != nil || bytes.IndexByte(data, 0) >= 0 {
		fc.Binary = true
		return fc, header + fmt.Sprintf("Binary files /dev/null and b/%s differ\n", path), fileTrunc
	}
	if len(data) == 0 {
		return fc, header, fileTrunc
	}
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	fc.Added = len(lines)
	var b strings.Builder
	fmt.Fprintf(&b, "%s--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", header, path, len(lines))
	for _, l := range lines {
		b.WriteString("+" + strings.TrimSuffix(l, "\n") + "\n")
	}
	if !cutKnown && !bytes.HasSuffix(data, []byte("\n")) {
		b.WriteString("\\ No newline at end of file\n")
	}
	return fc, b.String(), fileTrunc
}

var errNotRegular = errors.New("gitx: not a regular file")

func readHead(path string) ([]byte, os.FileMode, bool, error) {
	return readHeadLimit(path, maxNewFile)
}

// readHeadLimit reads at most limit bytes of a regular file, and says
// whether there was more.
func readHeadLimit(path string, limit int) ([]byte, os.FileMode, bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, 0, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, info.Mode(), false, errNotRegular
	}
	f, err := openRegularNoFollow(path)
	if err != nil {
		return nil, info.Mode(), false, err
	}
	defer f.Close()
	buf := make([]byte, limit+1)
	n, err := io.ReadFull(f, buf)
	if err != nil && n == 0 && !errors.Is(err, io.EOF) {
		return nil, info.Mode(), false, err
	}
	if n > limit {
		return buf[:limit], info.Mode(), true, nil
	}
	return buf[:n], info.Mode(), false, nil
}

func (g Git) computeContentDigest(ctx context.Context, root, base string, hasTracked bool, untrackedNames []string) (string, error) {
	h := sha256.New()
	var tracked []byte
	if hasTracked {
		s, err := g.diff(ctx, root, append(append([]string{"diff"}, patchArgs...), base, "--")...)
		if err != nil {
			return "", err
		}
		tracked = []byte(s)
	}
	hashTracked(h, tracked)
	for _, name := range untrackedNames {
		mode, data, err := readUntrackedForHash(filepath.Join(root, name))
		if err != nil {
			return "", err
		}
		hashUntrackedFile(h, name, mode, data)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func readUntrackedForHash(absPath string) (os.FileMode, []byte, error) {
	info, err := os.Lstat(absPath)
	if err != nil {
		return 0, nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(absPath)
		return info.Mode(), []byte(target), err
	}
	if !info.Mode().IsRegular() {
		return info.Mode(), nil, errNotRegular
	}
	f, err := openNoFollow(absPath)
	if err != nil {
		return info.Mode(), nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxMerge+1))
	if err != nil {
		return info.Mode(), nil, err
	}
	if len(data) > maxMerge {
		return info.Mode(), nil, fmt.Errorf("%w: a file is over %d bytes", ErrPatchTooLarge, maxMerge)
	}
	return info.Mode(), data, nil
}

func hashTracked(h hash.Hash, tracked []byte) {
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(tracked)))
	_, _ = h.Write([]byte("tracked\x00"))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write(tracked)
}

func hashUntrackedFile(h hash.Hash, name string, mode os.FileMode, data []byte) {
	var lenBuf [8]byte
	_, _ = h.Write([]byte("untracked\x00"))
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(name)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write([]byte(name))
	var modeBuf [4]byte
	binary.BigEndian.PutUint32(modeBuf[:], uint32(mode.Perm()|(mode&os.ModeType)))
	_, _ = h.Write(modeBuf[:])
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(data)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write(data)
}

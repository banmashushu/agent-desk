package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	// maxPatch bounds the patch shown; the files are all listed.
	maxPatch = 512 << 10
	// maxUntracked bounds the untracked files read, and maxNewFile each one.
	maxUntracked = 200
	maxNewFile   = 64 << 10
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
	extra, extraPatch, err := s.untracked(ctx, root)
	if err != nil {
		return Changes{}, err
	}
	branch, ahead, behind, _ := s.CurrentBranch(ctx, root)
	out := Changes{
		Root:  root,
		Files: append(files, extra...), Patch: patch + extraPatch, Truncated: truncated,
		Branch: branch, Ahead: ahead, Behind: behind,
	}
	if out, err = s.split(ctx, root, out, extra, extraPatch); err != nil {
		return Changes{}, err
	}
	if len(out.Patch) > maxPatch {
		out.Patch, out.Truncated = out.Patch[:maxPatch], true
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
func (g Git) untracked(ctx context.Context, root string) ([]FileChange, string, error) {
	out, err := g.run(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, "", err
	}
	var files []FileChange
	var patch strings.Builder
	for i, path := range strings.Split(strings.TrimRight(out, "\x00"), "\x00") {
		if path == "" || i >= maxUntracked {
			continue
		}
		fc, text := newFile(root, path)
		files = append(files, fc)
		patch.WriteString(text)
	}
	return files, patch.String(), nil
}

// newFile shows an untracked file as an added one. Only a regular file is
// read: a link could point outside the repository, and a pipe never ends.
func newFile(root, path string) (FileChange, string) {
	fc := FileChange{Path: path, Status: "added", Untracked: true}
	header := fmt.Sprintf("diff --git a/%s b/%s\nnew file mode 100644\n", path, path)
	data, err := readHead(filepath.Join(root, path))
	if err != nil || bytes.IndexByte(data, 0) >= 0 {
		fc.Binary = true
		return fc, header + fmt.Sprintf("Binary files /dev/null and b/%s differ\n", path)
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
	return fc, b.String()
}

var errNotRegular = errors.New("gitx: not a regular file")

func readHead(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, maxNewFile)
	n, err := io.ReadFull(f, buf)
	if err != nil && n == 0 && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:n], nil
}

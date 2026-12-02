package gitx

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"agent-desk/internal/proc"
)

// maxMerge bounds the changes a merge carries.
const maxMerge = 16 << 20

// patchArgs make a diff a patch git applies as it is, whatever the user's
// git configuration says: no external diff program or text conversion
// runs, and no colors, renames or other prefixes change what it says.
var patchArgs = []string{"--binary", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames",
	"--src-prefix=a/", "--dst-prefix=b/", "--ignore-submodules=all"}

var (
	// ErrNothingToMerge is returned for a worktree with no changes.
	ErrNothingToMerge = errors.New("gitx: the worktree has no changes")
	// ErrMergeConflict is returned when changes do not apply cleanly to the
	// checkout they would go into, which is then left as it was.
	ErrMergeConflict = errors.New("gitx: the changes clash with the checkout")
	// ErrMergePreviewStale is returned when the worktree's changes no longer
	// match the preview the user confirmed.
	ErrMergePreviewStale = errors.New("gitx: the worktree changed since the preview was generated")
)

// Merge brings everything a worktree under Root changed since its base,
// committed or not and new files too, into the checkout at intoDir, as
// changes there not yet committed, for the user to look at and commit.
// They go in only if every one applies cleanly; otherwise nothing changes.
// It returns how many files changed.
func (w Worktrees) Merge(ctx context.Context, from Worktree, intoDir string) (int, error) {
	return w.merge(ctx, from, intoDir, nil)
}

// MergeChecked merges from into intoDir only if the worktree's current changes
// match the previewed Changes (same files, line counts, and untruncated patch).
func (w Worktrees) MergeChecked(ctx context.Context, from Worktree, intoDir string, preview Changes) (int, error) {
	return w.merge(ctx, from, intoDir, &preview)
}

func (w Worktrees) merge(ctx context.Context, from Worktree, intoDir string, preview *Changes) (int, error) {
	if !samePath(dirOf(from.Path), w.Root) || !revRE.MatchString(from.Base) {
		return 0, fmt.Errorf("gitx: %q is not a worktree agent-desk made", from.Path)
	}
	// Read the exact mergeable patch and compute its SHA-256 content identity
	// in a single pass so no concurrent modification can slip between preview
	// validation and git apply.
	patch, digest, err := w.Git.patchWithDigest(ctx, from.Path, from.Base)
	if err != nil {
		return 0, err
	}
	if preview != nil {
		if preview.ContentDigest == "" || digest != preview.ContentDigest {
			return 0, ErrMergePreviewStale
		}
	}
	if len(patch) == 0 {
		return 0, ErrNothingToMerge
	}
	root, err := w.Git.Root(ctx, intoDir)
	if err != nil {
		return 0, err
	}
	if err := w.Git.apply(ctx, root, patch); err != nil {
		return 0, err
	}
	return bytes.Count(patch, []byte("\ndiff --git ")) + 1, nil
}

func dirOf(path string) string {
	i := strings.LastIndexByte(strings.TrimRight(path, "/"), '/')
	if i <= 0 {
		return "/"
	}
	return path[:i]
}

// Patch is everything the checkout at dir changed since base: its commits,
// its edits not committed and its new files, binary files too.
func (g Git) Patch(ctx context.Context, dir, base string) ([]byte, error) {
	patch, _, err := g.patchWithDigest(ctx, dir, base)
	return patch, err
}

// patchWithDigest builds the complete mergeable patch and its SHA-256 content
// digest from the exact same bytes that will be applied.
func (g Git) patchWithDigest(ctx context.Context, dir, base string) ([]byte, string, error) {
	if !revRE.MatchString(base) {
		return nil, "", fmt.Errorf("gitx: bad base %q", base)
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return nil, "", err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return nil, "", err
	}
	tracked, err := s.diff(ctx, root, append(append([]string{"diff"}, patchArgs...), base, "--")...)
	if err != nil {
		return nil, "", err
	}
	h := sha256.New()
	hashTracked(h, []byte(tracked))
	out := []byte(tracked)
	names, err := s.run(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, "", err
	}
	for _, name := range strings.Split(names, "\x00") {
		// A folder here is a repository of its own inside the worktree:
		// git does not diff it, and it does not go with the merge.
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		abs := filepath.Join(root, name)
		mode, raw, err := readUntrackedForHash(abs)
		if err != nil {
			return nil, "", err
		}
		hashUntrackedFile(h, name, mode, raw)
		var added []byte
		if mode.IsRegular() && bytes.IndexByte(raw, 0) < 0 && !strings.ContainsAny(name, "\"\t\r\n") {
			added = formatNewTextFilePatch(name, mode, raw)
		} else {
			diffStr, err := s.diff(ctx, root, append(append([]string{"diff"}, patchArgs...), "--no-index", "--", "/dev/null", name)...)
			if err != nil {
				return nil, "", err
			}
			// Verify the binary/special file did not change while git diff read it.
			afterMode, afterRaw, err := readUntrackedForHash(abs)
			if err != nil || afterMode != mode || !bytes.Equal(afterRaw, raw) {
				return nil, "", ErrMergePreviewStale
			}
			added = []byte(diffStr)
		}
		out = append(out, added...)
		if len(out) > maxMerge {
			return nil, "", fmt.Errorf("gitx: the changes are over %d bytes", maxMerge)
		}
	}
	return out, hex.EncodeToString(h.Sum(nil)), nil
}

func formatNewTextFilePatch(name string, mode os.FileMode, data []byte) []byte {
	modeStr := "100644"
	if mode&0o111 != 0 {
		modeStr = "100755"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "diff --git a/%s b/%s\nnew file mode %s\n", name, name, modeStr)
	if len(data) == 0 {
		return []byte(b.String())
	}
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	fmt.Fprintf(&b, "--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", name, len(lines))
	for _, l := range lines {
		b.WriteString("+" + strings.TrimSuffix(l, "\n") + "\n")
	}
	if !bytes.HasSuffix(data, []byte("\n")) {
		b.WriteString("\\ No newline at end of file\n")
	}
	return []byte(b.String())
}

// diff runs a git diff, which exits 1 when it found differences.
func (g Git) diff(ctx context.Context, dir string, args ...string) (string, error) {
	env := append(slices.Clone(g.Env), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	if g.Env == nil {
		env = append(proc.CleanEnv(os.Environ()), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	}
	spec := proc.Spec{Path: g.Path, Args: append(slices.Clone(safeArgs), args...), Dir: dir, Env: env}
	out, truncated, err := proc.OutputLimited(ctx, spec, maxMerge)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && len(bytes.TrimSpace(exit.Stderr)) == 0 {
		err = nil // differences found
	}
	if err != nil {
		return "", gitError(args[0], err)
	}
	if truncated {
		return "", fmt.Errorf("gitx: the changes are over %d bytes", maxMerge)
	}
	return string(out), nil
}

// apply applies patch to the checkout at root when all of it applies.
func (g Git) apply(ctx context.Context, root string, patch []byte) error {
	f, err := os.CreateTemp("", "agent-desk-merge-*.patch")
	if err != nil {
		return fmt.Errorf("gitx: merge: %w", err)
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(patch)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("gitx: merge: %w", werr)
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	if _, err := s.run(ctx, root, "apply", "--check", "--binary", "--whitespace=nowarn", f.Name()); err != nil {
		return fmt.Errorf("%w: %v", ErrMergeConflict, err)
	}
	_, err = s.run(ctx, root, "apply", "--binary", "--whitespace=nowarn", f.Name())
	return err
}

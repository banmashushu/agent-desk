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
	"strconv"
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
	// ErrPatchTooLarge is returned when the changes are too large to carry
	// as one patch.
	ErrPatchTooLarge = errors.New("gitx: the changes are too large")
	// ErrMergePreviewStale is returned when the worktree's changes no longer
	// match the preview the user confirmed.
	ErrMergePreviewStale = errors.New("gitx: the worktree changed since the preview was generated")
)

// MergeConflictError is a merge refused as ErrMergeConflict, with the
// exact patch that clashed: what resolving that conflict is about.
type MergeConflictError struct {
	Patch []byte
	err   error
}

func (e *MergeConflictError) Error() string { return e.err.Error() }
func (e *MergeConflictError) Unwrap() error { return e.err }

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
	unlock := lockRepos(from.Repo, from.Path, intoDir)
	defer unlock()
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
		if errors.Is(err, ErrMergeConflict) {
			return 0, &MergeConflictError{Patch: patch, err: err}
		}
		return 0, err
	}
	return bytes.Count(patch, []byte("\ndiff --git ")) + 1, nil
}

// CheckMerge dry-runs merging from into intoDir without modifying the working
// tree. It returns ErrNothingToMerge when the worktree has no changes, nil when
// every change applies cleanly, or the conflicting file paths when git apply
// --check reports conflicts.
func (w Worktrees) CheckMerge(ctx context.Context, from Worktree, intoDir string) ([]string, error) {
	if !samePath(dirOf(from.Path), w.Root) || !revRE.MatchString(from.Base) {
		return nil, fmt.Errorf("gitx: %q is not a worktree agent-desk made", from.Path)
	}
	patch, err := w.Git.Patch(ctx, from.Path, from.Base)
	if err != nil {
		return nil, err
	}
	if len(patch) == 0 {
		return nil, ErrNothingToMerge
	}
	root, err := w.Git.Root(ctx, intoDir)
	if err != nil {
		return nil, err
	}
	return w.Git.checkApply(ctx, root, patch)
}

func (g Git) checkApply(ctx context.Context, root string, patch []byte) ([]string, error) {
	clean, err := g.applies(ctx, root, patch)
	if err != nil || clean {
		return nil, err
	}
	// Which files clash is asked of git one file at a time, not read from
	// its messages, which are in the user's language and name a path in a
	// form that cannot be told apart from the rest of the line.
	var conflicts []string
	for _, sec := range splitPatch(patch) {
		ok, err := g.applies(ctx, root, sec.patch)
		if err != nil {
			return nil, err
		}
		if !ok {
			conflicts = append(conflicts, sec.path)
		}
	}
	if len(conflicts) == 0 {
		// Each file applies alone but not all together.
		return nil, fmt.Errorf("%w: the files apply one by one but not together", ErrMergeConflict)
	}
	slices.Sort(conflicts)
	return slices.Compact(conflicts), nil
}

// applies dry-runs patch against the checkout at root: true when all of it
// applies, false when git refuses it, and an error when git could not say.
func (g Git) applies(ctx context.Context, root string, patch []byte) (bool, error) {
	f, err := os.CreateTemp("", "agent-desk-check-*.patch")
	if err != nil {
		return false, fmt.Errorf("gitx: check merge: %w", err)
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(patch)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return false, fmt.Errorf("gitx: check merge: %w", werr)
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return false, err
	}
	env := append(slices.Clone(s.Env), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	args := append(slices.Clone(safeArgs), "apply", "--check", "--binary", "--whitespace=nowarn", f.Name())
	_, _, runErr := proc.OutputLimited(ctx, proc.Spec{Path: s.Path, Args: args, Dir: root, Env: env}, maxOutput)
	if runErr == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(runErr, &exit) && exit.ExitCode() == 1 {
		return false, nil // git apply's "does not apply"
	}
	return false, fmt.Errorf("gitx: check merge: %w", runErr)
}

// patchSection is one file's part of a patch Patch made.
type patchSection struct {
	path  string
	patch []byte
}

// splitPatch cuts a patch Patch made into its files. Every file starts with
// a "diff --git " line; no hunk or binary line can start so, as hunk lines
// start with a space, +, - or \ and base85 has no space.
func splitPatch(patch []byte) []patchSection {
	var out []patchSection
	start := -1
	add := func(end int) {
		if start < 0 {
			return
		}
		sec := patch[start:end]
		line, _, _ := bytes.Cut(sec, []byte("\n"))
		out = append(out, patchSection{path: headerPath(string(line)), patch: sec})
	}
	for i := 0; i < len(patch); {
		if bytes.HasPrefix(patch[i:], []byte("diff --git ")) {
			add(i)
			start = i
		}
		next := bytes.IndexByte(patch[i:], '\n')
		if next < 0 {
			break
		}
		i += next + 1
	}
	add(len(patch))
	return out
}

// headerPath is the path a "diff --git a/<path> b/<path>" line names. With
// no renames both paths are the same, so an unquoted line splits in half
// whatever spaces or colons the path holds; git quotes one with special
// characters C-style.
func headerPath(line string) string {
	rest := strings.TrimPrefix(line, "diff --git ")
	if strings.HasPrefix(rest, `"`) {
		end := 1
		for end < len(rest) && rest[end] != '"' {
			if rest[end] == '\\' {
				end++
			}
			end++
		}
		if end < len(rest) {
			if p, err := strconv.Unquote(rest[:end+1]); err == nil {
				return strings.TrimPrefix(p, "a/")
			}
		}
		return rest
	}
	if n := len(rest) - len("a/ b/"); n > 0 && n%2 == 0 {
		return rest[len("a/") : len("a/")+n/2]
	}
	return rest
}

func dirOf(path string) string {
	return filepath.Dir(filepath.Clean(path))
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
			return nil, "", fmt.Errorf("%w: over %d bytes", ErrPatchTooLarge, maxMerge)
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
		return "", fmt.Errorf("%w: over %d bytes", ErrPatchTooLarge, maxMerge)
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

// ChildPatch is exactly what Merge would bring into a checkout from the
// worktree: every change since its base, committed or not, new files too.
func (w Worktrees) ChildPatch(ctx context.Context, from Worktree) ([]byte, error) {
	if !samePath(dirOf(from.Path), w.Root) || !revRE.MatchString(from.Base) {
		return nil, fmt.Errorf("gitx: %q is not a worktree agent-desk made", from.Path)
	}
	return w.Git.Patch(ctx, from.Path, from.Base)
}

// PatchFiles lists the files a patch Patch made changes, in its order.
func PatchFiles(patch []byte) []string {
	secs := splitPatch(patch)
	out := make([]string, 0, len(secs))
	for _, s := range secs {
		out = append(out, s.path)
	}
	return out
}

// ReviewInput is a fixed set of changes to review: everything from Base to
// Commit, and its patch, made from Commit, not the live files, so nothing
// saved later changes it. Patch is nil when the changes are too large for
// one patch; the commits still hold them.
type ReviewInput struct {
	Base, Commit string
	Patch        []byte
}

// ReviewSnapshot freezes what the checkout at dir changed since base, ""
// for HEAD, committed or not, untracked files too: its working state is
// written as a commit, as CarryDirty writes one, and the patch is read from
// that commit.
func (w Worktrees) ReviewSnapshot(ctx context.Context, dir, base string) (ReviewInput, error) {
	if base == "" {
		base = "HEAD"
	}
	if !revRE.MatchString(base) {
		return ReviewInput{}, fmt.Errorf("gitx: bad base %q", base)
	}
	root, err := w.Git.Root(ctx, dir)
	if err != nil {
		return ReviewInput{}, err
	}
	out, err := w.Git.run(ctx, root, "rev-parse", "--verify", "-q", base+"^{commit}")
	if err != nil {
		return ReviewInput{}, err
	}
	in := ReviewInput{Base: strings.TrimSpace(out)}
	head, err := w.Git.Head(ctx, root)
	if err != nil {
		return ReviewInput{}, err
	}
	if in.Commit, err = w.Git.snapshotCommit(ctx, root, head); err != nil {
		return ReviewInput{}, err
	}
	if in.Commit == "" {
		in.Commit = head
	}
	s, err := w.Git.sealed(ctx, root)
	if err != nil {
		return ReviewInput{}, err
	}
	patch, err := s.diff(ctx, root, append(append([]string{"diff"}, patchArgs...), in.Base, in.Commit, "--")...)
	switch {
	case errors.Is(err, ErrPatchTooLarge):
	case err != nil:
		return ReviewInput{}, err
	default:
		in.Patch = []byte(patch)
	}
	return in, nil
}

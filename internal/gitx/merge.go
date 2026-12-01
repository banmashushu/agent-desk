package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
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
)

// Merge brings everything a worktree under Root changed since its base,
// committed or not and new files too, into the checkout at intoDir, as
// changes there not yet committed, for the user to look at and commit.
// They go in only if every one applies cleanly; otherwise nothing changes.
// It returns how many files changed.
func (w Worktrees) Merge(ctx context.Context, from Worktree, intoDir string) (int, error) {
	if !samePath(dirOf(from.Path), w.Root) || !revRE.MatchString(from.Base) {
		return 0, fmt.Errorf("gitx: %q is not a worktree agent-desk made", from.Path)
	}
	patch, err := w.Git.Patch(ctx, from.Path, from.Base)
	if err != nil {
		return 0, err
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
	f, err := os.CreateTemp("", "agent-desk-check-*.patch")
	if err != nil {
		return nil, fmt.Errorf("gitx: check merge: %w", err)
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(patch)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return nil, fmt.Errorf("gitx: check merge: %w", werr)
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return nil, err
	}
	env := s.Env
	if env == nil {
		env = proc.CleanEnv(os.Environ())
	}
	env = append(slices.Clone(env), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	args := append(slices.Clone(safeArgs), "apply", "--check", "--binary", "--whitespace=nowarn", f.Name())
	_, _, runErr := proc.OutputLimited(ctx, proc.Spec{Path: s.Path, Args: args, Dir: root, Env: env}, maxOutput)
	if runErr == nil {
		return nil, nil
	}
	var exit *exec.ExitError
	if !errors.As(runErr, &exit) {
		return nil, fmt.Errorf("gitx: check merge: %w", runErr)
	}
	conflicts := parseApplyCheckConflicts(string(exit.Stderr))
	if len(conflicts) == 0 {
		conflicts = []string{"(working tree)"}
	}
	return conflicts, nil
}

// parseApplyCheckConflicts extracts unique file paths reported by `git apply --check`.
func parseApplyCheckConflicts(stderr string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		p = strings.TrimPrefix(p, "a/")
		p = strings.TrimPrefix(p, "b/")
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "error:") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, "error:"))
		if strings.HasPrefix(rest, "patch failed:") {
			part := strings.TrimSpace(strings.TrimPrefix(rest, "patch failed:"))
			if path, _, ok := strings.Cut(part, ":"); ok {
				add(path)
			}
			continue
		}
		if path, msg, ok := strings.Cut(rest, ":"); ok {
			msg = strings.TrimSpace(msg)
			if strings.Contains(msg, "does not apply") ||
				strings.Contains(msg, "already exists in working directory") ||
				strings.Contains(msg, "does not exist in working tree") ||
				strings.Contains(msg, "No such file or directory") ||
				strings.Contains(msg, "does not match") {
				add(path)
			}
		}
	}
	slices.Sort(out)
	return out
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
	if !revRE.MatchString(base) {
		return nil, fmt.Errorf("gitx: bad base %q", base)
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return nil, err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return nil, err
	}
	tracked, err := s.diff(ctx, root, append(append([]string{"diff"}, patchArgs...), base, "--")...)
	if err != nil {
		return nil, err
	}
	out := []byte(tracked)
	names, err := s.run(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Split(names, "\x00") {
		// A folder here is a repository of its own inside the worktree:
		// git does not diff it, and it does not go with the merge.
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		added, err := s.diff(ctx, root, append(append([]string{"diff"}, patchArgs...), "--no-index", "--", "/dev/null", name)...)
		if err != nil {
			return nil, err
		}
		out = append(out, added...)
		if len(out) > maxMerge {
			return nil, fmt.Errorf("gitx: the changes are over %d bytes", maxMerge)
		}
	}
	return out, nil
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

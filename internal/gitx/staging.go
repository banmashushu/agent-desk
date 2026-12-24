package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"agent-desk/internal/proc"
)

// ErrNoPaths is returned when staging or unstaging names no file.
var ErrNoPaths = errors.New("gitx: no files given")

// ErrEmptyPatch is returned when a patch operation receives blank input.
var ErrEmptyPatch = errors.New("gitx: empty patch")

// diffCommand is a diff of revs, after its options, with -z.
func diffCommand(kind string, revs []string) []string {
	args := append([]string{"diff", kind, "-z"}, diffArgs...)
	return append(append(args, revs...), "--")
}

// split fills in what of out is staged and what is not, untracked files
// counting as not.
func (g Git) split(ctx context.Context, root string, out Changes, untracked []FileChange, untrackedPatch string) (Changes, error) {
	staged, err := g.fileChanges(ctx, root, "--cached")
	if err != nil {
		return out, err
	}
	unstaged, err := g.fileChanges(ctx, root)
	if err != nil {
		return out, err
	}
	stagedPatch, cut1, err := g.runCapped(ctx, root, maxPatch, append(append([]string{"diff", "--cached"}, diffArgs...), "--")...)
	if err != nil {
		return out, err
	}
	unstagedPatch, cut2, err := g.runCapped(ctx, root, maxPatch, append(append([]string{"diff"}, diffArgs...), "--")...)
	if err != nil {
		return out, err
	}
	out.Split = true
	out.Staged, out.StagedPatch = staged, stagedPatch
	out.Unstaged, out.UnstagedPatch = append(unstaged, untracked...), unstagedPatch+untrackedPatch
	if len(out.UnstagedPatch) > maxPatch {
		out.UnstagedPatch = strings.Clone(out.UnstagedPatch[:maxPatch])
		cut2 = true
	}
	out.Truncated = out.Truncated || cut1 || cut2
	return out, nil
}

// Stage puts paths' changes in dir's repository's index, new and deleted
// files too. Paths are from the top of the repository, taken literally.
func (g Git) Stage(ctx context.Context, dir string, paths []string) error {
	return g.onIndex(ctx, dir, paths, func(s Git, root string, specs []string) error {
		_, err := s.run(ctx, root, append([]string{"--literal-pathspecs", "add", "-A", "--"}, specs...)...)
		return err
	})
}

// Unstage takes paths' changes out of the index, keeping them in the
// working tree, before the first commit too.
func (g Git) Unstage(ctx context.Context, dir string, paths []string) error {
	return g.onIndex(ctx, dir, paths, func(s Git, root string, specs []string) error {
		args := []string{"--literal-pathspecs", "reset", "-q", "HEAD", "--"}
		if _, err := s.run(ctx, root, "rev-parse", "--verify", "-q", "HEAD"); err != nil {
			args = []string{"--literal-pathspecs", "rm", "--cached", "-r", "-q", "--ignore-unmatch", "--"}
		}
		_, err := s.run(ctx, root, append(args, specs...)...)
		return err
	})
}

// onIndex runs change on dir's repository's index for paths, each checked
// to stay in the repository, with its filters turned off.
func (g Git) onIndex(ctx context.Context, dir string, paths []string, change func(Git, string, []string) error) error {
	if len(paths) == 0 {
		return ErrNoPaths
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	specs := make([]string, 0, len(paths))
	for _, p := range paths {
		clean, _, err := safeRepoPath(root, p)
		if err != nil {
			return err
		}
		specs = append(specs, filepath.ToSlash(clean))
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	return change(s, root, slices.Compact(specs))
}

// hasStaged reports whether root's index holds changes to commit.
func (g Git) hasStaged(ctx context.Context, root string) (bool, error) {
	out, err := g.run(ctx, root, append(append([]string{"diff", "--cached", "--name-only", "-z"}, diffArgs...), "--")...)
	return strings.TrimSpace(out) != "", err
}

// StagePatch applies a single unified diff patch (such as one hunk) to dir's
// repository index without modifying the working tree.
func (g Git) StagePatch(ctx context.Context, dir, patch string) error {
	return g.applyPatchToIndex(ctx, dir, patch, false)
}

// UnstagePatch reverse-applies a single unified diff patch out of dir's
// repository index, keeping the working tree intact.
func (g Git) UnstagePatch(ctx context.Context, dir, patch string) error {
	return g.applyPatchToIndex(ctx, dir, patch, true)
}

// StagePatch applies a unified diff patch to dir's repository index.
func (w *Worktrees) StagePatch(ctx context.Context, dir, patch string) error {
	return w.Git.StagePatch(ctx, dir, patch)
}

// UnstagePatch reverse-applies a unified diff patch out of dir's repository index.
func (w *Worktrees) UnstagePatch(ctx context.Context, dir, patch string) error {
	return w.Git.UnstagePatch(ctx, dir, patch)
}

func (g Git) applyPatchToIndex(ctx context.Context, dir, patch string, reverse bool) error {
	if strings.TrimSpace(patch) == "" {
		return ErrEmptyPatch
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	if err := validatePatchPaths(root, patch); err != nil {
		return err
	}
	if !strings.HasSuffix(patch, "\n") {
		patch += "\n"
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	args := []string{"apply", "--cached"}
	if reverse {
		args = append(args, "-R")
	}
	args = append(args, "--unidiff-zero", "--whitespace=nowarn", "-")
	if err := s.runWithStdin(ctx, root, patch, args...); err != nil {
		if reverse {
			return fmt.Errorf("gitx: unstage hunk: %w", err)
		}
		return fmt.Errorf("gitx: stage hunk: %w", err)
	}
	return nil
}

const (
	stdinWaitDelay = 500 * time.Millisecond
	maxStdinStderr = 64 << 10
)

type cappedBuffer struct {
	buf bytes.Buffer
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (g Git) runWithStdin(ctx context.Context, dir, input string, args ...string) error {
	env := g.Env
	if env == nil {
		env = proc.CleanEnv(os.Environ())
	}
	env = append(slices.Clone(env), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	cmd := exec.CommandContext(ctx, g.Path, append(slices.Clone(safeArgs), args...)...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(input)
	stdout := &cappedBuffer{max: maxOutput}
	stderr := &cappedBuffer{max: maxStdinStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	proc.ConfigureContextGroup(cmd)
	cmd.WaitDelay = stdinWaitDelay
	err := cmd.Run()
	proc.KillGroup(cmd)
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			exit.Stderr = stderr.buf.Bytes()
		}
		return gitError(args[0], err)
	}
	return nil
}

// validatePatchPaths checks that every file path referenced in a unified diff
// patch stays within root (rejecting traversal, absolute paths, and .git).
func validatePatchPaths(root, patch string) error {
	lines := strings.Split(patch, "\n")
	inHunk := false
	oldRem, newRem := 0, 0
	validPaths := 0

	checkPath := func(raw, stripPrefix string) error {
		if tab := strings.IndexByte(raw, '\t'); tab >= 0 {
			raw = raw[:tab]
		}
		raw = strings.TrimSuffix(raw, "\r")
		if raw == "/dev/null" {
			return nil
		}
		if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
			unq, err := strconv.Unquote(raw)
			if err != nil {
				return ErrBadPath
			}
			raw = unq
		}
		if stripPrefix != "" {
			raw = strings.TrimPrefix(raw, stripPrefix)
		}
		if _, _, err := safeRepoPath(root, raw); err != nil {
			return err
		}
		validPaths++
		return nil
	}

	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if inHunk {
			if oldRem == 0 && newRem == 0 {
				if strings.HasPrefix(line, "\\") {
					continue
				}
				inHunk = false
			} else {
				switch {
				case strings.HasPrefix(line, " "):
					oldRem--
					newRem--
				case strings.HasPrefix(line, "-"):
					oldRem--
				case strings.HasPrefix(line, "+"):
					newRem--
				case strings.HasPrefix(line, "\\"):
					// No-newline marker does not consume hunk line counts.
				default:
					inHunk = false
				}
				if inHunk {
					continue
				}
			}
		}
		switch {
		case strings.HasPrefix(line, "@@ "):
			oc, nc, ok := parsePatchHunkCounts(line)
			if ok {
				inHunk = true
				oldRem, newRem = oc, nc
			}
		case strings.HasPrefix(line, "--- "):
			if err := checkPath(strings.TrimPrefix(line, "--- "), "a/"); err != nil {
				return err
			}
		case strings.HasPrefix(line, "+++ "):
			if err := checkPath(strings.TrimPrefix(line, "+++ "), "b/"); err != nil {
				return err
			}
		case strings.HasPrefix(line, "rename from "):
			if err := checkPath(strings.TrimPrefix(line, "rename from "), ""); err != nil {
				return err
			}
		case strings.HasPrefix(line, "rename to "):
			if err := checkPath(strings.TrimPrefix(line, "rename to "), ""); err != nil {
				return err
			}
		case strings.HasPrefix(line, "copy from "):
			if err := checkPath(strings.TrimPrefix(line, "copy from "), ""); err != nil {
				return err
			}
		case strings.HasPrefix(line, "copy to "):
			if err := checkPath(strings.TrimPrefix(line, "copy to "), ""); err != nil {
				return err
			}
		}
	}
	if validPaths == 0 {
		return ErrBadPath
	}
	return nil
}

func parsePatchHunkCounts(hunk string) (oldCount, newCount int, ok bool) {
	rest := strings.TrimPrefix(hunk, "@@ ")
	before, _, found := strings.Cut(rest, " @@")
	if !found {
		return 0, 0, false
	}
	fields := strings.Fields(before)
	if len(fields) < 2 {
		return 0, 0, false
	}
	parseCount := func(s string, prefix byte) (int, bool) {
		if len(s) < 2 || s[0] != prefix {
			return 0, false
		}
		_, cntStr, hasComma := strings.Cut(s[1:], ",")
		if !hasComma {
			return 1, true
		}
		n, err := strconv.Atoi(cntStr)
		return n, err == nil && n >= 0
	}
	oc, ok1 := parseCount(fields[0], '-')
	nc, ok2 := parseCount(fields[1], '+')
	return oc, nc, ok1 && ok2
}

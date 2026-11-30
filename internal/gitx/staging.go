package gitx

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

// ErrNoPaths is returned when staging or unstaging names no file.
var ErrNoPaths = errors.New("gitx: no files given")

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

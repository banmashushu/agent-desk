package gitx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ErrBadPath is returned when a file path escapes the repository root.
var ErrBadPath = errors.New("gitx: invalid repository file path")

// ErrEmptyCommitMessage is returned when a commit message is blank.
var ErrEmptyCommitMessage = errors.New("gitx: commit message is empty")

// RevertFile discards both staged and unstaged changes to relPath inside dir's
// repository: tracked files are restored to HEAD, and untracked/newly-added
// files are unstaged and removed.
func (g Git) RevertFile(ctx context.Context, dir, relPath string) error {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	clean, abs, err := safeRepoPath(root, relPath)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	// The path is taken literally: "[id].tsx" is that file, not a pattern
	// that matches "i.tsx" too.
	slash := filepath.ToSlash(clean)
	if _, err := s.run(ctx, root, "cat-file", "-e", "HEAD:"+slash); err == nil {
		_, err = s.run(ctx, root, "--literal-pathspecs", "checkout", "HEAD", "--", slash)
		return err
	}
	// File does not exist in HEAD: unstage if staged, then remove from disk.
	_, _ = s.run(ctx, root, "--literal-pathspecs", "rm", "--cached", "-f", "--", slash)
	if err := os.Remove(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("gitx: remove %s: %w", clean, err)
	}
	return nil
}

// CommitAll commits what is staged in dir's repository with message; when
// nothing is, it stages every change first. It returns the short SHA.
func (g Git) CommitAll(ctx context.Context, dir, message string) (string, error) {
	msg := strings.TrimSpace(message)
	if msg == "" {
		return "", ErrEmptyCommitMessage
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return "", err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return "", err
	}
	staged, err := s.hasStaged(ctx, root)
	if err != nil {
		return "", err
	}
	if !staged {
		if _, err := s.run(ctx, root, "add", "-A"); err != nil {
			return "", err
		}
	}
	if _, err := s.run(ctx, root, "commit", "-m", msg); err != nil {
		return "", err
	}
	sha, err := s.run(ctx, root, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(sha), nil
}

// safeRepoPath checks that relPath names a file inside root. Blanks around
// it are part of the name: a file may begin with a space.
func safeRepoPath(root, relPath string) (clean, abs string, err error) {
	p := relPath
	if strings.TrimSpace(p) == "" || filepath.IsAbs(p) {
		return "", "", ErrBadPath
	}
	clean = filepath.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", "", ErrBadPath
	}
	if clean == ".git" || strings.HasPrefix(clean, ".git"+string(filepath.Separator)) {
		return "", "", ErrBadPath
	}
	abs = filepath.Join(root, clean)
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", ErrBadPath
	}
	return clean, abs, nil
}

// Stage puts paths' changes in dir's repository's index.
func (w *Worktrees) Stage(ctx context.Context, dir string, paths []string) error {
	return w.Git.Stage(ctx, dir, paths)
}

// Unstage takes paths' changes out of dir's repository's index.
func (w *Worktrees) Unstage(ctx context.Context, dir string, paths []string) error {
	return w.Git.Unstage(ctx, dir, paths)
}

// RevertFile discards changes to relPath inside dir's repository.
func (w *Worktrees) RevertFile(ctx context.Context, dir, relPath string) error {
	return w.Git.RevertFile(ctx, dir, relPath)
}

// RevertPatch reverse-applies a single unified diff patch (such as one hunk)
// to dir's working tree when it applies cleanly.
func (g Git) RevertPatch(ctx context.Context, dir, patch string) error {
	if strings.TrimSpace(patch) == "" {
		return errors.New("gitx: empty patch")
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	if err := validatePatchPaths(root, patch); err != nil {
		return err
	}
	f, err := os.CreateTemp("", "agent-desk-hunk-*.patch")
	if err != nil {
		return fmt.Errorf("gitx: revert hunk: %w", err)
	}
	defer os.Remove(f.Name())
	if !strings.HasSuffix(patch, "\n") {
		patch += "\n"
	}
	if _, err := f.WriteString(patch); err != nil {
		_ = f.Close()
		return fmt.Errorf("gitx: revert hunk: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("gitx: revert hunk: %w", err)
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	// Check the index (--cached) and working tree independently: when the same
	// file has both a staged hunk and a separate unstaged hunk, `git apply --index`
	// refuses because the whole working file does not match the index, whereas
	// checking and applying --cached and working-tree separately reverts the
	// target hunk from whichever layer(s) contain it while preserving all other
	// staged and unstaged hunks.
	_, idxErr := s.run(ctx, root, "apply", "--reverse", "--cached", "--check", "--whitespace=nowarn", f.Name())
	_, wtErr := s.run(ctx, root, "apply", "--reverse", "--check", "--whitespace=nowarn", f.Name())
	if idxErr != nil && wtErr != nil {
		return fmt.Errorf("gitx: revert hunk: %w", wtErr)
	}
	if idxErr == nil {
		if _, err := s.run(ctx, root, "apply", "--reverse", "--cached", "--whitespace=nowarn", f.Name()); err != nil {
			return fmt.Errorf("gitx: revert hunk (index): %w", err)
		}
	}
	if wtErr == nil {
		if _, err := s.run(ctx, root, "apply", "--reverse", "--whitespace=nowarn", f.Name()); err != nil {
			return fmt.Errorf("gitx: revert hunk: %w", err)
		}
	}
	return nil
}

// RevertPatch reverse-applies a unified diff patch inside dir's repository.
func (w *Worktrees) RevertPatch(ctx context.Context, dir, patch string) error {
	return w.Git.RevertPatch(ctx, dir, patch)
}

// CommitAll commits what is staged in dir's repository, or every change
// when nothing is.
func (w *Worktrees) CommitAll(ctx context.Context, dir, message string) (string, error) {
	return w.Git.CommitAll(ctx, dir, message)
}

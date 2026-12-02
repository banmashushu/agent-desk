package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"agent-desk/internal/proc"
)

var (
	// ErrNoGH is returned when the GitHub CLI (`gh`) is not installed on PATH.
	ErrNoGH = errors.New("gitx: gh CLI is not installed")
	// ErrEmptyPRTitle is returned when a pull request title is blank.
	ErrEmptyPRTitle = errors.New("gitx: pull request title is empty")
	// ErrDetachedHEAD is returned when trying to open a PR from detached HEAD.
	ErrDetachedHEAD = errors.New("gitx: cannot create a pull request from detached HEAD")
)

// CreatePRRequest configures Git.CreatePR.
type CreatePRRequest struct {
	Title string
	Body  string
	Base  string
	Draft bool
}

// CreatePR pushes the current branch to origin and opens a GitHub pull request
// via `gh pr create`, returning the created PR URL.
func (g Git) CreatePR(ctx context.Context, dir string, req CreatePRRequest) (string, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return "", ErrEmptyPRTitle
	}
	env := g.Env
	if env == nil {
		env = proc.CleanEnv(os.Environ())
	}
	ghPath, err := proc.LookPath("gh", envPathValue(env))
	if err != nil {
		return "", ErrNoGH
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return "", err
	}
	branch, err := g.run(ctx, root, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	branch = strings.TrimSpace(branch)
	if branch == "" || branch == "HEAD" {
		return "", ErrDetachedHEAD
	}
	// Only the branch's own commits go out: a snapshot of a parent's
	// uncommitted changes that the branch was started on stays local.
	target := pushTarget{remote: "origin", ref: "refs/heads/" + branch}
	head, err := g.Head(ctx, root)
	if err != nil {
		return "", err
	}
	if err := g.pushPublishable(ctx, root, branch, head, target, true); err != nil {
		return "", err
	}
	args := []string{"pr", "create", "--title", title, "--body", req.Body}
	if base := strings.TrimSpace(req.Base); base != "" {
		args = append(args, "--base", base)
	}
	if req.Draft {
		args = append(args, "--draft")
	}
	out, _, err := proc.OutputLimited(ctx, proc.Spec{
		Path: ghPath,
		Args: args,
		Dir:  root,
		Env:  append(slices.Clone(env), "GH_PROMPT_DISABLED=1"),
	}, maxOutput)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			msg := strings.TrimSpace(string(exit.Stderr))
			if msg != "" {
				line, _, _ := strings.Cut(msg, "\n")
				return "", fmt.Errorf("gitx: gh pr create: %s", line)
			}
		}
		return "", fmt.Errorf("gitx: gh pr create: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// CreatePR pushes the branch in dir and creates a GitHub PR.
func (w *Worktrees) CreatePR(ctx context.Context, dir string, req CreatePRRequest) (string, error) {
	return w.Git.CreatePR(ctx, dir, req)
}

func envPathValue(env []string) string {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == "PATH" {
			return v
		}
	}
	return os.Getenv("PATH")
}

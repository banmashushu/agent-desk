// Package gitx runs the git commands agent-desk needs: where a repository
// is, its worktrees, and what a session changed. Every command runs with the
// repository's hooks, fsmonitor, external diff drivers and text conversions
// off, and commands that read or write files run with every filter driver
// the repository's configuration defines switched off, so a repository
// cannot make agent-desk run anything.
package gitx

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"agent-desk/internal/proc"
)

var (
	// ErrNotRepo is returned for a directory outside any git repository.
	ErrNotRepo = errors.New("gitx: not a git repository")
	// ErrNoCommits is returned for a repository with no commit yet.
	ErrNoCommits = errors.New("gitx: the repository has no commits yet")
	// ErrUnmerged is returned for a branch whose commits the checkout lacks.
	ErrUnmerged = errors.New("gitx: the branch has commits the checkout lacks")
	// ErrBranchGone is returned when a worktree's branch is no longer there.
	ErrBranchGone = errors.New("gitx: the worktree's branch is gone")
)

// maxOutput bounds what agent-desk reads of a git command's output.
const maxOutput = 16 << 20

var (
	safeArgs = []string{"-c", "core.hooksPath=/dev/null", "-c", "core.quotepath=false", "-c", "core.fsmonitor=false"}
	branchRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,100}$`)
	revRE    = regexp.MustCompile(`^([0-9a-f]{7,64}|HEAD)$`)
)

// Git runs the git at Path with Env, the environment without API
// credentials; the cleaned current environment when Env is nil.
type Git struct {
	Path string
	Env  []string
}

func (g Git) run(ctx context.Context, dir string, args ...string) (string, error) {
	out, truncated, err := g.runCapped(ctx, dir, maxOutput, args...)
	if err == nil && truncated {
		return "", fmt.Errorf("gitx: git %s wrote more than %d bytes", args[0], maxOutput)
	}
	return out, err
}

// runCapped runs git, keeping at most max bytes of its output.
func (g Git) runCapped(ctx context.Context, dir string, max int, args ...string) (string, bool, error) {
	env := g.Env
	if env == nil {
		env = proc.CleanEnv(os.Environ())
	}
	env = append(slices.Clone(env), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	spec := proc.Spec{Path: g.Path, Args: append(slices.Clone(safeArgs), args...), Dir: dir, Env: env}
	out, truncated, err := proc.OutputLimited(ctx, spec, max)
	if err == nil {
		return string(out), truncated, nil
	}
	return "", false, gitError(args[0], err)
}

func gitError(cmd string, err error) error {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return fmt.Errorf("gitx: git %s: %w", cmd, err)
	}
	msg := strings.TrimSpace(string(exit.Stderr))
	if strings.Contains(msg, "not a git repository") {
		return ErrNotRepo
	}
	line, _, _ := strings.Cut(msg, "\n")
	return &failure{cmd: cmd, code: exit.ExitCode(), msg: line}
}

// failure is a git command that exited with an error.
type failure struct {
	cmd  string
	code int
	msg  string
}

func (f *failure) Error() string { return fmt.Sprintf("gitx: git %s: %s", f.cmd, f.msg) }

// quietNo reports whether err is git saying no without a word, as a lookup
// that found nothing does.
func quietNo(err error) bool {
	var f *failure
	return errors.As(err, &f) && f.code == 1 && f.msg == ""
}

// sealed returns g with every filter driver dir's repository can see
// switched off, so a command that reads or writes files there runs no
// clean, smudge or process command. Settings given this way outrank every
// configuration file, and take any driver name as it is.
func (g Git) sealed(ctx context.Context, dir string) (Git, error) {
	out, err := g.run(ctx, dir, "config", "-z", "--name-only", "--get-regexp", `^filter\.`)
	if err != nil && !quietNo(err) {
		return Git{}, err
	}
	drivers := map[string]bool{}
	for _, name := range strings.Split(out, "\x00") {
		name = strings.TrimSpace(name)
		if i := strings.LastIndexByte(name, '.'); strings.HasPrefix(name, "filter.") && i > len("filter.") {
			drivers[name[len("filter."):i]] = true
		}
	}
	env := g.Env
	if env == nil {
		env = proc.CleanEnv(os.Environ())
	}
	env = slices.Clone(env)
	n := 0
	for _, d := range slices.Sorted(maps.Keys(drivers)) {
		for _, kv := range [][2]string{{"clean", ""}, {"smudge", ""}, {"process", ""}, {"required", "false"}} {
			env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=filter.%s.%s", n, d, kv[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, kv[1]))
			n++
		}
	}
	return Git{Path: g.Path, Env: append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", n))}, nil
}

// Root is the top directory of the repository dir is in.
func (g Git) Root(ctx context.Context, dir string) (string, error) {
	out, err := g.run(ctx, dir, "rev-parse", "--show-toplevel")
	return strings.TrimSpace(out), err
}

// Head is the commit dir's checkout is on; ErrNoCommits when there is none.
func (g Git) Head(ctx context.Context, dir string) (string, error) {
	out, err := g.run(ctx, dir, "rev-parse", "--verify", "-q", "HEAD^{commit}")
	if quietNo(err) {
		return "", ErrNoCommits
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// Dirty reports whether dir's checkout has changes, untracked files too.
func (g Git) Dirty(ctx context.Context, dir string) (bool, error) {
	s, err := g.sealed(ctx, dir)
	if err != nil {
		return false, err
	}
	out, err := s.run(ctx, dir, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=all")
	return strings.TrimSpace(out) != "", err
}

// AddWorktree checks base out at path, on a new branch.
func (g Git) AddWorktree(ctx context.Context, repoDir, path, branch, base string) error {
	if !branchRE.MatchString(branch) || strings.Contains(branch, "..") {
		return fmt.Errorf("gitx: %q is not a branch name agent-desk makes", branch)
	}
	if !revRE.MatchString(base) || !filepath.IsAbs(path) {
		return fmt.Errorf("gitx: bad worktree %q at %q", path, base)
	}
	s, err := g.sealed(ctx, repoDir)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, repoDir, "worktree", "add", "-q", "-b", branch, path, base)
	return err
}

// RemoveWorktree removes a worktree that has no changes; git refuses one
// that has, and nothing here forces it.
func (g Git) RemoveWorktree(ctx context.Context, repoDir, path string) error {
	s, err := g.sealed(ctx, repoDir)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, repoDir, "worktree", "remove", path)
	return err
}

// ForceRemoveWorktree removes a worktree even when it holds modified or
// untracked files (e.g. when deleting finished workflow run history).
func (g Git) ForceRemoveWorktree(ctx context.Context, repoDir, path string) error {
	s, err := g.sealed(ctx, repoDir)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, repoDir, "worktree", "remove", "--force", path)
	return err
}

// DeleteBranch deletes a branch whose commits the repository's checkout
// has. git's own check would also let go of a branch its upstream has,
// such as one an agent pushed, whose commits the checkout lacks: those
// stay, with ErrUnmerged. Nothing here forces a deletion.
func (g Git) DeleteBranch(ctx context.Context, repoDir, branch string) error {
	if !branchRE.MatchString(branch) || strings.Contains(branch, "..") {
		return fmt.Errorf("gitx: %q is not a branch name agent-desk makes", branch)
	}
	_, err := g.run(ctx, repoDir, "merge-base", "--is-ancestor", "refs/heads/"+branch, "HEAD")
	if quietNo(err) {
		return ErrUnmerged
	}
	if err != nil {
		return err
	}
	_, err = g.run(ctx, repoDir, "branch", "-d", "--", branch)
	return err
}

// BranchName names a session's branch after its title.
func BranchName(title, id string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := b.String()
	if len(slug) > 40 {
		slug = slug[:40]
	}
	slug = strings.Trim(slug, "-")
	if slug == "" {
		slug = "task"
	}
	if len(id) > 8 {
		id = id[:8]
	}
	return "agent-desk/" + slug + "-" + id
}

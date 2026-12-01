package gitx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const checkpointRefPrefix = "refs/agent-desk/checkpoints/"

var (
	// ErrBadCheckpointRef is returned when a checkpoint reference is malformed.
	ErrBadCheckpointRef = errors.New("gitx: invalid checkpoint ref")
	checkpointPartRE    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,80}$`)
	checkpointRefRE     = regexp.MustCompile(`^refs/agent-desk/checkpoints/[A-Za-z0-9][A-Za-z0-9._-]{0,80}/[A-Za-z0-9][A-Za-z0-9._-]{0,80}$`)
)

// SaveCheckpoint snapshots the working tree (tracked and untracked non-ignored
// files) inside dir's repository into a hidden git ref under
// refs/agent-desk/checkpoints/<sessionID>/<turnID> without modifying HEAD,
// branches, or the repository's real index.
func (g Git) SaveCheckpoint(ctx context.Context, dir, sessionID, turnID string) (string, error) {
	if !checkpointPartRE.MatchString(sessionID) || !checkpointPartRE.MatchString(turnID) {
		return "", ErrBadCheckpointRef
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return "", err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return "", err
	}

	tmpIdx, cleanup, err := tempIndexPath()
	if err != nil {
		return "", err
	}
	defer cleanup()

	idxGit := s.withEnv(
		"GIT_INDEX_FILE="+tmpIdx,
		"GIT_AUTHOR_NAME=agent-desk",
		"GIT_AUTHOR_EMAIL=agent-desk@local",
		"GIT_COMMITTER_NAME=agent-desk",
		"GIT_COMMITTER_EMAIL=agent-desk@local",
	)
	if _, err := idxGit.run(ctx, root, "add", "-A"); err != nil {
		return "", err
	}
	if err := s.addTracked(ctx, root, idxGit); err != nil {
		return "", err
	}
	tree, err := idxGit.run(ctx, root, "write-tree")
	if err != nil {
		return "", err
	}
	tree = strings.TrimSpace(tree)

	commitArgs := []string{"commit-tree", tree, "-m", "agent-desk checkpoint " + turnID}
	if head, err := s.run(ctx, root, "rev-parse", "--verify", "HEAD"); err == nil {
		if h := strings.TrimSpace(head); revRE.MatchString(h) {
			commitArgs = append(commitArgs, "-p", h)
		}
	}
	commit, err := idxGit.run(ctx, root, commitArgs...)
	if err != nil {
		return "", err
	}
	commit = strings.TrimSpace(commit)

	ref := checkpointRefPrefix + sessionID + "/" + turnID
	if _, err := s.run(ctx, root, "update-ref", ref, commit); err != nil {
		return "", err
	}
	return ref, nil
}

// RestoreCheckpoint restores dir's working tree to the snapshot stored at ref
// without moving HEAD, touching the real index (staged content is kept), or
// deleting ignored files (such as node_modules or .env). It changes exactly
// the files DiffCheckpoint lists.
func (g Git) RestoreCheckpoint(ctx context.Context, dir, ref string) error {
	if !checkpointRefRE.MatchString(ref) {
		return ErrBadCheckpointRef
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	if _, err := s.run(ctx, root, "rev-parse", "--verify", ref+"^{tree}"); err != nil {
		return err
	}

	tmpIdx, cleanup, err := tempIndexPath()
	if err != nil {
		return err
	}
	defer cleanup()

	idxGit := s.withEnv("GIT_INDEX_FILE=" + tmpIdx)
	if _, err := idxGit.run(ctx, root, "read-tree", ref); err != nil {
		return err
	}
	targetRaw, err := idxGit.run(ctx, root, "ls-files", "-z")
	if err != nil {
		return err
	}
	targetFiles := map[string]bool{}
	for _, p := range splitNull(targetRaw) {
		targetFiles[p] = true
	}

	currentRaw, err := s.run(ctx, root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	for _, p := range splitNull(currentRaw) {
		if targetFiles[p] {
			continue
		}
		_, abs, err := safeRepoPath(root, filepath.FromSlash(p))
		if err != nil {
			continue
		}
		if err := os.Remove(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("gitx: remove %s: %w", p, err)
		}
	}

	if _, err := idxGit.run(ctx, root, "checkout-index", "-a", "-f"); err != nil {
		return err
	}
	// The real index is left as it is: the checkpoint holds no index, and
	// DiffCheckpoint previews only the working tree, so resetting it here
	// would throw away staged content the preview never showed. Whatever is
	// staged stays staged, and git status shows it against the restored files.
	return nil
}

func (g Git) withEnv(extra ...string) Git {
	base := g.Env
	if base == nil {
		base = os.Environ()
	}
	env := slices.Clone(base)
	for _, kv := range extra {
		k, _, _ := strings.Cut(kv, "=")
		prefix := k + "="
		env = slices.DeleteFunc(env, func(e string) bool { return strings.HasPrefix(e, prefix) })
		env = append(env, kv)
	}
	return Git{Path: g.Path, Env: env}
}

// addTracked adds to idx's index, as they are on disk, the files root's
// own index tracks: add -A leaves out what .gitignore names, though git
// tracks it, and the index's flags, as assume-unchanged, are not to be
// trusted to say what changed. A restore then keeps both.
func (g Git) addTracked(ctx context.Context, root string, idx Git) error {
	out, err := g.run(ctx, root, "ls-files", "-z")
	if err != nil {
		return err
	}
	var list strings.Builder
	for _, p := range splitNull(out) {
		_, abs, err := safeRepoPath(root, filepath.FromSlash(p))
		if err != nil {
			continue
		}
		if info, err := os.Lstat(abs); err == nil && !info.IsDir() {
			list.WriteString(p)
			list.WriteByte(0)
		}
	}
	if list.Len() == 0 {
		return nil
	}
	f, err := os.CreateTemp("", "agent-desk-paths-*")
	if err != nil {
		return fmt.Errorf("gitx: list the tracked files: %w", err)
	}
	defer os.Remove(f.Name())
	_, werr := f.WriteString(list.String())
	if cerr := f.Close(); werr != nil || cerr != nil {
		return fmt.Errorf("gitx: list the tracked files: %w", errors.Join(werr, cerr))
	}
	_, err = idx.run(ctx, root, "--literal-pathspecs", "add", "-f", "--pathspec-from-file="+f.Name(), "--pathspec-file-nul")
	return err
}

func tempIndexPath() (string, func(), error) {
	f, err := os.CreateTemp("", "agent-desk-idx-*")
	if err != nil {
		return "", nil, fmt.Errorf("gitx: temp index: %w", err)
	}
	path := f.Name()
	_ = f.Close()
	// Remove the empty placeholder so git initializes a valid empty index file.
	_ = os.Remove(path)
	return path, func() { _ = os.Remove(path) }, nil
}

func splitNull(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, "\x00")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// DiffCheckpoint reports which files changed between the hidden checkpoint ref
// and the current working tree (tracked and untracked non-ignored files),
// without modifying the repository's real index. These are exactly the files
// RestoreCheckpoint rewrites or removes; it leaves the index alone.
func (g Git) DiffCheckpoint(ctx context.Context, dir, ref string) ([]FileChange, error) {
	if !checkpointRefRE.MatchString(ref) {
		return nil, ErrBadCheckpointRef
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return nil, err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return nil, err
	}
	if _, err := s.run(ctx, root, "rev-parse", "--verify", ref+"^{tree}"); err != nil {
		return nil, err
	}
	tmpIdx, cleanup, err := tempIndexPath()
	if err != nil {
		return nil, err
	}
	defer cleanup()

	idxGit := s.withEnv("GIT_INDEX_FILE=" + tmpIdx)
	if _, err := idxGit.run(ctx, root, "add", "-A"); err != nil {
		return nil, err
	}
	if err := s.addTracked(ctx, root, idxGit); err != nil {
		return nil, err
	}
	nsOut, err := idxGit.run(ctx, root, "diff", "--cached", "--name-status", ref)
	if err != nil {
		return nil, err
	}
	numOut, err := idxGit.run(ctx, root, "diff", "--cached", "--numstat", ref)
	if err != nil {
		return nil, err
	}
	stats := map[string][2]int{}
	for _, line := range strings.Split(strings.TrimSpace(numOut), "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		add, _ := strconv.Atoi(parts[0])
		del, _ := strconv.Atoi(parts[1])
		stats[parts[len(parts)-1]] = [2]int{add, del}
	}
	var out []FileChange
	for _, line := range strings.Split(strings.TrimSpace(nsOut), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			continue
		}
		code := parts[0]
		path := parts[len(parts)-1]
		st := "modified"
		switch {
		case strings.HasPrefix(code, "A"):
			st = "added"
		case strings.HasPrefix(code, "D"):
			st = "deleted"
		case strings.HasPrefix(code, "R"):
			st = "renamed"
		}
		counts := stats[path]
		out = append(out, FileChange{Path: path, Status: st, Added: counts[0], Deleted: counts[1]})
	}
	return out, nil
}

// SaveCheckpoint snapshots dir's working tree into a hidden git ref.
func (w *Worktrees) SaveCheckpoint(ctx context.Context, dir, sessionID, turnID string) (string, error) {
	return w.Git.SaveCheckpoint(ctx, dir, sessionID, turnID)
}

// RestoreCheckpoint restores dir's working tree from a hidden checkpoint ref.
func (w *Worktrees) RestoreCheckpoint(ctx context.Context, dir, ref string) error {
	return w.Git.RestoreCheckpoint(ctx, dir, ref)
}

// DiffCheckpoint lists the files changed between ref and dir's working tree.
func (w *Worktrees) DiffCheckpoint(ctx context.Context, dir, ref string) ([]FileChange, error) {
	return w.Git.DiffCheckpoint(ctx, dir, ref)
}

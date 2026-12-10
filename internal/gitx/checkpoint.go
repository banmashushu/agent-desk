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
	"sync"
	"time"
)

const (
	checkpointRefPrefix = "refs/agent-desk/checkpoints/"

	defaultCheckpointKeepMax = 200
	defaultCheckpointMaxAge  = 30 * 24 * time.Hour
	autoPruneInterval        = 5 * time.Minute
	autoPruneEvery           = 25
)

type checkpointPruneTracker struct {
	lastPrune time.Time
	saves     int
}

var (
	// ErrBadCheckpointRef is returned when a checkpoint reference is malformed.
	ErrBadCheckpointRef = errors.New("gitx: invalid checkpoint ref")
	checkpointPartRE    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,80}$`)
	checkpointRefRE     = regexp.MustCompile(`^refs/agent-desk/checkpoints/[A-Za-z0-9][A-Za-z0-9._-]{0,80}/[A-Za-z0-9][A-Za-z0-9._-]{0,80}$`)

	checkpointPruneMu    sync.Mutex
	checkpointPruneState = map[string]checkpointPruneTracker{}
	checkpointNow        = time.Now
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

	commitArgs := []string{"commit-tree", "--no-gpg-sign", tree, "-m", "agent-desk checkpoint " + turnID}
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
	s.maybeAutoPruneCheckpoints(ctx, root)
	return ref, nil
}

// PruneCheckpoints deletes stale hidden checkpoint refs under
// refs/agent-desk/checkpoints/ in dir's repository so old snapshots do not
// accumulate unboundedly and block git gc.
//
// Refs are ordered newest-first by committer timestamp. Any ref beyond
// keepMax (when keepMax > 0) or older than maxAge (when maxAge > 0) is
// deleted. Passing keepMax <= 0 and maxAge <= 0 is a no-op.
// Returns the number of pruned refs.
func (g Git) PruneCheckpoints(ctx context.Context, dir string, keepMax int, maxAge time.Duration) (int, error) {
	if keepMax <= 0 && maxAge <= 0 {
		return 0, nil
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return 0, err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return 0, err
	}
	return s.pruneCheckpointsInRoot(ctx, root, keepMax, maxAge)
}

func (s Git) maybeAutoPruneCheckpoints(ctx context.Context, root string) {
	now := checkpointNow()
	checkpointPruneMu.Lock()
	st := checkpointPruneState[root]
	st.saves++
	run := st.lastPrune.IsZero() || st.saves >= autoPruneEvery || now.Sub(st.lastPrune) >= autoPruneInterval
	if run {
		st.lastPrune = now
		st.saves = 0
	}
	checkpointPruneState[root] = st
	checkpointPruneMu.Unlock()
	if !run {
		return
	}
	_, _ = s.pruneCheckpointsInRoot(ctx, root, defaultCheckpointKeepMax, defaultCheckpointMaxAge)
}

func (s Git) pruneCheckpointsInRoot(ctx context.Context, root string, keepMax int, maxAge time.Duration) (int, error) {
	out, err := s.run(
		ctx,
		root,
		"for-each-ref",
		"--sort=-committerdate",
		"--sort=-refname",
		"--format=%(refname)\t%(committerdate:unix)\t%(objectname)",
		checkpointRefPrefix,
	)
	if err != nil {
		return 0, err
	}
	type candidate struct {
		ref string
		oid string
	}
	now := checkpointNow()
	var cutoff time.Time
	if maxAge > 0 {
		cutoff = now.Add(-maxAge)
	}
	var stale []candidate
	kept := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		ref := strings.TrimSpace(parts[0])
		oid := strings.TrimSpace(parts[2])
		if !checkpointRefRE.MatchString(ref) || !revRE.MatchString(oid) {
			continue
		}
		tooOld := false
		if maxAge > 0 {
			if unixSec, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64); err == nil {
				if time.Unix(unixSec, 0).Before(cutoff) {
					tooOld = true
				}
			}
		}
		overLimit := keepMax > 0 && kept >= keepMax
		if tooOld || overLimit {
			stale = append(stale, candidate{ref: ref, oid: oid})
			continue
		}
		kept++
	}
	if len(stale) == 0 {
		return 0, nil
	}
	var batch strings.Builder
	for _, c := range stale {
		fmt.Fprintf(&batch, "delete %s %s\n", c.ref, c.oid)
	}
	if err := s.runWithStdin(ctx, root, batch.String(), "update-ref", "--stdin"); err == nil {
		return len(stale), nil
	}
	// Fallback: delete individually if a concurrent ref update raced with the batch transaction.
	pruned := 0
	for _, c := range stale {
		if _, err := s.run(ctx, root, "update-ref", "-d", c.ref, c.oid); err == nil {
			pruned++
		}
	}
	return pruned, nil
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
	dir, err := os.MkdirTemp("", "agent-desk-idx-*")
	if err != nil {
		return "", nil, fmt.Errorf("gitx: temp index: %w", err)
	}
	return filepath.Join(dir, "index"), func() { _ = os.RemoveAll(dir) }, nil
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

// PruneCheckpoints deletes stale hidden checkpoint refs in dir's repository.
func (w *Worktrees) PruneCheckpoints(ctx context.Context, dir string, keepMax int, maxAge time.Duration) (int, error) {
	return w.Git.PruneCheckpoints(ctx, dir, keepMax, maxAge)
}

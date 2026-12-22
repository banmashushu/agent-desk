package gitx

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

var (
	repoLocksMu sync.Mutex
	repoLocks   = map[string]*sync.Mutex{}
)

// lockRepo acquires the process-wide administrative mutex for the canonical
// shared .git directory governing dir (resolving linked worktrees back to
// their common .git directory in pure Go without spawning a subprocess).
func lockRepo(dir string) (unlock func()) {
	return lockRepos(dir)
}

// lockRepos acquires the process-wide administrative mutexes for every distinct
// repository referenced by dirs in deterministic lexicographical order so
// multi-path operations (such as merging a linked worktree into a checkout)
// can never AB-BA deadlock.
func lockRepos(dirs ...string) (unlock func()) {
	var keys []string
	for _, d := range dirs {
		if k := canonicalRepoKey(d); k != "" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return func() {}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)

	repoLocksMu.Lock()
	locks := make([]*sync.Mutex, len(keys))
	for i, k := range keys {
		m, ok := repoLocks[k]
		if !ok {
			m = &sync.Mutex{}
			repoLocks[k] = m
		}
		locks[i] = m
	}
	repoLocksMu.Unlock()

	for _, m := range locks {
		m.Lock()
	}
	return func() {
		for i := len(locks) - 1; i >= 0; i-- {
			locks[i].Unlock()
		}
	}
}

// canonicalRepoKey resolves any path inside a main checkout or linked git
// worktree to the canonical path of the repository's shared common .git
// directory so concurrent `git worktree`, `git branch`, `git update-ref`, and
// `git apply` mutations against the same repository serialize cleanly.
func canonicalRepoKey(dir string) string {
	d := strings.TrimSpace(dir)
	if d == "" {
		return ""
	}
	cur := evalCleanPath(d)
	for {
		dotGit := filepath.Join(cur, ".git")
		if info, err := os.Stat(dotGit); err == nil {
			if info.IsDir() {
				return evalCleanPath(dotGit)
			}
			// Linked worktree: `.git` is a file containing `gitdir: <path>`.
			if raw, rerr := os.ReadFile(dotGit); rerr == nil {
				line := strings.TrimSpace(string(raw))
				if idx := strings.IndexByte(line, '\n'); idx >= 0 {
					line = strings.TrimSpace(line[:idx])
				}
				if gd, ok := strings.CutPrefix(line, "gitdir:"); ok {
					gd = strings.TrimSpace(gd)
					if !filepath.IsAbs(gd) {
						gd = filepath.Join(cur, gd)
					}
					gd = filepath.Clean(gd)
					if cdRaw, cerr := os.ReadFile(filepath.Join(gd, "commondir")); cerr == nil {
						cd := strings.TrimSpace(string(cdRaw))
						if cd != "" {
							if !filepath.IsAbs(cd) {
								cd = filepath.Join(gd, cd)
							}
							return evalCleanPath(cd)
						}
					}
					return evalCleanPath(gd)
				}
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return evalCleanPath(d)
}

func evalCleanPath(p string) string {
	cleaned := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(resolved)
	}
	// If the leaf path no longer exists (e.g. a deleted worktree directory),
	// resolve symlinks on its parent directory (important on macOS /var -> /private/var).
	parent := filepath.Dir(cleaned)
	if parent != cleaned {
		if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
			return filepath.Join(filepath.Clean(resolvedParent), filepath.Base(cleaned))
		}
	}
	return cleaned
}

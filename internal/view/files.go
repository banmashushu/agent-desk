package view

import (
	"cmp"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	fileIndexTTL     = 30 * time.Second
	maxIndexedFiles  = 4000
	maxFileIndexCwds = 16
)

var skipWorkspaceDirs = map[string]bool{
	".git":         true,
	".hg":          true,
	".svn":         true,
	".mygo":        true,
	".next":        true,
	".nuxt":        true,
	".cache":       true,
	".venv":        true,
	".idea":        true,
	".vscode":      true,
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	"target":       true,
	"__pycache__":  true,
}

type fileCache struct {
	files     []string
	fetchedAt time.Time
	at        time.Time
	loading   bool
}

func (c *fileCache) stamp() time.Time {
	if c == nil {
		return time.Time{}
	}
	if !c.at.IsZero() {
		return c.at
	}
	return c.fetchedAt
}

func (m *Model) pruneFileIndex(activeCwds map[string]bool) {
	for cwd := range m.fileIndex {
		if !activeCwds[cwd] {
			delete(m.fileIndex, cwd)
		}
	}
}

// workspaceFiles returns relative file paths under dir, loading them off the
// main thread on first access or once fileIndexTTL expires.
func (m *Model) workspaceFiles(dir string) []string {
	if dir == "" {
		return nil
	}
	clean := filepath.Clean(dir)
	if m.fileIndex == nil {
		m.fileIndex = map[string]*fileCache{}
	}
	now := time.Now()
	if m.now != nil {
		now = m.now()
	}
	c := m.fileIndex[clean]
	if c == nil {
		for len(m.fileIndex) >= maxFileIndexCwds {
			var oldestKey string
			var oldestAt time.Time
			first := true
			for k, ent := range m.fileIndex {
				t := ent.stamp()
				if first || t.Before(oldestAt) {
					oldestKey = k
					oldestAt = t
					first = false
				}
			}
			if first {
				break
			}
			delete(m.fileIndex, oldestKey)
		}
		c = &fileCache{at: now}
		m.fileIndex[clean] = c
	} else {
		c.at = now
	}
	if !c.loading && (c.fetchedAt.IsZero() || now.Sub(c.fetchedAt) >= fileIndexTTL) {
		c.loading = true
		listFn, post := m.listFiles, m.post
		done := func(files []string) {
			c.files = files
			if m.now != nil {
				c.fetchedAt = m.now()
			} else {
				c.fetchedAt = time.Now()
			}
			c.at = c.fetchedAt
			c.loading = false
		}
		if post == nil {
			done(listFn(clean))
		} else {
			m.background(func() {
				files := listFn(clean)
				post(func() { done(files) })
			})
		}
	}
	return c.files
}

// listWorkspaceFiles walks dir and returns up to maxIndexedFiles slash-separated
// relative file paths, skipping VCS and build/dependency directories.
func listWorkspaceFiles(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if path != dir && skipWorkspaceDirs[name] {
				return filepath.SkipDir
			}
			return nil
		}
		if name == ".DS_Store" {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return nil
		}
		out = append(out, filepath.ToSlash(rel))
		if len(out) >= maxIndexedFiles {
			return fs.SkipAll
		}
		return nil
	})
	slices.Sort(out)
	return out
}

// matchWorkspaceFiles ranks files against query (prefix > basename substring >
// path substring > fuzzy subsequence) and returns at most limit matches.
func matchWorkspaceFiles(files []string, query string, limit int) []string {
	if limit <= 0 || len(files) == 0 {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		if len(files) > limit {
			return files[:limit]
		}
		return files
	}
	type scored struct {
		path  string
		score int
	}
	var hits []scored
	for _, f := range files {
		if s := fileMatchScore(f, q); s > 0 {
			hits = append(hits, scored{path: f, score: s})
		}
	}
	slices.SortFunc(hits, func(a, b scored) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		if c := cmp.Compare(len(a.path), len(b.path)); c != 0 {
			return c
		}
		return cmp.Compare(a.path, b.path)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.path
	}
	return out
}

func fileMatchScore(path, q string) int {
	low := strings.ToLower(path)
	base := low
	if i := strings.LastIndexByte(low, '/'); i >= 0 {
		base = low[i+1:]
	}
	switch {
	case base == q:
		return 500
	case strings.HasPrefix(base, q):
		return 400
	case strings.Contains(base, q):
		return 300
	case strings.Contains(low, q):
		return 200
	case fuzzySubseq(low, q):
		return 100
	default:
		return 0
	}
}

func fuzzySubseq(text, query string) bool {
	qi := 0
	for i := 0; i < len(text) && qi < len(query); i++ {
		if text[i] == query[qi] {
			qi++
		}
	}
	return qi == len(query)
}

package gitx

import (
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	worktreeIncludeFile     = ".worktreeinclude"
	maxWorktreeIncludeFiles = 200
	maxWorktreeIncludeBytes = 10 << 20 // 10 MiB per file
)

// copyWorktreeIncludes reads <repo>/.worktreeinclude (if present) and copies
// matching untracked/ignored local files (such as .env.local or local configs)
// from repo into wtPath without ever escaping repo or overwriting tracked files.
func copyWorktreeIncludes(repo, wtPath string) {
	raw, err := os.ReadFile(filepath.Join(repo, worktreeIncludeFile))
	if err != nil {
		return
	}
	patterns := parseWorktreeIncludePatterns(string(raw))
	if len(patterns) == 0 {
		return
	}
	realRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		realRepo = filepath.Clean(repo)
	}
	copied := 0
	_ = filepath.WalkDir(repo, func(cur string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || copied >= maxWorktreeIncludeFiles {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(repo, cur)
		if err != nil || rel == "." {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		if d.IsDir() {
			if slashRel == ".git" || d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			// Skip symlinks so a crafted .worktreeinclude can never exfiltrate outside repo.
			return nil
		}
		if !matchesAnyWorktreePattern(slashRel, patterns) {
			return nil
		}
		// Never overwrite files already checked out by git in the new worktree.
		dst := filepath.Join(wtPath, rel)
		if _, err := os.Lstat(dst); err == nil {
			return nil
		}
		if realCur, err := filepath.EvalSymlinks(cur); err == nil {
			if !isWithinDir(realRepo, realCur) {
				return nil
			}
		}
		if err := copyRegularFileBounded(cur, dst, maxWorktreeIncludeBytes); err == nil {
			copied++
		}
		return nil
	})
}

func parseWorktreeIncludePatterns(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		line = strings.TrimPrefix(line, "./")
		line = strings.TrimPrefix(line, "/")
		if line == "" || strings.Contains(line, "..") {
			continue
		}
		out = append(out, filepath.ToSlash(line))
	}
	return out
}

func matchesAnyWorktreePattern(slashRel string, patterns []string) bool {
	base := path.Base(slashRel)
	for _, pat := range patterns {
		if strings.HasSuffix(pat, "/") {
			if strings.HasPrefix(slashRel, pat) {
				return true
			}
			continue
		}
		if strings.Contains(pat, "/") {
			if ok, _ := path.Match(pat, slashRel); ok {
				return true
			}
		} else {
			if ok, _ := path.Match(pat, slashRel); ok {
				return true
			}
			if ok, _ := path.Match(pat, base); ok {
				return true
			}
		}
	}
	return false
}

func isWithinDir(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func copyRegularFileBounded(src, dst string, maxBytes int64) error {
	info, err := os.Stat(src)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return fs.ErrInvalid
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, io.LimitReader(in, maxBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	return closeErr
}

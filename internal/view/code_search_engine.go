package view

import (
	"bufio"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

func searchProjectCode(ctx context.Context, cwd, query, glob string, useRegex, matchCase bool) ([]codeSearchGroup, int, error) {
	if useRegex {
		pat := query
		if !matchCase {
			pat = "(?i)" + pat
		}
		if _, err := regexp.Compile(pat); err != nil {
			return nil, 0, err
		}
	}
	if rgPath, err := exec.LookPath("rg"); err == nil && rgPath != "" {
		if groups, total, ok := searchWithRipgrep(ctx, rgPath, cwd, query, glob, useRegex, matchCase); ok {
			return groups, total, nil
		}
	}
	return searchWithGoWalk(ctx, cwd, query, glob, useRegex, matchCase)
}

func searchWithRipgrep(ctx context.Context, rgPath, cwd, query, glob string, useRegex, matchCase bool) ([]codeSearchGroup, int, bool) {
	args := []string{
		"--line-number",
		"--no-heading",
		"--color", "never",
		"--max-count", "20",
	}
	if !useRegex {
		args = append(args, "--fixed-strings")
	}
	if matchCase {
		args = append(args, "--case-sensitive")
	} else {
		args = append(args, "--ignore-case")
	}
	if glob != "" {
		args = append(args, "--glob", glob)
	}
	args = append(args, "--", query, ".")
	cmd := exec.CommandContext(ctx, rgPath, args...)
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		// Exit code 1 means zero matches, which is valid.
		var ee *exec.ExitError
		if !(err != nil && errorsAsExit1(err, &ee)) {
			return nil, 0, false
		}
	}
	var hits []codeSearchHit
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for sc.Scan() {
		line := sc.Text()
		p, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		lnStr, text, ok := strings.Cut(rest, ":")
		if !ok {
			continue
		}
		ln, err := strconv.Atoi(lnStr)
		if err != nil || ln <= 0 {
			continue
		}
		rel := strings.TrimPrefix(filepath.ToSlash(p), "./")
		hits = append(hits, codeSearchHit{
			RelPath: rel,
			Line:    ln,
			Text:    strings.TrimSpace(truncateRunes(text, 160)),
		})
		if len(hits) >= maxCodeSearchMatches {
			break
		}
	}
	groups := groupSearchHits(hits)
	return groups, len(hits), true
}

func errorsAsExit1(err error, target **exec.ExitError) bool {
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		*target = ee
		return true
	}
	return false
}

func searchWithGoWalk(ctx context.Context, cwd, query, glob string, useRegex, matchCase bool) ([]codeSearchGroup, int, error) {
	var re *regexp.Regexp
	needle := query
	if useRegex {
		pat := query
		if !matchCase {
			pat = "(?i)" + pat
		}
		var err error
		re, err = regexp.Compile(pat)
		if err != nil {
			return nil, 0, err
		}
	} else if !matchCase {
		needle = strings.ToLower(query)
	}

	var hits []codeSearchHit
	_ = filepath.WalkDir(cwd, func(p string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != cwd && (strings.HasPrefix(name, ".") || skipWorkspaceDirs[name]) {
				return filepath.SkipDir
			}
			return nil
		}
		if glob != "" {
			if ok, _ := filepath.Match(glob, name); !ok {
				return nil
			}
		}
		info, err := d.Info()
		if err != nil || info.Size() == 0 || info.Size() > maxSearchFileBytes {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || looksBinary(data) || !utf8.Valid(data) {
			return nil
		}
		rel, err := filepath.Rel(cwd, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		lines := strings.Split(string(data), "\n")
		fileHits := 0
		for i, line := range lines {
			matched := false
			if re != nil {
				matched = re.MatchString(line)
			} else if matchCase {
				matched = strings.Contains(line, needle)
			} else {
				matched = strings.Contains(strings.ToLower(line), needle)
			}
			if matched {
				hits = append(hits, codeSearchHit{
					RelPath: rel,
					Line:    i + 1,
					Text:    strings.TrimSpace(truncateRunes(line, 160)),
				})
				fileHits++
				if len(hits) >= maxCodeSearchMatches {
					return fs.SkipAll
				}
				if fileHits >= 20 {
					break
				}
			}
		}
		return nil
	})
	return groupSearchHits(hits), len(hits), nil
}

func groupSearchHits(hits []codeSearchHit) []codeSearchGroup {
	var groups []codeSearchGroup
	idx := map[string]int{}
	for _, h := range hits {
		gi, ok := idx[h.RelPath]
		if !ok {
			gi = len(groups)
			idx[h.RelPath] = gi
			groups = append(groups, codeSearchGroup{RelPath: h.RelPath})
		}
		groups[gi].Hits = append(groups[gi].Hits, h)
	}
	return groups
}

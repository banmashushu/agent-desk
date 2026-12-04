package gitx

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// SummaryLimits bound what Summary reads.
type SummaryLimits struct {
	// PatchBytes bounds the patch: the tracked diff git writes, then the
	// new files' bodies.
	PatchBytes int
	// ListBytes bounds the list of new files git writes.
	ListBytes int
	// NewFiles bounds the new files whose bodies are read, and
	// NewFileBytes what is read of each.
	NewFiles, NewFileBytes int
}

// ChangeSummary is a bounded, read-only view of what a checkout changed
// since a commit, for showing, not merging: no content digest, branch or
// staged and unstaged split is worked out.
type ChangeSummary struct {
	// Files are the changed files: tracked ones, then new ones git does
	// not track, ignored files left out. A new file whose body is not all
	// in Patch has PatchTruncated set, and its Added counts only the lines
	// read, none when it was not read.
	Files []FileChange
	// Patch is the unified diff, new files included.
	Patch string
	// Truncated is set when Patch is cut short anywhere, and
	// ListTruncated when there were more new files than Files holds.
	Truncated, ListTruncated bool
}

// Summary is what dir's repository changed since base, "" for HEAD,
// committed or not, new files too, read within lim.
func (g Git) Summary(ctx context.Context, dir, base string, lim SummaryLimits) (ChangeSummary, error) {
	if base == "" {
		base = "HEAD"
	}
	if !revRE.MatchString(base) {
		return ChangeSummary{}, fmt.Errorf("gitx: bad base %q", base)
	}
	if lim.PatchBytes <= 0 || lim.ListBytes <= 0 || lim.NewFiles < 0 || lim.NewFileBytes <= 0 {
		return ChangeSummary{}, fmt.Errorf("gitx: bad summary limits %+v", lim)
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return ChangeSummary{}, err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return ChangeSummary{}, err
	}
	files, err := s.fileChanges(ctx, root, base)
	if err != nil {
		return ChangeSummary{}, err
	}
	patch, cut, err := s.runCapped(ctx, root, lim.PatchBytes, append(append([]string{"diff"}, diffArgs...), base, "--")...)
	if err != nil {
		return ChangeSummary{}, err
	}
	if cut {
		patch = TrimPartialRune(patch)
	}
	out := ChangeSummary{Files: files, Truncated: cut}
	names, listCut, err := s.runCapped(ctx, root, lim.ListBytes, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return ChangeSummary{}, err
	}
	list := strings.Split(names, "\x00")
	if listCut {
		// The last name may be cut short: it goes.
		list = list[:len(list)-1]
		out.ListTruncated = true
	}
	var b strings.Builder
	b.WriteString(patch)
	read := 0
	for _, path := range list {
		if path == "" || strings.HasSuffix(path, "/") {
			continue
		}
		if read >= lim.NewFiles || b.Len() >= lim.PatchBytes {
			out.Truncated = true
			out.Files = append(out.Files, FileChange{Path: path, Status: "added", Untracked: true, PatchTruncated: true})
			continue
		}
		read++
		data, mode, fileCut, rerr := readHeadLimit(filepath.Join(root, path), lim.NewFileBytes)
		fc, text, _ := newFilePatch(path, data, mode, fileCut, rerr, true)
		if room := lim.PatchBytes - b.Len(); len(text) > room {
			text, fileCut = TrimPartialRune(text[:room]), true
		}
		if fileCut {
			fc.PatchTruncated, out.Truncated = true, true
		}
		out.Files = append(out.Files, fc)
		b.WriteString(text)
	}
	out.Patch = TrimPartialRune(b.String())
	return out, nil
}

// TrimPartialRune drops a UTF-8 sequence cut short at the end of s, as
// cutting text at a byte count leaves.
func TrimPartialRune(s string) string {
	for i := len(s) - 1; i >= 0 && i >= len(s)-utf8.UTFMax; i-- {
		if utf8.RuneStart(s[i]) {
			if !utf8.FullRuneInString(s[i:]) {
				return s[:i]
			}
			break
		}
	}
	return s
}

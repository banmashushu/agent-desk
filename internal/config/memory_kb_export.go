package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"agent-desk/internal/store"
)

// kbIndexMarker identifies an INDEX.md written by Agent Desk. An INDEX.md
// without it is hand-written and is never overwritten.
const kbIndexMarker = "_Managed by Agent Desk."

// maxKBCreateAttempts bounds how often a new export file is renamed when its
// planned path is taken between planning and commit.
const maxKBCreateAttempts = 20

var (
	// ErrKBExportConflict reports that a Markdown file changed between the
	// export plan and its commit. Nothing was overwritten for that file; the
	// next export or list shows both copies.
	ErrKBExportConflict = errors.New("memory: knowledge base file changed during export")

	errKBTargetExists  = errors.New("memory: knowledge base target already exists")
	errKBTargetChanged = errors.New("memory: knowledge base target changed since it was checked")
)

// kbBeforeCommit, when set by tests, runs right before each file commit so a
// concurrent editor can be simulated between planning and writing.
var kbBeforeCommit func(rel string)

// existingKBPaths returns the lowercased slash paths of every file and
// directory under root, so new exports never reuse a path that is taken on
// disk (including on case-insensitive file systems).
func existingKBPaths(root string) (map[string]struct{}, error) {
	taken := map[string]struct{}{}
	err := filepath.WalkDir(root, func(full string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		rel, err := filepath.Rel(root, full)
		if err != nil || rel == "." {
			return nil
		}
		taken[strings.ToLower(filepath.ToSlash(rel))] = struct{}{}
		return nil
	})
	return taken, err
}

type kbExportWrite struct {
	entry      MemoryEntry
	rel        string
	create     bool   // new file: must not replace anything at commit time
	expectHash string // update: commit only while the file still has these bytes
}

type kbLinkUpdate struct {
	id, rel, fp, hash string
}

// ExportProjectKB writes the project's JSON memories into Git-friendly
// Markdown files under <projectDir>/.agent-desk/kb/<category>/<slug>.md and
// refreshes INDEX.md.
//
// Targets are planned before anything is written, and each write is checked
// again at its commit point: a new file never replaces a file that appeared
// after planning (the note moves to the next free name), and an existing file
// is updated only while its bytes still equal those Agent Desk last wrote.
// If such a file changed in the meantime it is left untouched, its link and
// the index are not updated, and ErrKBExportConflict is returned; a retry
// then lists both copies. Every target stays inside the KB root. The return
// value counts entries present in the KB after the export.
func (s *MemoryStore) ExportProjectKB(projectDir string) (int, error) {
	if s == nil {
		return 0, errors.New("memory store unavailable")
	}
	projectDir = cleanProjectPath(projectDir)
	if projectDir == "" {
		return 0, errors.New("memory: project directory is required")
	}
	kbRoot := projectKBRoot(projectDir)
	if err := os.MkdirAll(kbRoot, 0o755); err != nil {
		return 0, err
	}

	s.mu.Lock()
	var jsonEntries []MemoryEntry
	for _, m := range s.list {
		if m.IsActive() && !m.IsGlobal() && m.Project != "" && filepath.Clean(m.Project) == projectDir {
			jsonEntries = append(jsonEntries, cloneListedEntry(m))
		}
	}
	s.mu.Unlock()
	sortMemoryEntries(jsonEntries)

	kbEntries := LoadMarkdownKB(kbRoot, projectDir, MemoryScopeProject)
	kbEntries = appendUnloadedLinkedKB(kbRoot, projectDir, jsonEntries, kbEntries)
	merged := mergeJSONWithKB(jsonEntries, kbEntries)

	taken, err := existingKBPaths(kbRoot)
	if err != nil {
		return 0, err
	}
	planned := map[string]struct{}{}
	writes, updates := planKBExport(jsonEntries, merged.links, taken, planned)

	var conflicts []string
	var writeErr error
	for _, w := range writes {
		rel, hash, err := commitKBWrite(kbRoot, w, taken, planned)
		if errors.Is(err, errKBTargetChanged) {
			conflicts = append(conflicts, w.rel)
			continue
		}
		if err != nil {
			writeErr = err
			break
		}
		updates = append(updates, kbLinkUpdate{id: w.entry.ID, rel: rel, fp: kbSyncFingerprint(w.entry), hash: hash})
	}
	// Links are recorded only for files that were really written (or were
	// already in sync), so a retry sees the truth.
	if err := s.applyKBLinks(updates); err != nil && writeErr == nil {
		writeErr = err
	}
	if writeErr != nil {
		return 0, writeErr
	}
	if len(conflicts) > 0 {
		return 0, fmt.Errorf("%w: %s", ErrKBExportConflict, strings.Join(conflicts, ", "))
	}

	relByID := make(map[string]string, len(updates))
	for _, u := range updates {
		relByID[u.id] = u.rel
	}
	return writeKBIndex(kbRoot, merged, relByID)
}

// appendUnloadedLinkedKB adds linked files that LoadMarkdownKB skipped (for
// example past its file-count cap), so they are compared rather than
// re-exported to a new path.
func appendUnloadedLinkedKB(root, project string, jsonEntries, kbEntries []MemoryEntry) []MemoryEntry {
	loaded := make(map[string]struct{}, len(kbEntries))
	for _, k := range kbEntries {
		loaded[strings.ToLower(kbRelOf(k))] = struct{}{}
	}
	out := kbEntries
	for _, j := range jsonEntries {
		rel, ok := cleanKBRelPath(j.KBPath)
		if !ok {
			continue
		}
		if _, dup := loaded[strings.ToLower(rel)]; dup {
			continue
		}
		if k, ok := readKBFile(root, rel, project, MemoryScopeProject); ok {
			loaded[strings.ToLower(rel)] = struct{}{}
			out = append(out, k)
		}
	}
	return out
}

// planKBExport decides, before anything is written, which file each JSON
// entry goes to. New files get a path that is free on disk and unique within
// this export.
func planKBExport(jsonEntries []MemoryEntry, links map[string]kbLinkState, taken, planned map[string]struct{}) ([]kbExportWrite, []kbLinkUpdate) {
	var writes []kbExportWrite
	var updates []kbLinkUpdate
	for _, j := range jsonEntries {
		link := links[j.ID]
		switch link.state {
		case kbJSONWins:
			planned[strings.ToLower(link.rel)] = struct{}{}
			writes = append(writes, kbExportWrite{entry: j, rel: link.rel, expectHash: link.fileHash})
		case kbJSONInSync:
			planned[strings.ToLower(link.rel)] = struct{}{}
			updates = append(updates, kbLinkUpdate{id: j.ID, rel: link.rel, fp: kbSyncFingerprint(j), hash: link.ownHash})
		case kbJSONOnly:
			rel := allocateKBPath(j, taken, planned)
			planned[strings.ToLower(rel)] = struct{}{}
			writes = append(writes, kbExportWrite{entry: j, rel: rel, create: true})
		}
	}
	return writes, updates
}

func allocateKBPath(j MemoryEntry, taken, planned map[string]struct{}) string {
	isFree := func(rel string) bool {
		key := strings.ToLower(rel)
		_, onDisk := taken[key]
		_, inPlan := planned[key]
		return !onDisk && !inPlan
	}
	// A previously exported file that was since deleted may be recreated in
	// place; any other existing path is someone else's file.
	if rel, ok := cleanKBRelPath(j.KBPath); ok && isFree(rel) {
		return rel
	}
	catDir := string(safeMemoryCategory(j.Category))
	slug := slugifyKBTitle(j.Title)
	for n := 1; ; n++ {
		name := slug
		if n > 1 {
			name = fmt.Sprintf("%s-%d", slug, n)
		}
		rel := path.Join(catDir, name+".md")
		if isFree(rel) {
			return rel
		}
	}
}

// commitKBWrite performs one planned write and returns the path actually
// written and the digest of the bytes written.
func commitKBWrite(root string, w kbExportWrite, taken, planned map[string]struct{}) (string, string, error) {
	if !w.create {
		hash, err := commitKBUpdate(root, w.rel, w.entry, w.expectHash)
		return w.rel, hash, err
	}
	data := []byte(renderMarkdownKBFile(w.entry))
	rel := w.rel
	for attempt := 0; attempt < maxKBCreateAttempts; attempt++ {
		err := commitKBCreate(root, rel, data)
		if err == nil {
			return rel, kbFileHash(data), nil
		}
		if !errors.Is(err, errKBTargetExists) {
			return rel, "", err
		}
		// Someone created this path after planning: keep their file and move
		// the note to the next free name.
		taken[strings.ToLower(rel)] = struct{}{}
		next := w.entry
		next.KBPath = ""
		rel = allocateKBPath(next, taken, planned)
		planned[strings.ToLower(rel)] = struct{}{}
	}
	return rel, "", fmt.Errorf("memory: no free knowledge base path for %q", w.entry.Title)
}

// commitKBCreate writes data to a new file at rel without ever replacing an
// existing file: the complete temp file is hard-linked into place, which
// fails if the target exists. Without hard-link support it falls back to an
// exclusive create.
func commitKBCreate(root, rel string, data []byte) error {
	full, err := kbTargetWithin(root, rel)
	if err != nil {
		return err
	}
	dir := filepath.Dir(full)
	if err := ensureKBDirWithin(root, dir); err != nil {
		return err
	}
	if kbBeforeCommit != nil {
		kbBeforeCommit(rel)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(full)+".*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	linkErr := os.Link(tmpName, full)
	if linkErr == nil {
		return nil
	}
	if errors.Is(linkErr, fs.ErrExist) {
		return errKBTargetExists
	}
	f, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return errKBTargetExists
	}
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(full)
		return err
	}
	return f.Close()
}

// commitKBUpdate rewrites an existing file only while its bytes still hash to
// expectHash, keeping frontmatter lines Agent Desk does not own.
func commitKBUpdate(root, rel string, e MemoryEntry, expectHash string) (string, error) {
	full, err := kbTargetWithin(root, rel)
	if err != nil {
		return "", err
	}
	if err := ensureKBDirWithin(root, filepath.Dir(full)); err != nil {
		return "", err
	}
	if kbBeforeCommit != nil {
		kbBeforeCommit(rel)
	}
	raw, err := os.ReadFile(full)
	if errors.Is(err, fs.ErrNotExist) {
		return "", errKBTargetChanged
	}
	if err != nil {
		return "", err
	}
	if expectHash == "" || kbFileHash(raw) != expectHash {
		return "", errKBTargetChanged
	}
	data := []byte(patchMarkdownKBFile(string(raw), e))
	if err := store.WriteFileAtomic(full, data); err != nil {
		return "", err
	}
	return kbFileHash(data), nil
}

func (s *MemoryStore) applyKBLinks(updates []kbLinkUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	byID := make(map[string]kbLinkUpdate, len(updates))
	for _, u := range updates {
		byID[u.id] = u
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]MemoryEntry, len(s.list))
	changed := false
	for i, m := range s.list {
		next[i] = m
		u, ok := byID[m.ID]
		if !ok || (m.KBPath == u.rel && m.KBSyncFingerprint == u.fp && m.KBFileHash == u.hash) {
			continue
		}
		next[i].KBPath = u.rel
		next[i].KBSyncFingerprint = u.fp
		next[i].KBFileHash = u.hash
		changed = true
	}
	if !changed {
		return nil
	}
	prev := s.list
	s.list = next
	if err := s.saveLocked(); err != nil {
		s.list = prev
		return err
	}
	return nil
}

func writeKBIndex(root string, merged kbMergeResult, relByID map[string]string) (int, error) {
	entries := append([]MemoryEntry(nil), merged.listed...)
	sortMemoryEntries(entries)
	lines := []string{"# Project Knowledge Base", "", kbIndexMarker + " Commit `.agent-desk/kb/` to share pitfalls, architecture notes, and conventions across your team and all AI coding agents._", ""}
	count := 0
	for _, e := range entries {
		rel := ""
		switch {
		case e.FilePath != "":
			rel = kbRelOf(e)
		case relByID[e.ID] != "":
			rel = relByID[e.ID]
		}
		pin := ""
		if e.Pinned {
			pin = " [CORE]"
		}
		cat := safeMemoryCategory(e.Category)
		if rel == "" {
			// JSON copy of a conflict: kept locally, not written over the file.
			lines = append(lines, fmt.Sprintf("- %s%s — `%s` (conflict: local copy differs from the Markdown file; not exported)", e.Title, pin, cat))
			continue
		}
		count++
		mark := ""
		if e.Conflict {
			mark = " (conflict: differs from a local copy)"
		}
		lines = append(lines, fmt.Sprintf("- [%s](%s)%s — `%s`%s", e.Title, rel, pin, cat, mark))
	}
	if len(entries) == 0 {
		lines = append(lines, "_No active knowledge entries yet._")
	}
	indexPath := filepath.Join(root, "INDEX.md")
	if raw, err := os.ReadFile(indexPath); err == nil {
		if !strings.Contains(string(raw), kbIndexMarker) {
			return count, nil // hand-written index: leave it alone
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return count, err
	}
	if err := store.WriteFileAtomic(indexPath, []byte(strings.Join(lines, "\n")+"\n")); err != nil {
		return count, err
	}
	return count, nil
}

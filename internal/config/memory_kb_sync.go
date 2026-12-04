package config

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"agent-desk/internal/store"
)

// kbIndexMarker identifies an INDEX.md written by Agent Desk. An INDEX.md
// without it is hand-written and is never overwritten.
const kbIndexMarker = "_Managed by Agent Desk."

// kbJSONState describes how a JSON memory relates to the Markdown KB file it
// is linked to (by KBPath) or matched with (legacy entries, by content/title).
type kbJSONState int

const (
	kbJSONOnly     kbJSONState = iota // no loaded Markdown copy: export creates one
	kbJSONInSync                      // Markdown copy has identical content
	kbJSONWins                        // only the JSON copy changed since the last sync
	kbMarkdownWins                    // only the Markdown copy changed since the last sync
	kbConflict                        // both changed, or a legacy copy differs: keep both
)

type kbLinkState struct {
	state kbJSONState
	rel   string // linked/matched Markdown path relative to the KB root
}

type kbMergeResult struct {
	listed []MemoryEntry
	links  map[string]kbLinkState // by JSON entry ID
}

func projectKBRoot(project string) string {
	return filepath.Join(project, ".agent-desk", "kb")
}

// kbSyncFingerprint hashes every field the Markdown file carries, so a
// teammate's edit to the body, title, category, pin, paths, or tags is
// detected against the last-sync baseline.
func kbSyncFingerprint(e MemoryEntry) string {
	norm := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	var b strings.Builder
	b.WriteString(string(safeMemoryCategory(e.Category)))
	b.WriteString("\n" + norm(e.Title))
	b.WriteString("\n" + norm(e.Content))
	b.WriteString("\n" + strconv.FormatBool(e.Pinned))
	b.WriteString("\n" + strings.Join(normalizeStringSlice(e.Paths), "\x00"))
	b.WriteString("\n" + strings.Join(normalizeStringSlice(e.Tags), "\x00"))
	sum := sha1.Sum([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

func kbRelOf(k MemoryEntry) string { return strings.TrimPrefix(k.ID, "kb:") }

// cleanKBRelPath validates a stored, slash-separated KB-relative Markdown path.
func cleanKBRelPath(rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	if rel == "" || strings.Contains(rel, "\\") || strings.ContainsRune(rel, 0) ||
		path.IsAbs(rel) || filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return "", false
	}
	rel = path.Clean(rel)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	if !strings.HasSuffix(strings.ToLower(rel), ".md") {
		return "", false
	}
	return rel, true
}

// kbTargetWithin resolves rel under root and fails unless the result stays
// inside root lexically.
func kbTargetWithin(root, rel string) (string, error) {
	clean, ok := cleanKBRelPath(rel)
	if !ok {
		return "", fmt.Errorf("memory: invalid knowledge base path %q", rel)
	}
	full := filepath.Join(root, filepath.FromSlash(clean))
	if !pathWithin(root, full) {
		return "", fmt.Errorf("memory: knowledge base path %q escapes %s", rel, root)
	}
	return full, nil
}

func pathWithin(root, target string) bool {
	r, err := filepath.Rel(root, target)
	if err != nil || filepath.IsAbs(r) {
		return false
	}
	return r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// ensureKBDirWithin creates dir and verifies that, after resolving symlinks,
// it is still inside root.
func ensureKBDirWithin(root, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if !pathWithin(realRoot, realDir) {
		return fmt.Errorf("memory: knowledge base directory %s resolves outside %s", dir, root)
	}
	return nil
}

// readKBFile parses a single KB file, applying LoadMarkdownKB's size limits.
func readKBFile(root, rel, project string, scope MemoryScope) (MemoryEntry, bool) {
	full, err := kbTargetWithin(root, rel)
	if err != nil {
		return MemoryEntry{}, false
	}
	fi, err := os.Stat(full)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || fi.Size() > maxKBFileSize {
		return MemoryEntry{}, false
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return MemoryEntry{}, false
	}
	clean, _ := cleanKBRelPath(rel)
	return parseMarkdownKBEntry(string(raw), clean, full, project, scope, fi.ModTime())
}

// kbLinkForEdit returns KBPath and KBSyncFingerprint for a JSON copy created
// by editing the Markdown-backed entry entry.ID ("kb:<rel>").
func (s *MemoryStore) kbLinkForEdit(entry MemoryEntry) MemoryEntry {
	if s == nil {
		return MemoryEntry{}
	}
	rel, ok := cleanKBRelPath(strings.TrimPrefix(entry.ID, "kb:"))
	if !ok {
		return MemoryEntry{}
	}
	root := s.globalKBDir
	if entry.Scope != MemoryScopeGlobal {
		if entry.Project == "" {
			return MemoryEntry{}
		}
		root = projectKBRoot(entry.Project)
	}
	if root == "" {
		return MemoryEntry{}
	}
	k, ok := readKBFile(root, rel, entry.Project, entry.Scope)
	if !ok {
		return MemoryEntry{}
	}
	return MemoryEntry{KBPath: rel, KBSyncFingerprint: kbSyncFingerprint(k)}
}

func (s *MemoryStore) linkedEntryIndexLocked(entry MemoryEntry, rel string) int {
	for i, m := range s.list {
		if m.KBPath != rel || m.IsDraft() || m.Scope != entry.Scope {
			continue
		}
		if entry.Scope != MemoryScopeGlobal && filepath.Clean(m.Project) != entry.Project {
			continue
		}
		return i
	}
	return -1
}

// mergeJSONWithKB overlays Markdown KB entries on JSON entries. A JSON entry
// linked to a file (KBPath) is compared with it against the last-sync
// baseline: the side that changed wins, and when both changed both are listed
// with Conflict set. Legacy JSON entries without a link adopt a file with
// identical content; a same-title file with different content is a conflict.
// No copy is ever hidden only because a title matches.
func mergeJSONWithKB(jsonEntries, kbEntries []MemoryEntry) kbMergeResult {
	res := kbMergeResult{links: make(map[string]kbLinkState, len(jsonEntries))}
	kbByRel := make(map[string]int, len(kbEntries))
	for i, k := range kbEntries {
		kbByRel[strings.ToLower(kbRelOf(k))] = i
	}
	claimed := make([]bool, len(kbEntries))
	showKB := make([]bool, len(kbEntries))
	conflictKB := make([]bool, len(kbEntries))
	for i := range showKB {
		showKB[i] = true
	}
	var listed []MemoryEntry
	addJSON := func(j MemoryEntry, conflict bool) {
		j.Conflict = conflict
		listed = append(listed, j)
	}

	var unlinked []MemoryEntry
	for _, j := range jsonEntries {
		ki := -1
		if rel, ok := cleanKBRelPath(j.KBPath); ok {
			if i, found := kbByRel[strings.ToLower(rel)]; found && !claimed[i] {
				ki = i
			}
		}
		if ki < 0 {
			unlinked = append(unlinked, j)
			continue
		}
		claimed[ki] = true
		k := kbEntries[ki]
		rel := kbRelOf(k)
		jFP, kFP := kbSyncFingerprint(j), kbSyncFingerprint(k)
		switch {
		case jFP == kFP:
			showKB[ki] = false
			addJSON(j, false)
			res.links[j.ID] = kbLinkState{state: kbJSONInSync, rel: rel}
		case kFP == j.KBSyncFingerprint:
			showKB[ki] = false
			addJSON(j, false)
			res.links[j.ID] = kbLinkState{state: kbJSONWins, rel: rel}
		case jFP == j.KBSyncFingerprint:
			res.links[j.ID] = kbLinkState{state: kbMarkdownWins, rel: rel}
		default:
			conflictKB[ki] = true
			addJSON(j, true)
			res.links[j.ID] = kbLinkState{state: kbConflict, rel: rel}
		}
	}

	for _, j := range unlinked {
		ki := -1
		jMemFP := MemoryFingerprint(safeMemoryCategory(j.Category), j.Title, j.Content)
		for i, k := range kbEntries {
			if !claimed[i] && k.Fingerprint == jMemFP {
				ki = i
				break
			}
		}
		if ki >= 0 {
			claimed[ki] = true
			showKB[ki] = false
			addJSON(j, false)
			res.links[j.ID] = kbLinkState{state: kbJSONInSync, rel: kbRelOf(kbEntries[ki])}
			continue
		}
		titleKey := strings.ToLower(strings.TrimSpace(j.Title))
		for i, k := range kbEntries {
			if !claimed[i] && strings.ToLower(strings.TrimSpace(k.Title)) == titleKey {
				ki = i
				break
			}
		}
		if ki >= 0 {
			claimed[ki] = true
			conflictKB[ki] = true
			addJSON(j, true)
			res.links[j.ID] = kbLinkState{state: kbConflict, rel: kbRelOf(kbEntries[ki])}
			continue
		}
		addJSON(j, false)
		res.links[j.ID] = kbLinkState{state: kbJSONOnly}
	}

	for i, k := range kbEntries {
		if showKB[i] {
			k.Conflict = conflictKB[i]
			listed = append(listed, k)
		}
	}
	res.listed = listed
	return res
}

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
	entry MemoryEntry
	rel   string
}

type kbLinkUpdate struct {
	id, rel, fp string
}

// ExportProjectKB writes the project's JSON memories into Git-friendly
// Markdown files under <projectDir>/.agent-desk/kb/<category>/<slug>.md and
// refreshes INDEX.md. Markdown files are never overwritten unless they are the
// unchanged copy last exported for that same entry: teammate edits win, both
// copies of a conflict are kept, read-only/hand-written files and unrelated
// paths are preserved, and every target stays inside the KB root. The return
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
	writes, updates := planKBExport(jsonEntries, merged.links, taken)

	var writeErr error
	for _, w := range writes {
		if err := writeKBEntryFile(kbRoot, w.rel, w.entry); err != nil {
			writeErr = err
			break
		}
		updates = append(updates, kbLinkUpdate{id: w.entry.ID, rel: w.rel, fp: kbSyncFingerprint(w.entry)})
	}
	if err := s.applyKBLinks(updates); err != nil && writeErr == nil {
		writeErr = err
	}
	if writeErr != nil {
		return 0, writeErr
	}

	relByID := make(map[string]string, len(updates))
	for _, u := range updates {
		relByID[u.id] = u.rel
	}
	count, err := writeKBIndex(kbRoot, merged, relByID)
	if err != nil {
		return count, err
	}
	return count, nil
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
func planKBExport(jsonEntries []MemoryEntry, links map[string]kbLinkState, taken map[string]struct{}) ([]kbExportWrite, []kbLinkUpdate) {
	var writes []kbExportWrite
	var updates []kbLinkUpdate
	planned := map[string]struct{}{}
	for _, j := range jsonEntries {
		link := links[j.ID]
		switch link.state {
		case kbJSONWins:
			planned[strings.ToLower(link.rel)] = struct{}{}
			writes = append(writes, kbExportWrite{entry: j, rel: link.rel})
		case kbJSONInSync:
			planned[strings.ToLower(link.rel)] = struct{}{}
			updates = append(updates, kbLinkUpdate{id: j.ID, rel: link.rel, fp: kbSyncFingerprint(j)})
		case kbJSONOnly:
			rel := allocateKBPath(j, taken, planned)
			planned[strings.ToLower(rel)] = struct{}{}
			writes = append(writes, kbExportWrite{entry: j, rel: rel})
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

func writeKBEntryFile(root, rel string, e MemoryEntry) error {
	full, err := kbTargetWithin(root, rel)
	if err != nil {
		return err
	}
	if err := ensureKBDirWithin(root, filepath.Dir(full)); err != nil {
		return err
	}
	return store.WriteFileAtomic(full, []byte(renderMarkdownKBFile(e)))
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
		if !ok || (m.KBPath == u.rel && m.KBSyncFingerprint == u.fp) {
			continue
		}
		next[i].KBPath = u.rel
		next[i].KBSyncFingerprint = u.fp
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

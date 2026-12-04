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

// kbCommitStage names the points in a file commit where tests may simulate
// a concurrent editor.
type kbCommitStage int

const (
	kbStageCheck   kbCommitStage = iota // before the target is compared with the plan
	kbStagePublish                      // after the last comparison, right before replacement
	kbStageAside                        // update only: after the old file was moved aside
)

// kbCommitHook, when set by tests, runs at each kbCommitStage.
var kbCommitHook func(stage kbCommitStage, rel string)

func runKBCommitHook(stage kbCommitStage, rel string) {
	if kbCommitHook != nil {
		kbCommitHook(stage, rel)
	}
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
// is replaced only if the file actually replaced still has the bytes Agent
// Desk last wrote (see commitKBUpdate). If it changed — even after the last
// comparison — no saved version is lost, nothing of ours is recorded as
// synced, the index is left alone, and ErrKBExportConflict is returned; a
// retry then lists every copy. Every target stays inside the KB root. On
// success INDEX.md and the returned count are rebuilt from the files on disk
// after the writes, so they include files that appeared during the export.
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
	// Finish any update an earlier export left half-done (previous file
	// still moved aside) before planning against the directory.
	if err := recoverKBAsides(kbRoot); err != nil {
		return 0, err
	}

	jsonEntries, merged := s.projectKBView(projectDir, kbRoot)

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
			conflicts = append(conflicts, w.rel+": "+err.Error())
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
		return 0, fmt.Errorf("%w: %s", ErrKBExportConflict, strings.Join(conflicts, "; "))
	}

	// Build the index and count from what is on disk now, not from the
	// pre-write snapshot: a note moved to a new name because another file
	// appeared at its planned path is listed together with that file.
	_, final := s.projectKBView(projectDir, kbRoot)
	relByID := make(map[string]string, len(final.links))
	for id, link := range final.links {
		if link.state == kbJSONInSync || link.state == kbJSONWins {
			relByID[id] = link.rel
		}
	}
	return writeKBIndex(kbRoot, final, relByID)
}

// projectKBView snapshots the project's active JSON entries and merges them
// with the Markdown files currently under kbRoot.
func (s *MemoryStore) projectKBView(projectDir, kbRoot string) ([]MemoryEntry, kbMergeResult) {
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
	return jsonEntries, mergeJSONWithKB(jsonEntries, kbEntries)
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
// existing file: the complete temp file is published with publishNoClobber.
func commitKBCreate(root, rel string, data []byte) error {
	full, err := kbTargetWithin(root, rel)
	if err != nil {
		return err
	}
	dir := filepath.Dir(full)
	if err := ensureKBDirWithin(root, dir); err != nil {
		return err
	}
	runKBCommitHook(kbStageCheck, rel)
	tmpName, err := writeKBTemp(dir, filepath.Base(full), data)
	if err != nil {
		return err
	}
	moved := false
	defer func() {
		if !moved {
			_ = os.Remove(tmpName) // our private temp name, never published
		}
	}()
	runKBCommitHook(kbStagePublish, rel)
	moved, err = publishNoClobber(tmpName, full)
	return err
}

// ErrKBNoSafePublish reports that a knowledge base file could not be put in
// place because this file system supports neither hard links nor an atomic
// no-replace rename. Nothing was replaced; previous files are kept (an
// original moved aside stays as a recoverable ".kbprev" file).
var ErrKBNoSafePublish = errors.New("memory: cannot publish knowledge base file without risking an overwrite on this file system")

// Indirections for tests: simulate file systems without hard links, and
// failures while writing the prepared temp file.
var (
	kbLinkFile        = os.Link
	kbRenameNoReplace = renameNoReplace
	kbWriteTemp       = func(f *os.File, data []byte) error {
		if _, err := f.Write(data); err != nil {
			return err
		}
		return f.Sync()
	}
)

// publishNoClobber puts the complete file src at dst in one atomic step that
// fails if dst exists: a hard link (src stays, moved=false) or, where links
// are unsupported, a no-replace rename (src moves, moved=true). Nothing is
// ever written into dst incrementally, so a failure leaves no partial file
// there and there is never anything at dst to clean up by name. Returns
// errKBTargetExists when dst exists, and ErrKBNoSafePublish when neither
// primitive is available.
func publishNoClobber(src, dst string) (moved bool, err error) {
	linkErr := kbLinkFile(src, dst)
	if linkErr == nil {
		return false, nil
	}
	if errors.Is(linkErr, fs.ErrExist) {
		return false, errKBTargetExists
	}
	if _, err := os.Lstat(src); err != nil {
		return false, err
	}
	renameErr := kbRenameNoReplace(src, dst)
	if renameErr == nil {
		return true, nil
	}
	if errors.Is(renameErr, fs.ErrExist) {
		return false, errKBTargetExists
	}
	return false, fmt.Errorf("%w (link: %v; no-replace rename: %v)", ErrKBNoSafePublish, linkErr, renameErr)
}

// commitKBUpdate replaces an existing file only if the file it actually
// replaces still has the bytes seen at plan time (expectHash).
//
// A plain check-then-rename cannot guarantee that: an editor may save between
// the check and the rename, and the rename would silently discard that save.
// Instead the current file is first moved aside (rename is atomic, so the
// file that is moved is exactly the one being replaced, including any save
// that landed before it), and only that moved file is compared:
//
//   - it matches: the new version is linked into the now-free path without
//     clobbering. If an editor created the path again in the meantime, their
//     file stays, our previous version is kept as a conflict copy, and
//     nothing of ours is published (conflict).
//   - it differs: someone saved after our last look. Their file is linked
//     back into place without clobbering; if the path was taken again by a
//     newer save, their earlier file is kept as a visible conflict copy next
//     to it. Nothing of ours is published (conflict).
//
// The moved-aside file is deleted only after a complete replacement is in
// place or after it was linked back / kept as a conflict copy. On any other
// failure — and if the process stops while the file is aside — it stays as a
// recognizable hidden "<.name>.<n>.kbprev" file: LoadMarkdownKB shows it in
// place of a missing original, and the next export restores it
// (recoverKBAsides). No step ever overwrites a file, so every version an
// editor saved through an atomic rename survives, and a conflict is always
// reported. Editors that keep writing through a file descriptor opened
// before the move are not covered by this protocol.
func commitKBUpdate(root, rel string, e MemoryEntry, expectHash string) (string, error) {
	full, err := kbTargetWithin(root, rel)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(full)
	if err := ensureKBDirWithin(root, dir); err != nil {
		return "", err
	}
	runKBCommitHook(kbStageCheck, rel)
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
	tmpName, err := writeKBTemp(dir, filepath.Base(full), data)
	if err != nil {
		return "", err
	}
	tmpMoved := false
	defer func() {
		if !tmpMoved {
			_ = os.Remove(tmpName) // our private temp name, never published
		}
	}()

	runKBCommitHook(kbStagePublish, rel)
	aside, err := reserveKBAsideName(dir, filepath.Base(full))
	if err != nil {
		return "", err
	}
	if err := os.Rename(full, aside); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", errKBTargetChanged // deleted meanwhile: publish nothing
		}
		return "", err
	}
	runKBCommitHook(kbStageAside, rel)

	moved, err := os.ReadFile(aside)
	if err != nil {
		return "", restoreKBAside(aside, full, err)
	}
	if kbFileHash(moved) != expectHash {
		return "", restoreKBAside(aside, full, errKBTargetChanged)
	}
	if tmpMoved, err = publishNoClobber(tmpName, full); err != nil {
		// Nothing of ours was published. Put the previous file back, or, if
		// the path was taken meanwhile, keep it as a conflict copy next to
		// the newer file.
		cause := err
		if errors.Is(err, errKBTargetExists) {
			cause = errKBTargetChanged
		}
		return "", restoreKBAside(aside, full, cause)
	}
	// The complete new version is in place: the moved-aside file (our own
	// previous version, verified above) is no longer needed.
	_ = os.Remove(aside)
	return kbFileHash(data), nil
}

// restoreKBAside puts a moved-aside file back without clobbering. If the
// path was taken again meanwhile, the moved file is kept as a conflict copy
// (or, failing that, stays at its aside name); it is never deleted unless it
// was linked back successfully. cause is returned, annotated with where the
// moved file was kept when it could not go back.
func restoreKBAside(aside, full string, cause error) error {
	moved, err := publishNoClobber(aside, full)
	if err == nil {
		if !moved {
			_ = os.Remove(aside) // the same file is now linked at full
		}
		return cause
	}
	if !errors.Is(err, errKBTargetExists) {
		return fmt.Errorf("%w (previous file kept at %s: %v)", cause, aside, err)
	}
	copyPath, moved, cerr := publishKBConflictCopy(aside, full)
	if cerr != nil {
		return fmt.Errorf("%w (previous file kept at %s: %v)", cause, aside, cerr)
	}
	if !moved {
		_ = os.Remove(aside) // the same file is now linked at copyPath
	}
	return fmt.Errorf("%w (displaced version kept at %s)", cause, filepath.Base(copyPath))
}

// publishKBConflictCopy publishes src next to full as "<name>.conflict-N.md"
// without clobbering anything and returns the path used and whether src was
// moved there (rather than linked).
func publishKBConflictCopy(src, full string) (string, bool, error) {
	stem := strings.TrimSuffix(full, filepath.Ext(full))
	for n := 1; n <= maxKBCreateAttempts; n++ {
		candidate := fmt.Sprintf("%s.conflict-%d.md", stem, n)
		moved, err := publishNoClobber(src, candidate)
		if err == nil {
			return candidate, moved, nil
		}
		if !errors.Is(err, errKBTargetExists) {
			return "", false, err
		}
	}
	return "", false, errors.New("memory: no free conflict copy name")
}

func writeKBTemp(dir, base string, data []byte) (string, error) {
	tmp, err := os.CreateTemp(dir, "."+base+".*.tmp")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	fail := func(err error) (string, error) {
		_ = tmp.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := kbWriteTemp(tmp, data); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	if err := os.Chmod(name, 0o644); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// reserveKBAsideName returns an unused hidden name "<.base>.<n>.kbprev" to
// move the current file to. It never ends in .md, so it is not loaded as a
// separate note, and kbAsideTarget can map it back to its original path.
func reserveKBAsideName(dir, base string) (string, error) {
	f, err := os.CreateTemp(dir, "."+base+".*"+kbAsideSuffix)
	if err != nil {
		return "", err
	}
	name := f.Name()
	_ = f.Close()
	// Free the name for the rename; it is random and hidden, so nothing else
	// claims it in between.
	if err := os.Remove(name); err != nil {
		return "", err
	}
	return name, nil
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

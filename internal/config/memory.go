package config

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/store"
)

const (
	memoryBlockStart  = "<!-- agent-desk:memory:start -->"
	memoryBlockEnd    = "<!-- agent-desk:memory:end -->"
	maxDraftsPerRepo  = 50
	maxIgnoredRecords = 500
)

// MemoryCategory classifies a distilled project memory entry.
type MemoryCategory string

const (
	MemoryCategoryArchitecture MemoryCategory = "architecture"
	MemoryCategoryBuildTest    MemoryCategory = "build"
	MemoryCategoryPitfall      MemoryCategory = "pitfall"
	MemoryCategoryConvention   MemoryCategory = "convention"
)

// MemoryStatus distinguishes active confirmed memories from auto-captured drafts.
type MemoryStatus string

const (
	MemoryStatusActive MemoryStatus = ""
	MemoryStatusDraft  MemoryStatus = "draft"
)

// MemoryScope distinguishes project-scoped memories from global memories.
type MemoryScope string

const (
	MemoryScopeProject MemoryScope = ""
	MemoryScopeGlobal  MemoryScope = "global"
)

// MemoryEntry is a reusable project insight shared across Claude, Codex,
// Antigravity, and discovered CLI sessions.
type MemoryEntry struct {
	ID          string         `json:"id"`
	Project     string         `json:"project,omitempty"` // normalized repo/workspace root (empty for global)
	Scope       MemoryScope    `json:"scope,omitempty"`   // "" (project) or "global"
	Status      MemoryStatus   `json:"status,omitempty"`  // "" (active) or "draft"
	Category    MemoryCategory `json:"category"`
	Title       string         `json:"title"`
	Content     string         `json:"content"`
	Source      string         `json:"source,omitempty"`      // e.g. session title, "manual", "auto:fail-fix"
	Paths       []string       `json:"paths,omitempty"`       // glob patterns like "internal/view/**"
	Tags        []string       `json:"tags,omitempty"`        // search keywords/tags
	Pinned      bool           `json:"pinned,omitempty"`      // L0 core rule injected on every new session
	Hits        int            `json:"hits,omitempty"`        // retrieval/injection hit counter
	Fingerprint string         `json:"fingerprint,omitempty"` // stable dedup key for auto-captured drafts
	UpdatedAt   time.Time      `json:"updatedAt"`
	// KBPath is the slash-separated path, relative to the KB root, of the
	// Markdown file this JSON entry was last exported to (or adopted from).
	KBPath string `json:"kbPath,omitempty"`
	// KBSyncFingerprint is kbSyncFingerprint() of the entry as it was written
	// to (or read from) KBPath at the last sync. It is the common baseline that
	// tells a local JSON edit apart from an external Markdown edit.
	KBSyncFingerprint string `json:"kbSyncFingerprint,omitempty"`
	// KBFileHash is the digest of the exact bytes Agent Desk last wrote to
	// KBPath (empty when the file's author is unknown). Any byte-level change
	// to the file — custom frontmatter, comments, whitespace — no longer
	// matches it, so the file is never treated as "still ours" and rewritten.
	// On entries loaded from Markdown it is the digest of the file as read.
	KBFileHash string `json:"kbFileHash,omitempty"`
	FilePath   string `json:"-"` // non-empty when overlaid from a local Markdown KB file
	// Conflict marks an entry whose JSON copy and Markdown copy were both
	// changed (or cannot be told apart); both copies are listed so neither is lost.
	Conflict bool `json:"-"`
}

// NormalizeMemoryCategory maps a category name or a known alias ("arch",
// "ci", "gotcha", …) to one of the four supported categories. ok is false for
// unknown values; "" is reported as unknown too.
func NormalizeMemoryCategory(s string) (MemoryCategory, bool) {
	cat := normalizeCategory(s)
	return cat, cat != ""
}

// safeMemoryCategory returns a supported category for any stored value, so
// legacy or hand-edited JSON with an unknown category is shown and exported as
// a pitfall instead of being trusted as a directory name.
func safeMemoryCategory(cat MemoryCategory) MemoryCategory {
	if norm, ok := NormalizeMemoryCategory(string(cat)); ok {
		return norm
	}
	return MemoryCategoryPitfall
}

// validateMemoryCategory defaults "" to pitfall, resolves aliases, and
// rejects unknown categories at the storage boundary.
func validateMemoryCategory(cat MemoryCategory) (MemoryCategory, error) {
	if strings.TrimSpace(string(cat)) == "" {
		return MemoryCategoryPitfall, nil
	}
	norm, ok := NormalizeMemoryCategory(string(cat))
	if !ok {
		return "", fmt.Errorf("memory: unknown category %q (want architecture, build, pitfall, or convention)", string(cat))
	}
	return norm, nil
}

// IsDraft reports whether the entry is waiting for user approval.
func (e MemoryEntry) IsDraft() bool { return e.Status == MemoryStatusDraft }

// IsGlobal reports whether the entry applies across all projects.
func (e MemoryEntry) IsGlobal() bool { return e.Scope == MemoryScopeGlobal }

// IsActive reports whether the entry is confirmed and eligible for search/injection.
func (e MemoryEntry) IsActive() bool { return e.Status != MemoryStatusDraft }

// MemoryStore persists structured per-project and global memories in the app
// data folder, overlays Git-tracked Markdown knowledge base files from
// <project>/.agent-desk/kb/ and ~/.agent-desk/kb/, maintains a candidate draft
// inbox with deduplication and ignore memory, and synchronizes active entries
// into AGENTS.md, CLAUDE.md, and .gemini/GEMINI.md.
type MemoryStore struct {
	path        string
	ignoredPath string
	globalKBDir string

	mu      sync.Mutex
	list    []MemoryEntry
	ignored map[string]time.Time
}

// OpenMemories loads saved memories from path; a missing file starts empty.
func OpenMemories(path string) (*MemoryStore, error) {
	s := &MemoryStore{
		path:    path,
		ignored: map[string]time.Time{},
	}
	if path != "" {
		dir := filepath.Dir(path)
		s.ignoredPath = filepath.Join(dir, "memory-ignored.json")
		s.globalKBDir = filepath.Join(dir, "kb")
	}
	if data, err := os.ReadFile(path); err == nil {
		if len(strings.TrimSpace(string(data))) > 0 {
			if err := json.Unmarshal(data, &s.list); err != nil {
				return nil, err
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if s.ignoredPath != "" {
		if raw, err := os.ReadFile(s.ignoredPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
			var ig map[string]time.Time
			if err := json.Unmarshal(raw, &ig); err == nil && ig != nil {
				s.ignored = ig
			}
		}
	}
	return s, nil
}

// MemoryFingerprint builds a deterministic dedup fingerprint from category,
// title, and normalized content.
func MemoryFingerprint(cat MemoryCategory, title, content string) string {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		return strings.Join(strings.Fields(s), " ")
	}
	raw := string(cat) + "\n" + norm(title) + "\n" + norm(content)
	sum := sha1.Sum([]byte(raw))
	return hex.EncodeToString(sum[:8])
}

// ListForProject returns active memories for project (or all active memories
// when project == ""), overlaid with Markdown KB files from
// <project>/.agent-desk/kb/ when project is non-empty. Drafts are excluded.
func (s *MemoryStore) ListForProject(project string) []MemoryEntry {
	if s == nil {
		return nil
	}
	project = strings.TrimSpace(project)
	s.mu.Lock()
	var out []MemoryEntry
	if project == "" {
		for _, m := range s.list {
			if m.IsActive() {
				out = append(out, cloneListedEntry(m))
			}
		}
		s.mu.Unlock()
		sortMemoryEntries(out)
		return out
	}
	norm := filepath.Clean(project)
	for _, m := range s.list {
		if !m.IsActive() || m.IsGlobal() {
			continue
		}
		if m.Project != "" && filepath.Clean(m.Project) == norm {
			out = append(out, cloneListedEntry(m))
		}
	}
	s.mu.Unlock()

	kbEntries := LoadMarkdownKB(projectKBRoot(norm), norm, MemoryScopeProject)
	out = mergeJSONWithKB(out, kbEntries).listed
	sortMemoryEntries(out)
	return out
}

// ListGlobal returns active global memories overlaid with ~/.agent-desk/kb/.
func (s *MemoryStore) ListGlobal() []MemoryEntry {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	var out []MemoryEntry
	for _, m := range s.list {
		if m.IsActive() && m.IsGlobal() {
			out = append(out, cloneListedEntry(m))
		}
	}
	globalDir := s.globalKBDir
	s.mu.Unlock()

	if globalDir != "" {
		kbEntries := LoadMarkdownKB(globalDir, "", MemoryScopeGlobal)
		out = mergeJSONWithKB(out, kbEntries).listed
	}
	sortMemoryEntries(out)
	return out
}

// ListDraftsForProject returns pending candidate drafts for project (or all
// pending drafts when project == ""), newest first.
func (s *MemoryStore) ListDraftsForProject(project string) []MemoryEntry {
	if s == nil {
		return nil
	}
	project = strings.TrimSpace(project)
	var norm string
	if project != "" {
		norm = filepath.Clean(project)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []MemoryEntry
	for _, m := range s.list {
		if !m.IsDraft() {
			continue
		}
		if norm != "" && filepath.Clean(m.Project) != norm {
			continue
		}
		out = append(out, cloneListedEntry(m))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

// DraftCountForProject returns the number of pending candidate drafts for
// project (or total drafts when project == "").
func (s *MemoryStore) DraftCountForProject(project string) int {
	if s == nil {
		return 0
	}
	project = strings.TrimSpace(project)
	var norm string
	if project != "" {
		norm = filepath.Clean(project)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, m := range s.list {
		if !m.IsDraft() {
			continue
		}
		if norm != "" && filepath.Clean(m.Project) != norm {
			continue
		}
		n++
	}
	return n
}

// AddDraft adds an automatically captured pitfall or correction to the
// candidate draft inbox. Returns (entry, true, nil) when added, or
// (existing, false, nil) when skipped due to deduplication or ignore history.
func (s *MemoryStore) AddDraft(entry MemoryEntry) (MemoryEntry, bool, error) {
	if s == nil {
		return MemoryEntry{}, false, nil
	}
	entry.Project = cleanProjectPath(entry.Project)
	entry.Title = strings.TrimSpace(entry.Title)
	entry.Content = strings.TrimSpace(entry.Content)
	if entry.Project == "" || entry.Title == "" || entry.Content == "" {
		return MemoryEntry{}, false, errors.New("memory: project, title, and content are required")
	}
	cat, err := validateMemoryCategory(entry.Category)
	if err != nil {
		return MemoryEntry{}, false, err
	}
	entry.Category = cat
	entry.Status = MemoryStatusDraft
	entry.Scope = MemoryScopeProject
	entry.Paths = normalizeStringSlice(entry.Paths)
	entry.Tags = normalizeStringSlice(entry.Tags)
	if entry.Fingerprint == "" {
		entry.Fingerprint = MemoryFingerprint(entry.Category, entry.Title, entry.Content)
	}
	entry.UpdatedAt = time.Now().UTC()

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ignored := s.ignored[entry.Fingerprint]; ignored {
		return MemoryEntry{}, false, nil
	}
	titleKey := strings.ToLower(entry.Title)
	for _, existing := range s.list {
		if existing.IsGlobal() || filepath.Clean(existing.Project) != entry.Project {
			continue
		}
		if existing.Fingerprint != "" {
			// Fingerprinted entries dedupe only on a replay of the same
			// fingerprint: detectors reuse one title for different failures.
			if existing.Fingerprint == entry.Fingerprint {
				return cloneMemoryEntry(existing), false, nil
			}
			continue
		}
		// Legacy entries saved before fingerprints existed: fall back to the
		// title, or to the fingerprint derived from their content.
		if strings.ToLower(strings.TrimSpace(existing.Title)) == titleKey ||
			MemoryFingerprint(existing.Category, existing.Title, existing.Content) == entry.Fingerprint {
			return cloneMemoryEntry(existing), false, nil
		}
	}
	if entry.ID == "" {
		entry.ID = fmt.Sprintf("draft-%d", time.Now().UnixNano())
	}
	s.list = append([]MemoryEntry{entry}, s.list...)
	s.trimProjectDraftsLocked(entry.Project)
	if err := s.saveLocked(); err != nil {
		return MemoryEntry{}, false, err
	}
	return cloneMemoryEntry(entry), true, nil
}

func (s *MemoryStore) trimProjectDraftsLocked(project string) {
	count := 0
	keep := s.list[:0]
	for _, m := range s.list {
		if m.IsDraft() && !m.IsGlobal() && filepath.Clean(m.Project) == project {
			count++
			if count > maxDraftsPerRepo {
				continue
			}
		}
		keep = append(keep, m)
	}
	s.list = keep
}

// ApproveDraft promotes a candidate draft to an active memory entry.
func (s *MemoryStore) ApproveDraft(id string) (MemoryEntry, error) {
	if s == nil {
		return MemoryEntry{}, errors.New("memory store unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := slices.IndexFunc(s.list, func(x MemoryEntry) bool { return x.ID == id })
	if idx < 0 {
		return MemoryEntry{}, errors.New("draft not found")
	}
	s.list[idx].Status = MemoryStatusActive
	s.list[idx].UpdatedAt = time.Now().UTC()
	if err := s.saveLocked(); err != nil {
		return MemoryEntry{}, err
	}
	return cloneMemoryEntry(s.list[idx]), nil
}

// DismissDraft deletes a candidate draft and optionally remembers its
// fingerprint so the same pattern is never suggested again.
func (s *MemoryStore) DismissDraft(id string, rememberIgnore bool) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := slices.IndexFunc(s.list, func(x MemoryEntry) bool { return x.ID == id })
	if idx < 0 {
		return nil
	}
	fp := s.list[idx].Fingerprint
	if fp == "" {
		fp = MemoryFingerprint(s.list[idx].Category, s.list[idx].Title, s.list[idx].Content)
	}
	prevList := s.list
	prevIgnored := s.ignored
	if rememberIgnore && fp != "" {
		// Persist the ignore record first: if the draft were removed from the
		// main file while the ignore record failed to save, the same pattern
		// would silently come back as a new draft later.
		next := make(map[string]time.Time, len(prevIgnored)+1)
		for k, v := range prevIgnored {
			next[k] = v
		}
		next[fp] = time.Now().UTC()
		s.ignored = next
		s.pruneIgnoredLocked()
		if err := s.saveIgnoredLocked(); err != nil {
			s.ignored = prevIgnored
			return fmt.Errorf("memory: save ignore list: %w", err)
		}
	}
	s.list = slices.Delete(slices.Clone(prevList), idx, idx+1)
	if err := s.saveLocked(); err != nil {
		// Keep the draft visible so the user can retry; the ignore record (if
		// written) is idempotent and also hides the draft after a restart.
		s.list = prevList
		return fmt.Errorf("memory: save memories: %w", err)
	}
	return nil
}

// Upsert saves or updates a memory entry.
//
// Knowledge-base link fields (KBPath, KBSyncFingerprint, KBFileHash) are owned
// by the store: for an existing JSON entry they are always kept from the
// stored copy. The only exception is an edit of a Markdown-backed entry
// (ID "kb:<rel>"), where the caller passes the KBFileHash/KBSyncFingerprint of
// the file version it opened, so a teammate's later change to that file is
// detected as a conflict instead of being overwritten on the next export.
//
// The dedup Fingerprint of an existing entry is kept when the caller passes
// none, so editing/approving an auto-captured draft keeps its detection
// identity separate from the editable text.
func (s *MemoryStore) Upsert(entry MemoryEntry) (MemoryEntry, error) {
	if entry.Scope == MemoryScopeGlobal {
		entry.Project = ""
	} else {
		entry.Scope = MemoryScopeProject
		entry.Project = cleanProjectPath(entry.Project)
	}
	entry.Title = strings.TrimSpace(entry.Title)
	entry.Content = strings.TrimSpace(entry.Content)
	if (entry.Scope != MemoryScopeGlobal && entry.Project == "") || entry.Title == "" || entry.Content == "" {
		return MemoryEntry{}, errors.New("memory: project, title, and content are required")
	}
	cat, err := validateMemoryCategory(entry.Category)
	if err != nil {
		return MemoryEntry{}, err
	}
	entry.Category = cat
	entry.Paths = normalizeStringSlice(entry.Paths)
	entry.Tags = normalizeStringSlice(entry.Tags)
	entry.UpdatedAt = time.Now().UTC()
	entry.FilePath = ""
	entry.Conflict = false

	s.mu.Lock()
	defer s.mu.Unlock()
	fromKB := strings.HasPrefix(entry.ID, "kb:")
	if fromKB {
		rel, ok := cleanKBRelPath(strings.TrimPrefix(entry.ID, "kb:"))
		entry.ID = ""
		if ok {
			// Reuse the JSON entry already linked to this file, if any, so one
			// file never has two JSON owners competing on export.
			if i := s.linkedEntryIndexLocked(entry, rel); i >= 0 {
				entry.ID = s.list[i].ID
			}
			entry.KBPath = rel // baseline fields come from the opened version
		} else {
			entry.KBPath, entry.KBSyncFingerprint, entry.KBFileHash = "", "", ""
		}
	}
	if entry.ID == "" {
		entry.ID = fmt.Sprintf("mem-%d", time.Now().UnixNano())
	}
	idx := slices.IndexFunc(s.list, func(x MemoryEntry) bool { return x.ID == entry.ID })
	if idx >= 0 {
		prev := s.list[idx]
		if entry.Hits == 0 {
			entry.Hits = prev.Hits
		}
		if entry.Fingerprint == "" {
			entry.Fingerprint = prev.Fingerprint
		}
		if !fromKB {
			entry.KBPath = prev.KBPath
			entry.KBSyncFingerprint = prev.KBSyncFingerprint
			entry.KBFileHash = prev.KBFileHash
		}
	} else if !fromKB {
		entry.KBPath, entry.KBSyncFingerprint, entry.KBFileHash = "", "", ""
	}
	if entry.Fingerprint == "" {
		entry.Fingerprint = MemoryFingerprint(entry.Category, entry.Title, entry.Content)
	}
	if idx >= 0 {
		next := slices.Clone(s.list)
		next[idx] = entry
		prevList := s.list
		s.list = next
		if err := s.saveLocked(); err != nil {
			s.list = prevList
			return MemoryEntry{}, err
		}
		return cloneMemoryEntry(entry), nil
	}
	prevList := s.list
	s.list = append([]MemoryEntry{entry}, s.list...)
	if err := s.saveLocked(); err != nil {
		s.list = prevList
		return MemoryEntry{}, err
	}
	return cloneMemoryEntry(entry), nil
}

// Delete removes a memory entry by ID.
func (s *MemoryStore) Delete(id string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := slices.DeleteFunc(slices.Clone(s.list), func(x MemoryEntry) bool { return x.ID == id })
	if len(next) == len(s.list) {
		return nil
	}
	s.list = next
	return s.saveLocked()
}

// RecordHits increments the hit counter for the given entry IDs.
func (s *MemoryStore) RecordHits(ids []string) {
	if s == nil || len(ids) == 0 {
		return
	}
	set := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id != "" && !strings.HasPrefix(id, "kb:") {
			set[id] = struct{}{}
		}
	}
	if len(set) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for i := range s.list {
		if _, ok := set[s.list[i].ID]; ok {
			s.list[i].Hits++
			changed = true
		}
	}
	if changed {
		_ = s.saveLocked()
	}
}

func (s *MemoryStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.list, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(s.path, append(data, '\n'))
}

func (s *MemoryStore) saveIgnoredLocked() error {
	if s.ignoredPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.ignoredPath), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.ignored, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(s.ignoredPath, append(data, '\n'))
}

func (s *MemoryStore) pruneIgnoredLocked() {
	if len(s.ignored) <= maxIgnoredRecords {
		return
	}
	type pair struct {
		k string
		t time.Time
	}
	pairs := make([]pair, 0, len(s.ignored))
	for k, t := range s.ignored {
		pairs = append(pairs, pair{k, t})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].t.After(pairs[j].t) })
	next := make(map[string]time.Time, maxIgnoredRecords)
	for _, p := range pairs[:maxIgnoredRecords] {
		next[p.k] = p.t
	}
	s.ignored = next
}

// MemorySyncTargets lists the standard rule file relative paths for Codex,
// Claude Code, and Antigravity CLI.
var MemorySyncTargets = []string{
	"AGENTS.md",
	"CLAUDE.md",
	filepath.Join(".gemini", "GEMINI.md"),
}

// SyncProjectRules writes the project's active shared memories into each
// selected relative rule file inside projectDir using a delimited managed
// section so all hand-written user rules outside the markers remain untouched.
func (s *MemoryStore) SyncProjectRules(projectDir string, relPaths []string) (int, error) {
	projectDir = cleanProjectPath(projectDir)
	if projectDir == "" {
		return 0, errors.New("memory: project directory is required")
	}
	entries := s.ListForProject(projectDir)
	block := renderMemoryBlock(entries)
	written := 0
	for _, rel := range relPaths {
		rel = filepath.Clean(strings.TrimSpace(rel))
		if rel == "" || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			continue
		}
		full := filepath.Join(projectDir, rel)
		existing := ""
		if raw, err := os.ReadFile(full); err == nil {
			existing = string(raw)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return written, err
		}
		updated := upsertMemoryBlock(existing, block)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return written, err
		}
		if err := store.WriteFileAtomic(full, []byte(updated)); err != nil {
			return written, err
		}
		written++
	}
	return written, nil
}

func renderMemoryBlock(entries []MemoryEntry) string {
	var b strings.Builder
	b.WriteString(memoryBlockStart + "\n")
	b.WriteString("## Shared Project Memory (synced by agent-desk)\n")
	if len(entries) == 0 {
		b.WriteString("\n_No shared memories yet._\n")
	} else {
		for _, m := range entries {
			prefix := ""
			if m.Pinned {
				prefix = "[CORE] "
			}
			scopeHint := ""
			if len(m.Paths) > 0 {
				scopeHint = " (`" + strings.Join(m.Paths, "`, `") + "`)"
			}
			fmt.Fprintf(&b, "\n- **%s[%s] %s**%s: %s\n", prefix, m.Category, m.Title, scopeHint, strings.ReplaceAll(m.Content, "\n", " "))
		}
	}
	b.WriteString("\n" + memoryBlockEnd)
	return b.String()
}

func upsertMemoryBlock(existing, block string) string {
	startIdx := strings.Index(existing, memoryBlockStart)
	endIdx := strings.Index(existing, memoryBlockEnd)
	if startIdx >= 0 && endIdx > startIdx {
		before := existing[:startIdx]
		after := existing[endIdx+len(memoryBlockEnd):]
		out := before + block + after
		if !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		return out
	}
	trimmed := strings.TrimRight(existing, "\n")
	if trimmed == "" {
		return block + "\n"
	}
	return trimmed + "\n\n" + block + "\n"
}

func cleanProjectPath(project string) string {
	project = strings.TrimSpace(project)
	if project == "" {
		return ""
	}
	cleaned := filepath.Clean(project)
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func cloneMemoryEntry(m MemoryEntry) MemoryEntry {
	m.Paths = slices.Clone(m.Paths)
	m.Tags = slices.Clone(m.Tags)
	return m
}

// cloneListedEntry clones a stored entry for callers outside the store and
// presents unknown legacy categories as a supported one. The stored JSON keeps
// the original value until the entry is edited.
func cloneListedEntry(m MemoryEntry) MemoryEntry {
	out := cloneMemoryEntry(m)
	out.Category = safeMemoryCategory(out.Category)
	return out
}

func normalizeStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, s)
	}
	return out
}

func sortMemoryEntries(entries []MemoryEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Pinned != entries[j].Pinned {
			return entries[i].Pinned
		}
		if !entries[i].UpdatedAt.Equal(entries[j].UpdatedAt) {
			return entries[i].UpdatedAt.After(entries[j].UpdatedAt)
		}
		return entries[i].Title < entries[j].Title
	})
}

func mergeKBOverlay(primary, overlay []MemoryEntry) []MemoryEntry {
	if len(overlay) == 0 {
		return primary
	}
	seenTitle := make(map[string]struct{}, len(primary))
	seenFP := make(map[string]struct{}, len(primary))
	for _, e := range primary {
		seenTitle[strings.ToLower(strings.TrimSpace(e.Title))] = struct{}{}
		if e.Fingerprint != "" {
			seenFP[e.Fingerprint] = struct{}{}
		}
	}
	out := append([]MemoryEntry(nil), primary...)
	for _, kb := range overlay {
		tKey := strings.ToLower(strings.TrimSpace(kb.Title))
		if _, ok := seenTitle[tKey]; ok {
			continue
		}
		if kb.Fingerprint != "" {
			if _, ok := seenFP[kb.Fingerprint]; ok {
				continue
			}
		}
		seenTitle[tKey] = struct{}{}
		if kb.Fingerprint != "" {
			seenFP[kb.Fingerprint] = struct{}{}
		}
		out = append(out, kb)
	}
	return out
}

package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/store"
)

const (
	memoryBlockStart = "<!-- agent-desk:memory:start -->"
	memoryBlockEnd   = "<!-- agent-desk:memory:end -->"
)

// MemoryCategory classifies a distilled project memory entry.
type MemoryCategory string

const (
	MemoryCategoryArchitecture MemoryCategory = "architecture"
	MemoryCategoryBuildTest    MemoryCategory = "build"
	MemoryCategoryPitfall      MemoryCategory = "pitfall"
	MemoryCategoryConvention   MemoryCategory = "convention"
)

// MemoryEntry is a reusable project insight shared across Claude, Codex, and
// Antigravity sessions.
type MemoryEntry struct {
	ID        string         `json:"id"`
	Project   string         `json:"project"` // normalized repo/workspace root
	Category  MemoryCategory `json:"category"`
	Title     string         `json:"title"`
	Content   string         `json:"content"`
	Source    string         `json:"source,omitempty"` // e.g. session title or "manual"
	UpdatedAt time.Time      `json:"updatedAt"`
}

// MemoryStore persists structured per-project memories in the app data folder
// and synchronizes them into AGENTS.md, CLAUDE.md, and .gemini/GEMINI.md via
// a non-destructive delimited block.
type MemoryStore struct {
	path string
	mu   sync.Mutex
	list []MemoryEntry
}

// OpenMemories loads saved memories from path; a missing file starts empty.
func OpenMemories(path string) (*MemoryStore, error) {
	s := &MemoryStore{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(data, &s.list); err != nil {
		return nil, err
	}
	return s, nil
}

// ListForProject returns memories for project (or all memories when project == "").
func (s *MemoryStore) ListForProject(project string) []MemoryEntry {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(project) == "" {
		return slices.Clone(s.list)
	}
	norm := filepath.Clean(project)
	var out []MemoryEntry
	for _, m := range s.list {
		if filepath.Clean(m.Project) == norm {
			out = append(out, m)
		}
	}
	return out
}

// Upsert saves or updates a memory entry.
func (s *MemoryStore) Upsert(entry MemoryEntry) (MemoryEntry, error) {
	entry.Project = filepath.Clean(strings.TrimSpace(entry.Project))
	entry.Title = strings.TrimSpace(entry.Title)
	entry.Content = strings.TrimSpace(entry.Content)
	if entry.Project == "" || entry.Project == "." || entry.Title == "" || entry.Content == "" {
		return MemoryEntry{}, errors.New("memory: project, title, and content are required")
	}
	if entry.Category == "" {
		entry.Category = MemoryCategoryPitfall
	}
	entry.UpdatedAt = time.Now().UTC()

	s.mu.Lock()
	defer s.mu.Unlock()
	if entry.ID == "" {
		entry.ID = fmt.Sprintf("mem-%d", time.Now().UnixNano())
	}
	idx := slices.IndexFunc(s.list, func(x MemoryEntry) bool { return x.ID == entry.ID })
	if idx >= 0 {
		s.list[idx] = entry
	} else {
		s.list = append([]MemoryEntry{entry}, s.list...)
	}
	if err := s.saveLocked(); err != nil {
		return MemoryEntry{}, err
	}
	return entry, nil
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

// MemorySyncTargets lists the standard rule file relative paths for Codex,
// Claude Code, and Antigravity CLI.
var MemorySyncTargets = []string{
	"AGENTS.md",
	"CLAUDE.md",
	filepath.Join(".gemini", "GEMINI.md"),
}

// SyncProjectRules writes the project's shared memories into each selected
// relative rule file inside projectDir using a delimited managed section so
// all hand-written user rules outside the markers remain untouched.
func (s *MemoryStore) SyncProjectRules(projectDir string, relPaths []string) (int, error) {
	projectDir = filepath.Clean(strings.TrimSpace(projectDir))
	if projectDir == "" || projectDir == "." {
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
			fmt.Fprintf(&b, "\n- **[%s] %s**: %s\n", m.Category, m.Title, strings.ReplaceAll(m.Content, "\n", " "))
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

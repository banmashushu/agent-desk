package dossier

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/store"
	"agent-desk/internal/todos"
)

// ErrCorruptStore is returned when an existing dossier.json or plan.json on
// disk cannot be parsed; the store refuses to overwrite it.
var ErrCorruptStore = errors.New("dossier: persisted JSON is unreadable; refusing to overwrite")

// ErrInvalidID is returned when a dossier, artifact, or source ID contains
// unsafe characters or path traversal segments.
var ErrInvalidID = errors.New("dossier: invalid identifier")

var safeIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,95}$`)

// WriteArtifactRequest specifies a new versioned artifact to store in a dossier.
type WriteArtifactRequest struct {
	Kind              ArtifactKind
	Title             string
	Summary           string
	Content           string
	MimeType          string
	ProducedByStep    string
	SupersedePrevious bool
}

// Store persists TaskDossiers, ExecutionPlans, source dumps, and versioned
// artifacts under ~/.agent-desk/dossiers/<dossier-id>/. When rootDir is empty
// it operates purely in memory.
type Store struct {
	rootDir string
	now     func() time.Time

	mu        sync.Mutex
	dossiers  map[string]TaskDossier
	plans     map[string]ExecutionPlan
	artifacts map[string]map[string]string // dossierID -> relPath -> content (memory mode)
	sources   map[string]map[string]string // dossierID -> relPath -> content (memory mode)
}

// Open creates a disk-backed dossier store rooted at rootDir.
func Open(rootDir string) *Store {
	return &Store{
		rootDir:   strings.TrimSpace(rootDir),
		now:       time.Now,
		dossiers:  map[string]TaskDossier{},
		plans:     map[string]ExecutionPlan{},
		artifacts: map[string]map[string]string{},
		sources:   map[string]map[string]string{},
	}
}

// NewMemoryStore creates an in-memory dossier store suitable for tests.
func NewMemoryStore() *Store {
	return Open("")
}

func (s *Store) nowTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func validateID(id string) error {
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, "..") || !safeIDRE.MatchString(id) {
		return fmt.Errorf("%w: %q", ErrInvalidID, id)
	}
	return nil
}

func newID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s-%s", prefix, hex.EncodeToString(b[:]))
}

func (s *Store) dossierDir(id string) string {
	return filepath.Join(s.rootDir, id)
}

func (s *Store) dossierFile(id string) string {
	return filepath.Join(s.rootDir, id, "dossier.json")
}

func (s *Store) planFile(id string) string {
	return filepath.Join(s.rootDir, id, "plan.json")
}

// Get loads a TaskDossier by ID. Returns (zero, false, nil) if it does not exist.
func (s *Store) Get(id string) (TaskDossier, bool, error) {
	if s == nil {
		return TaskDossier{}, false, nil
	}
	if err := validateID(id); err != nil {
		return TaskDossier{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getLocked(id)
}

func (s *Store) getLocked(id string) (TaskDossier, bool, error) {
	if d, ok := s.dossiers[id]; ok {
		return d.Clone(), true, nil
	}
	if s.rootDir == "" {
		return TaskDossier{}, false, nil
	}
	raw, err := os.ReadFile(s.dossierFile(id))
	if errors.Is(err, os.ErrNotExist) {
		return TaskDossier{}, false, nil
	}
	if err != nil {
		return TaskDossier{}, false, fmt.Errorf("dossier: read %s: %w", id, err)
	}
	var d TaskDossier
	if err := json.Unmarshal(raw, &d); err != nil {
		return TaskDossier{}, false, fmt.Errorf("%w: %v", ErrCorruptStore, err)
	}
	if d.ID == "" {
		d.ID = id
	}
	s.dossiers[id] = d.Clone()
	return d.Clone(), true, nil
}

// EnsureForTodo loads the dossier linked to item.DossierID or lazily creates
// and persists a seeded dossier from item.
func (s *Store) EnsureForTodo(item todos.Item) (TaskDossier, error) {
	if s == nil {
		return SeedFromTodo(item, time.Now()), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if id := strings.TrimSpace(item.DossierID); id != "" {
		if err := validateID(id); err == nil {
			d, ok, err := s.getLocked(id)
			if err != nil {
				return TaskDossier{}, err
			}
			if ok {
				return d, nil
			}
		}
	}

	now := s.nowTime()
	d := SeedFromTodo(item, now)
	if id := strings.TrimSpace(item.DossierID); id != "" && validateID(id) == nil {
		d.ID = id
	} else {
		d.ID = newID("dos")
	}
	if err := s.saveLocked(&d); err != nil {
		return TaskDossier{}, err
	}
	// If the todo already carried a raw snippet, persist it to sources/ as well
	// so raw evidence is inspectable uniformly.
	if raw := strings.TrimSpace(item.Source.RawSnippet); raw != "" && len(d.Sources) > 0 {
		if rel, err := s.writeSourceRawLocked(d.ID, d.Sources[0].ID, raw); err == nil {
			d.Sources[0].RawArtifactPath = rel
			_ = s.saveLocked(&d)
		}
	}
	return d.Clone(), nil
}

// Save atomically persists d, incrementing Version and updating UpdatedAt.
func (s *Store) Save(d TaskDossier) (TaskDossier, error) {
	if s == nil {
		return d, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if strings.TrimSpace(d.ID) == "" {
		d.ID = newID("dos")
	}
	if err := validateID(d.ID); err != nil {
		return TaskDossier{}, err
	}
	// Refuse to overwrite a corrupt file on disk.
	if s.rootDir != "" {
		if _, exists := s.dossiers[d.ID]; !exists {
			if _, _, err := s.getLocked(d.ID); err != nil {
				return TaskDossier{}, err
			}
		}
	}
	if err := s.saveLocked(&d); err != nil {
		return TaskDossier{}, err
	}
	return d.Clone(), nil
}

func (s *Store) saveLocked(d *TaskDossier) error {
	now := s.nowTime()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	d.UpdatedAt = now
	if existing, ok := s.dossiers[d.ID]; ok {
		d.Version = existing.Version + 1
	} else if d.Version <= 0 {
		d.Version = 1
	}

	if s.rootDir != "" {
		raw, err := json.MarshalIndent(d, "", "  ")
		if err != nil {
			return fmt.Errorf("dossier: encode %s: %w", d.ID, err)
		}
		raw = append(raw, '\n')
		if err := store.WriteFileAtomic(s.dossierFile(d.ID), raw); err != nil {
			return err
		}
	}
	s.dossiers[d.ID] = d.Clone()
	return nil
}

// WriteArtifact persists a versioned deliverable file under artifacts/ and
// updates the dossier's Artifacts index atomically.
func (s *Store) WriteArtifact(dossierID string, req WriteArtifactRequest) (ArtifactRef, error) {
	if s == nil {
		return ArtifactRef{}, errors.New("dossier: store is nil")
	}
	if err := validateID(dossierID); err != nil {
		return ArtifactRef{}, err
	}
	if req.Kind == "" {
		return ArtifactRef{}, errors.New("dossier: artifact kind is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	d, ok, err := s.getLocked(dossierID)
	if err != nil {
		return ArtifactRef{}, err
	}
	if !ok {
		return ArtifactRef{}, fmt.Errorf("dossier: %s not found", dossierID)
	}

	rev := 1
	var prevID string
	for _, a := range d.Artifacts {
		if a.Kind == req.Kind {
			if a.Revision >= rev {
				rev = a.Revision + 1
			}
		}
	}
	if req.SupersedePrevious {
		if latest, found := d.LatestArtifact(req.Kind); found {
			prevID = latest.ID
		}
	}

	ext := ".md"
	mime := strings.TrimSpace(req.MimeType)
	switch mime {
	case "application/json":
		ext = ".json"
	case "text/x-diff":
		ext = ".diff"
	case "":
		mime = "text/markdown"
	}
	relPath := filepath.ToSlash(filepath.Join("artifacts", fmt.Sprintf("%s.v%d%s", req.Kind, rev, ext)))
	if s.rootDir != "" {
		full := filepath.Join(s.dossierDir(dossierID), filepath.FromSlash(relPath))
		if err := store.WriteFileAtomic(full, []byte(req.Content)); err != nil {
			return ArtifactRef{}, err
		}
	} else {
		if s.artifacts[dossierID] == nil {
			s.artifacts[dossierID] = map[string]string{}
		}
		s.artifacts[dossierID][relPath] = req.Content
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = fmt.Sprintf("%s v%d", req.Kind, rev)
	}
	summary := strings.TrimSpace(req.Summary)
	if summary == "" {
		summary = firstNonEmptySummary(req.Content, 240)
	}
	ref := ArtifactRef{
		ID:             newID("art"),
		Kind:           req.Kind,
		Title:          title,
		Summary:        summary,
		Path:           relPath,
		MimeType:       mime,
		ProducedByStep: strings.TrimSpace(req.ProducedByStep),
		Revision:       rev,
		SupersedesID:   prevID,
		CreatedAt:      s.nowTime(),
	}
	d.Artifacts = append(d.Artifacts, ref)
	if err := s.saveLocked(&d); err != nil {
		return ArtifactRef{}, err
	}
	return ref, nil
}

// ReadArtifact reads the content of a stored artifact by ID.
func (s *Store) ReadArtifact(dossierID, artifactID string) (string, ArtifactRef, error) {
	if s == nil {
		return "", ArtifactRef{}, errors.New("dossier: store is nil")
	}
	if err := validateID(dossierID); err != nil {
		return "", ArtifactRef{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	d, ok, err := s.getLocked(dossierID)
	if err != nil {
		return "", ArtifactRef{}, err
	}
	if !ok {
		return "", ArtifactRef{}, fmt.Errorf("dossier: %s not found", dossierID)
	}
	var target ArtifactRef
	found := false
	for _, a := range d.Artifacts {
		if a.ID == artifactID {
			target = a
			found = true
			break
		}
	}
	if !found {
		return "", ArtifactRef{}, fmt.Errorf("dossier: artifact %s not found", artifactID)
	}
	content, err := s.readRelativeLocked(dossierID, target.Path, s.artifacts)
	return content, target, err
}

// WriteSourceRaw persists full raw source text under sources/ and returns its
// relative path inside the dossier directory.
func (s *Store) WriteSourceRaw(dossierID, sourceID, content string) (string, error) {
	if s == nil {
		return "", errors.New("dossier: store is nil")
	}
	if err := validateID(dossierID); err != nil {
		return "", err
	}
	if err := validateID(sourceID); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeSourceRawLocked(dossierID, sourceID, content)
}

func (s *Store) writeSourceRawLocked(dossierID, sourceID, content string) (string, error) {
	relPath := filepath.ToSlash(filepath.Join("sources", sourceID+".md"))
	if s.rootDir != "" {
		full := filepath.Join(s.dossierDir(dossierID), filepath.FromSlash(relPath))
		if err := store.WriteFileAtomic(full, []byte(content)); err != nil {
			return "", err
		}
	} else {
		if s.sources[dossierID] == nil {
			s.sources[dossierID] = map[string]string{}
		}
		s.sources[dossierID][relPath] = content
	}
	return relPath, nil
}

// ReadSourceRaw reads a raw source text file referenced by SourceRef.RawArtifactPath.
func (s *Store) ReadSourceRaw(dossierID, relPath string) (string, error) {
	if s == nil {
		return "", errors.New("dossier: store is nil")
	}
	if err := validateID(dossierID); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readRelativeLocked(dossierID, relPath, s.sources)
}

func (s *Store) readRelativeLocked(dossierID, relPath string, mem map[string]map[string]string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(strings.TrimSpace(relPath)))
	if clean == "." || clean == "" || filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return "", fmt.Errorf("%w: %q", ErrInvalidID, relPath)
	}
	if s.rootDir == "" {
		if m := mem[dossierID]; m != nil {
			if v, ok := m[filepath.ToSlash(clean)]; ok {
				return v, nil
			}
		}
		return "", os.ErrNotExist
	}
	full := filepath.Join(s.dossierDir(dossierID), clean)
	raw, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// SavePlan persists an ExecutionPlan beside its dossier.
func (s *Store) SavePlan(plan ExecutionPlan) (ExecutionPlan, error) {
	if s == nil {
		return plan, nil
	}
	if err := validateID(plan.DossierID); err != nil {
		return ExecutionPlan{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.nowTime()
	if strings.TrimSpace(plan.ID) == "" {
		plan.ID = newID("plan")
	}
	if plan.CreatedAt.IsZero() {
		plan.CreatedAt = now
	}
	plan.UpdatedAt = now
	if plan.Revision <= 0 {
		plan.Revision = 1
	}
	if plan.Status == "" {
		plan.Status = PlanProposed
	}

	if s.rootDir != "" {
		raw, err := json.MarshalIndent(plan, "", "  ")
		if err != nil {
			return ExecutionPlan{}, fmt.Errorf("dossier: encode plan %s: %w", plan.DossierID, err)
		}
		raw = append(raw, '\n')
		if err := store.WriteFileAtomic(s.planFile(plan.DossierID), raw); err != nil {
			return ExecutionPlan{}, err
		}
	}
	s.plans[plan.DossierID] = plan.Clone()
	return plan.Clone(), nil
}

// LoadPlan loads the persisted ExecutionPlan for dossierID.
func (s *Store) LoadPlan(dossierID string) (ExecutionPlan, bool, error) {
	if s == nil {
		return ExecutionPlan{}, false, nil
	}
	if err := validateID(dossierID); err != nil {
		return ExecutionPlan{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if p, ok := s.plans[dossierID]; ok {
		return p.Clone(), true, nil
	}
	if s.rootDir == "" {
		return ExecutionPlan{}, false, nil
	}
	raw, err := os.ReadFile(s.planFile(dossierID))
	if errors.Is(err, os.ErrNotExist) {
		return ExecutionPlan{}, false, nil
	}
	if err != nil {
		return ExecutionPlan{}, false, fmt.Errorf("dossier: read plan %s: %w", dossierID, err)
	}
	var p ExecutionPlan
	if err := json.Unmarshal(raw, &p); err != nil {
		return ExecutionPlan{}, false, fmt.Errorf("%w: %v", ErrCorruptStore, err)
	}
	s.plans[dossierID] = p.Clone()
	return p.Clone(), true, nil
}

// Delete removes a dossier directory and its in-memory state.
func (s *Store) Delete(id string) error {
	if s == nil {
		return nil
	}
	if err := validateID(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.dossiers, id)
	delete(s.plans, id)
	delete(s.artifacts, id)
	delete(s.sources, id)
	if s.rootDir != "" {
		if err := os.RemoveAll(s.dossierDir(id)); err != nil {
			return err
		}
	}
	return nil
}

func firstNonEmptySummary(text string, maxRunes int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(strings.TrimLeft(line, "#*- "))
		if t != "" {
			lines = append(lines, t)
		}
		if len(lines) >= 2 {
			break
		}
	}
	joined := strings.Join(lines, " ")
	runes := []rune(joined)
	if maxRunes > 0 && len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "..."
	}
	return joined
}

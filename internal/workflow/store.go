package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"agent-desk/internal/store"
)

const (
	runStoreVersion = 1
	maxStoredRuns   = 100
)

// RunStore persists workflow execution history to ~/.agent-desk/workflow-runs.json.
type RunStore struct {
	path string
	mu   sync.Mutex
	runs []RunRecord
}

// OpenRunStore loads persisted workflow runs from path; a missing file starts empty.
func OpenRunStore(path string) (*RunStore, error) {
	s := &RunStore{path: path}
	if path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("workflow: read %s: %w", path, err)
	}
	var f struct {
		Runs []RunRecord `json:"runs"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return s, fmt.Errorf("workflow: decode %s: %w", path, err)
	}
	for _, r := range f.Runs {
		s.runs = append(s.runs, r.Clone())
	}
	if len(s.runs) > maxStoredRuns {
		s.runs = s.runs[:maxStoredRuns]
	}
	return s, nil
}

// Save upserts rec (newest first) and persists atomically to disk.
func (s *RunStore) Save(rec RunRecord) error {
	if s == nil {
		return nil
	}
	snap := rec.Clone()
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := slices.IndexFunc(s.runs, func(r RunRecord) bool { return r.ID == snap.ID })
	if idx >= 0 {
		s.runs[idx] = snap
	} else {
		s.runs = append([]RunRecord{snap}, s.runs...)
		if len(s.runs) > maxStoredRuns {
			s.runs = s.runs[:maxStoredRuns]
		}
	}
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	payload := struct {
		Version int         `json:"version"`
		Runs    []RunRecord `json:"runs"`
	}{Version: runStoreVersion, Runs: s.runs}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(s.path, append(raw, '\n'))
}

// Get returns the persisted run with id, if found.
func (s *RunStore) Get(id string) (RunRecord, bool) {
	if s == nil {
		return RunRecord{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.runs {
		if r.ID == id {
			return r.Clone(), true
		}
	}
	return RunRecord{}, false
}

// List returns cloned snapshots of recent runs (newest first).
func (s *RunStore) List(limit int) []RunRecord {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.runs)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]RunRecord, n)
	for i := range n {
		out[i] = s.runs[i].Clone()
	}
	return out
}

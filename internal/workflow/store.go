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
	"time"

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
	changed := false
	now := time.Now().UTC()
	for _, r := range f.Runs {
		rec := r.Clone()
		if !rec.Status.Terminal() {
			rec.Status = RunStopped
			if rec.FinishedAt.IsZero() {
				rec.FinishedAt = now
			}
			for _, st := range rec.Nodes {
				if st != nil && (st.Status == NodeRunning || st.Status == NodeWaitingGate) {
					st.Status = NodeSkipped
					if st.FinishedAt.IsZero() {
						st.FinishedAt = now
					}
				}
			}
			changed = true
		}
		s.runs = append(s.runs, rec)
	}
	if len(s.runs) > maxStoredRuns {
		s.runs = s.runs[:maxStoredRuns]
		changed = true
	}
	if changed {
		_ = s.persistLocked(s.runs)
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

	var next []RunRecord
	idx := slices.IndexFunc(s.runs, func(r RunRecord) bool { return r.ID == snap.ID })
	if idx >= 0 {
		next = slices.Clone(s.runs)
		next[idx] = snap
	} else {
		next = make([]RunRecord, 0, min(len(s.runs)+1, maxStoredRuns))
		next = append(next, snap)
		next = append(next, s.runs...)
		if len(next) > maxStoredRuns {
			next = next[:maxStoredRuns]
		}
	}
	if err := s.persistLocked(next); err != nil {
		return err
	}
	s.runs = next
	return nil
}

// Delete removes the persisted run with id and flushes to disk.
func (s *RunStore) Delete(id string) error {
	if s == nil || id == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := slices.IndexFunc(s.runs, func(r RunRecord) bool { return r.ID == id })
	if idx < 0 {
		return nil
	}
	next := make([]RunRecord, 0, len(s.runs)-1)
	next = append(next, s.runs[:idx]...)
	next = append(next, s.runs[idx+1:]...)
	if err := s.persistLocked(next); err != nil {
		return err
	}
	s.runs = next
	return nil
}

// ClearTerminal removes all completed, failed, or stopped runs from history
// while preserving any non-terminal runs, returning how many were removed.
func (s *RunStore) ClearTerminal() (int, error) {
	removed, err := s.ClearTerminalRecords()
	return len(removed), err
}

// ClearTerminalRecords removes all terminal runs from history while preserving
// any non-terminal runs, returning snapshots of the removed runs.
func (s *RunStore) ClearTerminalRecords() ([]RunRecord, error) {
	return s.ClearTerminalRecordsExcept(nil)
}

// ClearTerminalRecordsExcept removes all terminal runs from history except IDs
// present in skip (e.g. runs actively being restarted), returning snapshots of
// the removed runs.
func (s *RunStore) ClearTerminalRecordsExcept(skip map[string]bool) ([]RunRecord, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]RunRecord, 0, len(s.runs))
	var removed []RunRecord
	for _, r := range s.runs {
		if r.Status.Terminal() && !skip[r.ID] {
			removed = append(removed, r.Clone())
			continue
		}
		kept = append(kept, r)
	}
	if len(removed) == 0 {
		return nil, nil
	}
	if err := s.persistLocked(kept); err != nil {
		return nil, err
	}
	s.runs = kept
	return removed, nil
}

func (s *RunStore) persistLocked(runs []RunRecord) error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	payload := struct {
		Version int         `json:"version"`
		Runs    []RunRecord `json:"runs"`
	}{Version: runStoreVersion, Runs: runs}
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

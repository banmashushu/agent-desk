// Package tasks persists Kanban engineering tasks with dependency tracking and
// automatic downstream unlocking when prerequisite tasks complete.
package tasks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent-desk/internal/agent"
)

// Status represents a Kanban column on the Agent Task Board.
type Status string

const (
	StatusTodo       Status = "todo"
	StatusInProgress Status = "in_progress"
	StatusReview     Status = "review"
	StatusDone       Status = "done"
)

// Task is one work item tracked on the Kanban board.
type Task struct {
	ID            string         `json:"id"`
	Title         string         `json:"title"`
	Description   string         `json:"description,omitempty"`
	ProjectDir    string         `json:"projectDir,omitempty"`
	Provider      agent.Provider `json:"provider,omitempty"`
	WorkflowID    string         `json:"workflowId,omitempty"`
	WorkflowRunID string         `json:"workflowRunId,omitempty"`
	IssueNumber   int            `json:"issueNumber,omitempty"`
	Worktree      bool           `json:"worktree"`
	Status        Status         `json:"status"`
	SessionID     string         `json:"sessionId,omitempty"`
	DependsOn     []string       `json:"dependsOn,omitempty"`
	AutoStart     bool           `json:"autoStart,omitempty"`
	CreatedAt     time.Time      `json:"createdAt"`
	UpdatedAt     time.Time      `json:"updatedAt"`
}

// Store persists Kanban tasks with thread-safe atomic writes.
type Store struct {
	mu    sync.Mutex
	path  string
	tasks []Task
}

// NewMemoryStore creates an in-memory task store.
func NewMemoryStore() *Store {
	return &Store{}
}

// Open loads or initializes ~/.agent-desk/tasks.json.
func Open(path string) (*Store, error) {
	st := &Store{path: path}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return nil, err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return st, nil
	}
	if err := json.Unmarshal(raw, &st.tasks); err != nil {
		return nil, err
	}
	return st, nil
}

// List returns a copy of all tasks.
func (s *Store) List() []Task {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tasks)
}

// ByID finds a task by ID.
func (s *Store) ByID(id string) (Task, bool) {
	for _, t := range s.List() {
		if t.ID == id {
			return t, true
		}
	}
	return Task{}, false
}

var taskIDSeq atomic.Uint64

// Save creates or updates a task and writes it to disk.
func (s *Store) Save(t Task) (Task, error) {
	if strings.TrimSpace(t.Title) == "" {
		return Task{}, fmt.Errorf("task title is required")
	}
	now := time.Now()
	if t.ID == "" {
		t.ID = fmt.Sprintf("task-%d-%d", now.UnixNano(), taskIDSeq.Add(1))
	}
	if t.Status == "" {
		t.Status = StatusTodo
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = now

	s.mu.Lock()
	defer s.mu.Unlock()
	replaced := false
	for i := range s.tasks {
		if s.tasks[i].ID == t.ID {
			s.tasks[i] = t
			replaced = true
			break
		}
	}
	if !replaced {
		s.tasks = append(s.tasks, t)
	}
	return t, s.saveLocked()
}

// Delete removes a task and cleans dangling dependency references.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks = slices.DeleteFunc(s.tasks, func(t Task) bool { return t.ID == id })
	for i := range s.tasks {
		s.tasks[i].DependsOn = slices.DeleteFunc(s.tasks[i].DependsOn, func(dep string) bool { return dep == id })
	}
	return s.saveLocked()
}

// BlockedCount returns how many prerequisite tasks of t are not yet StatusDone.
func (s *Store) BlockedCount(t Task) int {
	if len(t.DependsOn) == 0 {
		return 0
	}
	byID := map[string]Status{}
	for _, item := range s.List() {
		byID[item.ID] = item.Status
	}
	blocked := 0
	for _, dep := range t.DependsOn {
		if st, ok := byID[dep]; ok && st != StatusDone {
			blocked++
		}
	}
	return blocked
}

// SetStatus transitions task id to status and returns any StatusTodo tasks with
// AutoStart enabled whose prerequisites are now completely satisfied.
func (s *Store) SetStatus(id string, status Status) ([]Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	for i := range s.tasks {
		if s.tasks[i].ID == id {
			if s.tasks[i].Status == status {
				return nil, nil
			}
			s.tasks[i].Status = status
			s.tasks[i].UpdatedAt = time.Now()
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("unknown task %q", id)
	}
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	if status != StatusDone {
		return nil, nil
	}
	byID := map[string]Status{}
	for _, t := range s.tasks {
		byID[t.ID] = t.Status
	}
	var unblocked []Task
	for _, t := range s.tasks {
		if t.Status != StatusTodo || !t.AutoStart || len(t.DependsOn) == 0 {
			continue
		}
		if !slices.Contains(t.DependsOn, id) {
			continue
		}
		ready := true
		for _, dep := range t.DependsOn {
			if st, ok := byID[dep]; ok && st != StatusDone {
				ready = false
				break
			}
		}
		if ready {
			unblocked = append(unblocked, t)
		}
	}
	return unblocked, nil
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s.tasks, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

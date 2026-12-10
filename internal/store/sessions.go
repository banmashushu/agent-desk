package store

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"agent-desk/internal/agent"
)

const indexVersion = 1

// validID keeps session IDs usable as file names, with no way out of the
// sessions directory.
var validID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// SessionMeta is what the session list shows and what resuming needs.
type SessionMeta struct {
	ID       string
	Title    string
	Provider agent.Provider
	Model    string
	// ProviderID is the agent's own ID for the session, to resume it with.
	ProviderID string
	// ForkFrom is the provider session ID this session should fork from on
	// its first turn, cleared once it receives its own ProviderID.
	ForkFrom string
	// HistorySkipped is how many of an imported session's oldest items its
	// first import left out: later syncs count the history from there.
	HistorySkipped int
	Cwd            string
	// ParentID is the session that created this one, if an agent did.
	ParentID string
	// WorkflowRunID and WorkflowNodeID identify the workflow run & node that
	// spawned this internal worker session, so the UI can hide it from the
	// main session list and surface its progress/approvals on the run itself.
	WorkflowRunID  string `json:"workflowRunId,omitempty"`
	WorkflowNodeID string `json:"workflowNodeId,omitempty"`
	// ModelChoice is the model the user chose, "" for the agent's default;
	// Model is what the agent reported it runs.
	ModelChoice string
	// Effort is the reasoning effort chosen, "" for the default.
	Effort string
	// ServiceTier is the speed tier chosen ("priority"/"fast" or "default"), "" for server default.
	ServiceTier string
	// Permission is how freely the session's agent works.
	Permission agent.Permission
	// PlanMode tracks whether orthogonal read-only planning mode is active.
	PlanMode bool
	// Reporting is set while a child still owes its parent its result.
	Reporting bool
	// PendingReportsJSON persists a child's completed delegated reports until
	// the parent durably records them (compact JSON string so SessionMeta stays comparable).
	PendingReportsJSON string `json:"pendingReportsJson,omitempty"`
	// ContextPending is set on a new session until its first real message
	// (not a control command such as "/compact") went with the project's
	// knowledge in front of it.
	ContextPending bool `json:"contextPending,omitempty"`
	// Worktree, Branch and Base are the session's own git worktree, its
	// branch, and the commit it was cut from; Repo is the checkout it was
	// cut from, to make it again.
	Worktree, Branch, Base, Repo string
	// EnvText holds optional newline-separated KEY=VALUE project environment
	// variables for this session (kept as a string so SessionMeta stays comparable).
	EnvText string `json:"envText,omitempty"`
	// Archived sessions are put away: kept, but not run or listed.
	Archived bool
	// Pinned keeps a session at the top of its project group in the sidebar.
	Pinned bool `json:"pinned,omitempty"`
	// StepsJSON persists the session's latest live task checklist across restarts
	// (stored as compact JSON string so SessionMeta remains comparable).
	StepsJSON string `json:"stepsJson,omitempty"`
	// Usage is what the session used so far.
	Usage     agent.Usage
	Status    agent.Status
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Sessions keeps the session index and each session's log under one
// directory: sessions.json, and sessions/<id>.jsonl.
type Sessions struct {
	dir string

	// writing makes writes one at a time; mu guards metas, the index as
	// last written.
	writing sync.Mutex
	mu      sync.Mutex
	metas   map[string]SessionMeta
	// resendMu makes changes to the waiting messages (resend.go) one at a
	// time.
	resendMu sync.Mutex
}

// OpenSessions reads the index in dir. A missing index is an empty one; an
// unreadable one is moved aside, so a bad file never blocks starting.
func OpenSessions(dir string) (*Sessions, error) {
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), dirPerm); err != nil {
		return nil, fmt.Errorf("store: make %s: %w", dir, err)
	}
	// Transcripts hold what agents printed: keep the directory private even
	// when something else made it first.
	for _, d := range []string{dir, filepath.Join(dir, "sessions")} {
		if err := os.Chmod(d, dirPerm); err != nil {
			return nil, fmt.Errorf("store: make %s private: %w", d, err)
		}
	}
	s := &Sessions{dir: dir, metas: map[string]SessionMeta{}}
	metas, err := readIndex(s.indexPath())
	if err != nil {
		return nil, err
	}
	for _, m := range metas {
		if validID.MatchString(m.ID) {
			s.metas[m.ID] = m
		}
	}
	return s, nil
}

// List returns the sessions, most recently updated first.
func (s *Sessions) List() []SessionMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SessionMeta, 0, len(s.metas))
	for _, m := range s.metas {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b SessionMeta) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// Put adds or replaces a session in the index and writes the index.
func (s *Sessions) Put(m SessionMeta) error { return s.PutAll([]SessionMeta{m}) }

// PutAll adds or replaces sessions in the index and writes the index once:
// all of them are kept, or none. Readers wait only for the index in memory,
// never for the disk.
func (s *Sessions) PutAll(ms []SessionMeta) error {
	for _, m := range ms {
		if !validID.MatchString(m.ID) {
			return fmt.Errorf("store: bad session ID %q", m.ID)
		}
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	s.mu.Lock()
	next := make(map[string]SessionMeta, len(s.metas)+len(ms))
	for id, old := range s.metas {
		next[id] = old
	}
	s.mu.Unlock()
	for _, m := range ms {
		next[m.ID] = m
	}
	if err := writeIndex(s.indexPath(), next); err != nil {
		return err
	}
	s.mu.Lock()
	s.metas = next
	s.mu.Unlock()
	return nil
}

// Delete removes sessions from the index and deletes their transcript logs.
func (s *Sessions) Delete(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		if !validID.MatchString(id) {
			return fmt.Errorf("store: bad session ID %q", id)
		}
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	s.mu.Lock()
	next := make(map[string]SessionMeta, len(s.metas))
	for id, old := range s.metas {
		next[id] = old
	}
	s.mu.Unlock()
	for _, id := range ids {
		delete(next, id)
	}
	if err := writeIndex(s.indexPath(), next); err != nil {
		return err
	}
	s.mu.Lock()
	s.metas = next
	s.mu.Unlock()
	for _, id := range ids {
		if path, err := s.logPath(id); err == nil {
			_ = os.Remove(path)
		}
		_ = s.DropResends(id)
	}
	return nil
}

func (s *Sessions) indexPath() string { return filepath.Join(s.dir, "sessions.json") }

func (s *Sessions) logPath(id string) (string, error) {
	if !validID.MatchString(id) {
		return "", fmt.Errorf("store: bad session ID %q", id)
	}
	return filepath.Join(s.dir, "sessions", id+".jsonl"), nil
}

type indexFile struct {
	Version  int         `json:"version"`
	Sessions []indexMeta `json:"sessions"`
}

type indexMeta struct {
	ID                 string    `json:"id"`
	Title              string    `json:"title"`
	Provider           string    `json:"provider"`
	Model              string    `json:"model,omitempty"`
	ProviderID         string    `json:"providerId,omitempty"`
	ForkFrom           string    `json:"forkFrom,omitempty"`
	Skipped            int       `json:"historySkipped,omitempty"`
	Cwd                string    `json:"cwd"`
	ParentID           string    `json:"parentId,omitempty"`
	WorkflowRunID      string    `json:"workflowRunId,omitempty"`
	WorkflowNodeID     string    `json:"workflowNodeId,omitempty"`
	Choice             string    `json:"modelChoice,omitempty"`
	Effort             string    `json:"effort,omitempty"`
	ServiceTier        string    `json:"serviceTier,omitempty"`
	Restricted         bool      `json:"restricted,omitempty"` // before permissions: ask
	Permission         string    `json:"permission,omitempty"`
	PlanMode           bool      `json:"planMode,omitempty"`
	Reporting          bool      `json:"reporting,omitempty"`
	PendingReportsJSON string    `json:"pendingReportsJson,omitempty"`
	ContextPending     bool      `json:"contextPending,omitempty"`
	Worktree           string    `json:"worktree,omitempty"`
	Branch             string    `json:"branch,omitempty"`
	Base               string    `json:"base,omitempty"`
	Repo               string    `json:"repo,omitempty"`
	EnvText            string    `json:"envText,omitempty"`
	Archived           bool      `json:"archived,omitempty"`
	Pinned             bool      `json:"pinned,omitempty"`
	StepsJSON          string    `json:"stepsJson,omitempty"`
	Status             string    `json:"status"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
	Usage              *usage    `json:"usage,omitempty"`
}

// usage is a session's usage as the index keeps it.
type usage struct {
	Input            int64  `json:"input"`
	Cached           int64  `json:"cached"`
	Output           int64  `json:"output"`
	WorkMS           int64  `json:"workMs"`
	ContextUsed      int64  `json:"contextUsed,omitempty"`
	ContextWindow    int64  `json:"contextWindow,omitempty"`
	StreamOutput     int64  `json:"streamOutput,omitempty"`
	StreamDurationMS int64  `json:"streamDurationMs,omitempty"`
	Daily            string `json:"daily,omitempty"`
}

func writeUsage(u agent.Usage) *usage {
	if u == (agent.Usage{}) {
		return nil
	}
	return &usage{
		Input: u.Input, Cached: u.Cached, Output: u.Output, WorkMS: u.Work.Milliseconds(),
		ContextUsed: u.ContextUsed, ContextWindow: u.ContextWindow,
		StreamOutput: u.StreamOutput, StreamDurationMS: u.StreamDuration.Milliseconds(),
		Daily: u.Daily,
	}
}

func readUsage(u *usage) agent.Usage {
	if u == nil {
		return agent.Usage{}
	}
	return agent.Usage{
		Input: u.Input, Cached: u.Cached, Output: u.Output, Work: time.Duration(u.WorkMS) * time.Millisecond,
		ContextUsed: u.ContextUsed, ContextWindow: u.ContextWindow,
		StreamOutput: u.StreamOutput, StreamDuration: time.Duration(u.StreamDurationMS) * time.Millisecond,
		Daily: u.Daily,
	}
}

func readIndex(path string) ([]SessionMeta, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: read %s: %w", path, err)
	}
	var f indexFile
	if err := json.Unmarshal(data, &f); err != nil {
		aside := fmt.Sprintf("%s.corrupt-%d", path, time.Now().UnixNano())
		if rerr := os.Rename(path, aside); rerr != nil {
			return nil, fmt.Errorf("store: %s is unreadable (%v) and could not be moved aside: %w", path, err, rerr)
		}
		return nil, nil
	}
	if f.Version > indexVersion {
		return nil, fmt.Errorf("store: %s is from a newer agent-desk (version %d)", path, f.Version)
	}
	out := make([]SessionMeta, 0, len(f.Sessions))
	for _, m := range f.Sessions {
		out = append(out, SessionMeta{
			ID: m.ID, Title: m.Title, Provider: agent.Provider(m.Provider), Model: m.Model,
			ProviderID: m.ProviderID, ForkFrom: m.ForkFrom, HistorySkipped: m.Skipped, Cwd: m.Cwd, ParentID: m.ParentID,
			WorkflowRunID: m.WorkflowRunID, WorkflowNodeID: m.WorkflowNodeID,
			ModelChoice: m.Choice, Effort: m.Effort, ServiceTier: m.ServiceTier,
			Permission: readPermission(m), PlanMode: m.PlanMode, Reporting: m.Reporting, PendingReportsJSON: m.PendingReportsJSON, ContextPending: m.ContextPending, Worktree: m.Worktree, Branch: m.Branch, Base: m.Base,
			Repo: m.Repo, EnvText: m.EnvText, Archived: m.Archived, Pinned: m.Pinned, StepsJSON: m.StepsJSON,
			Status: parseStatus(m.Status), Usage: readUsage(m.Usage),
			CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
		})
	}
	return out, nil
}

func writeIndex(path string, metas map[string]SessionMeta) error {
	f := indexFile{Version: indexVersion, Sessions: make([]indexMeta, 0, len(metas))}
	for _, m := range metas {
		f.Sessions = append(f.Sessions, indexMeta{
			ID: m.ID, Title: m.Title, Provider: string(m.Provider), Model: m.Model,
			ProviderID: m.ProviderID, ForkFrom: m.ForkFrom, Skipped: m.HistorySkipped, Cwd: m.Cwd, ParentID: m.ParentID,
			WorkflowRunID: m.WorkflowRunID, WorkflowNodeID: m.WorkflowNodeID,
			Choice: m.ModelChoice, Effort: m.Effort, ServiceTier: m.ServiceTier,
			Permission: string(m.Permission), PlanMode: m.PlanMode, Restricted: m.Permission == agent.PermissionAsk || m.Permission == agent.PermissionPlan,
			Reporting: m.Reporting, PendingReportsJSON: m.PendingReportsJSON, ContextPending: m.ContextPending, Worktree: m.Worktree, Branch: m.Branch, Base: m.Base,
			Repo: m.Repo, EnvText: m.EnvText, Archived: m.Archived, Pinned: m.Pinned, StepsJSON: m.StepsJSON,
			Status: statusName(m.Status), Usage: writeUsage(m.Usage),
			CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
		})
	}
	slices.SortFunc(f.Sessions, func(a, b indexMeta) int { return cmp.Compare(a.ID, b.ID) })
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("store: encode session index: %w", err)
	}
	return WriteFileAtomic(path, data)
}

// readPermission is a stored session's permission; one stored before
// permissions said only whether it asked before every change.
func readPermission(m indexMeta) agent.Permission {
	if p := agent.Permission(m.Permission); p.Valid() {
		return p
	}
	if m.Restricted {
		return agent.PermissionAsk
	}
	return ""
}

var statusNames = map[agent.Status]string{
	agent.StatusIdle:        "idle",
	agent.StatusWorking:     "working",
	agent.StatusWaiting:     "waiting",
	agent.StatusDone:        "done",
	agent.StatusFailed:      "failed",
	agent.StatusInterrupted: "interrupted",
}

func statusName(s agent.Status) string {
	if name, ok := statusNames[s]; ok {
		return name
	}
	return "idle"
}

func parseStatus(name string) agent.Status {
	for s, n := range statusNames {
		if n == name {
			return s
		}
	}
	return agent.StatusIdle
}

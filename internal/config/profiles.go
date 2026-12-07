package config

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

// AgentProfile defines a reusable specialized agent persona (e.g. Code Reviewer,
// Test Verifier, Root-Cause Analyst) with engine, permission mode, and prompt.
type AgentProfile struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Description  string           `json:"description,omitempty"`
	Provider     agent.Provider   `json:"provider"`
	Model        string           `json:"model,omitempty"`
	Permission   agent.Permission `json:"permission"`
	Instructions string           `json:"instructions,omitempty"`
	Builtin      bool             `json:"builtin,omitempty"`
}

// Squad groups a read-only Lead profile with specialized execution/review
// member profiles to deliver features end-to-end.
type Squad struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Description      string   `json:"description,omitempty"`
	LeadProfileID    string   `json:"leadProfileId"`
	MemberProfileIDs []string `json:"memberProfileIds"`
	Directive        string   `json:"directive,omitempty"`
	Worktree         bool     `json:"worktree"`
	Builtin          bool     `json:"builtin,omitempty"`
}

type profilesFile struct {
	Profiles []AgentProfile `json:"profiles"`
	Squads   []Squad        `json:"squads"`
}

// ProfilesStore manages persisted AgentProfiles and Squads with built-in defaults.
type ProfilesStore struct {
	mu       sync.Mutex
	path     string
	corrupt  bool
	profiles []AgentProfile
	squads   []Squad
}

func defaultProfiles() []AgentProfile {
	return []AgentProfile{
		{
			ID:           "profile:reviewer",
			Name:         "Code Reviewer",
			Description:  "Reviews changes for correctness, edge cases, concurrency bugs, and missing tests.",
			Provider:     agent.Claude,
			Permission:   agent.PermissionPlan,
			Instructions: "You are a strict Code Reviewer. Stay read-only. Inspect git diffs and affected files, prioritize high-severity correctness, race conditions, security, and test-coverage gaps, and cite exact file:line locations.",
			Builtin:      true,
		},
		{
			ID:           "profile:tester",
			Name:         "Test Verifier",
			Description:  "Writes missing unit/integration tests, runs verification suites, and confirms fixes work.",
			Provider:     agent.Codex,
			Permission:   agent.PermissionEdit,
			Instructions: "You are a Test Verification Specialist. Add concise, high-signal regression tests covering edge cases, run the full relevant test suite with race detection, and report exact commands and results.",
			Builtin:      true,
		},
		{
			ID:           "profile:analyst",
			Name:         "Root-Cause Analyst",
			Description:  "Traces failures from symptoms down to exact root causes in code and logs.",
			Provider:     agent.Claude,
			Permission:   agent.PermissionPlan,
			Instructions: "You are a Root-Cause Analyst. Stay read-only. Trace the failure systematically from symptom to exact code line, separate confirmed facts from hypotheses, and propose the smallest safe fix.",
			Builtin:      true,
		},
	}
}

func defaultSquads() []Squad {
	return []Squad{
		{
			ID:               "squad:feature-delivery",
			Name:             "Feature Delivery Squad",
			Description:      "From design to implementation and review — orchestrated across specialized agents.",
			LeadProfileID:    "profile:reviewer",
			MemberProfileIDs: []string{"profile:tester", "profile:analyst"},
			Directive:        "Confirm the plan first, implement cleanly in an isolated worktree, verify with tests, and pass final code review before delivery.",
			Worktree:         true,
			Builtin:          true,
		},
	}
}

// NewMemoryProfilesStore creates an in-memory store pre-seeded with built-in defaults.
func NewMemoryProfilesStore() *ProfilesStore {
	return &ProfilesStore{
		profiles: defaultProfiles(),
		squads:   defaultSquads(),
	}
}

// OpenProfiles loads or initializes ~/.agent-desk/profiles.json with built-in defaults.
func OpenProfiles(path string) (*ProfilesStore, error) {
	st := &ProfilesStore{
		path:     path,
		profiles: defaultProfiles(),
		squads:   defaultSquads(),
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return st, err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return st, nil
	}
	var data profilesFile
	if err := json.Unmarshal(raw, &data); err != nil {
		st.corrupt = true
		return st, err
	}
	if len(data.Profiles) > 0 {
		st.profiles = data.Profiles
	}
	if len(data.Squads) > 0 {
		st.squads = data.Squads
	}
	return st, nil
}

// Profiles returns a snapshot copy of all profiles.
func (s *ProfilesStore) Profiles() []AgentProfile {
	if s == nil {
		return defaultProfiles()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.profiles)
}

// ProfileByID looks up one profile by ID.
func (s *ProfilesStore) ProfileByID(id string) (AgentProfile, bool) {
	for _, p := range s.Profiles() {
		if p.ID == id {
			return p, true
		}
	}
	return AgentProfile{}, false
}

var profileIDSeq atomic.Uint64

// SaveProfile inserts or updates a profile and persists to disk.
func (s *ProfilesStore) SaveProfile(p AgentProfile) (AgentProfile, error) {
	if strings.TrimSpace(p.Name) == "" {
		return AgentProfile{}, fmt.Errorf("profile name is required")
	}
	if p.ID == "" {
		p.ID = fmt.Sprintf("profile:%d-%d", time.Now().UnixNano(), profileIDSeq.Add(1))
	}
	if p.Permission == "" {
		p.Permission = agent.PermissionAsk
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	replaced := false
	for i := range s.profiles {
		if s.profiles[i].ID == p.ID {
			s.profiles[i] = p
			replaced = true
			break
		}
	}
	if !replaced {
		s.profiles = append(s.profiles, p)
	}
	return p, s.saveLocked()
}

// DeleteProfile removes a non-builtin profile by ID.
func (s *ProfilesStore) DeleteProfile(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.profiles = slices.DeleteFunc(s.profiles, func(p AgentProfile) bool {
		return p.ID == id && !p.Builtin
	})
	return s.saveLocked()
}

// Squads returns a snapshot copy of all squads.
func (s *ProfilesStore) Squads() []Squad {
	if s == nil {
		return defaultSquads()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.squads)
}

// SaveSquad inserts or updates a squad and persists to disk.
func (s *ProfilesStore) SaveSquad(sq Squad) (Squad, error) {
	if strings.TrimSpace(sq.Name) == "" {
		return Squad{}, fmt.Errorf("squad name is required")
	}
	if sq.ID == "" {
		sq.ID = fmt.Sprintf("squad:%d-%d", time.Now().UnixNano(), profileIDSeq.Add(1))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	replaced := false
	for i := range s.squads {
		if s.squads[i].ID == sq.ID {
			s.squads[i] = sq
			replaced = true
			break
		}
	}
	if !replaced {
		s.squads = append(s.squads, sq)
	}
	return sq, s.saveLocked()
}

// DeleteSquad removes a non-builtin squad by ID.
func (s *ProfilesStore) DeleteSquad(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.squads = slices.DeleteFunc(s.squads, func(sq Squad) bool {
		return sq.ID == id && !sq.Builtin
	})
	return s.saveLocked()
}

func (s *ProfilesStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if s.corrupt {
		return fmt.Errorf("refusing to overwrite corrupt profiles file %s; repair or remove it first", s.path)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(profilesFile{
		Profiles: s.profiles,
		Squads:   s.squads,
	}, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

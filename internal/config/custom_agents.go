package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

// CustomAgent is a user-added or overridden external AI coding agent CLI
// persisted in ~/.agent-desk/agents.json.
type CustomAgent struct {
	ID        agent.Provider `json:"id"`
	Name      string         `json:"name"`
	Binary    string         `json:"binary"`
	Protocol  agent.Protocol `json:"protocol"`
	Args      []string       `json:"args,omitempty"`
	AccentHex string         `json:"accentHex,omitempty"`
	Enabled   bool           `json:"enabled"`
	// PermissionArgs are, for a CLI protocol agent, the arguments that hold
	// it to each permission it can work in; with none it runs only as Auto
	// (see agent.ProviderInfo.PermissionArgs).
	PermissionArgs map[agent.Permission][]string `json:"permissionArgs,omitempty"`
}

// ErrCustomCodexProtocol refuses a custom agent set to speak Codex's
// app-server protocol: only the built-in Codex agent is driven that way, so
// such an agent would otherwise be run as a plain prompt CLI.
var ErrCustomCodexProtocol = errors.New("config: the codex app-server protocol is only for the built-in Codex agent; choose acp, claude, cli or auto")

type customAgentsFile struct {
	Version  int              `json:"version"`
	Disabled []agent.Provider `json:"disabled,omitempty"`
	Agents   []CustomAgent    `json:"agents,omitempty"`
}

// CustomAgentsStore persists user-configured custom AI agents and enable/disable
// preferences for auto-discovered agents.
type CustomAgentsStore struct {
	path string

	mu   sync.Mutex
	data customAgentsFile
}

// OpenCustomAgents loads ~/.agent-desk/agents.json; a missing file starts empty.
func OpenCustomAgents(path string) (*CustomAgentsStore, error) {
	s := &CustomAgentsStore{path: path, data: customAgentsFile{Version: 1}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("config: read custom agents %s: %w", path, err)
	}
	var read customAgentsFile
	if err := json.Unmarshal(raw, &read); err != nil {
		return s, fmt.Errorf("config: custom agents %s unreadable: %w", path, err)
	}
	if read.Version == 0 {
		read.Version = 1
	}
	s.data = read
	return s, nil
}

// List returns a snapshot of all user-defined custom agents.
func (s *CustomAgentsStore) List() []CustomAgent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]CustomAgent, len(s.data.Agents))
	for i, a := range s.data.Agents {
		a.Args = slices.Clone(a.Args)
		a.PermissionArgs = clonePermissionArgs(a.PermissionArgs)
		out[i] = a
	}
	return out
}

// IsDisabled reports whether provider p was explicitly disabled by the user.
func (s *CustomAgentsStore) IsDisabled(p agent.Provider) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.data.Disabled, p)
}

// SetEnabled enables or disables provider p (works for both auto-discovered
// and user-added custom agents).
func (s *CustomAgentsStore) SetEnabled(p agent.Provider, enabled bool) error {
	if !p.Valid() {
		return fmt.Errorf("config: invalid provider id %q", p)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneLocked()
	// Update disabled list for auto-discovered agents.
	idx := slices.Index(next.Disabled, p)
	if enabled && idx >= 0 {
		next.Disabled = slices.Delete(next.Disabled, idx, idx+1)
	} else if !enabled && idx < 0 {
		next.Disabled = append(next.Disabled, p)
	}
	// Also keep custom agent entry in sync if present.
	for i := range next.Agents {
		if next.Agents[i].ID == p {
			next.Agents[i].Enabled = enabled
		}
	}
	return s.commitLocked(next)
}

// Upsert validates and saves a user-defined custom agent.
func (s *CustomAgentsStore) Upsert(a CustomAgent) error {
	a.ID = agent.Provider(strings.ToLower(strings.TrimSpace(string(a.ID))))
	a.Name = strings.TrimSpace(a.Name)
	a.Binary = strings.TrimSpace(a.Binary)
	if !a.ID.Valid() || a.ID.BuiltIn() {
		return fmt.Errorf("config: invalid custom agent id %q", a.ID)
	}
	if a.Binary == "" {
		return errors.New("config: custom agent binary cannot be empty")
	}
	if a.Protocol == "" {
		a.Protocol = agent.ProtocolAuto
	}
	if !a.Protocol.Valid() {
		return fmt.Errorf("config: invalid protocol %q", a.Protocol)
	}
	if a.Protocol == agent.ProtocolCodex {
		return ErrCustomCodexProtocol
	}
	for p := range a.PermissionArgs {
		if !p.Valid() {
			return fmt.Errorf("config: invalid permission %q in permissionArgs", p)
		}
	}
	a.PermissionArgs = clonePermissionArgs(a.PermissionArgs)
	if a.Name == "" {
		a.Name = agent.ProviderDisplayName(a.ID)
	}
	a.Args = slices.Clone(a.Args)

	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneLocked()
	updated := false
	for i := range next.Agents {
		if next.Agents[i].ID == a.ID {
			next.Agents[i] = a
			updated = true
			break
		}
	}
	if !updated {
		next.Agents = append(next.Agents, a)
	}
	if a.Enabled {
		if idx := slices.Index(next.Disabled, a.ID); idx >= 0 {
			next.Disabled = slices.Delete(next.Disabled, idx, idx+1)
		}
	}
	return s.commitLocked(next)
}

// Delete removes a user-defined custom agent by ID.
func (s *CustomAgentsStore) Delete(id agent.Provider) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneLocked()
	filtered := next.Agents[:0]
	for _, a := range next.Agents {
		if a.ID != id {
			filtered = append(filtered, a)
		}
	}
	next.Agents = filtered
	if idx := slices.Index(next.Disabled, id); idx >= 0 {
		next.Disabled = slices.Delete(next.Disabled, idx, idx+1)
	}
	return s.commitLocked(next)
}

func (s *CustomAgentsStore) cloneLocked() customAgentsFile {
	out := customAgentsFile{
		Version:  1,
		Disabled: slices.Clone(s.data.Disabled),
		Agents:   make([]CustomAgent, len(s.data.Agents)),
	}
	for i, a := range s.data.Agents {
		a.Args = slices.Clone(a.Args)
		out.Agents[i] = a
	}
	return out
}

func (s *CustomAgentsStore) commitLocked(next customAgentsFile) error {
	raw, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return fmt.Errorf("config: encode custom agents: %w", err)
	}
	if err := store.WriteFileAtomic(s.path, raw); err != nil {
		return fmt.Errorf("config: save custom agents: %w", err)
	}
	s.data = next
	return nil
}

func clonePermissionArgs(in map[agent.Permission][]string) map[agent.Permission][]string {
	if in == nil {
		return nil
	}
	out := make(map[agent.Permission][]string, len(in))
	for p, args := range in {
		out[p] = slices.Clone(args)
	}
	return out
}

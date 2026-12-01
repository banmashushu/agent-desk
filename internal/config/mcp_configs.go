package config

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"agent-desk/internal/agent"
)

// MCPServerEntry describes one configured MCP server entry across Claude Code,
// Codex CLI, or Antigravity CLI.
type MCPServerEntry struct {
	Name    string            `json:"name"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	URL     string            `json:"url,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// MCPStore reads, writes, and syncs MCP server definitions across the three
// engines' native config files while preserving all unrelated config keys.
type MCPStore struct {
	ClaudePath      string
	CodexPath       string
	AntigravityPath string
	// AntigravityLegacyPath is the file older Antigravity builds used. Its
	// servers are listed and can be deleted, but writes go to
	// AntigravityPath, the documented location.
	AntigravityLegacyPath string
}

// DefaultMCPStore points at the standard user-level config paths for Claude
// Code (~/.claude.json), Codex CLI (~/.codex/config.toml), and Antigravity
// (~/.gemini/config/mcp_config.json, per https://antigravity.google/docs/mcp;
// ~/.gemini/antigravity/mcp_config.json is still read for older installs).
func DefaultMCPStore(home string) MCPStore {
	return MCPStore{
		ClaudePath:            filepath.Join(home, ".claude.json"),
		CodexPath:             filepath.Join(home, ".codex", "config.toml"),
		AntigravityPath:       filepath.Join(home, ".gemini", "config", "mcp_config.json"),
		AntigravityLegacyPath: filepath.Join(home, ".gemini", "antigravity", "mcp_config.json"),
	}
}

// PathFor returns the config file path for provider p.
func (s MCPStore) PathFor(p agent.Provider) string {
	switch p {
	case agent.Claude:
		return s.ClaudePath
	case agent.Codex:
		return s.CodexPath
	case agent.Antigravity:
		return s.AntigravityPath
	default:
		return ""
	}
}

// LoadAll returns the configured MCP servers keyed by provider.
func (s MCPStore) LoadAll() map[agent.Provider][]MCPServerEntry {
	out := map[agent.Provider][]MCPServerEntry{}
	for _, p := range []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity} {
		list, err := s.Load(p)
		if err == nil {
			out[p] = list
		}
	}
	return out
}

// Load reads MCP server entries for provider p. Missing files return nil, nil.
func (s MCPStore) Load(p agent.Provider) ([]MCPServerEntry, error) {
	path := s.PathFor(p)
	if path == "" {
		return nil, nil
	}
	switch p {
	case agent.Claude:
		return readJSONMCPServers(path)
	case agent.Antigravity:
		return s.loadAntigravity()
	case agent.Codex:
		return readCodexTOMLMCPServers(path)
	default:
		return nil, nil
	}
}

// loadAntigravity lists the documented file's servers plus legacy ones it
// does not define. The legacy file is best effort: a broken one is skipped.
func (s MCPStore) loadAntigravity() ([]MCPServerEntry, error) {
	list, err := readJSONMCPServers(s.AntigravityPath)
	if err != nil || s.AntigravityLegacyPath == "" {
		return list, err
	}
	legacy, err := readJSONMCPServers(s.AntigravityLegacyPath)
	if err != nil || len(legacy) == 0 {
		return list, nil
	}
	byName := map[string]MCPServerEntry{}
	for _, e := range legacy {
		byName[e.Name] = e
	}
	for _, e := range list {
		byName[e.Name] = e
	}
	out := make([]MCPServerEntry, 0, len(byName))
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		out = append(out, byName[name])
	}
	return out, nil
}

// Upsert adds an MCP server to provider p's native config, or merges into
// the existing entry of that name. Merging only changes what entry sets:
// headers, bearer tokens, the transport type, timeouts, other env keys and
// unknown keys are kept, so re-adding a server never drops its auth.
func (s MCPStore) Upsert(p agent.Provider, entry MCPServerEntry) error {
	return s.write(p, entry, false)
}

// Edit writes entry over the server of that name as the edit form shows
// it: command, args, url and env are set exactly, so an arg or env key the
// user removed goes. What the form does not show (headers, bearer tokens,
// the transport, timeouts, unknown keys) is kept, as Upsert keeps it.
func (s MCPStore) Edit(p agent.Provider, entry MCPServerEntry) error {
	return s.write(p, entry, true)
}

func (s MCPStore) write(p agent.Provider, entry MCPServerEntry, exact bool) error {
	entry.Name = strings.TrimSpace(entry.Name)
	entry.Command = strings.TrimSpace(entry.Command)
	entry.URL = strings.TrimSpace(entry.URL)
	if entry.Name == "" || (entry.Command == "" && entry.URL == "") {
		return errors.New("mcp: server needs a name and either command or url")
	}
	// Codex rejects a server with both, and the JSON engines would have to
	// guess which one wins.
	if entry.Command != "" && entry.URL != "" {
		return errors.New("mcp: server needs either a command or a url, not both")
	}
	path := s.PathFor(p)
	if path == "" {
		return fmt.Errorf("mcp: unsupported provider %q", p)
	}
	switch p {
	case agent.Claude:
		return upsertJSONMCPServer(path, entry, false, exact, nil)
	case agent.Antigravity:
		base := jsonServerObject(s.AntigravityLegacyPath, entry.Name)
		return upsertJSONMCPServer(path, entry, true, exact, base)
	case agent.Codex:
		return upsertCodexTOMLMCPServer(path, entry, exact)
	default:
		return fmt.Errorf("mcp: unsupported provider %q", p)
	}
}

// Delete removes the named MCP server from provider p's native config.
func (s MCPStore) Delete(p agent.Provider, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	path := s.PathFor(p)
	if path == "" {
		return nil
	}
	switch p {
	case agent.Claude:
		return deleteJSONMCPServer(path, name)
	case agent.Antigravity:
		// The server may be listed from either file, so remove it from both.
		// A legacy file that does not parse is skipped, as listing skips it.
		legacyErr := deleteJSONMCPServer(s.AntigravityLegacyPath, name)
		if errors.Is(legacyErr, errJSONUnparseable) {
			legacyErr = nil
		}
		return errors.Join(deleteJSONMCPServer(path, name), legacyErr)
	case agent.Codex:
		return deleteCodexTOMLMCPServer(path, name)
	default:
		return nil
	}
}

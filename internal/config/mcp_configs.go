package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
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
}

// DefaultMCPStore points at the standard user-level config paths for Claude
// Code (~/.claude.json), Codex CLI (~/.codex/config.toml), and Antigravity CLI
// (~/.gemini/antigravity/mcp_config.json).
func DefaultMCPStore(home string) MCPStore {
	return MCPStore{
		ClaudePath:      filepath.Join(home, ".claude.json"),
		CodexPath:       filepath.Join(home, ".codex", "config.toml"),
		AntigravityPath: filepath.Join(home, ".gemini", "antigravity", "mcp_config.json"),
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
	case agent.Claude, agent.Antigravity:
		return readJSONMCPServers(path)
	case agent.Codex:
		return readCodexTOMLMCPServers(path)
	default:
		return nil, nil
	}
}

// Upsert writes or replaces an MCP server entry in provider p's native config.
func (s MCPStore) Upsert(p agent.Provider, entry MCPServerEntry) error {
	entry.Name = strings.TrimSpace(entry.Name)
	entry.Command = strings.TrimSpace(entry.Command)
	entry.URL = strings.TrimSpace(entry.URL)
	if entry.Name == "" || (entry.Command == "" && entry.URL == "") {
		return errors.New("mcp: server needs a name and either command or url")
	}
	path := s.PathFor(p)
	if path == "" {
		return fmt.Errorf("mcp: unsupported provider %q", p)
	}
	switch p {
	case agent.Claude:
		return upsertJSONMCPServer(path, entry, false)
	case agent.Antigravity:
		return upsertJSONMCPServer(path, entry, true)
	case agent.Codex:
		return upsertCodexTOMLMCPServer(path, entry)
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
	case agent.Claude, agent.Antigravity:
		return deleteJSONMCPServer(path, name)
	case agent.Codex:
		return deleteCodexTOMLMCPServer(path, name)
	default:
		return nil
	}
}

// --- JSON (Claude ~/.claude.json & Antigravity mcp_config.json) ---

func readJSONMCPServers(path string) ([]MCPServerEntry, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	rawServers, _ := root["mcpServers"].(map[string]any)
	if len(rawServers) == 0 {
		return nil, nil
	}
	names := slices.Sorted(maps.Keys(rawServers))
	out := make([]MCPServerEntry, 0, len(names))
	for _, name := range names {
		obj, ok := rawServers[name].(map[string]any)
		if !ok {
			continue
		}
		e := MCPServerEntry{Name: name}
		if v, ok := obj["command"].(string); ok {
			e.Command = v
		}
		if v, ok := obj["url"].(string); ok && v != "" {
			e.URL = v
		} else if v, ok := obj["serverUrl"].(string); ok && v != "" {
			e.URL = v
		}
		if arr, ok := obj["args"].([]any); ok {
			for _, a := range arr {
				if str, ok := a.(string); ok {
					e.Args = append(e.Args, str)
				}
			}
		}
		if envMap, ok := obj["env"].(map[string]any); ok && len(envMap) > 0 {
			e.Env = map[string]string{}
			for k, v := range envMap {
				if str, ok := v.(string); ok {
					e.Env[k] = str
				}
			}
		}
		out = append(out, e)
	}
	return out, nil
}

func upsertJSONMCPServer(path string, entry MCPServerEntry, antigravity bool) error {
	root := map[string]any{}
	if data, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &root); err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	servers, _ := root["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	obj := map[string]any{}
	if entry.Command != "" {
		obj["command"] = entry.Command
		if len(entry.Args) > 0 {
			obj["args"] = entry.Args
		}
	}
	if entry.URL != "" {
		if antigravity {
			obj["serverUrl"] = entry.URL
		} else {
			obj["type"] = remoteMCPTransport(entry.URL)
			obj["url"] = entry.URL
		}
	}
	if len(entry.Env) > 0 {
		obj["env"] = entry.Env
	}
	servers[entry.Name] = obj
	root["mcpServers"] = servers

	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return store.WriteFileAtomic(path, append(data, '\n'))
}

func remoteMCPTransport(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err == nil {
		p := strings.TrimRight(strings.ToLower(u.Path), "/")
		if strings.HasSuffix(p, "/sse") {
			return "sse"
		}
	}
	return "http"
}

func deleteJSONMCPServer(path, name string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return err
	}
	servers, _ := root["mcpServers"].(map[string]any)
	if servers == nil {
		return nil
	}
	if _, exists := servers[name]; !exists {
		return nil
	}
	delete(servers, name)
	root["mcpServers"] = servers
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(path, append(out, '\n'))
}

// --- TOML (Codex ~/.codex/config.toml) ---

func readCodexTOMLMCPServers(path string) ([]MCPServerEntry, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	byName := map[string]*MCPServerEntry{}
	curName := ""
	curIsEnv := false

	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(stripTOMLComment(rawLine))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			header := strings.TrimSpace(line[1 : len(line)-1])
			curName, curIsEnv = parseCodexMCPHeader(header)
			if curName != "" {
				if _, ok := byName[curName]; !ok {
					byName[curName] = &MCPServerEntry{Name: curName}
				}
			}
			continue
		}
		if curName == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.Trim(strings.TrimSpace(k), "\"'")
		v = strings.TrimSpace(v)
		entry := byName[curName]
		if curIsEnv {
			if entry.Env == nil {
				entry.Env = map[string]string{}
			}
			entry.Env[k] = unquoteTOMLString(v)
			continue
		}
		switch k {
		case "command":
			entry.Command = unquoteTOMLString(v)
		case "url":
			entry.URL = unquoteTOMLString(v)
		case "args":
			entry.Args = parseTOMLStringArray(v)
		}
	}

	names := slices.Sorted(maps.Keys(byName))
	out := make([]MCPServerEntry, 0, len(names))
	for _, n := range names {
		out = append(out, *byName[n])
	}
	return out, nil
}

func upsertCodexTOMLMCPServer(path string, entry MCPServerEntry) error {
	existing := ""
	if data, err := os.ReadFile(path); err == nil {
		existing = string(data)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	cleaned := removeCodexMCPSections(existing, entry.Name)
	var b strings.Builder
	b.WriteString(strings.TrimRight(cleaned, "\n"))
	if b.Len() > 0 {
		b.WriteString("\n\n")
	}
	fmt.Fprintf(&b, "[mcp_servers.%s]\n", formatTOMLKey(entry.Name))
	if entry.Command != "" {
		fmt.Fprintf(&b, "command = %s\n", strconv.Quote(entry.Command))
		if len(entry.Args) > 0 {
			quoted := make([]string, len(entry.Args))
			for i, a := range entry.Args {
				quoted[i] = strconv.Quote(a)
			}
			fmt.Fprintf(&b, "args = [%s]\n", strings.Join(quoted, ", "))
		}
	}
	if entry.URL != "" {
		fmt.Fprintf(&b, "url = %s\n", strconv.Quote(entry.URL))
	}
	if len(entry.Env) > 0 {
		fmt.Fprintf(&b, "\n[mcp_servers.%s.env]\n", formatTOMLKey(entry.Name))
		for _, k := range slices.Sorted(maps.Keys(entry.Env)) {
			fmt.Fprintf(&b, "%s = %s\n", formatTOMLKey(k), strconv.Quote(entry.Env[k]))
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return store.WriteFileAtomic(path, []byte(b.String()))
}

func deleteCodexTOMLMCPServer(path, name string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	cleaned := removeCodexMCPSections(string(data), name)
	if cleaned == string(data) {
		return nil
	}
	if cleaned != "" && !strings.HasSuffix(cleaned, "\n") {
		cleaned += "\n"
	}
	return store.WriteFileAtomic(path, []byte(cleaned))
}

func removeCodexMCPSections(src, targetName string) string {
	lines := strings.Split(src, "\n")
	var out []string
	skipping := false
	for _, raw := range lines {
		trimmed := strings.TrimSpace(stripTOMLComment(raw))
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			header := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			name, _ := parseCodexMCPHeader(header)
			skipping = name == targetName
		}
		if !skipping {
			out = append(out, raw)
		}
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

func parseCodexMCPHeader(header string) (name string, isEnv bool) {
	const prefix = "mcp_servers."
	if !strings.HasPrefix(header, prefix) {
		return "", false
	}
	rest := strings.TrimSpace(header[len(prefix):])
	if strings.HasSuffix(rest, ".env") {
		isEnv = true
		rest = strings.TrimSuffix(rest, ".env")
	}
	rest = strings.Trim(strings.TrimSpace(rest), "\"'")
	if rest == "" || strings.Contains(rest, ".") {
		return "", false
	}
	return rest, isEnv
}

func formatTOMLKey(k string) string {
	for _, r := range k {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			return strconv.Quote(k)
		}
	}
	return k
}

func stripTOMLComment(line string) string {
	inQuotes := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuotes {
			escaped = true
			continue
		}
		if c == '"' {
			inQuotes = !inQuotes
			continue
		}
		if c == '#' && !inQuotes {
			return line[:i]
		}
	}
	return line
}

func unquoteTOMLString(s string) string {
	s = strings.TrimSpace(s)
	if u, err := strconv.Unquote(s); err == nil {
		return u
	}
	return strings.Trim(s, "\"'")
}

func parseTOMLStringArray(s string) []string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil
	}
	var out []string
	var cur strings.Builder
	inQuotes := false
	escaped := false
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && inQuotes {
			cur.WriteByte(c)
			escaped = true
			continue
		}
		if c == '"' {
			inQuotes = !inQuotes
			cur.WriteByte(c)
			continue
		}
		if c == ',' && !inQuotes {
			if tok := unquoteTOMLString(cur.String()); tok != "" {
				out = append(out, tok)
			}
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	if tok := unquoteTOMLString(cur.String()); tok != "" {
		out = append(out, tok)
	}
	return out
}

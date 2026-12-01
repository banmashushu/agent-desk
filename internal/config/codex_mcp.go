package config

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"agent-desk/internal/store"
)

var (
	errCodexUnparseable = errors.New("mcp: codex config.toml could not be parsed; it was left unchanged")
	errCodexInline      = errors.New("mcp: this codex server is defined inline in config.toml; edit it by hand")
)

// Codex rejects a server that mixes the stdio and HTTP transports, so
// switching transport drops the old one's keys. Everything else stays.
var (
	codexStdioKeys  = []string{"command", "args", "env", "env_vars", "cwd"}
	codexRemoteKeys = []string{"url", "bearer_token_env_var", "http_headers", "env_http_headers"}
)

// readOptionalFile returns the file's text, or "" when it does not exist.
func readOptionalFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(data), err
}

// writeAgentConfig replaces an agent's config file atomically: a temp file
// in the same directory, then a rename. It writes through a symlink so a
// dotfile manager's link survives.
func writeAgentConfig(path string, data []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return store.WriteFileAtomic(path, data)
}

// writeCodexConfig checks the edited text still scans before writing it,
// so a bug here can never leave Codex with a config it cannot load.
func writeCodexConfig(path, src string) error {
	if _, err := scanTOML(src); err != nil {
		return fmt.Errorf("mcp: refusing to write an invalid codex config: %w", err)
	}
	return writeAgentConfig(path, []byte(src))
}

func readCodexTOMLMCPServers(path string) ([]MCPServerEntry, error) {
	src, err := readOptionalFile(path)
	if err != nil || src == "" {
		return nil, err
	}
	doc, err := scanTOML(src)
	if err != nil {
		return nil, errCodexUnparseable
	}
	byName := map[string]*MCPServerEntry{}
	for _, st := range doc.stmts {
		p := st.path
		if len(p) < 2 || p[0] != "mcp_servers" {
			continue
		}
		e := byName[p[1]]
		if e == nil {
			e = &MCPServerEntry{Name: p[1]}
			byName[p[1]] = e
		}
		if st.kind == tomlKeyValue && len(p) > 2 {
			applyCodexValue(e, p[2:], src[st.valStart:st.valEnd])
		}
	}
	out := make([]MCPServerEntry, 0, len(byName))
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		out = append(out, *byName[name])
	}
	return out, nil
}

func applyCodexValue(e *MCPServerEntry, key []string, raw string) {
	switch {
	case len(key) == 1 && key[0] == "command":
		e.Command, _ = decodeTOMLString(raw)
	case len(key) == 1 && key[0] == "url":
		e.URL, _ = decodeTOMLString(raw)
	case len(key) == 1 && key[0] == "args":
		e.Args = decodeTOMLStringArray(raw)
	case len(key) == 2 && key[0] == "env":
		if v, ok := decodeTOMLString(raw); ok {
			if e.Env == nil {
				e.Env = map[string]string{}
			}
			e.Env[key[1]] = v
		}
	}
}

// upsertCodexTOMLMCPServer merges entry into [mcp_servers.<name>]. Only the
// keys the form manages change; timeouts, auth, headers, tool lists and
// any key we do not know keep their text, comments and position.
func upsertCodexTOMLMCPServer(path string, entry MCPServerEntry, exact bool) error {
	src, err := readOptionalFile(path)
	if err != nil {
		return err
	}
	doc, err := scanTOML(src)
	if err != nil {
		return errCodexUnparseable
	}
	server := []string{"mcp_servers", entry.Name}
	if codexServerIsInline(doc, server) {
		return errCodexInline
	}
	out, err := mergeCodexServer(src, server, entry, exact)
	if errors.Is(err, errTOMLInline) {
		return errCodexInline
	}
	if err != nil {
		return err
	}
	return writeCodexConfig(path, out)
}

// codexServerIsInline reports a server written as an inline table or with
// dotted keys from a parent table, or one nested in an inline parent.
func codexServerIsInline(doc *tomlDoc, server []string) bool {
	if doc.checkExtendable(server) != nil {
		return true
	}
	for _, st := range doc.stmts {
		if st.kind == tomlKeyValue && len(st.table) < len(server) && hasPathPrefix(st.path, server) {
			return true
		}
	}
	return false
}

// mergeCodexServer sets the keys entry gives. exact is for the edit form,
// which shows args and env in full: they are then written as given, so an
// arg list or env key the user removed goes.
func mergeCodexServer(src string, server []string, e MCPServerEntry, exact bool) (string, error) {
	drop, set := codexStdioKeys, [][2]string{{"url", quoteTOML(e.URL)}}
	if e.Command != "" {
		drop, set = codexRemoteKeys, [][2]string{{"command", quoteTOML(e.Command)}}
		if len(e.Args) > 0 {
			set = append(set, [2]string{"args", quoteTOMLArray(e.Args)})
		} else if exact {
			drop = append(slices.Clone(drop), "args")
		}
		if exact {
			drop = append(slices.Clone(drop), "env")
		}
	}
	var err error
	for _, k := range drop {
		if src, err = tomlDeleteTree(src, append(slices.Clone(server), k)); err != nil {
			return "", err
		}
	}
	for _, kv := range set {
		if src, err = tomlSetValue(src, server, kv[0], kv[1]); err != nil {
			return "", err
		}
	}
	// Codex refuses env on url servers, so env is only written for stdio.
	if e.Command == "" {
		return src, nil
	}
	envTable := append(slices.Clone(server), "env")
	for _, k := range slices.Sorted(maps.Keys(e.Env)) {
		if src, err = tomlSetValue(src, envTable, k, quoteTOML(e.Env[k])); err != nil {
			return "", err
		}
	}
	return src, nil
}

// deleteCodexTOMLMCPServer removes the server's table, its sub-tables
// (env, http_headers, tools, ...) and any inline form of it.
func deleteCodexTOMLMCPServer(path, name string) error {
	src, err := readOptionalFile(path)
	if err != nil || src == "" {
		return err
	}
	if _, err := scanTOML(src); err != nil {
		return errCodexUnparseable
	}
	out, err := tomlDeleteTree(src, []string{"mcp_servers", name})
	if errors.Is(err, errTOMLInline) {
		return errCodexInline
	}
	if err != nil || out == src {
		return err
	}
	return writeCodexConfig(path, out)
}

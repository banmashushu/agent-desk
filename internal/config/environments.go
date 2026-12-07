package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

const (
	maxEnvironments     = 100
	environmentsVersion = 1
)

// ProjectScript is a named quick command attached to a project environment
// (such as "Test: go test ./..." or "Build: npm run build").
type ProjectScript struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}

// Environment is a saved project workspace (similar to Claude's Environment):
// a pinned folder in the sidebar with optional default agent, model,
// permission, worktree preference, worktree setup script, quick scripts, and
// environment variables.
type Environment struct {
	ID          string            `json:"id"`
	Name        string            `json:"name,omitempty"`
	Color       string            `json:"color,omitempty"`
	Path        string            `json:"path"`
	Provider    agent.Provider    `json:"provider,omitempty"`
	Model       string            `json:"model,omitempty"`
	Permission  agent.Permission  `json:"permission,omitempty"`
	Worktree    bool              `json:"worktree,omitempty"`
	SetupScript string            `json:"setupScript,omitempty"`
	Scripts     []ProjectScript   `json:"scripts,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
}

// ParseScriptsText parses "Name: command" lines (or bare commands) into
// ProjectScript entries, skipping blank and '#' comment lines.
func ParseScriptsText(text string) []ProjectScript {
	var out []ProjectScript
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, cmd, ok := strings.Cut(line, ":")
		if ok && strings.TrimSpace(name) != "" && strings.TrimSpace(cmd) != "" {
			out = append(out, ProjectScript{Name: strings.TrimSpace(name), Command: strings.TrimSpace(cmd)})
			continue
		}
		out = append(out, ProjectScript{Name: line, Command: line})
	}
	return out
}

// FormatScriptsText formats ProjectScript entries as "Name: command" lines.
func FormatScriptsText(scripts []ProjectScript) string {
	if len(scripts) == 0 {
		return ""
	}
	lines := make([]string, 0, len(scripts))
	for _, sc := range scripts {
		if strings.TrimSpace(sc.Command) == "" {
			continue
		}
		if strings.TrimSpace(sc.Name) == "" || sc.Name == sc.Command {
			lines = append(lines, sc.Command)
		} else {
			lines = append(lines, sc.Name+": "+sc.Command)
		}
	}
	return strings.Join(lines, "\n")
}

// DisplayName returns the custom name, or the folder's base name.
func (e Environment) DisplayName() string {
	if name := strings.TrimSpace(e.Name); name != "" {
		return name
	}
	return filepath.Base(e.Path)
}

// EnvList returns Env as sorted KEY=VALUE entries.
func (e Environment) EnvList() []string {
	if len(e.Env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(e.Env))
	for k := range e.Env {
		if k = strings.TrimSpace(k); k != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+e.Env[k])
	}
	return out
}

// ParseEnvText parses KEY=VALUE lines into a map, ignoring blank lines and
// lines starting with '#'.
func ParseEnvText(text string) map[string]string {
	var out map[string]string
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[k] = v
	}
	return out
}

// FormatEnvText formats an environment map as sorted KEY=VALUE lines.
func FormatEnvText(env map[string]string) string {
	if len(env) == 0 {
		return ""
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+"="+env[k])
	}
	return strings.Join(lines, "\n")
}

var (
	// ErrBadEnvironment is returned when an environment lacks a valid absolute path.
	ErrBadEnvironment = errors.New("config: an environment needs an absolute folder path")
	// ErrEnvironmentsUnreadable is returned when the file could not be read on startup.
	ErrEnvironmentsUnreadable = errors.New("config: the environments file could not be read")
)

// Environments keeps the user's saved project environments in a private file.
// It is safe for concurrent use.
type Environments struct {
	path string

	mu     sync.Mutex
	list   []Environment
	broken bool
}

// OpenEnvironments reads environments from path; a missing file starts empty.
func OpenEnvironments(path string) (*Environments, error) {
	e := &Environments{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return e, nil
	}
	if err != nil {
		e.broken = true
		return e, fmt.Errorf("config: read %s: %w", path, err)
	}
	var f struct {
		Environments []Environment `json:"environments"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		e.broken = true
		return e, fmt.Errorf("config: %s is unreadable: %w", path, err)
	}
	for _, env := range f.Environments {
		if norm, ok := normalizeEnv(env); ok && len(e.list) < maxEnvironments {
			e.list = append(e.list, norm)
		}
	}
	return e, nil
}

// List returns all saved environments in user order.
func (e *Environments) List() []Environment {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Environment, len(e.list))
	for i, env := range e.list {
		out[i] = cloneEnv(env)
	}
	return out
}

// ByPath returns the saved environment for path, if any.
func (e *Environments) ByPath(path string) (Environment, bool) {
	if e == nil || path == "" {
		return Environment{}, false
	}
	clean := filepath.Clean(path)
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, env := range e.list {
		if env.Path == clean {
			return cloneEnv(env), true
		}
	}
	return Environment{}, false
}

// Save creates or updates an environment (matching by ID or normalized Path).
func (e *Environments) Save(env Environment) (Environment, error) {
	norm, ok := normalizeEnv(env)
	if !ok {
		return Environment{}, ErrBadEnvironment
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.broken {
		return Environment{}, ErrEnvironmentsUnreadable
	}
	next := make([]Environment, len(e.list))
	copy(next, e.list)
	idx := -1
	for i, cur := range next {
		if (norm.ID != "" && cur.ID == norm.ID) || cur.Path == norm.Path {
			idx = i
			if norm.ID == "" {
				norm.ID = cur.ID
			}
			break
		}
	}
	if norm.ID == "" {
		norm.ID = newEnvID()
	}
	if idx >= 0 {
		next[idx] = norm
	} else {
		if len(next) >= maxEnvironments {
			return Environment{}, ErrBadEnvironment
		}
		next = append(next, norm)
	}
	if err := e.saveLocked(next); err != nil {
		return Environment{}, err
	}
	return cloneEnv(norm), nil
}

// Delete removes the environment with id.
func (e *Environments) Delete(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.broken {
		return ErrEnvironmentsUnreadable
	}
	idx := slices.IndexFunc(e.list, func(env Environment) bool { return env.ID == id })
	if idx < 0 {
		return fmt.Errorf("config: no environment %q", id)
	}
	next := slices.Delete(slices.Clone(e.list), idx, idx+1)
	return e.saveLocked(next)
}

func (e *Environments) saveLocked(next []Environment) error {
	body := struct {
		Version      int           `json:"version"`
		Environments []Environment `json:"environments"`
	}{Version: environmentsVersion, Environments: next}
	data, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		return fmt.Errorf("config: encode environments: %w", err)
	}
	if err := store.WriteFileAtomic(e.path, data); err != nil {
		return fmt.Errorf("config: save environments: %w", err)
	}
	e.list = next
	return nil
}

func normalizeEnv(env Environment) (Environment, bool) {
	p := strings.TrimSpace(env.Path)
	if !filepath.IsAbs(p) {
		return Environment{}, false
	}
	env.Path = filepath.Clean(p)
	env.Name = strings.TrimSpace(env.Name)
	env.Model = strings.TrimSpace(env.Model)
	env.SetupScript = strings.TrimSpace(env.SetupScript)
	if env.Provider != "" && !env.Provider.Valid() {
		env.Provider = ""
	}
	if env.Permission != "" && !env.Permission.Valid() {
		env.Permission = ""
	}
	if len(env.Env) > 0 {
		clean := make(map[string]string, len(env.Env))
		for k, v := range env.Env {
			if k = strings.TrimSpace(k); k != "" {
				clean[k] = v
			}
		}
		env.Env = clean
	} else {
		env.Env = nil
	}
	return env, true
}

func cloneEnv(env Environment) Environment {
	if len(env.Env) > 0 {
		cp := make(map[string]string, len(env.Env))
		for k, v := range env.Env {
			cp[k] = v
		}
		env.Env = cp
	}
	return env
}

func newEnvID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "env-" + hex.EncodeToString(b[:])
}

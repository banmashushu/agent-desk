package view

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

const maxScriptCacheDirs = 16

type scriptCacheEntry struct {
	at      time.Time
	scripts []config.ProjectScript
}

func (m *Model) pruneScriptCache(activeCwds map[string]bool) {
	for dir := range m.scriptCache {
		trimmed := strings.TrimSpace(dir)
		if trimmed == "" || !activeCwds[filepath.Clean(trimmed)] {
			delete(m.scriptCache, dir)
		}
	}
}

// projectScripts merges user-configured scripts from the project's Environment
// with auto-detected scripts (Go, Node/npm/pnpm/yarn/bun, Makefile, Cargo).
func (m *Model) projectScripts(s agent.Snapshot) []config.ProjectScript {
	var out []config.ProjectScript
	seen := map[string]bool{}
	add := func(sc config.ProjectScript) {
		cmd := strings.TrimSpace(sc.Command)
		if cmd == "" || seen[cmd] {
			return
		}
		seen[cmd] = true
		name := strings.TrimSpace(sc.Name)
		if name == "" {
			name = cmd
		}
		out = append(out, config.ProjectScript{Name: name, Command: cmd})
	}
	if env, ok := m.environmentFor(projectOf(s)); ok {
		for _, sc := range env.Scripts {
			add(sc)
		}
	}
	if s.Cwd != "" {
		for _, sc := range m.detectedScripts(s.Cwd) {
			add(sc)
		}
	}
	return out
}

func (m *Model) detectedScripts(dir string) []config.ProjectScript {
	if m.scriptCache == nil {
		m.scriptCache = map[string]scriptCacheEntry{}
	}
	now := time.Now()
	if m.now != nil {
		now = m.now()
	}
	if entry, ok := m.scriptCache[dir]; ok && now.Sub(entry.at) < 30*time.Second {
		return entry.scripts
	}
	scripts := detectProjectScripts(dir)
	if _, exists := m.scriptCache[dir]; !exists {
		for len(m.scriptCache) >= maxScriptCacheDirs {
			var oldestKey string
			var oldestAt time.Time
			first := true
			for k, ent := range m.scriptCache {
				if first || ent.at.Before(oldestAt) {
					oldestKey = k
					oldestAt = ent.at
					first = false
				}
			}
			if first {
				break
			}
			delete(m.scriptCache, oldestKey)
		}
	}
	m.scriptCache[dir] = scriptCacheEntry{at: now, scripts: scripts}
	return scripts
}

// detectProjectScripts inspects common manifest files in dir to propose
// one-click project commands without executing anything.
func detectProjectScripts(dir string) []config.ProjectScript {
	var out []config.ProjectScript
	hasFile := func(name string) bool {
		st, err := os.Stat(filepath.Join(dir, name))
		return err == nil && !st.IsDir()
	}

	// Go project.
	if hasFile("go.mod") {
		out = append(out,
			config.ProjectScript{Name: "Go Test", Command: "go test ./..."},
			config.ProjectScript{Name: "Go Vet", Command: "go vet ./..."},
		)
	}

	// Node / JS / TS project.
	if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil && len(raw) < 256<<10 {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(raw, &pkg) == nil && len(pkg.Scripts) > 0 {
			runner := "npm run"
			switch {
			case hasFile("pnpm-lock.yaml"):
				runner = "pnpm"
			case hasFile("yarn.lock"):
				runner = "yarn"
			case hasFile("bun.lockb") || hasFile("bun.lock"):
				runner = "bun run"
			}
			priority := []string{"test", "build", "lint", "typecheck", "check", "dev"}
			added := 0
			for _, key := range priority {
				if _, ok := pkg.Scripts[key]; ok {
					out = append(out, config.ProjectScript{
						Name:    key,
						Command: runner + " " + key,
					})
					added++
				}
			}
			if added == 0 {
				for key := range pkg.Scripts {
					out = append(out, config.ProjectScript{Name: key, Command: runner + " " + key})
					added++
					if added >= 4 {
						break
					}
				}
			}
		}
	}

	// Rust project.
	if hasFile("Cargo.toml") {
		out = append(out,
			config.ProjectScript{Name: "Cargo Test", Command: "cargo test"},
			config.ProjectScript{Name: "Cargo Check", Command: "cargo check"},
		)
	}

	// Makefile common targets.
	if raw, err := os.ReadFile(filepath.Join(dir, "Makefile")); err == nil && len(raw) < 128<<10 {
		targets := map[string]bool{}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ".") {
				continue
			}
			name, _, ok := strings.Cut(line, ":")
			if ok {
				name = strings.TrimSpace(name)
				if name != "" && !strings.ContainsAny(name, " \t$%=") {
					targets[name] = true
				}
			}
		}
		for _, t := range []string{"test", "build", "lint", "check"} {
			if targets[t] {
				out = append(out, config.ProjectScript{Name: "make " + t, Command: "make " + t})
			}
		}
	}

	return out
}

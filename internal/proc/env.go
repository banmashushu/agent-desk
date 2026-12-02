package proc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// credentialVars are variables that would make an agent bill an API account,
// or route to another provider, instead of using the user's own sign-in,
// which agent-desk relies on.
var credentialVars = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CODEX_API_KEY",
}

// CleanEnv returns env without the variables that hold API credentials or
// switch providers (credentialVars and every OPENAI_ variable). The input is
// not changed.
func CleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(credentialVars, name) || strings.HasPrefix(name, "OPENAI_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// WithPath returns env with PATH set to path.
func WithPath(env []string, path string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !strings.EqualFold(name, "PATH") {
			out = append(out, kv)
		}
	}
	return append(out, "PATH="+path)
}

// LookPath finds an executable named name in the directories of path. A name
// with a path separator is checked as it is.
func LookPath(name, path string) (string, error) {
	if strings.ContainsAny(name, `/\`) {
		if found, ok := checkExecutable(name); ok {
			return found, nil
		}
		return "", fmt.Errorf("proc: %s is not an executable file", name)
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, name)
		if found, ok := checkExecutable(candidate); ok {
			return found, nil
		}
	}
	return "", fmt.Errorf("proc: %s not found in PATH", name)
}

func checkExecutable(path string) (string, bool) {
	if runtime.GOOS != "windows" {
		if isExecutable(path) {
			return path, true
		}
		return "", false
	}
	if filepath.Ext(path) != "" {
		if isExecutable(path) {
			return path, true
		}
		return "", false
	}
	exts := []string{".exe", ".cmd", ".bat", ".com"}
	if raw := os.Getenv("PATHEXT"); raw != "" {
		var parsed []string
		for _, e := range strings.Split(raw, ";") {
			e = strings.TrimSpace(e)
			if e != "" {
				parsed = append(parsed, strings.ToLower(e))
			}
		}
		if len(parsed) > 0 {
			exts = parsed
		}
	}
	for _, ext := range exts {
		cand := path + ext
		if isExecutable(cand) {
			return cand, true
		}
	}
	return "", false
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

const (
	pathStart = "__AGENT_DESK_PATH__"
	pathEnd   = "__AGENT_DESK_END__"
)

// LoginPath returns the PATH of a login shell, as Terminal sets it up. An app
// opened from the Finder gets a minimal PATH without Homebrew or npm, where
// the agents' programs usually live. Shell start-up files may print anything,
// so the value is read between markers.
func LoginPath(ctx context.Context, shell string) (string, error) {
	if runtime.GOOS == "windows" {
		return os.Getenv("PATH"), nil
	}
	out, err := Output(ctx, Spec{Path: shell, Args: []string{"-lic", `printf '` + pathStart + `%s` + pathEnd + `' "$PATH"`}})
	if start := bytes.Index(out, []byte(pathStart)); start >= 0 {
		rest := out[start+len(pathStart):]
		if end := bytes.Index(rest, []byte(pathEnd)); end >= 0 {
			return string(rest[:end]), nil
		}
	}
	if err != nil {
		return "", fmt.Errorf("proc: login shell %s: %w", shell, err)
	}
	return "", errors.New("proc: login shell printed no PATH")
}

// FallbackPath is path with the usual places of developer tools added, for
// when the login shell cannot be asked.
func FallbackPath(path string) string {
	dirs := filepath.SplitList(path)
	home, _ := os.UserHomeDir()
	var extra []string
	if runtime.GOOS == "windows" {
		if home != "" {
			extra = append(extra,
				filepath.Join(home, ".local", "bin"),
				filepath.Join(home, ".bun", "bin"),
				filepath.Join(home, "AppData", "Roaming", "npm"),
				filepath.Join(home, "AppData", "Local", "Programs", "Git", "cmd"),
			)
		}
		extra = append(extra, `C:\Program Files\Git\cmd`, `C:\Program Files\nodejs`)
	} else {
		extra = []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"}
		if home != "" {
			extra = append(extra, filepath.Join(home, ".local", "bin"), filepath.Join(home, ".bun", "bin"))
		}
	}
	for _, dir := range extra {
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return strings.Join(dirs, string(filepath.ListSeparator))
}

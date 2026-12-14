package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent-desk/internal/proc"
)

const (
	cuaNotifyTimeout = 3 * time.Second
	helperStopGrace  = 400 * time.Millisecond
)

// helperProc identifies a detached helper child process (such as node_repl)
// spawned by a Codex app-server in its own process group.
type helperProc struct {
	pid  int
	ppid int
	pgid int
	cmd  string
}

type turnEndedPayload struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread-id"`
	TurnID   string `json:"turn-id"`
}

func formatTurnEndedPayload(threadID, turnID string) string {
	b, _ := json.Marshal(turnEndedPayload{
		Type:     "agent-turn-complete",
		ThreadID: threadID,
		TurnID:   turnID,
	})
	return string(b)
}

// resolveCodexHome locates the Codex config directory from env (CODEX_HOME)
// or the user's home directory (~/.codex).
func resolveCodexHome(env []string) string {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == "CODEX_HOME" && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	if home := strings.TrimSpace(os.Getenv("CODEX_HOME")); home != "" {
		return home
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// resolveComputerUseNotifyCmd returns the SkyComputerUseClient command used to
// notify Codex Computer Use.app that a turn has ended. It inspects
// <codexHome>/config.toml's `notify = [...]` first (honoring only
// SkyComputerUseClient binaries so arbitrary user scripts are never executed
// unexpectedly), then falls back to the standard Codex Computer Use bundle path.
func resolveComputerUseNotifyCmd(env []string) []string {
	codexHome := resolveCodexHome(env)
	if codexHome == "" {
		return nil
	}
	if cmd := parseSkyNotifyFromConfig(filepath.Join(codexHome, "config.toml")); len(cmd) > 0 {
		if _, err := os.Stat(cmd[0]); err == nil {
			return cmd
		}
	}
	fallback := filepath.Join(
		codexHome,
		"computer-use",
		"Codex Computer Use.app",
		"Contents",
		"SharedSupport",
		"SkyComputerUseClient.app",
		"Contents",
		"MacOS",
		"SkyComputerUseClient",
	)
	if _, err := os.Stat(fallback); err == nil {
		return []string{fallback, "turn-ended"}
	}
	return nil
}

// parseSkyNotifyFromConfig extracts a top-level `notify = [...]` string array
// from Codex's config.toml when its executable is SkyComputerUseClient.
func parseSkyNotifyFromConfig(configPath string) []string {
	f, err := os.Open(configPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			// Stop at the first TOML table header: `notify` is a top-level key.
			break
		}
		key, rest, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "notify" {
			continue
		}
		arr, ok := parseTOMLStringArray(rest)
		if !ok || len(arr) == 0 {
			return nil
		}
		if !isSkyComputerUseClient(arr[0]) {
			return nil
		}
		return arr
	}
	return nil
}

func isSkyComputerUseClient(binPath string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(binPath)))
	return base == "skycomputeruseclient" || base == "skycomputeruseclient.exe"
}

// parseTOMLStringArray decodes a single-line TOML array of double-quoted strings
// (e.g. `["/path/to/SkyComputerUseClient", "turn-ended"]`), stripping any
// trailing `# comment` outside quotes.
func parseTOMLStringArray(raw string) ([]string, bool) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "[") {
		return nil, false
	}
	inQuote := false
	escaped := false
	end := -1
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && inQuote {
			escaped = true
			continue
		}
		if ch == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && ch == ']' {
			end = i
			break
		}
	}
	if end < 0 {
		return nil, false
	}
	var out []string
	if err := json.Unmarshal([]byte(s[:end+1]), &out); err != nil {
		return nil, false
	}
	return out, true
}

// isCodexHelperCommand reports whether a command line belongs to a detached
// MCP/CUA helper spawned by codex app-server (such as node_repl or
// codex-code-mode-host).
func isCodexHelperCommand(args string) bool {
	lower := strings.ToLower(strings.TrimSpace(args))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "node_repl") ||
		strings.Contains(lower, "codex-code-mode-host") ||
		strings.Contains(lower, "skycomputeruseclient")
}

// selectHelperDescendants returns every descendant of rootPID (children and
// grandchildren) whose command line matches a Codex helper process.
func selectHelperDescendants(all []helperProc, rootPID int) []helperProc {
	if rootPID <= 0 || len(all) == 0 {
		return nil
	}
	byParent := make(map[int][]helperProc, len(all))
	for _, p := range all {
		if p.pid <= 0 || p.pid == rootPID {
			continue
		}
		byParent[p.ppid] = append(byParent[p.ppid], p)
	}
	visited := map[int]bool{rootPID: true}
	queue := []int{rootPID}
	var out []helperProc
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, child := range byParent[cur] {
			if visited[child.pid] {
				continue
			}
			visited[child.pid] = true
			queue = append(queue, child.pid)
			if isCodexHelperCommand(child.cmd) {
				out = append(out, child)
			}
		}
	}
	return out
}

func runComputerUseTurnEnded(ctx context.Context, cmdArgs []string, threadID, turnID string, env []string, log *slog.Logger) {
	if len(cmdArgs) == 0 || threadID == "" {
		return
	}
	if turnID == "" {
		turnID = "turn-ended"
	}
	payload := formatTurnEndedPayload(threadID, turnID)
	args := make([]string, 0, len(cmdArgs))
	args = append(args, cmdArgs[1:]...)
	args = append(args, payload)

	runCtx, cancel := context.WithTimeout(ctx, cuaNotifyTimeout)
	defer cancel()
	if _, err := proc.Output(runCtx, proc.Spec{
		Path: cmdArgs[0],
		Args: args,
		Env:  env,
	}); err != nil && log != nil {
		log.Debug("codex: computer-use turn-ended notification failed", "thread", threadID, "turn", turnID, "error", err)
	}
}

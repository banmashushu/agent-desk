package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/proc"
	"agent-desk/internal/view"
)

const (
	mcpOAuthWaitDelay   = 500 * time.Millisecond
	mcpOAuthMaxOutput   = 32 << 10
	mcpAuthProbeMaxOut  = 256 << 10
	mcpAuthProbeTimeout = 25 * time.Second
)

var (
	ansiEscapeRE = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	httpURLRE    = regexp.MustCompile(`https?://[^\s"'<>)\]]+`)
)

// newMCPOAuthRunner runs the provider's native `mcp login <name>` CLI command
// so the CLI starts its localhost OAuth callback server, opens the user's
// default browser, and stores credentials in the provider's credential store.
//
// Because CLIs such as `codex mcp login` (and `claude mcp login` in non-TTY
// subprocesses) often print the authorization URL instead of launching the
// browser themselves, we stream stdout+stderr in real time, detect the
// authorization URL, immediately open it via the foreground app shell, and
// notify the UI so the user can also click or copy the link directly.
func newMCPOAuthRunner(tools config.Tools, env []string) view.MCPOAuthRunner {
	return newMCPOAuthRunnerWithOpener(tools, env, mygo.Shell.OpenExternal)
}

func newMCPOAuthRunnerWithOpener(tools config.Tools, env []string, openURL func(string) error) view.MCPOAuthRunner {
	return func(ctx context.Context, provider agent.Provider, serverName string) error {
		serverName = strings.TrimSpace(serverName)
		if serverName == "" {
			return errors.New("server name is required")
		}
		if strings.HasPrefix(serverName, "-") {
			return fmt.Errorf("invalid MCP server name %q: must not start with '-'", serverName)
		}
		bin, args, err := mcpOAuthCommand(provider, tools, serverName)
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = env
		proc.ConfigureContextGroup(cmd)
		cmd.WaitDelay = mcpOAuthWaitDelay

		out := newOAuthOutputWatcher(mcpOAuthMaxOutput, func(authURL string) {
			cleanURL := strings.TrimSpace(authURL)
			if strings.HasPrefix(cleanURL, "-") || (!strings.HasPrefix(cleanURL, "https://") && !strings.HasPrefix(cleanURL, "http://")) {
				return
			}
			view.NotifyMCPOAuthURL(ctx, cleanURL)
			if openURL != nil {
				_ = openURL(cleanURL)
			}
		})
		cmd.Stdout = out
		cmd.Stderr = out

		runErr := cmd.Run()
		out.Flush()
		proc.KillGroup(cmd)
		if runErr == nil || errors.Is(runErr, exec.ErrWaitDelay) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if msg := summarizeCLIError(out.String()); msg != "" {
			return errors.New(msg)
		}
		return fmt.Errorf("%s mcp login %s: %w", provider, serverName, runErr)
	}
}

func mcpOAuthCommand(provider agent.Provider, tools config.Tools, serverName string) (string, []string, error) {
	serverName = strings.TrimSpace(serverName)
	if serverName == "" {
		return "", nil, errors.New("server name is required")
	}
	if strings.HasPrefix(serverName, "-") {
		return "", nil, fmt.Errorf("invalid MCP server name %q: must not start with '-'", serverName)
	}
	switch provider {
	case agent.Claude:
		bin := strings.TrimSpace(tools.Claude)
		if bin == "" {
			return "", nil, errors.New("Claude CLI not found")
		}
		return bin, []string{"mcp", "login", serverName}, nil
	case agent.Codex:
		bin := strings.TrimSpace(tools.Codex)
		if bin == "" {
			return "", nil, errors.New("Codex CLI not found")
		}
		return bin, []string{"mcp", "login", serverName}, nil
	default:
		return "", nil, fmt.Errorf("OAuth login is not supported via CLI for %s", provider)
	}
}

// newMCPAuthStatusLoader probes live OAuth/connection status for configured
// MCP servers using each CLI's native list command (`codex mcp list --json`
// and `claude mcp list`).
func newMCPAuthStatusLoader(tools config.Tools, env []string) view.MCPAuthStatusLoader {
	return func(ctx context.Context, provider agent.Provider) (map[string]view.MCPAuthInfo, error) {
		probeCtx, cancel := context.WithTimeout(ctx, mcpAuthProbeTimeout)
		defer cancel()
		switch provider {
		case agent.Codex:
			bin := strings.TrimSpace(tools.Codex)
			if bin == "" {
				return nil, nil
			}
			out, err := runMCPProbeCLI(probeCtx, bin, []string{"mcp", "list", "--json"}, env)
			if err != nil {
				return nil, err
			}
			return parseCodexMCPAuthJSON(out), nil
		case agent.Claude:
			bin := strings.TrimSpace(tools.Claude)
			if bin == "" {
				return nil, nil
			}
			out, err := runMCPProbeCLI(probeCtx, bin, []string{"mcp", "list"}, env)
			if err != nil && len(out) == 0 {
				return nil, err
			}
			return parseClaudeMCPList(string(out)), nil
		default:
			return nil, nil
		}
	}
}

func runMCPProbeCLI(ctx context.Context, bin string, args []string, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	proc.ConfigureContextGroup(cmd)
	cmd.WaitDelay = mcpOAuthWaitDelay
	out := &limitedBuffer{max: mcpAuthProbeMaxOut}
	cmd.Stdout = out
	cmd.Stderr = out
	err := cmd.Run()
	proc.KillGroup(cmd)
	return out.Bytes(), err
}

func parseCodexMCPAuthJSON(raw []byte) map[string]view.MCPAuthInfo {
	// Skip any leading warning lines before the JSON array.
	idx := bytes.IndexByte(raw, '[')
	if idx < 0 {
		return nil
	}
	var entries []struct {
		Name       string `json:"name"`
		AuthStatus string `json:"auth_status"`
	}
	if err := json.Unmarshal(raw[idx:], &entries); err != nil {
		return nil
	}
	out := make(map[string]view.MCPAuthInfo, len(entries))
	for _, e := range entries {
		key := strings.ToLower(strings.TrimSpace(e.Name))
		if key == "" {
			continue
		}
		var st view.MCPAuthStatus
		switch strings.ToLower(strings.TrimSpace(e.AuthStatus)) {
		case "oauth", "bearer_token", "authenticated", "logged_in", "connected":
			st = view.MCPAuthConnected
		case "not_logged_in", "needs_auth", "unauthenticated":
			st = view.MCPAuthNeedsAuth
		case "unsupported":
			st = view.MCPAuthUnsupported
		default:
			st = view.MCPAuthUnknown
		}
		out[key] = view.MCPAuthInfo{Status: st, Detail: strings.TrimSpace(e.AuthStatus)}
	}
	return out
}

func parseClaudeMCPList(raw string) map[string]view.MCPAuthInfo {
	clean := ansiEscapeRE.ReplaceAllString(raw, "")
	clean = strings.ReplaceAll(clean, "\r", "\n")
	out := map[string]view.MCPAuthInfo{}
	// First pass: collect explicit entries; keep non-claude.ai entries authoritative
	// when a short alias collides with a claude.ai cloud connector.
	cloudAliases := map[string]view.MCPAuthInfo{}
	for _, line := range strings.Split(clean, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(strings.ToLower(line), "checking") {
			continue
		}
		sepIdx := strings.LastIndex(line, " - ")
		if sepIdx < 0 {
			continue
		}
		left := strings.TrimSpace(line[:sepIdx])
		right := strings.TrimSpace(line[sepIdx+3:])
		colonIdx := strings.IndexByte(left, ':')
		if colonIdx <= 0 {
			continue
		}
		name := strings.TrimSpace(left[:colonIdx])
		if name == "" {
			continue
		}
		info := classifyClaudeMCPStatus(right)
		info.DisplayName = name
		key := strings.ToLower(name)
		if strings.HasPrefix(key, "claude.ai ") {
			info.IsCloud = true
		}
		out[key] = info
		if short, ok := strings.CutPrefix(key, "claude.ai "); ok {
			short = strings.TrimSpace(short)
			if short != "" {
				alias := info
				alias.IsCloud = false
				cloudAliases[short] = alias
			}
		}
	}
	for k, v := range cloudAliases {
		if _, exists := out[k]; !exists {
			out[k] = v
		}
	}
	return out
}

func classifyClaudeMCPStatus(statusText string) view.MCPAuthInfo {
	low := strings.ToLower(strings.TrimSpace(statusText))
	switch {
	case strings.Contains(low, "needs authentication") || strings.Contains(low, "needs auth") || strings.Contains(low, "unauthorized") || strings.HasPrefix(low, "!"):
		return view.MCPAuthInfo{Status: view.MCPAuthNeedsAuth, Detail: statusText}
	case strings.Contains(low, "failed") || strings.Contains(low, "error") || strings.HasPrefix(low, "✘"):
		return view.MCPAuthInfo{Status: view.MCPAuthFailed, Detail: statusText}
	case strings.Contains(low, "connected") || strings.Contains(statusText, "✔"):
		return view.MCPAuthInfo{Status: view.MCPAuthConnected, Detail: statusText}
	default:
		return view.MCPAuthInfo{Status: view.MCPAuthUnknown, Detail: statusText}
	}
}

type oauthOutputWatcher struct {
	mu           sync.Mutex
	buf          limitedBuffer
	pending      strings.Builder
	recentPrompt bool
	openedURL    string
	onURL        func(string)
}

func newOAuthOutputWatcher(max int, onURL func(string)) *oauthOutputWatcher {
	return &oauthOutputWatcher{
		buf:   limitedBuffer{max: max},
		onURL: onURL,
	}
}

func (w *oauthOutputWatcher) Write(p []byte) (int, error) {
	w.mu.Lock()
	_, _ = w.buf.Write(p)
	w.pending.Write(p)
	var emit string
	for {
		s := w.pending.String()
		nl := strings.IndexAny(s, "\r\n")
		if nl < 0 {
			// Also check an unterminated chunk if a full OAuth URL already arrived.
			if w.openedURL == "" {
				if u := w.scanLineLocked(s, false); u != "" {
					w.openedURL = u
					emit = u
				}
			}
			break
		}
		line := s[:nl]
		rest := s[nl+1:]
		w.pending.Reset()
		w.pending.WriteString(rest)
		if w.openedURL == "" {
			if u := w.scanLineLocked(line, true); u != "" {
				w.openedURL = u
				emit = u
			}
		}
	}
	w.mu.Unlock()
	if emit != "" && w.onURL != nil {
		w.onURL(emit)
	}
	return len(p), nil
}

func (w *oauthOutputWatcher) Flush() {
	w.mu.Lock()
	var emit string
	if w.openedURL == "" && w.pending.Len() > 0 {
		if u := w.scanLineLocked(w.pending.String(), true); u != "" {
			w.openedURL = u
			emit = u
		}
	}
	w.pending.Reset()
	w.mu.Unlock()
	if emit != "" && w.onURL != nil {
		w.onURL(emit)
	}
}

func (w *oauthOutputWatcher) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func (w *oauthOutputWatcher) scanLineLocked(rawLine string, complete bool) string {
	clean := strings.TrimSpace(ansiEscapeRE.ReplaceAllString(rawLine, ""))
	if clean == "" {
		return ""
	}
	low := strings.ToLower(clean)
	hasPromptHint := strings.Contains(low, "browser") ||
		strings.Contains(low, "authorize") ||
		strings.Contains(low, "opening this url") ||
		strings.Contains(low, "open this url") ||
		strings.Contains(low, "visit") ||
		strings.Contains(low, "login")

	if u := extractOAuthURL(clean, hasPromptHint || w.recentPrompt); u != "" {
		return u
	}
	if complete {
		w.recentPrompt = hasPromptHint
	}
	return ""
}

func extractOAuthURL(line string, allowGenericHTTPS bool) string {
	matches := httpURLRE.FindAllString(line, -1)
	for _, raw := range matches {
		u := strings.TrimRight(raw, ".,;:")
		low := strings.ToLower(u)
		// Never open bare local OAuth callback listeners.
		if strings.HasPrefix(low, "http://127.0.0.1") || strings.HasPrefix(low, "http://localhost") || strings.HasPrefix(low, "http://[::1]") {
			continue
		}
		if isLikelyOAuthAuthorizeURL(low) || (allowGenericHTTPS && strings.HasPrefix(low, "https://")) {
			return u
		}
	}
	return ""
}

func isLikelyOAuthAuthorizeURL(lowURL string) bool {
	for _, kw := range []string{"response_type=", "client_id=", "redirect_uri=", "code_challenge=", "/authorize", "/oauth", "/login", "auth."} {
		if strings.Contains(lowURL, kw) {
			return true
		}
	}
	return false
}

func summarizeCLIError(raw string) string {
	clean := ansiEscapeRE.ReplaceAllString(raw, "")
	var lines []string
	for _, line := range strings.Split(clean, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "WARNING: proceeding, even though") {
			continue
		}
		lines = append(lines, t)
	}
	if len(lines) == 0 {
		return ""
	}
	// Prefer the most informative error line rather than trailing stack noise.
	for _, l := range lines {
		low := strings.ToLower(l)
		if strings.HasPrefix(low, "error:") || strings.Contains(low, "does not support oauth") || strings.Contains(low, "not found") || strings.Contains(low, "no mcp server") {
			return l
		}
	}
	return lines[len(lines)-1]
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if rem := b.max - b.buf.Len(); rem > 0 {
		b.buf.Write(p[:min(rem, len(p))])
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }
func (b *limitedBuffer) Bytes() []byte  { return b.buf.Bytes() }

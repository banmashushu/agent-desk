package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/view"
)

const (
	mcpOAuthWaitDelay = 500 * time.Millisecond
	mcpOAuthMaxOutput = 32 << 10
)

var ansiEscapeRE = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)

// newMCPOAuthRunner runs the provider's native `mcp login <name>` CLI command
// so the CLI opens the user's default browser to the MCP server's OAuth consent
// screen, receives the localhost OAuth callback, and stores credentials in the
// provider's own credential store.
func newMCPOAuthRunner(tools config.Tools, env []string) view.MCPOAuthRunner {
	return func(ctx context.Context, provider agent.Provider, serverName string) error {
		serverName = strings.TrimSpace(serverName)
		if serverName == "" {
			return errors.New("server name is required")
		}
		bin, args, err := mcpOAuthCommand(provider, tools, serverName)
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = env
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error {
			if cmd.Process != nil {
				return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
			return nil
		}
		cmd.WaitDelay = mcpOAuthWaitDelay
		out := &limitedBuffer{max: mcpOAuthMaxOutput}
		cmd.Stdout = out
		cmd.Stderr = out

		runErr := cmd.Run()
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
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

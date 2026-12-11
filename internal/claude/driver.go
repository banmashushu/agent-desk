package claude

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/proc"
)

// stopGrace is how long Claude Code gets to exit before it is killed.
const stopGrace = 1 * time.Second

// baseArgs run Claude Code headless on the user's own login: stream-json
// both ways, and every permission question sent to agent-desk, which asks
// the user. Never --bare, which would skip the login. modeArgs add the
// permission mode.
var baseArgs = []string{
	"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
	"--include-partial-messages", "--permission-prompt-tool", "stdio",
	"--prompt-suggestions", "true",
}

var (
	sessionIDRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	// modelRE takes names such as "opus" or "claude-opus-5-5[1m]", and never
	// something that reads as a flag.
	modelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\[\]-]*$`)
)

// Driver starts Claude Code sessions, one process each.
type Driver struct {
	// Path is the claude executable.
	Path string
	// Env is the process environment, without API credentials, so Claude
	// Code uses the user's subscription.
	Env    []string
	Logger *slog.Logger
	// OnRateLimits receives the usage windows sessions report. It must not
	// block.
	OnRateLimits func(RateLimits)
	// Chrome reports whether to enable Claude in Chrome for started sessions.
	// When non-nil and returning true (and not in PermissionPlan), open passes
	// --chrome. When false or nil, no Chrome flag is passed so older claude CLIs
	// and custom ProtocolClaude wrappers remain compatible.
	Chrome func() bool

	// spawn starts a process; tests replace it.
	spawn func(proc.Spec) (process, error)

	mu sync.Mutex
	// models are those Claude Code offered last, kept for the pickers.
	models []agent.Model
	// skills are the commands/skills Claude Code reported at initialize.
	skills []agent.Skill
}

// process is a running Claude Code.
type process struct {
	stdio io.ReadWriteCloser
	stop  func()
	// stderr is what it printed to stderr lately.
	stderr func() string
}

var (
	_ agent.Driver      = (*Driver)(nil)
	_ agent.Forker      = (*Driver)(nil)
	_ agent.ModelLister = (*Driver)(nil)
	_ agent.SkillLister = (*Driver)(nil)
)

// Start begins a new session.
func (d *Driver) Start(ctx context.Context, opts agent.StartOptions) (agent.Session, error) {
	id, err := newSessionID()
	if err != nil {
		return nil, err
	}
	return d.open(ctx, id, []string{"--session-id", id}, opts)
}

// Resume continues the session with the given ID. Claude Code remembers
// it, but does not replay it: the transcript is agent-desk's own.
func (d *Driver) Resume(ctx context.Context, id string, opts agent.StartOptions) (agent.Session, error) {
	if !sessionIDRE.MatchString(id) {
		return nil, fmt.Errorf("claude: %q is not a session ID", id)
	}
	return d.open(ctx, id, []string{"--resume", id}, opts)
}

// Fork starts a new Claude Code session branched from an existing session ID.
// Claude Code assigns a fresh session ID and reports it in system/init.
func (d *Driver) Fork(ctx context.Context, id string, opts agent.StartOptions) (agent.Session, error) {
	if !sessionIDRE.MatchString(id) {
		return nil, fmt.Errorf("claude: %q is not a session ID", id)
	}
	return d.open(ctx, "", []string{"--resume", id, "--fork-session"}, opts)
}

func (d *Driver) open(ctx context.Context, id string, extra []string, opts agent.StartOptions) (agent.Session, error) {
	args := append(append(slices.Clone(baseArgs), modeArgs(opts.Permission)...), extra...)
	if d.Chrome != nil && opts.Permission != agent.PermissionPlan && d.Chrome() {
		args = append(args, "--chrome")
	}
	if e := effortOf(opts.Effort); e != "" {
		args = append(args, "--effort", e)
	}
	if opts.Model != "" {
		if !modelRE.MatchString(opts.Model) {
			return nil, fmt.Errorf("claude: %q is not a model name", opts.Model)
		}
		args = append(args, "--model", opts.Model)
	}
	extraSkills, skillDirs := extraAgentSkills(opts.Cwd)
	var appendPrompts []string
	if prompt := formatExtraSkillsPrompt(extraSkills); prompt != "" {
		appendPrompts = append(appendPrompts, prompt)
	}
	mcpName := ""
	if opts.MCP != nil && strings.TrimSpace(opts.MCP.Name) != "" {
		mcpName = strings.TrimSpace(opts.MCP.Name)
		appendPrompts = append(appendPrompts, formatUpdatePlanPrompt(mcpName))
	}
	if len(appendPrompts) > 0 {
		args = append(args, "--append-system-prompt", strings.Join(appendPrompts, "\n\n"))
	}
	for _, dir := range skillDirs {
		args = append(args, "--add-dir", dir)
	}
	cleanup := func() {}
	if opts.MCP != nil {
		path, remove, err := writeMCPConfig(opts.MCP)
		if err != nil {
			return nil, err
		}
		args, cleanup = append(args, "--mcp-config", path), remove
	}
	spawn := d.spawn
	if spawn == nil {
		spawn = d.spawnProcess
	}
	env := d.Env
	if len(opts.Env) > 0 {
		env = append(slices.Clone(d.Env), opts.Env...)
	}
	p, err := spawn(proc.Spec{Path: d.Path, Args: args, Dir: opts.Cwd, Env: env})
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("claude: start: %w", err)
	}
	stop := p.stop
	p.stop = func() {
		if stop != nil {
			stop()
		}
		cleanup()
	}
	s := newSession(p.stdio, sessionOptions{
		ID: id, Cwd: opts.Cwd, OnEvent: opts.OnEvent, OnRateLimits: d.OnRateLimits,
		Stop: p.stop, Logger: d.logger(), Starting: true, Effort: effortOf(opts.Effort),
		Permission: opts.Permission, ExtraSkills: extraSkills, MCPName: mcpName,
	})
	if err := s.initialize(ctx); err != nil {
		return nil, startFailed(ctx, s, p, err)
	}
	if err := s.markReady(); err != nil {
		return nil, startFailed(ctx, s, p, err)
	}
	d.remember(s.listedModels())
	d.rememberSkills(s.listedSkills())
	// Claude Code has read its MCP config: the token need not wait on disk,
	// where other agents' commands could read it.
	cleanup()
	if id != "" {
		s.mu.Lock()
		s.emitLocked(agent.SessionStarted{ProviderID: id})
		s.mu.Unlock()
	}
	return s, nil
}

// startFailed ends a session that did not start and says why: what Claude
// Code printed while starting, such as that it is not logged in, holds no
// conversation yet.
func startFailed(ctx context.Context, s *session, p process, err error) error {
	select {
	case <-s.conn.Done():
	case <-ctx.Done(): // the start was abandoned: no reason to wait for
	case <-time.After(time.Second): // give it a moment to say why it exits
	}
	_ = s.Close()
	if p.stderr != nil {
		if why := strings.TrimSpace(tail(p.stderr(), 512)); why != "" {
			return fmt.Errorf("claude: start: %w (%s)", err, why)
		}
	}
	return fmt.Errorf("claude: start: %w", err)
}

// spawnProcess runs claude; once a session runs, its stderr goes to the log
// only at debug level, as it can hold what the agent saw.
func (d *Driver) spawnProcess(spec proc.Spec) (process, error) {
	p, err := proc.Start(spec)
	if err != nil {
		return process{}, err
	}
	go func() {
		<-p.Done()
		if err := p.Err(); err != nil {
			d.logger().Debug("claude: process ended", "error", err, "stderr", tail(p.StderrTail(), 2048))
		}
	}()
	return process{stdio: p.Stdio(), stop: func() { p.Stop(stopGrace) }, stderr: p.StderrTail}, nil
}

func (d *Driver) logger() *slog.Logger {
	if d.Logger != nil {
		return d.Logger
	}
	return slog.Default()
}

// newSessionID returns a random version 4 UUID.
func newSessionID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errors.New("claude: no randomness for a session ID")
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// formatUpdatePlanPrompt instructs Claude Code to maintain a live task
// progress checklist via Agent Desk's built-in MCP update_plan tool, matching
// Claude Desktop's checklist UX in headless stream-json sessions.
func formatUpdatePlanPrompt(mcpName string) string {
	tool := "mcp__" + mcpName + "__update_plan"
	return fmt.Sprintf(
		"Task progress checklist: For multi-step tasks (3+ distinct steps), call %s to show a live progress checklist in Agent Desk. "+
			"Call it once with items=[{\"content\": \"short step title\", \"status\": \"in_progress\"|\"pending\"|\"done\"}] (3-8 concise steps, one in_progress at a time), "+
			"then call %s with {\"advance\": true} (or done/start 1-based indices, or updated items) as you finish each step. Skip it for simple 1-2 step questions.",
		tool, tool,
	)
}

// tail returns the last n bytes of s.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// writeMCPConfig puts agent-desk's MCP server, with the session's token, in
// a file only the user can read: on the command line the token would show
// to every process. remove deletes it.
func writeMCPConfig(m *agent.MCPServer) (path string, remove func(), err error) {
	dir, err := os.MkdirTemp("", "agent-desk-mcp-")
	if err != nil {
		return "", nil, fmt.Errorf("claude: mcp config: %w", err)
	}
	remove = func() { _ = os.RemoveAll(dir) }
	cfg := map[string]any{"mcpServers": map[string]any{
		m.Name: map[string]any{"type": "http", "url": m.URL, "headers": map[string]string{"Authorization": "Bearer " + m.Token}},
	}}
	data, err := json.Marshal(cfg)
	if err == nil {
		err = os.Chmod(dir, 0o700)
	}
	if err == nil {
		path = filepath.Join(dir, "mcp.json")
		err = os.WriteFile(path, data, 0o600)
	}
	if err != nil {
		remove()
		return "", nil, fmt.Errorf("claude: mcp config: %w", err)
	}
	return path, remove, nil
}

// Models lists the models Claude Code offers. A started session's list is
// kept; without one, a Claude Code started just to ask gives it.
func (d *Driver) Models(ctx context.Context) ([]agent.Model, error) {
	d.mu.Lock()
	kept := slices.Clone(d.models)
	d.mu.Unlock()
	if len(kept) > 0 {
		return kept, nil
	}
	spawn := d.spawn
	if spawn == nil {
		spawn = d.spawnProcess
	}
	// Only to ask: in a neutral folder, and without the user's MCP servers,
	// which would start for a session nobody uses.
	args := append(append(slices.Clone(baseArgs), modeArgs(agent.PermissionAsk)...), "--strict-mcp-config")
	p, err := spawn(proc.Spec{Path: d.Path, Args: args, Dir: os.TempDir(), Env: d.Env})
	if err != nil {
		return nil, fmt.Errorf("claude: list models: %w", err)
	}
	s := newSession(p.stdio, sessionOptions{Stop: p.stop, Logger: d.logger(), Starting: true})
	if err := s.initialize(ctx); err != nil {
		return nil, startFailed(ctx, s, p, err)
	}
	models := s.listedModels()
	_ = s.Close()
	d.remember(models)
	return models, nil
}

func (d *Driver) remember(models []agent.Model) {
	if len(models) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.models = slices.Clone(models)
}

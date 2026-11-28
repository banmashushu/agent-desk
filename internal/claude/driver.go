package claude

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/proc"
)

// stopGrace is how long Claude Code gets to exit before it is killed.
const stopGrace = 2 * time.Second

// baseArgs run Claude Code headless on the user's own login: stream-json
// both ways, and every permission question sent to agent-desk, which asks
// the user. Never --bare, which would skip the login.
var baseArgs = []string{
	"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
	"--include-partial-messages", "--permission-prompt-tool", "stdio", "--permission-mode", "manual",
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

	// spawn starts a process; tests replace it.
	spawn func(proc.Spec) (process, error)
}

// process is a running Claude Code.
type process struct {
	stdio io.ReadWriteCloser
	stop  func()
	// stderr is what it printed to stderr lately.
	stderr func() string
}

var _ agent.Driver = (*Driver)(nil)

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

func (d *Driver) open(ctx context.Context, id string, extra []string, opts agent.StartOptions) (agent.Session, error) {
	args := append(append([]string(nil), baseArgs...), extra...)
	if opts.Model != "" {
		if !modelRE.MatchString(opts.Model) {
			return nil, fmt.Errorf("claude: %q is not a model name", opts.Model)
		}
		args = append(args, "--model", opts.Model)
	}
	spawn := d.spawn
	if spawn == nil {
		spawn = d.spawnProcess
	}
	p, err := spawn(proc.Spec{Path: d.Path, Args: args, Dir: opts.Cwd, Env: d.Env})
	if err != nil {
		return nil, fmt.Errorf("claude: start: %w", err)
	}
	s := newSession(p.stdio, sessionOptions{
		ID: id, Cwd: opts.Cwd, OnEvent: opts.OnEvent, OnRateLimits: d.OnRateLimits,
		Stop: p.stop, Logger: d.logger(), Starting: true,
	})
	if err := s.initialize(ctx); err != nil {
		return nil, startFailed(ctx, s, p, err)
	}
	if err := s.markReady(); err != nil {
		return nil, startFailed(ctx, s, p, err)
	}
	s.mu.Lock()
	s.emitLocked(agent.SessionStarted{ProviderID: id})
	s.mu.Unlock()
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

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

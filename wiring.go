package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/internal/claude"
	"agent-desk/internal/codex"
	"agent-desk/internal/gitx"
	"agent-desk/internal/proc"
	"agent-desk/internal/quota"
	"agent-desk/internal/session"
	"agent-desk/internal/store"
)

const (
	appVersion       = "0.1.0"
	startTimeout     = 30 * time.Second
	shellTimeout     = 5 * time.Second
	quotaRefreshTick = 5 * time.Minute
	// maxCodexRestarts is how often a crashed app server is started again.
	maxCodexRestarts = 3
)

var errCodexStarting = errors.New("the Codex app server is not running")

// lazyCodex is the Codex app server's client before, between and after its
// runs. Account calls fail at once while no server runs; sessions wait for
// one that is starting.
type lazyCodex struct {
	client atomic.Pointer[codex.Client]

	mu    sync.Mutex
	ready chan struct{} // closed while a client is set
	gone  chan struct{} // closed once no server will run again
	once  sync.Once
}

func newLazyCodex() *lazyCodex {
	return &lazyCodex{ready: make(chan struct{}), gone: make(chan struct{})}
}

// set makes c the client, or none when c is nil.
func (l *lazyCodex) set(c *codex.Client) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.client.Store(c)
	select {
	case <-l.ready:
		if c == nil {
			l.ready = make(chan struct{})
		}
	default:
		if c != nil {
			close(l.ready)
		}
	}
}

// giveUp tells waiting sessions that no server is coming.
func (l *lazyCodex) giveUp() { l.once.Do(func() { close(l.gone) }) }

// Client returns the running server's client, waiting while one starts.
func (l *lazyCodex) Client(ctx context.Context) (*codex.Client, error) {
	for {
		if c := l.client.Load(); c != nil {
			return c, nil
		}
		l.mu.Lock()
		ready := l.ready
		l.mu.Unlock()
		select {
		case <-ready:
		case <-l.gone:
			return nil, errCodexStarting
		case <-ctx.Done():
			return nil, errCodexStarting
		}
	}
}

func (l *lazyCodex) RateLimits(ctx context.Context) (codex.RateLimits, error) {
	c := l.client.Load()
	if c == nil {
		return codex.RateLimits{}, errCodexStarting
	}
	return c.RateLimits(ctx)
}

func (l *lazyCodex) ConsumeResetCredit(ctx context.Context, creditID, key string) (codex.Outcome, error) {
	c := l.client.Load()
	if c == nil {
		return "", errCodexStarting
	}
	return c.ConsumeResetCredit(ctx, creditID, key)
}

// engine is what main starts and must stop.
type engine struct {
	logger    *slog.Logger
	env       []string
	codexPath string
	lazy      *lazyCodex
	quotas    *quota.Service
	sessions  *session.Manager
	agents    *orchestration
	desk      *app.Desk

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	server   *codex.Server
	restarts int
}

// newEngine sets up what the window needs without waiting on any agent:
// the Codex app server starts later, in start.
func newEngine(logger *slog.Logger) (*engine, error) {
	ctx, cancel := context.WithCancel(context.Background())
	e := &engine{logger: logger, env: agentEnv(logger), ctx: ctx, cancel: cancel}
	opts := quota.Options{Logger: logger}
	if l := openLedger(logger); l != nil {
		opts.Ledger = l
	}
	drivers := map[agent.Provider]agent.Driver{}
	if path, err := proc.LookPath("codex", envValue(e.env, "PATH")); err == nil {
		e.codexPath, e.lazy = path, newLazyCodex()
		opts.Codex = e.lazy
		drivers[agent.Codex] = codex.NewDriver(e.lazy.Client)
	} else {
		logger.Warn("codex not found; Codex sessions and quota are off", "error", err)
	}
	if path, err := proc.LookPath("claude", envValue(e.env, "PATH")); err == nil {
		drivers[agent.Claude] = &claude.Driver{
			Path: path, Env: e.env, Logger: logger,
			// Each session's usage events keep Claude's quota current.
			OnRateLimits: func(rl claude.RateLimits) { e.quotas.ApplyClaudeUpdate(rl) },
		}
	} else {
		logger.Warn("claude not found; Claude sessions are off", "error", err)
	}
	if cli, ok := quota.FindCodexBar(quota.DefaultCodexBarPath); ok {
		opts.Claude = quota.CodexBar{Path: cli, Env: e.env}
	}
	e.quotas = quota.NewService(opts)
	sessions, err := openSessions(logger)
	if err != nil {
		cancel()
		return nil, err
	}
	e.agents = startOrchestration(logger)
	e.sessions = session.NewManager(session.Options{
		Store: sessions, Drivers: drivers, Logger: logger,
		MCP: e.agents.issue, OnTurnEnded: e.agents.turnEnded,
		OnSend: e.agents.userSent, OnInterrupt: e.agents.interrupted,
	})
	e.desk = app.NewDesk(e.sessions, e.quotas)
	if worktrees := findWorktrees(e.env, logger); worktrees != nil {
		e.agents.attach(e.sessions, logger, worktrees)
		e.desk = e.desk.WithWorktrees(worktrees).WithChanges(changes.New(worktrees.Git, time.Now))
	} else {
		e.agents.attach(e.sessions, logger, nil)
	}
	return e, nil
}

// start starts the Codex app server, then keeps the quota fresh. It runs on
// its own goroutine; the window is already open.
func (e *engine) start() {
	if e.codexPath != "" {
		e.startCodex()
	}
	e.desk.RefreshQuotas()
	ticker := time.NewTicker(quotaRefreshTick)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			e.desk.RefreshQuotas()
		case <-e.ctx.Done():
			return
		}
	}
}

func (e *engine) startCodex() {
	ctx, cancel := context.WithTimeout(e.ctx, startTimeout)
	defer cancel()
	home, _ := os.UserHomeDir()
	srv, err := codex.StartServer(ctx, codex.ServerOptions{
		Path: e.codexPath, Env: e.env, Dir: home, Version: appVersion,
		Client: codex.Options{Logger: e.logger, OnRateLimitsUpdated: e.quotas.ApplyCodexUpdate},
	})
	if err != nil {
		e.logger.Warn("codex app server did not start; Codex sessions and quota are off", "error", err)
		e.lazy.giveUp()
		return
	}
	e.mu.Lock()
	if e.ctx.Err() != nil {
		e.mu.Unlock()
		srv.Stop() // the app quit while the server was starting
		return
	}
	e.server = srv
	e.mu.Unlock()
	e.lazy.set(srv.Client())
	go e.watchCodex(srv)
}

// watchCodex starts the app server again when it stops on its own, a few
// times. Its sessions resume on their next message.
func (e *engine) watchCodex(srv *codex.Server) {
	select {
	case <-srv.Done():
	case <-e.ctx.Done():
		return
	}
	if e.ctx.Err() != nil {
		return
	}
	e.lazy.set(nil)
	e.desk.RefreshQuotas()
	e.mu.Lock()
	e.restarts++
	n := e.restarts
	e.mu.Unlock()
	if n > maxCodexRestarts {
		e.logger.Warn("the Codex app server keeps stopping; Codex is off until agent-desk restarts")
		e.lazy.giveUp()
		return
	}
	e.logger.Warn("the Codex app server stopped; starting it again", "attempt", n)
	select {
	case <-time.After(time.Duration(n) * 2 * time.Second):
		e.startCodex()
	case <-e.ctx.Done():
	}
}

// shutdown ends the sessions, then stops the refreshes and the Codex app
// server.
func (e *engine) shutdown() {
	e.sessions.Close()
	e.agents.close(e.logger)
	e.cancel()
	e.mu.Lock()
	srv := e.server
	e.server = nil
	e.mu.Unlock()
	if srv != nil {
		srv.Stop()
	}
}

// findWorktrees is how sessions get their own git worktrees, under
// ~/.agent-desk/worktrees; nil without git or a home directory.
func findWorktrees(env []string, logger *slog.Logger) *gitx.Worktrees {
	path, err := proc.LookPath("git", envValue(env, "PATH"))
	if err != nil {
		logger.Warn("git not found; sessions cannot get their own worktrees", "error", err)
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return &gitx.Worktrees{Git: gitx.Git{Path: path, Env: env}, Root: filepath.Join(home, ".agent-desk", "worktrees")}
}

// openSessions opens the session store in ~/.agent-desk. When it cannot,
// sessions live in a temporary directory for this run.
func openSessions(logger *slog.Logger) (*store.Sessions, error) {
	if home, err := os.UserHomeDir(); err == nil {
		s, err := store.OpenSessions(filepath.Join(home, ".agent-desk"))
		if err == nil {
			return s, nil
		}
		logger.Warn("session store unreadable; sessions will not be kept", "error", err)
	}
	dir, err := os.MkdirTemp("", "agent-desk-sessions-")
	if err != nil {
		return nil, fmt.Errorf("no directory to keep sessions in: %w", err)
	}
	return store.OpenSessions(dir)
}

// openLedger returns the reset-credit ledger, or a nil Ledger interface when
// it cannot be read: a nil *store.Ledger in the interface would not be nil.
func openLedger(logger *slog.Logger) quota.Ledger {
	home, err := os.UserHomeDir()
	if err != nil {
		logger.Warn("no home directory; reset cards are off", "error", err)
		return nil
	}
	ledger, err := store.OpenLedger(filepath.Join(home, ".agent-desk", "reset-credits.json"), time.Now)
	if err != nil {
		logger.Warn("reset-credit ledger unreadable; reset cards are off", "error", err)
		return nil
	}
	return ledger
}

// agentEnv is the environment for the agents' programs: the login shell's
// PATH, which an app opened from the Finder lacks, and no API credentials.
func agentEnv(logger *slog.Logger) []string {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), shellTimeout)
	defer cancel()
	path, err := proc.LoginPath(ctx, shell)
	if err != nil {
		logger.Warn("login shell PATH unavailable; using a fallback", "error", err)
		path = proc.FallbackPath(os.Getenv("PATH"))
	}
	return proc.WithPath(proc.CleanEnv(os.Environ()), path)
}

func envValue(env []string, name string) string {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			return v
		}
	}
	return ""
}

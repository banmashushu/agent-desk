package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent-desk/internal/app"
	"agent-desk/internal/codex"
	"agent-desk/internal/proc"
	"agent-desk/internal/quota"
	"agent-desk/internal/store"
)

const (
	appVersion       = "0.1.0"
	startTimeout     = 30 * time.Second
	shellTimeout     = 5 * time.Second
	quotaRefreshTick = 5 * time.Minute
)

var errCodexStarting = errors.New("the Codex app server is not running")

// lazyCodex is the Codex account before and after its app server runs:
// while it does not, every call fails with errCodexStarting.
type lazyCodex struct{ client atomic.Pointer[codex.Client] }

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
	desk      *app.Desk

	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	server *codex.Server
}

// newEngine sets up what the window needs without waiting on any agent:
// the Codex app server starts later, in start.
func newEngine(logger *slog.Logger) *engine {
	ctx, cancel := context.WithCancel(context.Background())
	e := &engine{logger: logger, env: agentEnv(logger), ctx: ctx, cancel: cancel}
	opts := quota.Options{Logger: logger}
	if l := openLedger(logger); l != nil {
		opts.Ledger = l
	}
	if path, err := proc.LookPath("codex", envValue(e.env, "PATH")); err == nil {
		e.codexPath, e.lazy = path, &lazyCodex{}
		opts.Codex = e.lazy
	} else {
		logger.Warn("codex not found; Codex quota is off", "error", err)
	}
	if cli, ok := quota.FindCodexBar(quota.DefaultCodexBarPath); ok {
		opts.Claude = quota.CodexBar{Path: cli, Env: e.env}
	}
	e.quotas = quota.NewService(opts)
	e.desk = app.NewDesk(app.NewDemo(time.Now), e.quotas)
	return e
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
		e.logger.Warn("codex app server did not start; Codex quota is off", "error", err)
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
	e.lazy.client.Store(srv.Client())
	go e.watchCodex(srv)
}

// watchCodex notes when the app server stops on its own.
func (e *engine) watchCodex(srv *codex.Server) {
	select {
	case <-srv.Done():
		if e.ctx.Err() == nil {
			e.lazy.client.Store(nil)
			e.logger.Warn("the Codex app server stopped; Codex quota is off until agent-desk restarts")
			e.desk.RefreshQuotas()
		}
	case <-e.ctx.Done():
	}
}

// shutdown stops the refreshes and the Codex app server.
func (e *engine) shutdown() {
	e.cancel()
	e.mu.Lock()
	srv := e.server
	e.server = nil
	e.mu.Unlock()
	if srv != nil {
		srv.Stop()
	}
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

package codex

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/proc"
)

const (
	stopGrace        = 1 * time.Second
	maxNotifiedTurns = 256
)

// ServerOptions configures StartServer.
type ServerOptions struct {
	// Path is the codex program.
	Path string
	// Env is the server's whole environment, already cleaned of API
	// credentials (see proc.CleanEnv).
	Env []string
	// Dir is the working directory of the server process.
	Dir string
	// Version is agent-desk's version, sent in the handshake.
	Version string
	// Client configures the connection.
	Client Options
}

// Server is a running `codex app-server` and the client connected to it.
type Server struct {
	process   *proc.Process
	serverPID int
	client    *Client
	env       []string
	log       *slog.Logger
	notifyCmd []string

	isCUARunning func() bool
	runNotify    func(ctx context.Context, cmd []string, threadID, turnID string, env []string, log *slog.Logger)
	findHelpers  func(serverPID int) []helperProc
	killHelpers  func(serverPID int, candidates []helperProc, grace time.Duration, log *slog.Logger)

	done        chan struct{}
	stop        sync.Once
	cleanupOnce sync.Once

	mu             sync.Mutex
	trackedHelpers map[int]helperProc
	notifiedTurns  map[string]struct{}
	exitActive     []activeTurn
	exitHelpers    map[int]helperProc
}

// StartServer starts `codex app-server` and completes the handshake.
func StartServer(ctx context.Context, opts ServerOptions) (*Server, error) {
	if opts.Path == "" {
		return nil, errors.New("codex: no path to the codex program")
	}
	p, err := proc.Start(proc.Spec{Path: opts.Path, Args: []string{"app-server"}, Dir: opts.Dir, Env: opts.Env})
	if err != nil {
		return nil, fmt.Errorf("codex: start app server: %w", err)
	}
	s := &Server{
		process:        p,
		serverPID:      p.PID(),
		env:            opts.Env,
		log:            logger(opts.Client.Logger),
		notifyCmd:      resolveComputerUseNotifyCmd(opts.Env),
		isCUARunning:   isCodexComputerUseRunning,
		runNotify:      runComputerUseTurnEnded,
		findHelpers:    findCodexHelperChildren,
		killHelpers:    terminateCodexHelpers,
		done:           make(chan struct{}),
		trackedHelpers: map[int]helperProc{},
		notifiedTurns:  map[string]struct{}{},
		exitHelpers:    map[int]helperProc{},
	}
	clientOpts := opts.Client
	prevTurnEnded := clientOpts.onTurnEnded
	clientOpts.onTurnEnded = func(threadID, turnID string, status agent.Status) {
		if prevTurnEnded != nil {
			prevTurnEnded(threadID, turnID, status)
		}
		s.handleTurnEnded(threadID, turnID, status)
	}
	prevThreadsIdle := clientOpts.onThreadsIdle
	clientOpts.onThreadsIdle = func() {
		if prevThreadsIdle != nil {
			prevThreadsIdle()
		}
		s.handleThreadsIdle()
	}
	s.client = NewClient(p.Stdio(), clientOpts)
	go s.watch()
	if err := s.client.Initialize(ctx, opts.Version); err != nil {
		// stderr can hold account details: only at debug level, and only its end.
		logger(opts.Client.Logger).Debug("codex: app server failed to start", "stderr", lastBytes(p.StderrTail(), 2048))
		s.Stop()
		return nil, err
	}
	return s, nil
}

// Client returns the client connected to the server.
func (s *Server) Client() *Client { return s.client }

// Done is closed once the server process has exited or its connection ended.
func (s *Server) Done() <-chan struct{} { return s.done }

// Stop closes the connection and stops the server process, notifying Codex
// Computer Use for any interrupted active turns and cleaning up detached
// helper children (such as node_repl) spawned in their own process groups.
func (s *Server) Stop() {
	s.stop.Do(func() {
		s.stageExitCleanup()
		_ = s.client.Close()
		s.process.Stop(stopGrace)
		s.cleanupAfterExit()
	})
	select {
	case <-s.done:
	case <-time.After(500 * time.Millisecond):
	}
}

func (s *Server) watch() {
	select {
	case <-s.process.Done():
		s.stageExitCleanup()
		_ = s.client.Close()
		s.process.Stop(stopGrace)
	case <-s.client.Done():
		s.stageExitCleanup()
		s.process.Stop(stopGrace)
	}
	s.cleanupAfterExit()
	close(s.done)
}

func (s *Server) stageExitCleanup() {
	var active []activeTurn
	if s.client != nil {
		active = s.client.activeTurns()
	}
	helpers := s.snapshotHelpers()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exitHelpers == nil {
		s.exitHelpers = map[int]helperProc{}
	}
	for _, a := range active {
		s.exitActive = append(s.exitActive, a)
	}
	for _, h := range helpers {
		s.exitHelpers[h.pid] = h
	}
}

func (s *Server) handleTurnEnded(threadID, turnID string, _ agent.Status) {
	go func() {
		s.recordHelpers()
		s.notifyTurnEndedOnce(context.Background(), threadID, turnID)
	}()
}

func (s *Server) handleThreadsIdle() {
	go func() {
		if s.client != nil && s.client.threadCount() > 0 {
			return
		}
		helpers := s.snapshotHelpers()
		if len(helpers) == 0 {
			return
		}
		// Re-check right before signalling so a newly opened thread's helpers are left intact.
		if s.client != nil && s.client.threadCount() > 0 {
			return
		}
		if s.killHelpers != nil {
			s.killHelpers(s.serverPID, helpers, helperStopGrace, s.log)
		}
		s.mu.Lock()
		for _, h := range helpers {
			delete(s.trackedHelpers, h.pid)
		}
		s.mu.Unlock()
	}()
}

func (s *Server) processExited() bool {
	if s.process == nil {
		return false
	}
	select {
	case <-s.process.Done():
		return true
	default:
		return false
	}
}

func (s *Server) recordHelpers() {
	if s.findHelpers == nil || s.serverPID <= 0 || s.processExited() {
		return
	}
	found := s.findHelpers(s.serverPID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trackedHelpers == nil {
		s.trackedHelpers = map[int]helperProc{}
	}
	if len(found) == 0 {
		clear(s.trackedHelpers)
		return
	}
	live := make(map[int]struct{}, len(found))
	for _, h := range found {
		s.trackedHelpers[h.pid] = h
		live[h.pid] = struct{}{}
	}
	for pid := range s.trackedHelpers {
		if _, ok := live[pid]; !ok {
			delete(s.trackedHelpers, pid)
		}
	}
}

func (s *Server) snapshotHelpers() []helperProc {
	if s.findHelpers != nil && s.serverPID > 0 {
		s.recordHelpers()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.trackedHelpers) == 0 {
		return nil
	}
	out := make([]helperProc, 0, len(s.trackedHelpers))
	for _, h := range s.trackedHelpers {
		out = append(out, h)
	}
	return out
}

func (s *Server) notifyTurnEndedOnce(ctx context.Context, threadID, turnID string) {
	if len(s.notifyCmd) == 0 || threadID == "" || s.runNotify == nil {
		return
	}
	if s.isCUARunning != nil && !s.isCUARunning() {
		return
	}
	key := threadID + "\x00" + turnID
	s.mu.Lock()
	if _, already := s.notifiedTurns[key]; already {
		s.mu.Unlock()
		return
	}
	if len(s.notifiedTurns) >= maxNotifiedTurns {
		clear(s.notifiedTurns)
	}
	s.notifiedTurns[key] = struct{}{}
	s.mu.Unlock()

	s.runNotify(ctx, s.notifyCmd, threadID, turnID, s.env, s.log)
}

func (s *Server) cleanupAfterExit() {
	s.cleanupOnce.Do(func() {
		s.mu.Lock()
		active := append([]activeTurn(nil), s.exitActive...)
		helpers := make([]helperProc, 0, len(s.exitHelpers))
		for _, h := range s.exitHelpers {
			helpers = append(helpers, h)
		}
		s.mu.Unlock()

		for _, t := range active {
			s.notifyTurnEndedOnce(context.Background(), t.threadID, t.turnID)
		}
		if len(helpers) > 0 && s.killHelpers != nil {
			s.killHelpers(s.serverPID, helpers, helperStopGrace, s.log)
		}
	})
}

func logger(l *slog.Logger) *slog.Logger {
	if l != nil {
		return l
	}
	return slog.Default()
}

// lastBytes returns at most n bytes from the end of s.
func lastBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

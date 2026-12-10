package codex

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"agent-desk/internal/proc"
)

const stopGrace = 1 * time.Second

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
	process *proc.Process
	client  *Client
	done    chan struct{}
	stop    sync.Once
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
	s := &Server{process: p, client: NewClient(p.Stdio(), opts.Client), done: make(chan struct{})}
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

// Stop closes the connection and stops the server process.
func (s *Server) Stop() {
	s.stop.Do(func() {
		_ = s.client.Close()
		s.process.Stop(stopGrace)
	})
	select {
	case <-s.done:
	case <-time.After(500 * time.Millisecond):
	}
}

func (s *Server) watch() {
	select {
	case <-s.process.Done():
		_ = s.client.Close()
	case <-s.client.Done():
		s.process.Stop(stopGrace)
	}
	close(s.done)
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

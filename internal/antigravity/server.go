// Package antigravity drives Google Antigravity CLI sessions over its
// Agent Client Protocol (ACP) stdio server (`agy acp --stdio`).
package antigravity

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/proc"
)

const stopGrace = 1 * time.Second

// ServerOptions configures StartServer.
type ServerOptions struct {
	// Name labels this ACP server in logs/errors (defaults to "antigravity").
	Name string
	// Path is the ACP-capable CLI binary (e.g. agy, opencode, gemini, zcode-acp-server).
	Path string
	// Args are the arguments passed to Path to launch its ACP stdio server.
	// When nil, defaults to []string{"acp", "--stdio"} for Antigravity compatibility.
	// Pass an explicit empty slice ([]string{}) for standalone *-acp binaries that take no args.
	Args []string
	// Env is the server's environment.
	Env []string
	// Dir is the working directory of the server process.
	Dir string
	// Version is agent-desk's version, sent in the ACP initialize handshake.
	Version string
	// Client configures the JSON-RPC connection.
	Client Options
}

// Server is a running ACP stdio process and the client connected to it.
type Server struct {
	process *proc.Process
	client  *Client
	done    chan struct{}
	stop    sync.Once
}

// StartServer starts an ACP stdio server and completes the ACP handshake.
func StartServer(ctx context.Context, opts ServerOptions) (*Server, error) {
	name := opts.Name
	if name == "" {
		name = "antigravity"
	}
	if opts.Path == "" {
		return nil, fmt.Errorf("%s: no path to the ACP program", name)
	}
	args := opts.Args
	if args == nil {
		args = []string{"acp", "--stdio"}
	}
	p, err := proc.Start(proc.Spec{
		Path: opts.Path,
		Args: args,
		Dir:  opts.Dir,
		Env:  opts.Env,
	})
	if err != nil {
		return nil, fmt.Errorf("%s: start acp server: %w", name, err)
	}
	clientOpts := opts.Client
	if strings.TrimSpace(clientOpts.Source) == "" {
		if strings.EqualFold(strings.TrimSpace(name), "antigravity") {
			clientOpts.Source = "antigravity"
		} else {
			clientOpts.Source = strings.ToLower(strings.TrimSpace(name))
		}
	}
	s := &Server{
		process: p,
		client:  NewClient(p.Stdio(), clientOpts),
		done:    make(chan struct{}),
	}
	go s.watch()
	if err := s.client.Initialize(ctx, opts.Version); err != nil {
		logger(opts.Client.Logger).Debug(name+": acp server failed to start", "stderr", lastBytes(p.StderrTail(), 2048))
		s.Stop()
		return nil, err
	}
	return s, nil
}

// Client returns the client connected to the ACP server.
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
		s.process.Stop(stopGrace)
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

func lastBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

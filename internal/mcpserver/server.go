// Package mcpserver is agent-desk's own MCP server, through which a
// session's agent hands work to other agents. It listens on localhost only;
// each session gets its own bearer token, good until its agent stops, and
// every call acts for the session whose token made it.
package mcpserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agent-desk/internal/agent"
	"agent-desk/internal/orchestrator"
)

// Name is the server's name as agents see it; their tools read
// mcp__agent_desk__create_agent and so on.
const Name = "agent_desk"

const (
	maxBody      = 1 << 20
	headerWait   = 10 * time.Second
	closeTimeout = 300 * time.Millisecond
)

// Agents starts child sessions and acts on them; see
// orchestrator.Orchestrator. Every call acts for callerID, on sessions
// under it only.
type Agents interface {
	CreateAgent(callerID string, req orchestrator.CreateRequest) (orchestrator.CreateResult, error)
	SendPrompt(callerID, id, prompt string) error
	AgentStatus(callerID, id string) (orchestrator.AgentInfo, error)
	AgentResult(callerID, id string) (orchestrator.AgentResult, error)
	ListAgents(callerID string) ([]orchestrator.AgentInfo, error)
	CancelAgent(callerID, id string) (int, error)
}

// Options configures a Server.
type Options struct {
	Agents        Agents
	Workspace     WorkspaceControlPlane
	Browser       BrowserController
	Computer      ComputerController
	SessionPolicy func(sessionID string) SessionPolicy
	Version       string
	Logger        *slog.Logger
}

// Server is the running MCP server.
type Server struct {
	opts Options
	log  *slog.Logger
	http *http.Server
	url  string

	mu sync.Mutex
	// tokens maps a token's hash to its session.
	tokens map[[sha256.Size]byte]string
	// plans tracks live update_plan checklist steps per session so advance/done/start
	// return accurate progress summaries to the agent.
	plans map[string][]agent.Step
}

// Start listens on a port of the loopback interface and serves.
func Start(opts Options) (*Server, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("mcpserver: listen: %w", err)
	}
	s := &Server{
		opts:   opts,
		log:    opts.Logger,
		tokens: map[[sha256.Size]byte]string{},
		plans:  map[string][]agent.Step{},
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	// Stateless: every request stands alone, and its token alone says which
	// session it acts for.
	handler := mcp.NewStreamableHTTPHandler(s.serverFor, &mcp.StreamableHTTPOptions{Stateless: true, MaxRequestBodyBytes: maxBody})
	verified := auth.RequireBearerToken(s.verify, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(handler)
	mux := http.NewServeMux()
	mux.Handle("/mcp", refuseBrowsers(verified))
	s.http = &http.Server{Handler: mux, ReadHeaderTimeout: headerWait}
	s.url = "http://" + ln.Addr().String() + "/mcp"
	go func() {
		if err := s.http.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.log.Warn("mcpserver: serving stopped", "error", err)
		}
	}()
	return s, nil
}

// Issue gives a session its own access, and a function that ends it.
func (s *Server) Issue(sessionID string) (*agent.MCPServer, func()) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		s.log.Warn("mcpserver: no randomness for a token; the session gets no access", "error", err)
		return nil, func() {}
	}
	token := hex.EncodeToString(raw[:])
	key := sha256.Sum256([]byte(token))
	s.mu.Lock()
	s.tokens[key] = sessionID
	s.mu.Unlock()
	var once sync.Once
	revoke := func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			delete(s.tokens, key)
			stillLive := false
			for _, id := range s.tokens {
				if id == sessionID {
					stillLive = true
					break
				}
			}
			if !stillLive {
				delete(s.plans, sessionID)
			}
		})
	}
	return &agent.MCPServer{Name: Name, URL: s.url, Token: token}, revoke
}

// Close stops serving promptly, force-closing lingering agent HTTP streams if
// graceful shutdown exceeds closeTimeout.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	if err := s.http.Shutdown(ctx); err != nil {
		_ = s.http.Close()
		return err
	}
	return nil
}

// verify looks the token up by its hash, so how long the lookup takes says
// nothing about the token.
func (s *Server) verify(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	key := sha256.Sum256([]byte(token))
	s.mu.Lock()
	id, ok := s.tokens[key]
	s.mu.Unlock()
	if !ok {
		return nil, auth.ErrInvalidToken
	}
	return &auth.TokenInfo{UserID: id}, nil
}

// serverFor is the MCP server of the session whose token the request has.
// It is made for each request: nothing kept outlives the token.
func (s *Server) serverFor(r *http.Request) *mcp.Server {
	info := auth.TokenInfoFromContext(r.Context())
	if info == nil || info.UserID == "" {
		return nil
	}
	return s.newServer(info.UserID)
}

// alive reports whether a session still holds a token: its agent runs.
func (s *Server) alive(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.tokens {
		if id == sessionID {
			return true
		}
	}
	return false
}

// refuseBrowsers turns away requests a web page makes (agents never send an
// Origin header) and non-loopback Host headers (preventing DNS rebinding).
func refuseBrowsers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" {
			http.Error(w, "browsers may not call this server", http.StatusForbidden)
			return
		}
		if !isLoopbackHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return false
	}
	if strings.HasPrefix(h, "[") {
		if stripped, _, err := net.SplitHostPort(h); err == nil {
			h = stripped
		} else if strings.HasSuffix(h, "]") {
			h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
		} else {
			return false
		}
	} else if stripped, _, err := net.SplitHostPort(h); err == nil {
		h = stripped
	}
	h = strings.ToLower(h)
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

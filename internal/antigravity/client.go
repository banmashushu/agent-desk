package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/jsonrpc"
)

const acpProtocolVersion = 1

// Options configures a Client. Every field is optional.
type Options struct {
	Logger *slog.Logger
	// Source labels slash commands reported by available_commands_update.
	// Empty defaults to "antigravity" for built-in Antigravity clients.
	Source string
}

// Client is a JSON-RPC connection to an `agy acp --stdio` server.
type Client struct {
	conn *jsonrpc.Conn
	opts Options

	mu       sync.Mutex
	sessions map[string]*acpSession
	loaders  map[string]*historyCollector
	gone     bool
	// commands caches slash commands reported by available_commands_update.
	commands []agent.Skill
}

// NewClient wraps rwc as an Antigravity ACP client. Call Initialize before
// opening sessions.
func NewClient(rwc io.ReadWriteCloser, opts Options) *Client {
	c := &Client{
		opts:     opts,
		sessions: map[string]*acpSession{},
		loaders:  map[string]*historyCollector{},
	}
	c.conn = jsonrpc.New(rwc, jsonrpc.Options{
		OnNotification: c.onNotification,
		OnRequest:      c.onRequest,
		Logger:         opts.Logger,
	})
	go c.watch()
	return c
}

// Initialize runs the ACP protocol version 1 handshake.
func (c *Client) Initialize(ctx context.Context, version string) error {
	if version == "" {
		version = "0.1.0"
	}
	params := map[string]any{
		"protocolVersion":    acpProtocolVersion,
		"clientCapabilities": map[string]any{},
		"clientInfo": map[string]any{
			"name":    "agent-desk",
			"version": version,
		},
	}
	var res struct {
		ProtocolVersion int `json:"protocolVersion"`
	}
	if err := c.call(ctx, "initialize", params, &res); err != nil {
		return fmt.Errorf("antigravity: initialize: %w", err)
	}
	return nil
}

// Close closes the ACP connection.
func (c *Client) Close() error { return c.conn.Close() }

// Done is closed when the connection ends.
func (c *Client) Done() <-chan struct{} { return c.conn.Done() }

func (c *Client) call(ctx context.Context, method string, params, result any) error {
	err := c.conn.Call(ctx, method, params, result)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, jsonrpc.ErrClosed):
		return fmt.Errorf("antigravity: %s: %w", method, agent.ErrClosed)
	default:
		return fmt.Errorf("antigravity: %s: %w", method, err)
	}
}

func (c *Client) notify(method string, params any) error {
	err := c.conn.Notify(method, params)
	if errors.Is(err, jsonrpc.ErrClosed) {
		return fmt.Errorf("antigravity: %s: %w", method, agent.ErrClosed)
	}
	return err
}

func (c *Client) onNotification(method string, params json.RawMessage) {
	if method != "session/update" {
		return
	}
	var p struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if json.Unmarshal(params, &p) != nil || p.SessionID == "" {
		return
	}
	// Cache available slash commands server-wide for skill discovery.
	c.maybeCacheCommands(p.Update)
	if h := c.loader(p.SessionID); h != nil {
		h.onUpdate(p.Update)
	}
	if s := c.session(p.SessionID); s != nil {
		s.onUpdate(p.Update)
	}
}

func (c *Client) maybeCacheCommands(raw json.RawMessage) {
	var head struct {
		SessionUpdate     string `json:"sessionUpdate"`
		AvailableCommands []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"availableCommands"`
	}
	if json.Unmarshal(raw, &head) != nil || head.SessionUpdate != "available_commands_update" {
		return
	}
	source := strings.TrimSpace(c.opts.Source)
	if source == "" {
		source = "antigravity"
	}
	cmds := make([]agent.Skill, 0, len(head.AvailableCommands))
	for _, cmd := range head.AvailableCommands {
		if strings.TrimSpace(cmd.Name) == "" {
			continue
		}
		cmds = append(cmds, agent.Skill{
			Name:        strings.TrimSpace(cmd.Name),
			Description: strings.TrimSpace(cmd.Description),
			Source:      source,
		})
	}
	c.mu.Lock()
	c.commands = cmds
	c.mu.Unlock()
}

func (c *Client) cachedCommands() []agent.Skill {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]agent.Skill, len(c.commands))
	copy(out, c.commands)
	return out
}

func (c *Client) onRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if method != "session/request_permission" {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "not supported: " + method}
	}
	var req permissionRequest
	if err := json.Unmarshal(params, &req); err != nil || req.SessionID == "" {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "bad permission request"}
	}
	s := c.session(req.SessionID)
	if s == nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidRequest, Message: "no open session"}
	}
	return s.awaitPermission(ctx, req)
}

func (c *Client) session(id string) *acpSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessions[id]
}

func (c *Client) register(s *acpSession) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gone {
		return fmt.Errorf("antigravity: open session: %w", agent.ErrClosed)
	}
	c.sessions[s.id] = s
	return nil
}

func (c *Client) unregister(s *acpSession) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessions[s.id] == s {
		delete(c.sessions, s.id)
	}
}

func (c *Client) watch() {
	<-c.conn.Done()
	cause := c.conn.Err()
	if cause == nil {
		cause = agent.ErrClosed
	}
	c.mu.Lock()
	c.gone = true
	open := make([]*acpSession, 0, len(c.sessions))
	for _, s := range c.sessions {
		open = append(open, s)
	}
	clear(c.sessions)
	c.mu.Unlock()
	for _, s := range open {
		s.disconnected(cause)
	}
}

const acpExternalMaxPages = 50

func isPromptSuggestionTitle(title string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(title)), "you predict the user's single most likely next message")
}

// ListExternal lists saved Antigravity CLI sessions via ACP session/list,
// following nextCursor pagination when supported and filtering out internal
// one-shot prompt-suggestion invocations.
func (c *Client) ListExternal(ctx context.Context) ([]agent.ExternalSession, error) {
	var (
		out         []agent.ExternalSession
		seenIDs     = map[string]bool{}
		seenCursors = map[string]bool{}
		cursor      string
	)
	for page := 0; page < acpExternalMaxPages; page++ {
		if ctx.Err() != nil {
			if len(out) > 0 {
				return out, nil
			}
			return nil, ctx.Err()
		}
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var res struct {
			Sessions []struct {
				SessionID string `json:"sessionId"`
				Cwd       string `json:"cwd"`
				Title     string `json:"title"`
				UpdatedAt string `json:"updatedAt"`
			} `json:"sessions"`
			NextCursor string `json:"nextCursor"`
		}
		if err := c.call(ctx, "session/list", params, &res); err != nil {
			if len(out) > 0 {
				return out, nil
			}
			return nil, err
		}
		for _, s := range res.Sessions {
			if s.SessionID == "" || seenIDs[s.SessionID] || !filepath.IsAbs(s.Cwd) {
				continue
			}
			title := strings.TrimSpace(s.Title)
			if isPromptSuggestionTitle(title) {
				continue
			}
			seenIDs[s.SessionID] = true
			var updated time.Time
			if s.UpdatedAt != "" {
				if t, err := time.Parse(time.RFC3339, s.UpdatedAt); err == nil {
					updated = t
				}
			}
			out = append(out, agent.ExternalSession{
				Provider:   agent.Antigravity,
				ProviderID: s.SessionID,
				Title:      title,
				Cwd:        filepath.Clean(s.Cwd),
				UpdatedAt:  updated,
			})
		}
		next := strings.TrimSpace(res.NextCursor)
		if next == "" || seenCursors[next] || len(res.Sessions) == 0 {
			break
		}
		seenCursors[next] = true
		cursor = next
	}
	return out, nil
}

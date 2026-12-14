// Package codex drives the Codex CLI's app server (`codex app-server`), which
// speaks JSON-RPC over its stdio, with the user's existing `codex login`.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"agent-desk/internal/agent"
	"agent-desk/internal/jsonrpc"
)

const (
	clientName  = "agent_desk"
	clientTitle = "agent-desk"
)

// Options configures a Client. Every field is optional.
type Options struct {
	// OnRateLimitsUpdated receives the rate limits the server pushes after
	// each turn. It runs on the connection's reading goroutine and must not
	// block.
	OnRateLimitsUpdated func(Snapshot)
	Logger              *slog.Logger

	// Internal lifecycle hooks wired by StartServer to notify external
	// Codex Computer Use overlays and clean up detached helper processes.
	onTurnEnded   func(threadID, turnID string, status agent.Status)
	onThreadsIdle func()
}

type activeTurn struct {
	threadID string
	turnID   string
}

// Client talks to one app server. Its sessions are threads on it.
type Client struct {
	conn *jsonrpc.Conn
	opts Options

	mu      sync.Mutex
	threads map[string]*thread
	gone    bool
}

// NewClient returns a client on the app server's stdio stream.
func NewClient(rwc io.ReadWriteCloser, opts Options) *Client {
	c := &Client{opts: opts, threads: map[string]*thread{}}
	c.conn = jsonrpc.New(rwc, jsonrpc.Options{
		OnNotification: c.onNotification,
		OnRequest:      c.onRequest,
		Allow:          allowed,
		Logger:         opts.Logger,
	})
	go c.watch()
	return c
}

// Initialize introduces the client, as the server requires before anything
// else.
func (c *Client) Initialize(ctx context.Context, version string) error {
	params := map[string]any{
		"clientInfo":   map[string]string{"name": clientName, "title": clientTitle, "version": version},
		"capabilities": map[string]bool{"experimentalApi": true},
	}
	if err := c.conn.Call(ctx, "initialize", params, nil); err != nil {
		return fmt.Errorf("codex: initialize: %w", err)
	}
	if err := c.conn.Notify("initialized", struct{}{}); err != nil {
		return fmt.Errorf("codex: initialized: %w", err)
	}
	return nil
}

// RateLimits reads the plan's rate limits and the banked reset credits.
func (c *Client) RateLimits(ctx context.Context) (RateLimits, error) {
	var w wireRateLimits
	if err := c.conn.Call(ctx, "account/rateLimits/read", struct{}{}, &w); err != nil {
		return RateLimits{}, fmt.Errorf("codex: read rate limits: %w", err)
	}
	return w.toRateLimits(), nil
}

// ConsumeResetCredit uses a banked reset credit. It cannot be undone. The
// idempotency key must be stored before the call and reused for any retry of
// the same use, so a retry after a lost answer cannot use a second credit.
func (c *Client) ConsumeResetCredit(ctx context.Context, creditID, idempotencyKey string) (Outcome, error) {
	if idempotencyKey == "" {
		return "", errors.New("codex: using a reset credit needs an idempotency key")
	}
	if creditID == "" {
		// Without an ID the server picks a credit itself: never ask it to.
		return "", errors.New("codex: using a reset credit needs its ID")
	}
	params := map[string]any{"idempotencyKey": idempotencyKey, "creditId": creditID}
	var res struct {
		Outcome Outcome `json:"outcome"`
	}
	if err := c.conn.Call(ctx, "account/rateLimitResetCredit/consume", params, &res); err != nil {
		return "", fmt.Errorf("codex: use reset credit: %w", err)
	}
	if !res.Outcome.known() {
		return "", fmt.Errorf("codex: use reset credit: unknown outcome %q", res.Outcome)
	}
	return res.Outcome, nil
}

// Close closes the connection to the server.
func (c *Client) Close() error { return c.conn.Close() }

// Done is closed when the connection ends.
func (c *Client) Done() <-chan struct{} { return c.conn.Done() }

// call makes a request; a lost connection reads as a closed session.
func (c *Client) call(ctx context.Context, method string, params, result any) error {
	err := c.conn.Call(ctx, method, params, result)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, jsonrpc.ErrClosed):
		return fmt.Errorf("codex: %s: %w", method, agent.ErrClosed)
	default:
		return fmt.Errorf("codex: %s: %w", method, err)
	}
}

func (c *Client) onNotification(method string, params json.RawMessage) {
	if method == "account/rateLimits/updated" {
		c.rateLimitsUpdated(params)
		return
	}
	var head struct {
		ThreadID       string `json:"threadId"`
		ConversationID string `json:"conversationId"`
		ThreadIDSnake  string `json:"thread_id"`
	}
	if json.Unmarshal(params, &head) != nil {
		return
	}
	threadID := firstNonEmpty(head.ThreadID, head.ConversationID, head.ThreadIDSnake)
	if threadID == "" {
		if method == "mcpServer/startupStatus/updated" || method == "warning" {
			for _, t := range c.allThreads() {
				t.notify(method, params)
			}
		}
		return
	}
	if t := c.thread(threadID); t != nil {
		t.notify(method, params)
	}
}

func (c *Client) rateLimitsUpdated(params json.RawMessage) {
	if c.opts.OnRateLimitsUpdated == nil {
		return
	}
	var update struct {
		RateLimits wireSnapshot `json:"rateLimits"`
	}
	if err := json.Unmarshal(params, &update); err != nil {
		c.logger().Debug("codex: bad rate limits update", "error", err)
		return
	}
	c.opts.OnRateLimitsUpdated(update.RateLimits.toSnapshot())
}

// onRequest hands approval requests to their session, which waits for the
// user. Anything else the server asks is refused.
func (c *Client) onRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if method == elicitationMethod {
		return c.onElicitation(ctx, params)
	}
	if method == userInputMethod {
		return c.onUserInput(ctx, params)
	}
	kind, ok := approvalKinds[method]
	if !ok {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "not supported: " + method}
	}
	var p approvalParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "bad approval request"}
	}
	t := c.thread(p.ThreadID)
	if t == nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidRequest, Message: "no open session for the thread"}
	}
	requestID, _ := jsonrpc.RequestID(ctx)
	return t.awaitApproval(ctx, kind, p, requestID)
}

func (c *Client) thread(id string) *thread {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.threads[id]
}

func (c *Client) allThreads() []*thread {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*thread, 0, len(c.threads))
	for _, t := range c.threads {
		out = append(out, t)
	}
	return out
}

func (c *Client) register(t *thread) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gone {
		return fmt.Errorf("codex: open thread: %w", agent.ErrClosed)
	}
	if _, open := c.threads[t.id]; open {
		return fmt.Errorf("codex: thread %s is already open", t.id)
	}
	c.threads[t.id] = t
	return nil
}

func (c *Client) unregister(t *thread) {
	c.mu.Lock()
	var becameIdle bool
	if c.threads[t.id] == t {
		delete(c.threads, t.id)
		becameIdle = !c.gone && len(c.threads) == 0
	}
	cb := c.opts.onThreadsIdle
	c.mu.Unlock()
	if becameIdle && cb != nil {
		cb()
	}
}

func (c *Client) threadCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.threads)
}

func (c *Client) activeTurns() []activeTurn {
	threads := c.allThreads()
	var out []activeTurn
	for _, t := range threads {
		t.mu.Lock()
		tid := t.turnID
		t.mu.Unlock()
		if tid != "" {
			out = append(out, activeTurn{threadID: t.id, turnID: tid})
		}
	}
	return out
}

func (c *Client) notifyTurnEnded(threadID, turnID string, status agent.Status) {
	if c.opts.onTurnEnded != nil {
		c.opts.onTurnEnded(threadID, turnID, status)
	}
}

// watch closes every session when the connection ends.
func (c *Client) watch() {
	<-c.conn.Done()
	cause := c.conn.Err()
	if cause == nil {
		cause = agent.ErrClosed
	}
	c.mu.Lock()
	c.gone = true
	open := c.threads
	c.threads = map[string]*thread{}
	c.mu.Unlock()
	for _, t := range open {
		t.shut(cause)
	}
}

func (c *Client) logger() *slog.Logger {
	if c.opts.Logger != nil {
		return c.opts.Logger
	}
	return slog.Default()
}

// elicitationMethod is how Codex asks before an MCP tool runs.
const elicitationMethod = "mcpServer/elicitation/request"

// declined answers an elicitation agent-desk does not take up.
var declined = map[string]any{"action": "decline"}

// onElicitation shows an MCP tool call to the user, who decides; any other
// elicitation, as one asking for input or a sign-in, is declined.
func (c *Client) onElicitation(ctx context.Context, params json.RawMessage) (any, error) {
	var p approvalParams
	if err := json.Unmarshal(params, &p); err != nil || !p.isToolCall() {
		return declined, nil
	}
	t := c.thread(p.ThreadID)
	if t == nil {
		return declined, nil
	}
	requestID, _ := jsonrpc.RequestID(ctx)
	return t.awaitApproval(ctx, agent.ApprovalTool, p, requestID)
}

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
}

// Client talks to one app server.
type Client struct {
	conn *jsonrpc.Conn
	opts Options
}

// NewClient returns a client on the app server's stdio stream.
func NewClient(rwc io.ReadWriteCloser, opts Options) *Client {
	c := &Client{opts: opts}
	c.conn = jsonrpc.New(rwc, jsonrpc.Options{
		OnNotification: c.onNotification,
		OnRequest:      c.onRequest,
		Allow:          allowed,
		Logger:         opts.Logger,
	})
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

func (c *Client) onNotification(method string, params json.RawMessage) {
	if method != "account/rateLimits/updated" || c.opts.OnRateLimitsUpdated == nil {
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

// onRequest declines the server's requests until sessions land: approvals
// and questions need a session to show them.
func (c *Client) onRequest(_ context.Context, method string, _ json.RawMessage) (any, error) {
	return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "not supported: " + method}
}

func (c *Client) logger() *slog.Logger {
	if c.opts.Logger != nil {
		return c.opts.Logger
	}
	return slog.Default()
}

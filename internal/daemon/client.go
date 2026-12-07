package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/quota"
)

// Client communicates with an independent Agent Host Daemon over local IPC.
type Client struct {
	dir     string
	token   string
	nextSeq atomic.Uint64
}

// NewClient prepares a daemon Client targeting data directory dir.
func NewClient(dir string) *Client {
	return &Client{dir: dir}
}

// WithToken overrides the authentication token (useful for testing auth rejection).
func (c *Client) WithToken(tok string) *Client {
	c.token = tok
	return c
}

func (c *Client) authToken() (string, error) {
	if c.token != "" {
		return c.token, nil
	}
	return readToken(c.dir)
}

func (c *Client) call(ctx context.Context, method string, params any, out any) error {
	tok, err := c.authToken()
	if err != nil {
		return err
	}
	conn, err := dialIPC(ctx, c.dir)
	if err != nil {
		return err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	var rawParams json.RawMessage
	if params != nil {
		rawParams, err = json.Marshal(params)
		if err != nil {
			return err
		}
	}
	req := Request{
		ID:     c.nextSeq.Add(1),
		Token:  tok,
		Method: method,
		Params: rawParams,
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return err
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return err
		}
		return errors.New("daemon: connection closed")
	}
	var resp Response
	if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
		return err
	}
	if resp.Error != "" {
		return errors.New(resp.Error)
	}
	if out != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, out)
	}
	return nil
}

// Ping probes the daemon and returns its live Status.
func (c *Client) Ping(ctx context.Context) (Status, error) {
	var st Status
	err := c.call(ctx, "ping", nil, &st)
	return st, err
}

// Sessions fetches the daemon's current session snapshots.
func (c *Client) Sessions(ctx context.Context) ([]agent.Snapshot, error) {
	var out []agent.Snapshot
	err := c.call(ctx, "sessions.list", nil, &out)
	return out, err
}

// Providers fetches the providers registered in the daemon.
func (c *Client) Providers(ctx context.Context) ([]agent.Provider, error) {
	var out []agent.Provider
	err := c.call(ctx, "providers.list", nil, &out)
	return out, err
}

// Quotas fetches the daemon's latest quota snapshots.
func (c *Client) Quotas(ctx context.Context) ([]quota.Snapshot, error) {
	var out []quota.Snapshot
	err := c.call(ctx, "quotas.list", nil, &out)
	return out, err
}

// CreateSession creates a new hosted agent session inside the daemon.
func (c *Client) CreateSession(ctx context.Context, req app.NewSessionRequest) (string, error) {
	var res createResult
	if err := c.call(ctx, "sessions.create", req, &res); err != nil {
		return "", err
	}
	return res.ID, nil
}

// Send dispatches a user message to a daemon-hosted session.
func (c *Client) Send(ctx context.Context, sessionID, text string) error {
	return c.call(ctx, "sessions.send", sendParams{SessionID: sessionID, Text: text}, nil)
}

// Interrupt stops the active turn of a daemon-hosted session.
func (c *Client) Interrupt(ctx context.Context, sessionID string) error {
	return c.call(ctx, "sessions.interrupt", sessionIDParams{SessionID: sessionID}, nil)
}

// Respond answers a pending tool approval on a daemon-hosted session.
func (c *Client) Respond(ctx context.Context, sessionID, approvalID string, d agent.Decision) error {
	return c.call(ctx, "sessions.approve", approveParams{SessionID: sessionID, ApprovalID: approvalID, Decision: d}, nil)
}

// Shutdown asks the daemon to shut down cleanly.
func (c *Client) Shutdown(ctx context.Context) error {
	return c.call(ctx, "shutdown", nil, nil)
}

// Subscribe opens a streaming NDJSON event connection from lastSeq onwards,
// calling onEvent for each pushed Event until ctx is canceled or the stream ends.
func (c *Client) Subscribe(ctx context.Context, lastSeq uint64, onEvent func(Event)) error {
	tok, err := c.authToken()
	if err != nil {
		return err
	}
	conn, err := dialIPC(ctx, c.dir)
	if err != nil {
		return err
	}
	defer conn.Close()
	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	go func() {
		<-subCtx.Done()
		_ = conn.Close()
	}()
	rawParams, _ := json.Marshal(subscribeParams{LastSeq: lastSeq})
	req := Request{
		ID:     c.nextSeq.Add(1),
		Token:  tok,
		Method: "subscribe",
		Params: rawParams,
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return err
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var resp Response
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			continue
		}
		if resp.Error != "" {
			return errors.New(resp.Error)
		}
		if resp.Event != nil && onEvent != nil {
			onEvent(*resp.Event)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return sc.Err()
}

// SpawnDetached launches `<exePath> daemon start --foreground` as an independent
// background daemon process and waits until it responds to Ping.
func SpawnDetached(ctx context.Context, dir, exePath string) (Status, error) {
	c := NewClient(dir)
	if st, err := c.Ping(ctx); err == nil && st.Running {
		return st, nil
	}
	cmd := exec.Command(exePath, "daemon", "start", "--foreground", "--dir", dir)
	if err := cmd.Start(); err != nil {
		return Status{}, fmt.Errorf("start daemon: %w", err)
	}
	_ = cmd.Process.Release()

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return Status{}, ctx.Err()
		}
		pingCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		st, err := c.Ping(pingCtx)
		cancel()
		if err == nil && st.Running {
			return st, nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return Status{}, errors.New("daemon did not become ready in time")
}

// Package claude drives Claude Code headless (`claude -p` with stream-json
// input and output), with the user's own `claude` login.
package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"agent-desk/internal/jsonrpc"
)

const (
	// maxLine bounds one message; a tool result can be large.
	maxLine = 128 << 20
	// writeTimeout bounds one write: Claude Code reads its input all the
	// time, so a write that does not go through means it is stuck.
	writeTimeout = 30 * time.Second
)

// ErrClosed is returned once the stream to Claude Code ended.
var ErrClosed = errors.New("claude: connection closed")

var errStalled = fmt.Errorf("%w: Claude Code stopped reading its input", ErrClosed)

// Message is one message from Claude Code.
type Message struct {
	Type string
	// Subtype is the message's subtype, or a control request's.
	Subtype string
	// RequestID is set on control requests, to answer them with.
	RequestID string
	Raw       json.RawMessage
}

// ConnOptions configures a Conn.
type ConnOptions struct {
	// OnMessage receives every message but the answers to the Conn's own
	// control requests, in order, on the reading goroutine. It must not
	// block.
	OnMessage func(Message)
	Logger    *slog.Logger
	// WriteTimeout bounds one write; 30 seconds when zero. A write that
	// takes longer closes the Conn.
	WriteTimeout time.Duration
}

// Conn speaks Claude Code's stream-json protocol over its stdio: one JSON
// object per line each way, with control requests going both ways.
type Conn struct {
	rwc  io.ReadWriteCloser
	opts ConnOptions
	log  *slog.Logger
	done chan struct{}

	wmu sync.Mutex // one line at a time

	mu      sync.Mutex
	next    int
	pending map[string]chan controlResponse
	err     error
	once    sync.Once
}

type envelope struct {
	Type      string                    `json:"type"`
	Subtype   string                    `json:"subtype"`
	RequestID string                    `json:"request_id"`
	Request   *struct{ Subtype string } `json:"request"`
	Response  *controlResponse          `json:"response"`
}

type controlResponse struct {
	Subtype   string          `json:"subtype"`
	RequestID string          `json:"request_id"`
	Response  json.RawMessage `json:"response,omitempty"`
	Error     string          `json:"error,omitempty"`
}

// NewConn starts reading Claude Code's stdout from rwc.
func NewConn(rwc io.ReadWriteCloser, opts ConnOptions) *Conn {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	c := &Conn{rwc: rwc, opts: opts, log: log, done: make(chan struct{}), pending: map[string]chan controlResponse{}}
	go c.readLoop()
	return c
}

// Send writes one message.
func (c *Conn) Send(v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("claude: encode message: %w", err)
	}
	select {
	case <-c.done:
		return ErrClosed
	default:
	}
	return c.write(append(line, '\n'))
}

// write writes one line, giving up, and closing the Conn, when it stalls.
func (c *Conn) write(line []byte) error {
	done := make(chan error, 1)
	go func() {
		c.wmu.Lock()
		defer c.wmu.Unlock()
		_, err := c.rwc.Write(line)
		done <- err
	}()
	limit := c.opts.WriteTimeout
	if limit <= 0 {
		limit = writeTimeout
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%w: %v", ErrClosed, err)
		}
		return nil
	case <-timer.C:
		c.shutdown(errStalled)
		return errStalled
	}
}

// Control sends a control request and waits for its answer, decoded into
// result when it is not nil.
func (c *Conn) Control(ctx context.Context, request, result any) error {
	id, ch, err := c.register()
	if err != nil {
		return err
	}
	defer c.unregister(id)
	if err := c.Send(map[string]any{"type": "control_request", "request_id": id, "request": request}); err != nil {
		return err
	}
	select {
	case resp := <-ch:
		if resp.Subtype != "success" {
			return fmt.Errorf("claude: control request failed: %s", resp.Error)
		}
		if result == nil || len(resp.Response) == 0 {
			return nil
		}
		if err := json.Unmarshal(resp.Response, result); err != nil {
			return fmt.Errorf("claude: decode control response: %w", err)
		}
		return nil
	case <-c.done:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Reply answers one of Claude Code's control requests.
func (c *Conn) Reply(requestID string, response any) error {
	raw, err := json.Marshal(response)
	if err != nil {
		return fmt.Errorf("claude: encode reply: %w", err)
	}
	return c.Send(map[string]any{"type": "control_response", "response": controlResponse{
		Subtype: "success", RequestID: requestID, Response: raw,
	}})
}

// ReplyError refuses one of Claude Code's control requests.
func (c *Conn) ReplyError(requestID, msg string) error {
	return c.Send(map[string]any{"type": "control_response", "response": controlResponse{
		Subtype: "error", RequestID: requestID, Error: msg,
	}})
}

// Close ends the stream.
func (c *Conn) Close() error {
	c.shutdown(ErrClosed)
	return nil
}

// Done is closed when the stream ends.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err says why the stream ended.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *Conn) register() (string, chan controlResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return "", nil, ErrClosed
	}
	c.next++
	id := "req_" + strconv.Itoa(c.next)
	ch := make(chan controlResponse, 1)
	c.pending[id] = ch
	return id, ch, nil
}

func (c *Conn) unregister(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.pending, id)
}

func (c *Conn) readLoop() {
	lr := jsonrpc.NewLineReader(c.rwc, maxLine)
	for {
		line, err := lr.Next()
		if err != nil {
			c.shutdown(err)
			return
		}
		c.dispatch(line)
	}
}

func (c *Conn) dispatch(line []byte) {
	var env envelope
	if err := json.Unmarshal(line, &env); err != nil || env.Type == "" {
		c.log.Debug("claude: unreadable line", "error", err)
		return
	}
	if env.Type == "control_response" && env.Response != nil {
		c.deliver(*env.Response)
		return
	}
	msg := Message{Type: env.Type, Subtype: env.Subtype, Raw: append(json.RawMessage(nil), line...)}
	if env.Type == "control_request" {
		msg.RequestID = env.RequestID
		if env.Request != nil {
			msg.Subtype = env.Request.Subtype
		}
	}
	if c.opts.OnMessage != nil {
		c.opts.OnMessage(msg)
	}
}

func (c *Conn) deliver(resp controlResponse) {
	c.mu.Lock()
	ch, ok := c.pending[resp.RequestID]
	c.mu.Unlock()
	if !ok {
		return
	}
	select {
	case ch <- resp:
	default:
	}
}

func (c *Conn) shutdown(reason error) {
	c.once.Do(func() {
		if reason == nil || errors.Is(reason, io.EOF) {
			reason = ErrClosed
		}
		c.mu.Lock()
		c.err = reason
		c.mu.Unlock()
		close(c.done)
		_ = c.rwc.Close()
	})
}

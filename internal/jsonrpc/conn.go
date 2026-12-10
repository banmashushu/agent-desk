// Package jsonrpc is a JSON-RPC 2.0 connection over a stream of JSON lines,
// as the coding agents' app servers speak it on their stdio: either side
// sends requests, responses and notifications.
package jsonrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrClosed is returned once the connection is closed or the peer hung up.
	ErrClosed = errors.New("jsonrpc: connection closed")
	// ErrMethodNotAllowed is returned for a method Options.Allow refuses.
	ErrMethodNotAllowed = errors.New("jsonrpc: method not allowed")

	errStalled = fmt.Errorf("%w: peer stopped reading its input", ErrClosed)
)

const (
	// DefaultMaxLine is the longest line accepted when Options.MaxLine is zero:
	// resuming a long session can send a single line of tens of megabytes.
	DefaultMaxLine = 128 << 20
	// DefaultWriteTimeout bounds one write when Options.WriteTimeout is zero:
	// a blocked peer stdin pipe times out, closes the connection, and lets
	// the supervisor restart the server instead of deadlocking all sessions.
	DefaultWriteTimeout = 30 * time.Second
)

// Options configures a Conn. Every field is optional.
type Options struct {
	// OnNotification receives the peer's notifications, one at a time and in
	// order, on the connection's reading goroutine: it must not block.
	OnNotification func(method string, params json.RawMessage)
	// OnRequest answers the peer's requests, each on a goroutine of its own,
	// so it may wait, as for a user's approval. A returned *Error goes to the
	// peer as it is; any other error goes as a generic internal error.
	OnRequest func(ctx context.Context, method string, params json.RawMessage) (any, error)
	// Allow, when set, must approve every method this side sends.
	Allow func(method string) bool
	// MaxLine is the longest line accepted; DefaultMaxLine when zero.
	MaxLine int
	// WriteTimeout bounds one write; DefaultWriteTimeout when zero. A write
	// that takes longer closes the Conn.
	WriteTimeout time.Duration
	// Logger logs dropped messages; slog.Default() when nil.
	Logger *slog.Logger
}

// Conn is a JSON-RPC connection. Its methods are safe for concurrent use.
type Conn struct {
	rwc  io.ReadWriteCloser
	opts Options
	log  *slog.Logger

	wmu          sync.Mutex
	writeTimeout atomic.Int64

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan incoming
	err     error

	done      chan struct{}
	handlers  context.Context
	cancel    context.CancelFunc
	closeOnce sync.Once
	closeErr  error
}

// New starts a connection on rwc and reads from it until it ends.
func New(rwc io.ReadWriteCloser, opts Options) *Conn {
	if opts.MaxLine <= 0 {
		opts.MaxLine = DefaultMaxLine
	}
	writeLimit := opts.WriteTimeout
	if writeLimit <= 0 {
		writeLimit = DefaultWriteTimeout
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Conn{
		rwc:      rwc,
		opts:     opts,
		log:      logger,
		pending:  map[int64]chan incoming{},
		done:     make(chan struct{}),
		handlers: ctx,
		cancel:   cancel,
	}
	c.writeTimeout.Store(int64(writeLimit))
	go c.readLoop()
	return c
}

// SetWriteTimeout sets the per-write deadline; a non-positive value restores
// DefaultWriteTimeout.
func (c *Conn) SetWriteTimeout(d time.Duration) {
	if d <= 0 {
		d = DefaultWriteTimeout
	}
	c.writeTimeout.Store(int64(d))
}

// Call sends a request and waits for its response, which it decodes into
// result unless result is nil.
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	if c.opts.Allow != nil && !c.opts.Allow(method) {
		return fmt.Errorf("%w: %s", ErrMethodNotAllowed, method)
	}
	id, ch, err := c.register()
	if err != nil {
		return err
	}
	defer c.unregister(id)
	if err := c.write(outgoingRequest{ID: &id, Method: method, Params: params}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		// A response that arrived just before the end still counts.
		select {
		case resp := <-ch:
			return decodeResponse(method, resp, result)
		default:
			return c.Err()
		}
	case resp := <-ch:
		return decodeResponse(method, resp, result)
	}
}

func decodeResponse(method string, resp incoming, result any) error {
	if resp.Error != nil {
		return resp.Error
	}
	if result == nil || len(resp.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(resp.Result, result); err != nil {
		return fmt.Errorf("jsonrpc: decode result of %s: %w", method, err)
	}
	return nil
}

// Notify sends a notification.
func (c *Conn) Notify(method string, params any) error {
	if c.opts.Allow != nil && !c.opts.Allow(method) {
		return fmt.Errorf("%w: %s", ErrMethodNotAllowed, method)
	}
	return c.write(outgoingRequest{Method: method, Params: params})
}

// Close closes the connection, failing calls still waiting with ErrClosed.
func (c *Conn) Close() error {
	c.shutdown(ErrClosed)
	return c.closeErr
}

// Done is closed once the connection has ended.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err returns why the connection ended, or nil while it is open.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *Conn) register() (int64, chan incoming, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return 0, nil, c.err
	}
	c.nextID++
	ch := make(chan incoming, 1)
	c.pending[c.nextID] = ch
	return c.nextID, ch, nil
}

func (c *Conn) unregister(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.pending, id)
}

func (c *Conn) write(msg any) error {
	line, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("jsonrpc: encode: %w", err)
	}
	if err := c.Err(); err != nil {
		return err
	}
	payload := append(line, '\n')
	done := make(chan error, 1)
	go func() {
		c.wmu.Lock()
		defer c.wmu.Unlock()
		if err := c.Err(); err != nil {
			done <- err
			return
		}
		_, err := c.rwc.Write(payload)
		done <- err
	}()
	limit := time.Duration(c.writeTimeout.Load())
	if limit <= 0 {
		limit = DefaultWriteTimeout
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			c.shutdown(ErrClosed)
			return fmt.Errorf("%w: %v", ErrClosed, err)
		}
		return nil
	case <-timer.C:
		c.shutdown(errStalled)
		return errStalled
	}
}

func (c *Conn) readLoop() {
	lr := NewLineReader(c.rwc, c.opts.MaxLine)
	for {
		line, err := lr.Next()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				c.log.Warn("jsonrpc: read failed", "error", err)
			}
			c.shutdown(ErrClosed)
			return
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var msg incoming
		if err := json.Unmarshal(line, &msg); err != nil {
			c.log.Debug("jsonrpc: dropped a malformed line", "bytes", len(line))
			continue
		}
		select {
		case <-c.done:
			return // closed: nothing more is delivered
		default:
		}
		c.dispatch(msg)
	}
}

func (c *Conn) dispatch(msg incoming) {
	switch {
	case msg.Method != "" && msg.hasID():
		go c.answer(msg)
	case msg.Method != "":
		if c.opts.OnNotification != nil {
			c.opts.OnNotification(msg.Method, msg.Params)
		}
	case msg.hasID():
		c.deliver(msg)
	}
}

func (c *Conn) deliver(msg incoming) {
	id, err := strconv.ParseInt(string(msg.ID), 10, 64)
	if err != nil {
		c.log.Debug("jsonrpc: response with a foreign id", "id", string(msg.ID))
		return
	}
	c.mu.Lock()
	ch, ok := c.pending[id]
	c.mu.Unlock()
	if !ok {
		return
	}
	select {
	case ch <- msg:
	default:
		// A second response to the same request: the first one counts.
		c.log.Debug("jsonrpc: dropped a duplicate response", "id", id)
	}
}

func (c *Conn) answer(req incoming) {
	resp := outgoingResponse{ID: req.ID}
	if c.opts.OnRequest == nil {
		resp.Error = &Error{Code: CodeMethodNotFound, Message: "method not found: " + req.Method}
	} else if result, err := c.opts.OnRequest(withRequestID(c.handlers, req.ID), req.Method, req.Params); err != nil {
		resp.Error = toWireError(err, c.log, req.Method)
	} else if raw, mErr := json.Marshal(result); mErr != nil {
		resp.Error = toWireError(mErr, c.log, req.Method)
	} else {
		resp.Result = raw
	}
	if err := c.write(resp); err != nil {
		c.log.Debug("jsonrpc: could not answer a request", "method", req.Method, "error", err)
	}
}

// toWireError keeps the details of unexpected errors out of the peer's view.
func toWireError(err error, log *slog.Logger, method string) *Error {
	var rpcErr *Error
	if errors.As(err, &rpcErr) {
		return rpcErr
	}
	log.Warn("jsonrpc: request handler failed", "method", method, "error", err)
	return &Error{Code: CodeInternal, Message: "internal error"}
}

func (c *Conn) shutdown(reason error) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.err = reason
		c.pending = map[int64]chan incoming{}
		c.mu.Unlock()
		c.cancel()
		close(c.done)
		c.closeErr = c.rwc.Close()
	})
}

type requestIDKey struct{}

func withRequestID(ctx context.Context, id json.RawMessage) context.Context {
	return context.WithValue(ctx, requestIDKey{}, string(id))
}

// RequestID returns the ID of the request a handler answers, as the JSON text
// the peer sent (a number, or a quoted string), so the peer's later mentions
// of the request can be matched to it.
func RequestID(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(requestIDKey{}).(string)
	return id, ok
}

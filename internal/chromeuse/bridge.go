package chromeuse

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultBridgePort is the loopback port the Agent Desk Chrome Extension connects to.
	DefaultBridgePort = 19222
)

type bridgeRequest struct {
	ID     int64  `json:"id"`
	Action string `json:"action"`
	Params any    `json:"params,omitempty"`
}

type bridgeEnvelope struct {
	ID     int64           `json:"id,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	Event  string          `json:"event,omitempty"`
	TabID  string          `json:"tabId,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Reason string          `json:"reason,omitempty"`
}

type bridgeResponse struct {
	result json.RawMessage
	err    error
}

type bridgeTabInfo struct {
	TargetID string `json:"targetId"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Active   bool   `json:"active"`
}

type bridgeConn struct {
	conn    net.Conn
	br      *bufio.Reader
	writeMu sync.Mutex

	nextID   atomic.Int64
	mu       sync.Mutex
	pending  map[int64]chan bridgeResponse
	closed   bool
	done     chan struct{}
	onEvent  func(tabID, method string, params json.RawMessage)
	onDetach func(tabID, reason string)
}

func (c *bridgeConn) Call(ctx context.Context, action string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan bridgeResponse, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("chromeuse: extension bridge disconnected")
	}
	c.pending[id] = ch
	c.mu.Unlock()

	payload, err := json.Marshal(bridgeRequest{ID: id, Action: action, Params: params})
	if err != nil {
		c.dropPending(id)
		return nil, err
	}
	if err := c.writeServerFrame(0x1, payload); err != nil {
		c.dropPending(id)
		return nil, err
	}
	select {
	case res := <-ch:
		return res.result, res.err
	case <-ctx.Done():
		c.dropPending(id)
		return nil, ctx.Err()
	case <-c.done:
		return nil, errors.New("chromeuse: extension bridge disconnected")
	}
}

func (c *bridgeConn) dropPending(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *bridgeConn) Alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (c *bridgeConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	for id, ch := range c.pending {
		ch <- bridgeResponse{err: errors.New("chromeuse: extension bridge closed")}
		delete(c.pending, id)
	}
	c.mu.Unlock()
	_ = c.writeServerFrame(0x8, nil)
	return c.conn.Close()
}

func (c *bridgeConn) readLoop() {
	defer func() {
		c.mu.Lock()
		c.closed = true
		for id, ch := range c.pending {
			ch <- bridgeResponse{err: errors.New("chromeuse: extension bridge disconnected")}
			delete(c.pending, id)
		}
		c.mu.Unlock()
		close(c.done)
	}()

	var frag []byte
	for {
		fin, op, data, err := c.readClientFrame()
		if err != nil {
			return
		}
		switch op {
		case 0x8:
			return
		case 0x9:
			_ = c.writeServerFrame(0xA, data)
			continue
		case 0xA:
			continue
		case 0x0:
			frag = append(frag, data...)
			if !fin {
				continue
			}
			data = frag
			frag = nil
		case 0x1, 0x2:
			if !fin {
				frag = append(frag[:0], data...)
				continue
			}
		default:
			continue
		}
		var env bridgeEnvelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		if env.ID != 0 {
			c.mu.Lock()
			ch, ok := c.pending[env.ID]
			delete(c.pending, env.ID)
			c.mu.Unlock()
			if ok {
				if env.Error != "" {
					ch <- bridgeResponse{err: errors.New(env.Error)}
				} else {
					ch <- bridgeResponse{result: env.Result}
				}
			}
			continue
		}
		switch env.Event {
		case "cdp_event":
			if c.onEvent != nil {
				c.onEvent(env.TabID, env.Method, env.Params)
			}
		case "user_detached":
			if c.onDetach != nil {
				c.onDetach(env.TabID, env.Reason)
			}
		}
	}
}

func (c *bridgeConn) writeServerFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	hdr := make([]byte, 0, 10)
	hdr = append(hdr, 0x80|opcode)
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 0xFFFF:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, 127)
		hdr = append(hdr, ext[:]...)
	}
	if _, err := c.conn.Write(hdr); err != nil {
		return err
	}
	if n > 0 {
		if _, err := c.conn.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func (c *bridgeConn) readClientFrame() (fin bool, opcode byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err = io.ReadFull(c.br, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin = hdr[0]&0x80 != 0
	opcode = hdr[0] & 0x0F
	masked := hdr[1]&0x80 != 0
	length := uint64(hdr[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err = io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err = io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > maxWSFrameSize {
		return false, 0, nil, fmt.Errorf("chromeuse: bridge frame too large (%d bytes)", length)
	}
	var mask [4]byte
	if masked {
		if _, err = io.ReadFull(c.br, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload = make([]byte, length)
	if length > 0 {
		if _, err = io.ReadFull(c.br, payload); err != nil {
			return false, 0, nil, err
		}
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return fin, opcode, payload, nil
}

// bridgeServer accepts loopback WebSocket connections from the Agent Desk
// Chrome Extension so Agent Desk can control already-open tabs in the user's
// main Chrome browser with existing cookies and Chrome's native debugger banner.
type bridgeServer struct {
	logger   *slog.Logger
	onEvent  func(tabID, method string, params json.RawMessage)
	onDetach func(tabID, reason string)

	srv  *http.Server
	port int

	mu   sync.Mutex
	conn *bridgeConn
}

func startBridgeServer(port int, logger *slog.Logger, onEvent func(tabID, method string, params json.RawMessage), onDetach func(tabID, reason string)) (*bridgeServer, error) {
	if port < 0 || port > 65535 {
		port = DefaultBridgePort
	}
	addr := "127.0.0.1:" + strconv.Itoa(port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port
	b := &bridgeServer{
		logger:   logger,
		onEvent:  onEvent,
		onDetach: onDetach,
		port:     actualPort,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/bridge", b.handleWS)
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":        true,
			"connected": b.Connected(),
			"port":      b.port,
		})
	})
	b.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := b.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			if b.logger != nil {
				b.logger.Debug("chromeuse bridge stopped", "error", err)
			}
		}
	}()
	return b, nil
}

func (b *bridgeServer) Port() int { return b.port }

func (b *bridgeServer) Connected() bool {
	b.mu.Lock()
	c := b.conn
	b.mu.Unlock()
	return c != nil && c.Alive()
}

func (b *bridgeServer) activeConn() *bridgeConn {
	b.mu.Lock()
	c := b.conn
	b.mu.Unlock()
	if c != nil && c.Alive() {
		return c
	}
	return nil
}

func (b *bridgeServer) Close() {
	b.mu.Lock()
	c := b.conn
	b.conn = nil
	b.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
	if b.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_ = b.srv.Shutdown(ctx)
	}
}

func (b *bridgeServer) handleWS(w http.ResponseWriter, r *http.Request) {
	// Security: only accept connections from a Chrome extension (or empty Origin in tests).
	origin := r.Header.Get("Origin")
	if origin != "" && !strings.HasPrefix(origin, "chrome-extension://") {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		http.Error(w, "missing websocket key", http.StatusBadRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return
	}

	bc := &bridgeConn{
		conn:     conn,
		br:       bufio.NewReaderSize(rw.Reader, 64*1024),
		pending:  map[int64]chan bridgeResponse{},
		done:     make(chan struct{}),
		onEvent:  b.onEvent,
		onDetach: b.onDetach,
	}
	b.mu.Lock()
	prev := b.conn
	b.conn = bc
	b.mu.Unlock()
	if prev != nil {
		_ = prev.Close()
	}
	if b.logger != nil {
		b.logger.Info("chromeuse: Chrome extension connected", "origin", origin)
	}
	bc.readLoop()
}

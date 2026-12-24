package chromeuse

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	wsGUID         = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	maxWSFrameSize = 32 << 20 // 32 MiB for high-DPI full-page PNG screenshots
)

type cdpRequest struct {
	ID        int64  `json:"id"`
	SessionID string `json:"sessionId,omitempty"`
	Method    string `json:"method"`
	Params    any    `json:"params,omitempty"`
}

type cdpEnvelope struct {
	ID        int64           `json:"id,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpError       `json:"error,omitempty"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *cdpError) Error() string {
	return fmt.Sprintf("cdp error %d: %s", e.Code, e.Message)
}

type cdpResponse struct {
	result json.RawMessage
	err    error
}

// cdpConn is a minimal, zero-dependency RFC 6455 WebSocket JSON-RPC client for
// Chrome DevTools Protocol over loopback.
type cdpConn struct {
	conn    net.Conn
	br      *bufio.Reader
	writeMu sync.Mutex

	nextID  atomic.Int64
	mu      sync.Mutex
	pending map[int64]chan cdpResponse
	closed  bool
	onEvent func(sessionID, method string, params json.RawMessage)
	done    chan struct{}
}

func dialCDP(ctx context.Context, wsURL string, onEvent func(sessionID, method string, params json.RawMessage)) (*cdpConn, error) {
	c, err := dialCDPNoLoop(ctx, wsURL)
	if err != nil {
		return nil, err
	}
	c.onEvent = onEvent
	go c.readLoop()
	return c, nil
}

func dialCDPNoLoop(ctx context.Context, wsURL string) (*cdpConn, error) {
	u, err := url.Parse(wsURL)
	if err != nil {
		return nil, fmt.Errorf("chromeuse: parse ws url: %w", err)
	}
	if u.Scheme != "ws" {
		return nil, fmt.Errorf("chromeuse: unsupported scheme %q (expected loopback ws://)", u.Scheme)
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host += ":80"
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, fmt.Errorf("chromeuse: dial %s: %w", host, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	var keyRaw [16]byte
	if _, err := rand.Read(keyRaw[:]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyRaw[:])
	path := u.RequestURI()
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		path, u.Host, key)
	if _, err := io.WriteString(conn, req); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("chromeuse: ws handshake write: %w", err)
	}
	br := bufio.NewReaderSize(conn, 64*1024)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("chromeuse: ws handshake read: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return nil, fmt.Errorf("chromeuse: ws handshake status %s", resp.Status)
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	expected := base64.StdEncoding.EncodeToString(sum[:])
	if resp.Header.Get("Sec-WebSocket-Accept") != expected {
		_ = conn.Close()
		return nil, errors.New("chromeuse: ws handshake accept mismatch")
	}
	_ = conn.SetDeadline(time.Time{})

	return &cdpConn{
		conn:    conn,
		br:      br,
		pending: map[int64]chan cdpResponse{},
		done:    make(chan struct{}),
	}, nil
}

func (c *cdpConn) Call(ctx context.Context, sessionID, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan cdpResponse, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("chromeuse: CDP connection closed")
	}
	c.pending[id] = ch
	c.mu.Unlock()

	payload, err := json.Marshal(cdpRequest{ID: id, SessionID: sessionID, Method: method, Params: params})
	if err != nil {
		c.dropPending(id)
		return nil, err
	}
	if err := c.writeFrame(0x1, payload); err != nil {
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
		return nil, errors.New("chromeuse: CDP connection closed")
	}
}

func (c *cdpConn) dropPending(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *cdpConn) Alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (c *cdpConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	for id, ch := range c.pending {
		ch <- cdpResponse{err: errors.New("chromeuse: CDP connection closed")}
		delete(c.pending, id)
	}
	c.mu.Unlock()
	_ = c.writeFrame(0x8, nil)
	return c.conn.Close()
}

func (c *cdpConn) readLoop() {
	defer func() {
		c.mu.Lock()
		c.closed = true
		for id, ch := range c.pending {
			ch <- cdpResponse{err: errors.New("chromeuse: CDP connection closed")}
			delete(c.pending, id)
		}
		c.mu.Unlock()
		_ = c.conn.Close()
		close(c.done)
	}()

	var frag []byte
	var inFrag bool
	for {
		fin, op, data, err := c.readFrame()
		if err != nil {
			return
		}
		switch op {
		case 0x8: // close
			return
		case 0x9: // ping
			_ = c.writeFrame(0xA, data)
			continue
		case 0xA: // pong
			continue
		case 0x0: // continuation
			if !inFrag {
				_ = c.conn.Close()
				return
			}
			if uint64(len(frag))+uint64(len(data)) > maxWSFrameSize {
				_ = c.conn.Close()
				return
			}
			frag = append(frag, data...)
			if !fin {
				continue
			}
			data = frag
			frag = nil
			inFrag = false
		case 0x1, 0x2: // text/binary
			if !fin {
				if uint64(len(data)) > maxWSFrameSize {
					_ = c.conn.Close()
					return
				}
				frag = append(frag[:0], data...)
				inFrag = true
				continue
			}
			frag = nil
			inFrag = false
		default:
			continue
		}
		var env cdpEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		if env.ID != 0 {
			c.mu.Lock()
			ch, ok := c.pending[env.ID]
			delete(c.pending, env.ID)
			c.mu.Unlock()
			if ok {
				if env.Error != nil {
					ch <- cdpResponse{err: env.Error}
				} else {
					ch <- cdpResponse{result: env.Result}
				}
			}
		} else if env.Method != "" && c.onEvent != nil {
			c.onEvent(env.SessionID, env.Method, env.Params)
		}
	}
}

func (c *cdpConn) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	hdr := make([]byte, 0, 14)
	hdr = append(hdr, 0x80|opcode)
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n <= 0xFFFF:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		var lenBuf [8]byte
		binary.BigEndian.PutUint64(lenBuf[:], uint64(n))
		hdr = append(hdr, 0x80|127)
		hdr = append(hdr, lenBuf[:]...)
	}
	hdr = append(hdr, mask[:]...)
	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ mask[i%4]
	}
	if _, err := c.conn.Write(hdr); err != nil {
		return err
	}
	if n > 0 {
		if _, err := c.conn.Write(masked); err != nil {
			return err
		}
	}
	return nil
}

func (c *cdpConn) readFrame() (fin bool, opcode byte, payload []byte, err error) {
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
		return false, 0, nil, fmt.Errorf("chromeuse: ws frame too large (%d bytes)", length)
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

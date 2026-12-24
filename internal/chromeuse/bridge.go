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

	// gen is the pairing generation this connection authenticated under; it
	// is set once before the connection is registered and never changes.
	gen uint64
}

func (c *bridgeConn) Call(ctx context.Context, action string, params any) (json.RawMessage, error) {
	wait, err := c.send(action, params)
	if err != nil {
		return nil, err
	}
	return wait(ctx)
}

// send writes a request and returns a function that waits for its reply.
// Splitting the two lets a caller order the write against other writes (the
// extension handles one socket's messages in order) without holding that
// ordering while the reply is pending.
func (c *bridgeConn) send(action string, params any) (func(context.Context) (json.RawMessage, error), error) {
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
	return func(ctx context.Context) (json.RawMessage, error) {
		select {
		case res := <-ch:
			return res.result, res.err
		case <-ctx.Done():
			c.dropPending(id)
			return nil, ctx.Err()
		case <-c.done:
			return nil, errors.New("chromeuse: extension bridge disconnected")
		}
	}, nil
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
		_ = c.conn.Close()
		close(c.done)
	}()

	var frag []byte
	var inFrag bool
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
		case 0x1, 0x2:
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

func (c *bridgeConn) writeJSON(v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.writeServerFrame(0x1, payload)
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
	return c.readClientFrameLimit(maxWSFrameSize)
}

// readClientFrameLimit reads one frame, refusing payloads above limit before
// allocating them (unauthenticated peers get a small limit).
func (c *bridgeConn) readClientFrameLimit(limit uint64) (fin bool, opcode byte, payload []byte, err error) {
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
	if length > limit {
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
//
// A connection only becomes the active peer after it proves it is the
// extension instance the user paired (see bridge_auth.go); until then the
// existing authenticated connection stays in place.
type bridgeServer struct {
	logger   *slog.Logger
	onEvent  func(tabID, method string, params json.RawMessage)
	onDetach func(tabID, reason string)
	pairing  *bridgePairing

	srv  *http.Server
	port int

	// pendingAuth counts connections still authenticating, to bound them.
	pendingAuth atomic.Int32

	mu   sync.Mutex
	conn *bridgeConn
}

// maxPendingBridgeAuth bounds concurrent unauthenticated bridge connections.
const maxPendingBridgeAuth = 8

// maxBridgeAuthFrame bounds frames read before a peer has authenticated.
const maxBridgeAuthFrame = 8 << 10

func startBridgeServer(port int, logger *slog.Logger, pairing *bridgePairing, onEvent func(tabID, method string, params json.RawMessage), onDetach func(tabID, reason string)) (*bridgeServer, error) {
	if port < 0 || port > 65535 {
		port = DefaultBridgePort
	}
	if pairing == nil {
		pairing = newBridgePairing("")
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
		pairing:  pairing,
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
	return b.activeConn() != nil
}

// activeConn returns the registered connection only while it is alive and
// its pairing generation is still the authorized one, so a revoked
// connection is unusable even before revokeStale closes it.
// Lock order: b.mu, then pairing.mu.
func (b *bridgeServer) activeConn() *bridgeConn {
	b.mu.Lock()
	c := b.conn
	ok := c != nil && b.pairing.authorizes(c.gen)
	b.mu.Unlock()
	if ok && c.Alive() {
		return c
	}
	return nil
}

// register makes bc the active connection if, at this moment, the pairing
// generation it authenticated under is still current. The check and the
// swap happen under b.mu, and revokeStale also takes b.mu after the
// generation changes, so a connection authorized before a revoke either is
// refused here or is closed by that revokeStale.
func (b *bridgeServer) register(bc *bridgeConn) bool {
	b.mu.Lock()
	if !b.pairing.authorizes(bc.gen) {
		b.mu.Unlock()
		return false
	}
	prev := b.conn
	b.conn = bc
	b.mu.Unlock()
	if prev != nil && prev != bc {
		_ = prev.Close()
	}
	return true
}

// unregister clears b.conn if bc is still the active connection, so an
// exited bridgeConn and its reader buffer can be reclaimed immediately.
func (b *bridgeServer) unregister(bc *bridgeConn) {
	b.mu.Lock()
	if b.conn == bc {
		b.conn = nil
	}
	b.mu.Unlock()
}

// revokeStale closes the active connection if its generation is no longer
// authorized (after unpairing or pairing a different instance). A newer
// connection registered under the current generation is left alone.
func (b *bridgeServer) revokeStale() {
	b.mu.Lock()
	c := b.conn
	if c != nil && !b.pairing.authorizes(c.gen) {
		b.conn = nil
	} else {
		c = nil
	}
	b.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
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
	// Only a Chrome extension origin can be paired; the origin is also bound
	// into the authentication proof, so it is checked again there.
	origin := r.Header.Get("Origin")
	if !validExtensionOrigin(origin) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		http.Error(w, "missing websocket key", http.StatusBadRequest)
		return
	}
	if b.pendingAuth.Add(1) > maxPendingBridgeAuth {
		b.pendingAuth.Add(-1)
		http.Error(w, "too many pending connections", http.StatusServiceUnavailable)
		return
	}
	authPending := true
	defer func() {
		if authPending {
			b.pendingAuth.Add(-1)
		}
	}()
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
	paired, err := b.authenticate(bc, origin)
	b.pendingAuth.Add(-1)
	authPending = false
	if err != nil {
		if b.logger != nil {
			// Only the failure class is logged, never nonces, MACs or codes.
			b.logger.Debug("chromeuse: Chrome extension authentication failed", "origin", origin, "reason", err.Error())
		}
		_ = bc.Close()
		// A pairing may have completed before the reply failed; never leave a
		// connection of a superseded generation registered.
		b.revokeStale()
		return
	}

	if !b.register(bc) {
		// Authorization was revoked or replaced while this handshake ran.
		if b.logger != nil {
			b.logger.Debug("chromeuse: Chrome extension authorization changed during handshake", "origin", origin)
		}
		_ = bc.Close()
		b.revokeStale()
		return
	}
	defer b.unregister(bc)
	if b.logger != nil {
		b.logger.Info("chromeuse: Chrome extension connected", "origin", origin, "newlyPaired", paired)
	}
	bc.readLoop()
}

type bridgeProof struct {
	InstanceID  string `json:"instanceId"`
	ClientNonce string `json:"clientNonce"`
	MAC         string `json:"mac"`
}

type bridgeHello struct {
	Auth *bridgeProof `json:"auth,omitempty"`
	Pair *bridgeProof `json:"pair,omitempty"`
}

// authenticate runs the challenge/response of bridge_auth.go on a fresh
// connection. It reports whether this connection created a new pairing.
func (b *bridgeServer) authenticate(bc *bridgeConn, origin string) (bool, error) {
	nonce, err := newBridgeNonce()
	if err != nil {
		return false, err
	}
	_ = bc.conn.SetReadDeadline(time.Now().Add(bridgeAuthTimeout))
	defer func() { _ = bc.conn.SetReadDeadline(time.Time{}) }()
	if err := bc.writeJSON(map[string]any{"event": "auth_challenge", "v": bridgeAuthVersion, "nonce": nonce}); err != nil {
		return false, err
	}
	for {
		fin, op, data, err := bc.readClientFrameLimit(maxBridgeAuthFrame)
		if err != nil {
			return false, errors.New("no_auth_response")
		}
		switch op {
		case 0x8:
			return false, errors.New("closed_before_auth")
		case 0x9:
			_ = bc.writeServerFrame(0xA, data)
			continue
		case 0xA:
			continue
		case 0x1:
			if !fin {
				return false, errBridgeBadRequest
			}
		default:
			return false, errBridgeBadRequest
		}
		var hello bridgeHello
		if json.Unmarshal(data, &hello) != nil {
			return false, b.rejectAuth(bc, errBridgeBadRequest)
		}
		switch {
		case hello.Auth != nil:
			p := hello.Auth
			smac, gen, err := b.pairing.verifyAuthGen(origin, p.InstanceID, nonce, p.ClientNonce, p.MAC)
			if err != nil {
				return false, b.rejectAuth(bc, err)
			}
			bc.gen = gen
			if err := bc.writeJSON(map[string]any{"event": "auth_ok", "mac": smac}); err != nil {
				return false, err
			}
			return false, nil
		case hello.Pair != nil:
			p := hello.Pair
			wrapped, smac, gen, err := b.pairing.completePairingGen(origin, p.InstanceID, nonce, p.ClientNonce, p.MAC)
			if err != nil {
				return false, b.rejectAuth(bc, err)
			}
			bc.gen = gen
			if err := bc.writeJSON(map[string]any{"event": "paired", "secret": wrapped, "mac": smac}); err != nil {
				return false, err
			}
			return true, nil
		default:
			return false, b.rejectAuth(bc, errBridgeBadRequest)
		}
	}
}

// rejectAuth tells the extension why it was refused (a fixed reason code only).
func (b *bridgeServer) rejectAuth(bc *bridgeConn, reason error) error {
	_ = bc.writeJSON(map[string]any{"event": "auth_failed", "reason": reason.Error()})
	return reason
}

package daemon

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/app"
)

// Server exposes a Host over a token-authenticated local IPC socket with
// sequenced NDJSON event replay so UI clients can disconnect and reconnect
// without interrupting running agent sessions.
type Server struct {
	dir       string
	version   string
	host      Host
	logger    *slog.Logger
	token     string
	startedAt time.Time

	ln        net.Listener
	transport string
	address   string

	mu        sync.Mutex
	closed    bool
	seq       uint64
	ring      []Event
	ringCap   int
	subs      map[uint64]chan Event
	nextSubID uint64
	unsubHost func()

	shutdownOnce sync.Once
	shutdownCh   chan struct{}
}

// Start creates and starts an authenticated daemon Server listening in dir.
func Start(dir, version string, host Host, logger *slog.Logger) (*Server, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if host == nil {
		return nil, errors.New("daemon: nil host")
	}
	token, err := ensureToken(dir)
	if err != nil {
		return nil, err
	}
	ln, transport, addr, err := listenIPC(dir)
	if err != nil {
		return nil, err
	}
	s := &Server{
		dir:        dir,
		version:    version,
		host:       host,
		logger:     logger,
		token:      token,
		startedAt:  time.Now(),
		ln:         ln,
		transport:  transport,
		address:    addr,
		ringCap:    defaultEventRingSize,
		subs:       map[uint64]chan Event{},
		shutdownCh: make(chan struct{}),
	}
	if err := s.writeMeta(); err != nil {
		_ = ln.Close()
		cleanupIPC(dir)
		return nil, err
	}
	s.unsubHost = host.Subscribe(func() {
		s.Publish("sessions", s.host.Sessions())
	})
	go s.acceptLoop()
	return s, nil
}

// Done returns a channel closed when the server shuts down.
func (s *Server) Done() <-chan struct{} {
	return s.shutdownCh
}

// Address returns the transport address the server listens on.
func (s *Server) Address() string {
	return s.address
}

// Close shuts down the daemon listener, closes subscribers, and cleans up files.
func (s *Server) Close() error {
	var err error
	s.shutdownOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		for id, ch := range s.subs {
			close(ch)
			delete(s.subs, id)
		}
		clear(s.ring)
		s.ring = nil
		s.mu.Unlock()
		if s.unsubHost != nil {
			s.unsubHost()
		}
		if s.ln != nil {
			err = s.ln.Close()
		}
		cleanupIPC(s.dir)
		_ = os.Remove(filepath.Join(s.dir, MetaFileName))
		close(s.shutdownCh)
	})
	return err
}

// Publish records an event into the ring buffer and fans it out to all active
// UI subscribers without blocking if a slow subscriber falls behind.
func (s *Server) Publish(kind string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.seq++
	ev := Event{
		Seq:       s.seq,
		Kind:      kind,
		Timestamp: time.Now(),
		Payload:   raw,
	}
	if s.ringCap > 0 {
		if len(s.ring) >= s.ringCap {
			copy(s.ring, s.ring[1:])
			s.ring[len(s.ring)-1] = ev
		} else {
			if s.ring == nil {
				s.ring = make([]Event, 0, s.ringCap)
			}
			s.ring = append(s.ring, ev)
		}
	}
	for _, ch := range s.subs {
		select {
		case ch <- ev:
		default:
			// Drop oldest queued event for slow subscriber to stay non-blocking.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
	s.mu.Unlock()
}

func (s *Server) acceptLoop() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			select {
			case <-s.shutdownCh:
				return
			default:
				s.logger.Debug("daemon accept error", "error", err)
				return
			}
		}
		go s.serveConn(conn)
	}
}

func (s *Server) serveConn(conn net.Conn) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	enc := json.NewEncoder(conn)
	var writeMu sync.Mutex
	writeResp := func(resp Response) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return enc.Encode(resp)
	}

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var req Request
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = writeResp(Response{Error: "invalid request JSON"})
			continue
		}
		if subtle.ConstantTimeCompare([]byte(req.Token), []byte(s.token)) != 1 {
			_ = writeResp(Response{ID: req.ID, Error: "unauthorized"})
			return
		}
		if req.Method == "subscribe" {
			var p subscribeParams
			_ = json.Unmarshal(req.Params, &p)
			s.streamEvents(req.ID, p.LastSeq, writeResp)
			return
		}
		res, err := s.dispatch(req)
		if err != nil {
			_ = writeResp(Response{ID: req.ID, Error: err.Error()})
			continue
		}
		raw, _ := json.Marshal(res)
		if err := writeResp(Response{ID: req.ID, Result: raw}); err != nil {
			return
		}
		if req.Method == "shutdown" {
			go func() { _ = s.Close() }()
			return
		}
	}
}

func (s *Server) streamEvents(reqID uint64, lastSeq uint64, writeResp func(Response) error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = writeResp(Response{ID: reqID, Error: "daemon shutting down"})
		return
	}
	s.nextSubID++
	subID := s.nextSubID
	ch := make(chan Event, 64)
	s.subs[subID] = ch
	var replay []Event
	for _, ev := range s.ring {
		if ev.Seq > lastSeq {
			replay = append(replay, ev)
		}
	}
	curSeq := s.seq
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.subs, subID)
		s.mu.Unlock()
	}()

	// Acknowledge subscription.
	ack, _ := json.Marshal(map[string]any{"subscribed": true, "seq": curSeq})
	if err := writeResp(Response{ID: reqID, Result: ack}); err != nil {
		return
	}
	// If the client had no prior state or missed events beyond the ring, send an immediate full sessions snapshot.
	if len(replay) == 0 {
		raw, _ := json.Marshal(s.host.Sessions())
		ev := Event{Seq: curSeq, Kind: "sessions", Timestamp: time.Now(), Payload: raw}
		if err := writeResp(Response{Event: &ev}); err != nil {
			return
		}
	} else {
		for i := range replay {
			ev := replay[i]
			if err := writeResp(Response{Event: &ev}); err != nil {
				return
			}
		}
	}
	replay = nil

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-s.shutdownCh:
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := writeResp(Response{Event: &ev}); err != nil {
				return
			}
		case <-heartbeat.C:
			ev := Event{Seq: curSeq, Kind: "heartbeat", Timestamp: time.Now()}
			if err := writeResp(Response{Event: &ev}); err != nil {
				return
			}
		}
	}
}

func (s *Server) dispatch(req Request) (any, error) {
	switch req.Method {
	case "ping":
		sessions := s.host.Sessions()
		active := 0
		for _, snap := range sessions {
			if snap.AtWork() {
				active++
			}
		}
		return Status{
			Running:        true,
			PID:            os.Getpid(),
			Version:        s.version,
			Transport:      s.transport,
			Address:        s.address,
			StartedAt:      s.startedAt,
			UptimeSeconds:  int64(time.Since(s.startedAt).Seconds()),
			ActiveSessions: active,
			TotalSessions:  len(sessions),
		}, nil
	case "sessions.list":
		return s.host.Sessions(), nil
	case "providers.list":
		return s.host.Providers(), nil
	case "quotas.list":
		return s.host.Quotas(), nil
	case "sessions.create":
		var p app.NewSessionRequest
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, fmt.Errorf("invalid create params: %w", err)
		}
		id, err := s.host.NewSession(p)
		if err != nil {
			return nil, err
		}
		return createResult{ID: id}, nil
	case "sessions.send":
		var p sendParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, fmt.Errorf("invalid send params: %w", err)
		}
		if err := s.host.Send(p.SessionID, p.Text); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	case "sessions.interrupt":
		var p sessionIDParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, fmt.Errorf("invalid interrupt params: %w", err)
		}
		if err := s.host.Interrupt(p.SessionID); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	case "sessions.approve":
		var p approveParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, fmt.Errorf("invalid approve params: %w", err)
		}
		if err := s.host.Respond(p.SessionID, p.ApprovalID, p.Decision); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	case "shutdown":
		return map[string]bool{"ok": true}, nil
	default:
		return nil, fmt.Errorf("unknown method %q", req.Method)
	}
}

func (s *Server) writeMeta() error {
	meta := Meta{
		PID:       os.Getpid(),
		Version:   s.version,
		Transport: s.transport,
		Address:   s.address,
		StartedAt: s.startedAt,
	}
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.dir, MetaFileName), raw, 0o600)
}

func ensureToken(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, TokenFileName)
	if raw, err := os.ReadFile(path); err == nil {
		if tok := strings.TrimSpace(string(raw)); len(tok) >= 32 {
			return tok, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(tok), 0o600); err != nil {
		return "", err
	}
	return tok, nil
}

func readToken(dir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, TokenFileName))
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", errors.New("daemon: empty auth token")
	}
	return tok, nil
}

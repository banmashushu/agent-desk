package session

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

// fakeDriver starts fakeSessions and remembers how it was asked.
type fakeDriver struct {
	mu       sync.Mutex
	starts   []agent.StartOptions
	resumes  []string
	sessions []*fakeSession
	startErr error
	listed   int
	started  chan *fakeSession
	// gate, when set, holds starts until it is closed or their context ends.
	gate chan struct{}
	// sendErr is what the sessions it starts answer every message with.
	sendErr error
	// opened are the permissions sessions were started or resumed with;
	// fixed makes its sessions unable to switch permission while they run.
	opened []agent.Permission
	fixed  bool
}

func newFakeDriver() *fakeDriver { return &fakeDriver{started: make(chan *fakeSession, 16)} }

func (d *fakeDriver) Start(ctx context.Context, opts agent.StartOptions) (agent.Session, error) {
	return d.open(ctx, opts, "")
}

func (d *fakeDriver) Resume(ctx context.Context, id string, opts agent.StartOptions) (agent.Session, error) {
	return d.open(ctx, opts, id)
}

func (d *fakeDriver) open(ctx context.Context, opts agent.StartOptions, resumeID string) (agent.Session, error) {
	d.mu.Lock()
	gate := d.gate
	d.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	d.mu.Lock()
	if resumeID == "" {
		d.starts = append(d.starts, opts)
	} else {
		d.resumes = append(d.resumes, resumeID)
	}
	d.opened = append(d.opened, opts.Permission)
	fixed := d.fixed
	if d.startErr != nil {
		err := d.startErr
		d.mu.Unlock()
		return nil, err
	}
	s := &fakeSession{onEvent: opts.OnEvent, sent: make(chan string, 16), sendErr: d.sendErr}
	d.sessions = append(d.sessions, s)
	d.mu.Unlock()
	id := resumeID
	if id == "" {
		id = "prov-1"
	}
	opts.OnEvent(agent.SessionStarted{ProviderID: id, Model: "model-x"})
	d.started <- s
	if fixed {
		return fixedSession{s}, nil
	}
	return s, nil
}

// fixedSession is a session that cannot switch permission while it runs.
type fixedSession struct{ s *fakeSession }

func (f fixedSession) Send(ctx context.Context, text string) error { return f.s.Send(ctx, text) }
func (f fixedSession) Interrupt(ctx context.Context) error         { return f.s.Interrupt(ctx) }
func (f fixedSession) Respond(id string, d agent.Decision) error   { return f.s.Respond(id, d) }
func (f fixedSession) Close() error                                { return f.s.Close() }

func (d *fakeDriver) openedWith() []agent.Permission {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]agent.Permission(nil), d.opened...)
}

// Models makes the fake driver list models, counting the requests.
func (d *fakeDriver) Models(context.Context) ([]agent.Model, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.listed++
	return []agent.Model{{ID: "fast", Name: "Fast", Efforts: []string{"low", "high"}}}, nil
}

func (d *fakeDriver) counts() (starts, resumes int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.starts), len(d.resumes)
}

// fakeSession is a session whose agent the test plays.
type fakeSession struct {
	onEvent func(agent.Event)

	mu         sync.Mutex
	sent       chan string
	interrupts int
	// interruptGate, when set, holds Interrupt until it is closed.
	interruptGate chan struct{}
	responses     map[string]agent.Decision
	closed        bool
	sendErr       error
	respondErr    error
	models        []string // model:effort, as set
	// rejected is a model the fake agent refuses; modelErr what every
	// switch answers.
	rejected string
	modelErr error
	// gate, when set, holds each model switch until it can receive;
	// closeGate holds Close the same way.
	gate, closeGate chan struct{}
	// permissions are the switches asked of the running agent; permErr is
	// what they answer.
	permissions []agent.Permission
	permErr     error
	// restartFor is an effort it takes only at a start.
	restartFor string
	// tiers are the speed tiers asked of the running agent.
	tiers []string
}

func (s *fakeSession) SetServiceTier(_ context.Context, tier string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tiers = append(s.tiers, tier)
	return nil
}

func (s *fakeSession) serviceTiers() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.tiers...)
}

func (s *fakeSession) SetPermission(_ context.Context, p agent.Permission) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.permissions = append(s.permissions, p)
	return s.permErr
}

func (s *fakeSession) SetModel(_ context.Context, model, effort string) error {
	s.mu.Lock()
	s.models = append(s.models, model+":"+effort)
	gate := s.gate
	s.mu.Unlock()
	if gate != nil {
		<-gate
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if model != "" && model == s.rejected {
		return errBoom
	}
	if effort != "" && effort == s.restartFor {
		return agent.ErrNeedsRestart
	}
	return s.modelErr
}

func (s *fakeSession) Send(_ context.Context, text string) error {
	s.mu.Lock()
	err := s.sendErr
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.sent <- text
	return nil
}

// SendFiles hands on the text with the files, as "text [file,file]".
func (s *fakeSession) SendFiles(ctx context.Context, text string, files []string) error {
	return s.Send(ctx, text+" ["+strings.Join(files, ",")+"]")
}

func (s *fakeSession) Interrupt(context.Context) error {
	s.mu.Lock()
	gate := s.interruptGate
	s.interrupts++
	s.mu.Unlock()
	if gate != nil {
		<-gate // a slow agent: the interrupt takes until the gate opens
	}
	return nil
}

func (s *fakeSession) Respond(id string, d agent.Decision) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.respondErr != nil {
		return s.respondErr
	}
	if s.responses == nil {
		s.responses = map[string]agent.Decision{}
	}
	s.responses[id] = d
	return nil
}

func (s *fakeSession) Close() error {
	s.mu.Lock()
	gate := s.closeGate
	s.mu.Unlock()
	if gate != nil {
		<-gate
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

func (s *fakeSession) emit(events ...agent.Event) {
	for _, e := range events {
		s.onEvent(e)
	}
}

func (s *fakeSession) state() (interrupts int, responses map[string]agent.Decision, closed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]agent.Decision{}
	for k, v := range s.responses {
		out[k] = v
	}
	return s.interrupts, out, s.closed
}

var errBoom = errors.New("boom")

// harness is a manager on a temporary store with a fake Codex driver.
type harness struct {
	t      *testing.T
	dir    string
	store  *store.Sessions
	driver *fakeDriver
	m      *Manager
	clock  time.Time
	mu     sync.Mutex
	// extra adds to the manager's options.
	extra func(*Options)
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessWith(t, nil)
}

func newHarnessWith(t *testing.T, extra func(*Options)) *harness {
	t.Helper()
	h := &harness{t: t, dir: t.TempDir(), driver: newFakeDriver(), clock: time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC), extra: extra}
	h.open()
	return h
}

func (h *harness) open() {
	h.t.Helper()
	st, err := store.OpenSessions(h.dir)
	if err != nil {
		h.t.Fatal(err)
	}
	h.store = st
	opts := Options{
		Store:   st,
		Drivers: map[agent.Provider]agent.Driver{agent.Codex: h.driver},
		Now:     h.now,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if h.extra != nil {
		h.extra(&opts)
	}
	h.m = NewManager(opts)
	h.t.Cleanup(h.m.Close)
}

func (h *harness) now() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clock = h.clock.Add(time.Second)
	return h.clock
}

// session waits until the session's snapshot satisfies ok.
func (h *harness) session(id string, ok func(agent.Snapshot) bool) agent.Snapshot {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last agent.Snapshot
	for time.Now().Before(deadline) {
		for _, s := range h.m.Sessions() {
			if s.ID == id {
				last = s
				if ok(s) {
					return s
				}
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	h.t.Fatalf("session %s never got there; last = %+v", id, last)
	return agent.Snapshot{}
}

func (h *harness) newSession() string {
	h.t.Helper()
	id, err := h.m.NewSession(agent.Codex, "/repo", "")
	if err != nil {
		h.t.Fatal(err)
	}
	return id
}

// sendAndStart sends text to a new session and returns the agent's side.
func (h *harness) sendAndStart(id, text string) *fakeSession {
	h.t.Helper()
	if err := h.m.Send(id, text); err != nil {
		h.t.Fatal(err)
	}
	select {
	case s := <-h.driver.started:
		if got := <-s.sent; got != text {
			h.t.Fatalf("agent got %q, want %q", got, text)
		}
		return s
	case <-time.After(5 * time.Second):
		h.t.Fatal("the agent was never started")
		return nil
	}
}

func status(st agent.Status) func(agent.Snapshot) bool {
	return func(s agent.Snapshot) bool { return s.Status == st }
}

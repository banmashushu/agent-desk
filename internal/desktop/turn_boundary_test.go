package desktop

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/session"
	"agent-desk/internal/store"
)

// boundaryLog records, in order, what the turn boundary and the synthetic
// agent did.
type boundaryLog struct {
	mu     sync.Mutex
	events []string
}

func (l *boundaryLog) add(e string) {
	l.mu.Lock()
	l.events = append(l.events, e)
	l.mu.Unlock()
}

func (l *boundaryLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

func (l *boundaryLog) waitFor(t *testing.T, e string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !slices.Contains(l.all(), e) {
		if time.Now().After(deadline) {
			t.Fatalf("never saw %q; saw %q", e, l.all())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// boundaryDriver is a synthetic agent: it starts at once and records what
// it is sent.
type boundaryDriver struct {
	log     *boundaryLog
	started chan *boundarySession
}

func (d *boundaryDriver) Start(_ context.Context, opts agent.StartOptions) (agent.Session, error) {
	s := &boundarySession{emit: opts.OnEvent, log: d.log}
	opts.OnEvent(agent.SessionStarted{ProviderID: "synthetic-1"})
	d.started <- s
	return s, nil
}

func (d *boundaryDriver) Resume(ctx context.Context, _ string, opts agent.StartOptions) (agent.Session, error) {
	return d.Start(ctx, opts)
}

type boundarySession struct {
	emit func(agent.Event)
	log  *boundaryLog
}

func (s *boundarySession) Send(_ context.Context, text string) error {
	s.log.add("send:" + text)
	return nil
}
func (s *boundarySession) Interrupt(context.Context) error      { return nil }
func (s *boundarySession) Respond(string, agent.Decision) error { return nil }
func (s *boundarySession) Close() error                         { return nil }

// fakeChrome holds Chrome bindings by session, as chromeuse.Manager's
// ReleaseSession lets them go.
type fakeChrome struct {
	log   *boundaryLog
	mu    sync.Mutex
	bound map[string]bool
}

func (c *fakeChrome) bind(id string) {
	c.mu.Lock()
	c.bound[id] = true
	c.mu.Unlock()
}

func (c *fakeChrome) ReleaseSession(id string) {
	c.mu.Lock()
	had := c.bound[id]
	delete(c.bound, id)
	c.mu.Unlock()
	if had {
		c.log.add("release:" + id)
	}
}

func (c *fakeChrome) isBound(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bound[id]
}

type boundaryRig struct {
	log      *boundaryLog
	chrome   *fakeChrome
	drv      *boundaryDriver
	m        *session.Manager
	mu       sync.Mutex
	captured []agent.Snapshot
	drafts   []config.MemoryEntry
}

func newBoundaryRig(t *testing.T) *boundaryRig {
	t.Helper()
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &boundaryRig{log: &boundaryLog{}}
	r.chrome = &fakeChrome{log: r.log, bound: map[string]bool{}}
	r.drv = &boundaryDriver{log: r.log, started: make(chan *boundarySession, 8)}
	b := turnBoundary{
		capture: func(snap agent.Snapshot) {
			r.mu.Lock()
			r.captured = append(r.captured, snap)
			r.drafts = append(r.drafts, detectSessionPitfalls(snap)...)
			r.mu.Unlock()
			r.log.add("capture:" + snap.ID)
		},
		chrome: r.chrome,
	}
	r.m = session.NewManager(session.Options{
		Store:          st,
		Drivers:        map[agent.Provider]agent.Driver{agent.Claude: r.drv},
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnTurnFinished: b.finished,
	})
	t.Cleanup(r.m.Close)
	return r
}

func (r *boundaryRig) session(t *testing.T, id string, ok func(agent.Snapshot) bool) agent.Snapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range r.m.Sessions() {
			if s.ID == id && ok(s) {
				return s
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("session %s never got there", id)
	return agent.Snapshot{}
}

func (r *boundaryRig) newSession(t *testing.T, dir string) string {
	t.Helper()
	id, err := r.m.Create(session.Spec{Provider: agent.Claude, Cwd: dir, Permission: agent.PermissionAsk})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (r *boundaryRig) start(t *testing.T) *boundarySession {
	t.Helper()
	select {
	case s := <-r.drv.started:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("the agent never started")
		return nil
	}
}

// A turn holding a user correction and a fail -> fix loop, which bound
// Chrome, ends with a plain follow-up already queued: by the time the
// follow-up reaches the agent, the first turn was captured once (its own
// correction and fix, not the follow-up) and its Chrome binding released.
func TestATurnEndingIntoAQueuedFollowUpIsCapturedAndLetsChromeGo(t *testing.T) {
	r := newBoundaryRig(t)
	dir := t.TempDir()
	id := r.newSession(t, dir)
	correction := "不要用 rg 搜索，统一用 grep"
	if err := r.m.Send(id, correction); err != nil {
		t.Fatal(err)
	}
	side := r.start(t)
	r.log.waitFor(t, "send:"+correction)
	r.chrome.bind(id) // the turn drives Chrome
	for _, it := range []agent.Item{
		{ID: "t1", Kind: agent.ItemTool, Title: "go test ./internal/parser/...", Failed: true,
			Text: "--- FAIL: TestEmpty (0.00s)\ninternal/parser/parse_test.go:12: unexpected EOF"},
		{ID: "t2", Kind: agent.ItemTool, Title: "edit_file internal/parser/parse.go", Text: "Updated internal/parser/parse.go"},
		{ID: "t3", Kind: agent.ItemTool, Title: "go test ./internal/parser/...", Text: "ok  repo/internal/parser 0.02s"},
		{ID: "a1", Kind: agent.ItemAgent, Text: "Handled empty input in the parser."},
	} {
		side.emit(agent.ItemCompleted{Item: it})
	}
	follow := "好的，继续下一步"
	if err := r.m.Send(id, follow); err != nil {
		t.Fatal(err)
	}
	r.session(t, id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })

	side.emit(agent.TurnEnded{Status: agent.StatusDone})
	r.log.waitFor(t, "send:"+follow)

	events := r.log.all()
	capture := slices.Index(events, "capture:"+id)
	release := slices.Index(events, "release:"+id)
	sent := slices.Index(events, "send:"+follow)
	if capture < 0 || release < 0 || capture > sent || release > sent {
		t.Fatalf("events = %q", events)
	}
	if r.chrome.isBound(id) {
		t.Fatal("the first turn's Chrome binding is still held")
	}
	r.mu.Lock()
	captured, drafts := len(r.captured), slices.Clone(r.drafts)
	r.mu.Unlock()
	if captured != 1 {
		t.Fatalf("captured %d times", captured)
	}
	var sources []string
	for _, d := range drafts {
		sources = append(sources, d.Source)
		if strings.Contains(d.Content, follow) {
			t.Fatalf("the follow-up was taken for the turn's: %+v", d)
		}
	}
	if len(drafts) != 2 || !strings.HasPrefix(sources[0], "auto:fail-fix") || !strings.HasPrefix(sources[1], "auto:user-correction") {
		t.Fatalf("drafts = %q", sources)
	}

	// The follow-up's own turn binds Chrome again; it ends, and is captured
	// once more: two in all.
	r.chrome.bind(id)
	side.emit(agent.TurnEnded{Status: agent.StatusDone})
	r.session(t, id, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone })
	r.mu.Lock()
	captured = len(r.captured)
	r.mu.Unlock()
	if captured != 2 || r.chrome.isBound(id) {
		t.Fatalf("after the second turn: captured %d, bound %v", captured, r.chrome.isBound(id))
	}
}

// A plain turn ending releases its own Chrome binding only: another
// session's running turn keeps its binding.
func TestATurnEndingLeavesAnotherRunningSessionsChrome(t *testing.T) {
	r := newBoundaryRig(t)
	dir := t.TempDir()
	busy := r.newSession(t, dir)
	if err := r.m.Send(busy, "long job"); err != nil {
		t.Fatal(err)
	}
	r.start(t)
	r.log.waitFor(t, "send:long job")
	r.chrome.bind(busy)
	id := r.newSession(t, dir)
	if err := r.m.Send(id, "short job"); err != nil {
		t.Fatal(err)
	}
	side := r.start(t)
	r.log.waitFor(t, "send:short job")
	r.chrome.bind(id)
	side.emit(agent.TurnEnded{Status: agent.StatusDone})
	r.session(t, id, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone })
	if r.chrome.isBound(id) || !r.chrome.isBound(busy) {
		t.Fatalf("bound: finished %v, running %v", r.chrome.isBound(id), r.chrome.isBound(busy))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.captured) != 1 || r.captured[0].ID != id {
		t.Fatalf("captured = %d", len(r.captured))
	}
}

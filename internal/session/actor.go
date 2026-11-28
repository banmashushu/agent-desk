package session

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

const (
	startTimeout     = 2 * time.Minute
	sendTimeout      = time.Minute
	interruptTimeout = 15 * time.Second
	// maxRounds bounds how many inbox batches run before a publish, so a
	// stream of events still shows up.
	maxRounds = 4
)

type (
	cmdSend      struct{ text string }
	cmdInterrupt struct{}
	cmdRespond   struct {
		approvalID string
		decision   agent.Decision
	}
	cmdClose struct{}
	// event is a driver's event, tagged with the connection it came from.
	event struct {
		gen int
		e   agent.Event
	}
	// startResult is the outcome of starting or resuming the agent's session.
	startResult struct {
		gen  int
		sess agent.Session
		err  error
	}
)

// actor owns one session. Only its goroutine touches the fields below
// published; everyone else reads the published snapshot.
type actor struct {
	m         *Manager
	id        string
	inbox     *inbox
	done      chan struct{}
	published atomic.Pointer[agent.Snapshot]

	meta, saved store.SessionMeta
	items       []agent.Item
	ids         map[string]bool
	// inflight are the items being written, oldest first; the newest shows.
	inflight  []agent.Item
	approvals []agent.Approval
	// beforeWaiting is the status to go back to once nothing waits on the
	// user: an approval can come between turns, as from a background task.
	beforeWaiting agent.Status
	// turnError is the agent's error already noted this turn.
	turnError string
	sess      agent.Session
	// gen numbers connections, so a dropped one's events are ignored.
	gen int
	// cancelStart stops the agent's session from starting; nil unless one
	// is starting. queued holds the messages that wait for it.
	cancelStart context.CancelFunc
	queued      []string
	log         *store.Log
}

func newActor(m *Manager, meta, saved store.SessionMeta, items []agent.Item) *actor {
	a := &actor{
		m: m, id: meta.ID, inbox: newInbox(), done: make(chan struct{}),
		meta: meta, saved: saved, items: items, ids: map[string]bool{},
	}
	for _, it := range items {
		a.ids[it.ID] = true
	}
	snap := a.snapshot()
	a.published.Store(&snap)
	return a
}

func (a *actor) run(ctx context.Context) {
	defer close(a.done)
	defer a.discardLeftovers()
	a.publish()
	for {
		select {
		case <-a.inbox.wake:
		case <-ctx.Done():
			a.shutdown()
			return
		}
		for round := 0; round < maxRounds; round++ {
			batch := a.inbox.drain()
			if len(batch) == 0 {
				break
			}
			for _, msg := range batch {
				if a.handle(ctx, msg) {
					return
				}
			}
		}
		a.publish()
	}
}

// handle runs one message and reports whether the actor is done.
func (a *actor) handle(ctx context.Context, msg any) bool {
	switch m := msg.(type) {
	case cmdSend:
		a.send(ctx, m.text)
	case cmdInterrupt:
		a.interrupt(ctx)
	case cmdRespond:
		a.respond(m)
	case startResult:
		a.onStarted(ctx, m)
	case cmdClose:
		a.shutdown()
		return true
	case event:
		if m.gen == a.gen {
			a.apply(m.e)
		}
	}
	return false
}

func (a *actor) send(ctx context.Context, text string) {
	running := a.sess != nil && a.meta.Status.Busy()
	if a.meta.Title == "" {
		a.meta.Title = titleFrom(text)
	}
	a.appendItem(agent.Item{ID: "u-" + newID(), Kind: agent.ItemUser, Text: text})
	if len(a.approvals) > 0 {
		a.beforeWaiting = agent.StatusWorking
		a.setStatus(agent.StatusWaiting)
	} else {
		a.setStatus(agent.StatusWorking)
	}
	if a.sess == nil {
		a.queued = append(a.queued, text)
		if a.cancelStart == nil {
			a.beginStart(ctx)
		}
		return
	}
	a.deliver(ctx, text, running)
}

// deliver hands text to the agent. When that fails while a turn runs, the
// turn goes on and only the message is noted as lost.
func (a *actor) deliver(ctx context.Context, text string, running bool) bool {
	sctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	err := a.sess.Send(sctx, text)
	switch {
	case err == nil:
		return true
	case errors.Is(err, agent.ErrClosed):
		a.dropSession()
		a.fail(ctx, "send", err)
	case running:
		a.noteSendFailed(ctx, "send", err)
	default:
		a.fail(ctx, "send", err)
	}
	return false
}

// beginStart starts or resumes the agent's session in the background, so
// the session can still be stopped while it starts.
func (a *actor) beginStart(ctx context.Context) {
	a.gen++
	gen := a.gen
	opts := agent.StartOptions{
		Cwd: a.meta.Cwd, Model: a.meta.Model,
		OnEvent: func(e agent.Event) { a.inbox.push(event{gen: gen, e: e}) },
	}
	provider, providerID := a.meta.Provider, a.meta.ProviderID
	drv := a.m.opts.Drivers[provider]
	sctx, cancel := context.WithTimeout(ctx, startTimeout)
	a.cancelStart = cancel
	go func() {
		var (
			s   agent.Session
			err error
		)
		switch {
		case drv == nil:
			err = errors.New("session: no driver for " + string(provider))
		case providerID != "":
			s, err = drv.Resume(sctx, providerID, opts)
		default:
			s, err = drv.Start(sctx, opts)
		}
		if !a.inbox.push(startResult{gen: gen, sess: s, err: err}) && s != nil {
			_ = s.Close() // the session closed while its agent started
		}
	}()
}

// onStarted takes the started session and hands it the waiting messages.
func (a *actor) onStarted(ctx context.Context, r startResult) {
	if r.gen != a.gen {
		// Stopped while starting: nothing may run in that session.
		if r.sess != nil {
			_ = r.sess.Close()
		}
		return
	}
	a.cancelStart()
	a.cancelStart = nil
	texts := a.queued
	a.queued = nil
	if r.err != nil {
		a.fail(ctx, "start", r.err)
		return
	}
	a.sess = r.sess
	running := false
	for _, text := range texts {
		if a.sess == nil {
			return
		}
		running = a.deliver(ctx, text, running) || running
	}
}

func (a *actor) interrupt(ctx context.Context) {
	if a.cancelStart != nil {
		if len(a.queued) > 0 {
			a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Code: agent.NoteNotSent})
		}
		a.stopStart()
		a.finishInflight()
		a.approvals = nil
		a.setStatus(agent.StatusInterrupted)
		return
	}
	if a.sess == nil {
		return
	}
	sctx, cancel := context.WithTimeout(ctx, interruptTimeout)
	defer cancel()
	if err := a.sess.Interrupt(sctx); err != nil {
		a.m.opts.Logger.Warn("session: interrupt failed", "session", a.id, "error", err)
	}
}

// stopStart abandons a starting session and the messages waiting for it.
func (a *actor) stopStart() {
	if a.cancelStart == nil {
		return
	}
	a.cancelStart()
	a.cancelStart = nil
	a.queued = nil
	a.gen++
}

func (a *actor) respond(c cmdRespond) {
	if a.sess == nil {
		a.approvals = nil
		return
	}
	err := a.sess.Respond(c.approvalID, c.decision)
	if errors.Is(err, agent.ErrNoApproval) {
		a.approvals = agent.Snapshot{Approvals: a.approvals}.WithoutApproval(c.approvalID).Approvals
		return
	}
	if err != nil {
		a.m.opts.Logger.Warn("session: answering an approval failed", "session", a.id, "error", err)
	}
}

// fail records that the agent could not be reached and ends the turn. While
// agent-desk shuts down that is expected: the turn just counts as
// interrupted.
func (a *actor) fail(ctx context.Context, what string, err error) {
	a.finishInflight()
	a.approvals = nil
	if ctx.Err() != nil {
		a.setStatus(agent.StatusInterrupted)
		return
	}
	a.noteSendFailed(ctx, what, err)
	a.setStatus(agent.StatusFailed)
	a.syncLog()
}

func (a *actor) noteSendFailed(ctx context.Context, what string, err error) {
	if ctx.Err() != nil {
		return
	}
	a.m.opts.Logger.Warn("session: could not reach the agent", "session", a.id, "step", what, "error", err)
	a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Code: agent.NoteSendFailed})
}

// shutdown closes the agent's session and writes the session's last state.
func (a *actor) shutdown() {
	a.stopStart()
	a.dropSession()
	a.approvals = nil
	if a.meta.Status.Busy() {
		a.finishInflight()
		a.setStatus(agent.StatusInterrupted)
	}
	a.publish()
	if a.log != nil {
		if err := a.log.Close(); err != nil {
			a.m.opts.Logger.Warn("session: closing the transcript failed", "session", a.id, "error", err)
		}
		a.log = nil
	}
}

// discardLeftovers takes no more messages once the actor is done, and
// closes any session whose start finished meanwhile.
func (a *actor) discardLeftovers() {
	a.inbox.close()
	for _, msg := range a.inbox.drain() {
		if r, ok := msg.(startResult); ok && r.sess != nil {
			_ = r.sess.Close()
		}
	}
}

// dropSession closes the agent's session; its late events are ignored.
func (a *actor) dropSession() {
	if a.sess == nil {
		return
	}
	if err := a.sess.Close(); err != nil {
		a.m.opts.Logger.Debug("session: closing the agent's session failed", "session", a.id, "error", err)
	}
	a.sess = nil
	a.gen++
}

// publish writes changed metadata, then shows the session as it is now.
func (a *actor) publish() {
	if a.meta != a.saved {
		if err := a.m.opts.Store.Put(a.meta); err != nil {
			a.m.opts.Logger.Warn("session: saving the session failed", "session", a.id, "error", err)
		} else {
			a.saved = a.meta
		}
	}
	snap := a.snapshot()
	a.published.Store(&snap)
	a.m.changes.Notify()
}

func (a *actor) snapshot() agent.Snapshot {
	n := len(a.items)
	s := agent.Snapshot{
		ID: a.meta.ID, Title: a.meta.Title, Provider: a.meta.Provider, Model: a.meta.Model,
		Status: a.meta.Status, Items: a.items[:n:n], Approvals: a.approvals,
		Cwd: a.meta.Cwd, UpdatedAt: a.meta.UpdatedAt,
	}
	if n := len(a.inflight); n > 0 {
		live := a.inflight[n-1]
		s.Live = &live
	}
	return s
}

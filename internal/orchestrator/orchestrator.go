// Package orchestrator lets agents hand work to other agents: a session's
// agent asks for a child session on a task, and the child's result comes
// back to it as a message once the child's turn ends.
package orchestrator

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/session"
)

const (
	// MaxDepth bounds how deep sessions nest; the user's own sessions are
	// at depth 0.
	MaxDepth = 2
	// MaxChildren bounds the sessions agents create in one tree.
	MaxChildren = 8
	// MaxDeliveries bounds the results delivered automatically in one tree,
	// so agents that keep handing work around stop on their own.
	MaxDeliveries = 20

	maxPrompt  = 32 << 10
	maxTitle   = 60
	mergeDelay = time.Second
	// settleDelay is how long a child must stay idle before it reports.
	settleDelay = time.Second
)

var (
	// ErrTooDeep is returned when a child would nest too deep.
	ErrTooDeep = errors.New("orchestrator: sessions may not nest deeper")
	// ErrTooMany is returned when a tree already has all its children.
	ErrTooMany = errors.New("orchestrator: this session tree has as many agents as it may have")
)

// Sessions is the session engine; see session.Manager.
type Sessions interface {
	Sessions() []agent.Snapshot
	Providers() []agent.Provider
	Create(session.Spec) (string, error)
	Deliver(sessionID string, notes []agent.Item, text string) error
	// Record adds notes to a transcript without waking the agent.
	Record(sessionID string, notes []agent.Item) error
	// Reported notes that a child's result reached its parent.
	Reported(sessionID string) error
}

// Options configures an Orchestrator.
type Options struct {
	Sessions Sessions
	Logger   *slog.Logger
	// After runs f after d, as time.AfterFunc; tests replace it.
	After func(d time.Duration, f func())
}

// CreateRequest is what an agent asks for.
type CreateRequest struct {
	// Agent is "codex" or "claude".
	Agent  string
	Prompt string
	Title  string
}

// Orchestrator tracks which children report to which parent.
type Orchestrator struct {
	s     Sessions
	log   *slog.Logger
	after func(time.Duration, func())

	// createMu makes checking the limits and creating a child one step, so
	// calls at the same time cannot all pass the check.
	createMu sync.Mutex

	mu sync.Mutex
	// awaiting are children whose task's result goes to their parent.
	awaiting map[string]bool
	// parentOf is each child's parent.
	parentOf map[string]string
	// muted are sessions the user stopped: results reach them as notes
	// only, until the user writes to them again.
	muted map[string]bool
	// settling are children whose report waits to see them stay idle.
	settling map[string]bool
	// unseen are results recorded for a muted session, which its agent did
	// not see: its own report carries them up.
	unseen map[string][]report
	// delivered counts results delivered, by tree.
	delivered map[string]int
	// pending are results waiting to go to a parent together.
	pending map[string][]report
}

type report struct {
	id, title string
	status    agent.Status
	result    string
}

// New returns an Orchestrator over opts.Sessions.
func New(opts Options) *Orchestrator {
	o := &Orchestrator{
		s: opts.Sessions, log: opts.Logger, after: opts.After,
		awaiting: map[string]bool{}, parentOf: map[string]string{}, muted: map[string]bool{},
		settling: map[string]bool{}, unseen: map[string][]report{},
		delivered: map[string]int{}, pending: map[string][]report{},
	}
	if o.log == nil {
		o.log = slog.Default()
	}
	if o.after == nil {
		o.after = func(d time.Duration, f func()) { time.AfterFunc(d, f) }
	}
	o.adopt()
	return o
}

// adopt takes up children that still owe a report, as after a restart:
// those that are not working report what they have, so no parent waits on
// a result that will never come.
func (o *Orchestrator) adopt() {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, s := range o.s.Sessions() {
		if !s.Reporting || s.ParentID == "" {
			continue
		}
		o.awaiting[s.ID], o.parentOf[s.ID] = true, s.ParentID
		if !s.Status.Busy() {
			o.settleLaterLocked(s.ID, s.ParentID)
		}
	}
}

// CreateAgent starts a child of the caller's session on a task, in the
// caller's working directory, and returns its ID.
func (o *Orchestrator) CreateAgent(callerID string, req CreateRequest) (string, error) {
	provider, err := o.checkRequest(req)
	if err != nil {
		return "", err
	}
	o.createMu.Lock()
	defer o.createMu.Unlock()
	tree := index(o.s.Sessions())
	caller, ok := tree[callerID]
	if !ok {
		return "", fmt.Errorf("%w: %q", agent.ErrUnknownSession, callerID)
	}
	if depth(tree, callerID)+1 > MaxDepth {
		return "", ErrTooDeep
	}
	if children(tree, root(tree, callerID)) >= MaxChildren {
		return "", ErrTooMany
	}
	title := tidyTitle(req.Title, req.Prompt)
	id, err := o.s.Create(session.Spec{
		Provider: provider, Cwd: caller.Cwd, ParentID: callerID, Title: title,
		Restricted: asksForEverything(caller), Reporting: true,
	})
	if err != nil {
		return "", err
	}
	o.mu.Lock()
	o.awaiting[id], o.parentOf[id] = true, callerID
	o.mu.Unlock()
	task := agent.Item{Kind: agent.ItemNote, Code: agent.NoteTask, Text: req.Prompt}
	if err := o.s.Deliver(id, []agent.Item{task}, taskMessage(caller, req.Prompt, newNonce())); err != nil {
		o.mu.Lock()
		delete(o.awaiting, id)
		delete(o.parentOf, id)
		o.mu.Unlock()
		return "", err
	}
	return id, nil
}

// asksForEverything reports whether a session asks the user before every
// change: Claude sessions do, and restricted ones. Their children must too,
// so handing work on never buys more freedom than the session had.
func asksForEverything(s agent.Snapshot) bool {
	return s.Provider == agent.Claude || s.Restricted
}

func (o *Orchestrator) checkRequest(req CreateRequest) (agent.Provider, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return "", errors.New("orchestrator: the task is empty")
	}
	if len(req.Prompt) > maxPrompt {
		return "", fmt.Errorf("orchestrator: the task is longer than %d bytes", maxPrompt)
	}
	p := agent.Provider(strings.ToLower(strings.TrimSpace(req.Agent)))
	if !slices.Contains(o.s.Providers(), p) {
		return "", fmt.Errorf("orchestrator: agent %q is not available", req.Agent)
	}
	return p, nil
}

// TurnEnded takes a turn that is over, however it ended. A child's task
// reports to its parent once the child settles: idle a moment later, with
// no results still to come from children of its own. An agent may start
// its next turn right away, as one that queued a message does, and then
// that turn's end is what reports.
func (o *Orchestrator) TurnEnded(s agent.Snapshot) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.settleLaterLocked(s.ID, s.ParentID)
}

func (o *Orchestrator) settleLaterLocked(id, parentID string) {
	if !o.awaiting[id] || parentID == "" || o.settling[id] {
		return
	}
	o.settling[id] = true
	o.after(settleDelay, func() { o.settle(id) })
}

// settle reports a child that stayed idle with nothing outstanding.
func (o *Orchestrator) settle(id string) {
	s, ok := index(o.s.Sessions())[id]
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.settling, id)
	if !ok || !o.awaiting[id] || s.Status.Busy() || o.outstandingLocked(id) {
		return
	}
	delete(o.awaiting, id)
	delete(o.parentOf, id)
	rep := report{id: id, title: s.Title, status: s.Status, result: turnResult(s) + unseenText(o.unseen[id])}
	delete(o.unseen, id)
	o.pending[s.ParentID] = append(o.pending[s.ParentID], rep)
	if len(o.pending[s.ParentID]) == 1 {
		parent := s.ParentID
		o.after(mergeDelay, func() { o.flush(parent) })
	}
}

// outstandingLocked reports whether results are still to reach a session.
func (o *Orchestrator) outstandingLocked(id string) bool {
	if len(o.pending[id]) > 0 {
		return true
	}
	for child, parent := range o.parentOf {
		if parent == id && o.awaiting[child] {
			return true
		}
	}
	return false
}

// Interrupted notes that the user stopped a session: results meant for it
// no longer wake its agent.
func (o *Orchestrator) Interrupted(sessionID string) {
	o.mu.Lock()
	o.muted[sessionID] = true
	o.mu.Unlock()
}

// UserSent notes that the user wrote to a session: results wake its agent
// again.
func (o *Orchestrator) UserSent(sessionID string) {
	o.mu.Lock()
	delete(o.muted, sessionID)
	o.mu.Unlock()
}

// flush delivers the results waiting for a parent, in one message.
func (o *Orchestrator) flush(parentID string) {
	tree := index(o.s.Sessions())
	rootID := root(tree, parentID)
	o.mu.Lock()
	reps := o.pending[parentID]
	delete(o.pending, parentID)
	muted := o.muted[parentID]
	capped := !muted && o.delivered[rootID] >= MaxDeliveries
	if !muted && !capped {
		o.delivered[rootID]++
	}
	o.mu.Unlock()
	if len(reps) == 0 {
		return
	}
	switch {
	case muted || capped:
		if capped {
			o.log.Warn("orchestrator: results kept as notes; the tree had its share of deliveries", "parent", parentID)
		}
		if err := o.s.Record(parentID, resultNotes(reps)); err != nil {
			o.log.Warn("orchestrator: recording results failed", "parent", parentID, "error", err)
			return
		}
		o.markReported(reps)
		// No turn may follow: a parent that waited on these settles, and
		// carries them up, as its agent never saw them.
		o.mu.Lock()
		o.unseen[parentID] = append(o.unseen[parentID], reps...)
		o.settleLaterLocked(parentID, tree[parentID].ParentID)
		o.mu.Unlock()
	default:
		if err := o.s.Deliver(parentID, resultNotes(reps), resultsMessage(reps, newNonce())); err != nil {
			o.log.Warn("orchestrator: delivering results failed", "parent", parentID, "error", err)
			return
		}
		o.markReported(reps)
	}
}

// markReported clears the children's debt once their results are in the
// parent's hands; until then a restart reports them again.
func (o *Orchestrator) markReported(reps []report) {
	for _, r := range reps {
		if err := o.s.Reported(r.id); err != nil {
			o.log.Debug("orchestrator: noting a report failed", "session", r.id, "error", err)
		}
	}
}

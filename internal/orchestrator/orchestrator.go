// Package orchestrator lets agents hand work to other agents: a session's
// agent asks for a child session on a task, and the child's result comes
// back to it as a message once the child's turn ends.
package orchestrator

import (
	"errors"
	"log/slog"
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
	// Interrupt stops a session's running turn.
	Interrupt(sessionID string) error
	// Assigned notes that a child owes its parent a result again, and
	// Reported that the result reached the parent.
	Assigned(sessionID string) error
	Reported(sessionID string) error
}

// Options configures an Orchestrator.
type Options struct {
	Sessions Sessions
	Logger   *slog.Logger
	// After runs f after d, as time.AfterFunc; tests replace it.
	After func(d time.Duration, f func())
	// Worktrees gives each child its own git worktree when its parent works
	// in a repository; without it children share their parent's folder.
	Worktrees Worktrees
	// ChildModel is the model the user chose for the children of an agent:
	// the agent's default when it returns "" or is nil.
	ChildModel func(agent.Provider) string
}

// Orchestrator tracks which children report to which parent.
type Orchestrator struct {
	s     Sessions
	wt    Worktrees
	log   *slog.Logger
	after func(time.Duration, func())
	model func(agent.Provider) string

	// createMu makes checking the limits and creating a child one step, so
	// calls at the same time cannot all pass the check.
	createMu sync.Mutex

	mu sync.Mutex
	// awaiting are children whose task's result goes to their parent.
	awaiting map[string]bool
	// parentOf is each child's parent.
	parentOf map[string]string
	// muted are sessions that were stopped, and the sessions under them:
	// results reach them as notes only, until the user writes to them or
	// their parent gives them another task.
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
	// budgets are the trees' clocks, by root.
	budgets map[string]budget
	// stopping are sessions agent-desk is stopping, as part of a larger stop.
	stopping map[string]bool
	// held are sessions the user stopped: no agent may start them again.
	held map[string]bool
	// tasks counts the tasks handed to each child, and waits how often its
	// report waited for the session to show the latest of them.
	tasks, waits map[string]int
	// handed are the tasks the user handed to children, by child, until
	// their result goes up with the task it answers.
	handed map[string]string
}

type report struct {
	id, title string
	status    agent.Status
	result    string
	// task is the task the user handed the child, if the user did.
	task string
}

// New returns an Orchestrator over opts.Sessions.
func New(opts Options) *Orchestrator {
	o := &Orchestrator{
		s: opts.Sessions, log: opts.Logger, after: opts.After, wt: opts.Worktrees, model: opts.ChildModel,
		awaiting: map[string]bool{}, parentOf: map[string]string{}, muted: map[string]bool{},
		settling: map[string]bool{}, unseen: map[string][]report{},
		delivered: map[string]int{}, pending: map[string][]report{},
		budgets: map[string]budget{}, stopping: map[string]bool{}, held: map[string]bool{},
		tasks: map[string]int{}, waits: map[string]int{}, handed: map[string]string{},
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
	tree := index(o.s.Sessions())
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, s := range tree {
		// A session left stopped, by the user or by agent-desk quitting, is
		// not woken by results; a child is not restarted by an agent either.
		if s.Status == agent.StatusInterrupted {
			o.muted[s.ID] = true
			if s.ParentID != "" {
				o.held[s.ID] = true
			}
		}
		if !s.Reporting || s.ParentID == "" {
			continue
		}
		o.awaiting[s.ID], o.parentOf[s.ID] = true, s.ParentID
		o.startClockLocked(root(tree, s.ID))
		if !s.AtWork() {
			o.settleLaterLocked(s.ID, s.ParentID)
		}
	}
}

// TurnEnded takes a turn that is over, however it ended. A child's task
// reports to its parent once the child settles: idle a moment later, with
// no results still to come from children of its own. An agent may start
// its next turn right away, as one that queued a message does, and then
// that turn's end is what reports. A turn that left tasks running in the
// background is not the child's last: the session ends its turn again once
// they end and its agent reported on them, or no report came, and that end
// is what reports, even when the tasks end within the settle delay.
func (o *Orchestrator) TurnEnded(s agent.Snapshot) {
	if s.BackgroundRunning() > 0 || s.ReportDue {
		return
	}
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

// settle reports a child that stayed idle with nothing outstanding, once
// the session shows the last task it was handed: until then the idle it
// shows is from before that task.
func (o *Orchestrator) settle(id string) {
	s, ok := index(o.s.Sessions())[id]
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.settling, id)
	if !ok || !o.awaiting[id] || s.AtWork() || o.outstandingLocked(id) {
		return
	}
	if countTasks(s) < o.tasks[id] && o.waits[id] < maxWaits {
		o.waits[id]++
		o.settleLaterLocked(id, s.ParentID)
		return
	}
	delete(o.waits, id)
	o.reportLocked(s)
}

// maxWaits bounds how many times a report waits for its task to show.
const maxWaits = 60

// countTasks counts the tasks a session's transcript shows.
func countTasks(s agent.Snapshot) int {
	n := 0
	for _, it := range s.Items {
		if it.Code == agent.NoteTask {
			n++
		}
	}
	return n
}

// reportLocked sends a child's result to its parent, together with others
// that come in a moment.
func (o *Orchestrator) reportLocked(s agent.Snapshot) {
	id := s.ID
	delete(o.awaiting, id)
	delete(o.parentOf, id)
	rep := report{id: id, title: s.Title, status: s.Status, result: turnResult(s) + unseenText(o.unseen[id]), task: o.handed[id]}
	delete(o.handed, id)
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

// flush delivers the results waiting for a parent, in one message.
func (o *Orchestrator) flush(parentID string) {
	tree := index(o.s.Sessions())
	rootID := root(tree, parentID)
	o.mu.Lock()
	reps := o.pending[parentID]
	delete(o.pending, parentID)
	muted := o.muted[parentID] || o.budgets[rootID].expired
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
		// No turn may follow: a child that waited on these settles, and
		// carries them up, as its agent never saw them. A session the user
		// started carries nothing up.
		if grand := tree[parentID].ParentID; grand != "" {
			o.mu.Lock()
			o.unseen[parentID] = append(o.unseen[parentID], shortened(reps)...)
			o.settleLaterLocked(parentID, grand)
			o.mu.Unlock()
		}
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
		if o.owes(r.id) { // given another task since: it owes that result
			continue
		}
		if err := o.s.Reported(r.id); err != nil {
			o.log.Debug("orchestrator: noting a report failed", "session", r.id, "error", err)
		}
		// Another task may have come in meanwhile: its debt must stand.
		if o.owes(r.id) {
			if err := o.s.Assigned(r.id); err != nil {
				o.log.Debug("orchestrator: noting a debt failed", "session", r.id, "error", err)
			}
		}
	}
}

func (o *Orchestrator) owes(id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.awaiting[id]
}

// shortened are reports cut to what a message carries.
func shortened(reps []report) []report {
	out := make([]report, len(reps))
	for i, r := range reps {
		out[i] = report{id: r.id, title: r.title, status: r.status, result: shorten(r.result)}
	}
	return out
}

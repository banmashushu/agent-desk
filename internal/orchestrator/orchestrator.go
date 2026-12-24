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
	"agent-desk/internal/router"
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
	// flushRetryDelay and maxFlushRetries bound transient delivery retries
	// before leaving reports persisted on disk for a later restart.
	flushRetryDelay = 2 * time.Second
	maxFlushRetries = 3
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
	// UsageSnapshots includes archived children that have already incurred spend.
	UsageSnapshots() []agent.Snapshot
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

// durableSessions is optionally implemented by session engines that can
// confirm when delivered or recorded notes are durably persisted on disk,
// persist pending child reports, and cancel queued deliveries.
type durableSessions interface {
	DeliverWithAck(sessionID string, notes []agent.Item, text string, onPersisted func()) error
	RecordWithAck(sessionID string, notes []agent.Item, onPersisted func()) error
	QueuePendingReport(sessionID string, rep agent.PendingReport) error
	AckPendingReport(sessionID, reportID string, clearReporting bool) error
	CancelPendingDelivery(parentID string, childIDs []string) error
}

// ProfileSpec describes a reusable Agent Profile resolved for child creation.
type ProfileSpec struct {
	ID           string
	Name         string
	Provider     agent.Provider
	Model        string
	Permission   agent.Permission
	Instructions string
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
	// Route optionally resolves "auto" or quota-exhausted provider requests.
	Route func(preferred agent.Provider, allowFallback bool) (router.Decision, error)
	// TreeMaxCostUSD optionally returns the max estimated USD spend per tree (0 = unlimited).
	TreeMaxCostUSD func() float64
	// MaxTreeTime optionally bounds how long a tree's agents work without user
	// input. Zero or negative disables the time limit (the default); users and
	// parent agents can stop or cancel any child session at any time.
	MaxTreeTime time.Duration
	// ProfileResolver optionally resolves a reusable Agent Profile by ID or name.
	ProfileResolver func(nameOrID string) (ProfileSpec, bool)
}

// Orchestrator tracks which children report to which parent.
type Orchestrator struct {
	s              Sessions
	wt             Worktrees
	log            *slog.Logger
	after          func(time.Duration, func())
	model          func(agent.Provider) string
	route          func(preferred agent.Provider, allowFallback bool) (router.Decision, error)
	treeMaxCost    func() float64
	maxTreeTime    time.Duration
	resolveProfile func(nameOrID string) (ProfileSpec, bool)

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
	// unheld are sessions whose Interrupted status came from an agent cancel,
	// parent cascade, or a user follow-up in this run, so they are not held.
	unheld map[string]bool
	// lastReady snapshots a child's completed turn while it settles, so a
	// direct user follow-up on the child cannot overwrite its delegated answer.
	lastReady map[string]agent.Snapshot
	// inFlight tracks unacknowledged report IDs already sent to a parent,
	// keyed by childID -> reportID, so acking an earlier report never clears
	// debt for a newer queued report from the same child.
	inFlight map[string]map[string]bool
	// tasks counts the tasks handed to each child, and waits how often its
	// report waited for the session to show the latest of them.
	tasks, waits map[string]int
	// handed are the tasks the user handed to children, by child, until
	// their result goes up with the task it answers.
	handed map[string]string

	// timerMu protects closed and timers so Close() can stop all scheduled
	// time.AfterFunc timers (including 2h MaxTreeTime budget timers) cleanly.
	timerMu sync.Mutex
	closed  bool
	timers  map[*time.Timer]struct{}
}

type report struct {
	reportID  string
	id, title string
	status    agent.Status
	result    string
	// task is the task the user handed the child, if the user did.
	task    string
	retries int
}

type deliveredAck struct {
	childID  string
	reportID string
	clearAll bool
}

// New returns an Orchestrator over opts.Sessions.
func New(opts Options) *Orchestrator {
	o := &Orchestrator{
		s: opts.Sessions, log: opts.Logger, after: opts.After, wt: opts.Worktrees, model: opts.ChildModel,
		route: opts.Route, treeMaxCost: opts.TreeMaxCostUSD, maxTreeTime: opts.MaxTreeTime, resolveProfile: opts.ProfileResolver,
		awaiting: map[string]bool{}, parentOf: map[string]string{}, muted: map[string]bool{},
		settling: map[string]bool{}, unseen: map[string][]report{},
		delivered: map[string]int{}, pending: map[string][]report{},
		budgets: map[string]budget{}, stopping: map[string]bool{}, held: map[string]bool{},
		unheld: map[string]bool{}, lastReady: map[string]agent.Snapshot{},
		inFlight: map[string]map[string]bool{},
		tasks:    map[string]int{}, waits: map[string]int{}, handed: map[string]string{},
		timers: map[*time.Timer]struct{}{},
	}
	if o.log == nil {
		o.log = slog.Default()
	}
	if opts.After == nil {
		o.after = func(d time.Duration, f func()) {
			o.timerMu.Lock()
			if o.closed {
				o.timerMu.Unlock()
				return
			}
			var t *time.Timer
			t = time.AfterFunc(d, func() {
				o.timerMu.Lock()
				closed := o.closed
				delete(o.timers, t)
				o.timerMu.Unlock()
				if closed {
					return
				}
				f()
			})
			o.timers[t] = struct{}{}
			o.timerMu.Unlock()
		}
	} else {
		customAfter := opts.After
		o.after = func(d time.Duration, f func()) {
			o.timerMu.Lock()
			if o.closed {
				o.timerMu.Unlock()
				return
			}
			o.timerMu.Unlock()
			customAfter(d, func() {
				o.timerMu.Lock()
				closed := o.closed
				o.timerMu.Unlock()
				if closed {
					return
				}
				f()
			})
		}
	}
	o.adopt()
	return o
}

// Close stops all pending background timers (including 2h tree budget timers
// and settle/flush timers) and prevents any future timer callbacks from
// running. It is safe to call more than once.
func (o *Orchestrator) Close() {
	if o == nil {
		return
	}
	o.timerMu.Lock()
	if o.closed {
		o.timerMu.Unlock()
		return
	}
	o.closed = true
	active := make([]*time.Timer, 0, len(o.timers))
	for t := range o.timers {
		active = append(active, t)
	}
	clear(o.timers)
	o.timerMu.Unlock()

	for _, t := range active {
		t.Stop()
	}
}

// adopt takes up children that still owe a report, as after a restart:
// those that are not working report what they have, so no parent waits on
// a result that will never come.
func (o *Orchestrator) adopt() {
	tree := index(o.s.Sessions())
	var alreadyDelivered []deliveredAck
	o.mu.Lock()
	for _, s := range tree {
		// A session left stopped, by the user or by agent-desk quitting, is
		// not woken by results; a child is not restarted by an agent either
		// unless it was explicitly cancelled by its parent agent.
		if s.Status == agent.StatusInterrupted {
			o.muted[s.ID] = true
			if s.ParentID != "" {
				if lastTurnWasAgentCancelled(s) {
					o.unheld[s.ID] = true
				} else {
					o.held[s.ID] = true
				}
			}
		}
		if s.ParentID == "" {
			continue
		}
		parent := tree[s.ParentID]
		if len(s.PendingReports) > 0 {
			o.startClockLocked(root(tree, s.ID))
			queuedAny := false
			for _, pr := range s.PendingReports {
				if hasItemID(parent, "cr-"+pr.ID) {
					alreadyDelivered = append(alreadyDelivered, deliveredAck{s.ID, pr.ID, false})
					continue
				}
				rep := report{
					reportID: pr.ID,
					id:       s.ID,
					title:    pr.Title,
					status:   pr.Status,
					result:   pr.Result,
					task:     pr.Task,
				}
				o.pending[s.ParentID] = append(o.pending[s.ParentID], rep)
				if len(o.pending[s.ParentID]) == 1 {
					p := s.ParentID
					o.after(mergeDelay, func() { o.flush(p) })
				}
				queuedAny = true
			}
			if !queuedAny {
				alreadyDelivered = append(alreadyDelivered, deliveredAck{s.ID, "", true})
			}
			continue
		}
		if !s.Reporting {
			continue
		}
		// If the parent already durably persisted this task's result before a
		// crash (while the child's debt clearance hadn't reached disk yet),
		// clear the child's debt without duplicating the report.
		if tid := lastTaskID(s); tid != "" && hasItemID(parent, "cr-"+s.ID+"-"+tid) {
			alreadyDelivered = append(alreadyDelivered, deliveredAck{s.ID, "", true})
			continue
		}
		o.awaiting[s.ID], o.parentOf[s.ID] = true, s.ParentID
		o.startClockLocked(root(tree, s.ID))
		if !s.AtWork() {
			o.lastReady[s.ID] = s
			o.settleLaterLocked(s.ID, s.ParentID)
		}
	}
	o.mu.Unlock()

	o.clearAlreadyDelivered(alreadyDelivered)
}

func (o *Orchestrator) clearAlreadyDelivered(alreadyDelivered []deliveredAck) {
	for _, done := range alreadyDelivered {
		if done.clearAll {
			if err := o.s.Reported(done.childID); err != nil {
				o.log.Debug("orchestrator: clearing already-delivered debt failed", "session", done.childID, "error", err)
			}
		} else if ds, ok := o.s.(durableSessions); ok {
			if err := ds.AckPendingReport(done.childID, done.reportID, false); err != nil {
				o.log.Debug("orchestrator: acking already-delivered report failed", "session", done.childID, "error", err)
			}
		}
	}
}

// Adopted restores muted/held/reporting state for sessions brought back from
// the archive so user-stopped children remain held after a restart/unarchive,
// while agent-cancelled children remain re-assignable. Any persisted
// PendingReports are re-queued and flushed just like adopt().
func (o *Orchestrator) Adopted(snaps []agent.Snapshot) {
	if len(snaps) == 0 {
		return
	}
	tree := index(o.s.Sessions())
	for _, s := range snaps {
		if _, ok := tree[s.ID]; !ok {
			tree[s.ID] = s
		}
	}
	var alreadyDelivered []deliveredAck
	o.mu.Lock()
	for _, s := range snaps {
		if s.Status == agent.StatusInterrupted {
			o.muted[s.ID] = true
			if s.ParentID != "" {
				if lastTurnWasAgentCancelled(s) {
					delete(o.held, s.ID)
					o.unheld[s.ID] = true
				} else {
					o.held[s.ID] = true
					delete(o.unheld, s.ID)
				}
			}
		}
		if s.ParentID == "" {
			continue
		}
		parent := tree[s.ParentID]
		if len(s.PendingReports) > 0 {
			o.startClockLocked(root(tree, s.ID))
			queuedAny := false
			for _, pr := range s.PendingReports {
				if hasItemID(parent, "cr-"+pr.ID) {
					alreadyDelivered = append(alreadyDelivered, deliveredAck{s.ID, pr.ID, false})
					continue
				}
				queuedAny = true
				if o.inFlight[s.ID][pr.ID] || o.hasPendingReportLocked(s.ParentID, s.ID, pr.ID) {
					continue
				}
				rep := report{
					reportID: pr.ID,
					id:       s.ID,
					title:    pr.Title,
					status:   pr.Status,
					result:   pr.Result,
					task:     pr.Task,
				}
				o.pending[s.ParentID] = append(o.pending[s.ParentID], rep)
				if len(o.pending[s.ParentID]) == 1 {
					p := s.ParentID
					o.after(mergeDelay, func() { o.flush(p) })
				}
			}
			if !queuedAny {
				alreadyDelivered = append(alreadyDelivered, deliveredAck{s.ID, "", true})
			}
			continue
		}
		if !s.Reporting {
			continue
		}
		if tid := lastTaskID(s); tid != "" && hasItemID(parent, "cr-"+s.ID+"-"+tid) {
			alreadyDelivered = append(alreadyDelivered, deliveredAck{s.ID, "", true})
			continue
		}
		o.awaiting[s.ID], o.parentOf[s.ID] = true, s.ParentID
		o.startClockLocked(root(tree, s.ID))
		if !s.AtWork() {
			o.lastReady[s.ID] = s
			o.settleLaterLocked(s.ID, s.ParentID)
		}
	}
	o.mu.Unlock()

	o.clearAlreadyDelivered(alreadyDelivered)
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
	if o.awaiting[s.ID] && !s.AtWork() {
		o.lastReady[s.ID] = s
	}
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
	delete(o.settling, id)
	if !ok || !o.awaiting[id] || s.AtWork() || o.outstandingLocked(id) {
		o.mu.Unlock()
		return
	}
	if countTasks(s) < o.tasks[id] && o.waits[id] < maxWaits {
		o.waits[id]++
		o.settleLaterLocked(id, s.ParentID)
		o.mu.Unlock()
		return
	}
	delete(o.waits, id)
	rep := o.reportLocked(s)
	o.mu.Unlock()
	o.persistPendingReport(rep)
}

func (o *Orchestrator) persistPendingReport(rep report) {
	ds, ok := o.s.(durableSessions)
	if !ok || rep.reportID == "" {
		return
	}
	if err := ds.QueuePendingReport(rep.id, agent.PendingReport{
		ID:     rep.reportID,
		Title:  rep.title,
		Status: rep.status,
		Result: rep.result,
		Task:   rep.task,
	}); err != nil {
		o.log.Debug("orchestrator: persisting pending report failed", "session", rep.id, "error", err)
	}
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
func (o *Orchestrator) reportLocked(s agent.Snapshot) report {
	id := s.ID
	delete(o.awaiting, id)
	delete(o.parentOf, id)
	delete(o.lastReady, id)
	rep := report{
		reportID: reportIDFor(s),
		id:       id,
		title:    s.Title,
		status:   s.Status,
		result:   turnResult(s) + unseenText(o.unseen[id]),
		task:     o.handed[id],
	}
	delete(o.handed, id)
	delete(o.unseen, id)
	o.pending[s.ParentID] = append(o.pending[s.ParentID], rep)
	if len(o.pending[s.ParentID]) == 1 {
		parent := s.ParentID
		o.after(mergeDelay, func() { o.flush(parent) })
	}
	return rep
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
	if len(reps) == 0 {
		o.mu.Unlock()
		return
	}
	muted := o.muted[parentID] || o.budgets[rootID].expired
	capped := !muted && o.delivered[rootID] >= MaxDeliveries
	countedDelivery := !muted && !capped
	if countedDelivery {
		o.delivered[rootID]++
	}
	for _, r := range reps {
		if r.reportID != "" {
			if o.inFlight[r.id] == nil {
				o.inFlight[r.id] = map[string]bool{}
			}
			o.inFlight[r.id][r.reportID] = true
		}
	}
	o.mu.Unlock()
	for _, r := range reps {
		o.persistPendingReport(r)
	}
	switch {
	case muted || capped:
		if capped {
			o.log.Warn("orchestrator: results kept as notes; the tree had its share of deliveries", "parent", parentID)
		}
		if ds, ok := o.s.(durableSessions); ok {
			if err := ds.RecordWithAck(parentID, resultNotes(reps), func() { o.markReported(reps) }); err != nil {
				o.handleFlushFailure(parentID, rootID, reps, countedDelivery, err)
				o.log.Warn("orchestrator: recording results failed", "parent", parentID, "error", err)
				return
			}
		} else {
			if err := o.s.Record(parentID, resultNotes(reps)); err != nil {
				o.handleFlushFailure(parentID, rootID, reps, countedDelivery, err)
				o.log.Warn("orchestrator: recording results failed", "parent", parentID, "error", err)
				return
			}
			o.markReported(reps)
		}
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
		if ds, ok := o.s.(durableSessions); ok {
			if err := ds.DeliverWithAck(parentID, resultNotes(reps), resultsMessage(reps, newNonce()), func() { o.markReported(reps) }); err != nil {
				o.handleFlushFailure(parentID, rootID, reps, countedDelivery, err)
				o.log.Warn("orchestrator: delivering results failed", "parent", parentID, "error", err)
				return
			}
		} else {
			if err := o.s.Deliver(parentID, resultNotes(reps), resultsMessage(reps, newNonce())); err != nil {
				o.handleFlushFailure(parentID, rootID, reps, countedDelivery, err)
				o.log.Warn("orchestrator: delivering results failed", "parent", parentID, "error", err)
				return
			}
			o.markReported(reps)
		}
	}
}

func (o *Orchestrator) handleFlushFailure(parentID, rootID string, reps []report, countedDelivery bool, err error) {
	retryable := !errors.Is(err, agent.ErrClosed) && !errors.Is(err, agent.ErrUnknownSession)
	o.mu.Lock()
	defer o.mu.Unlock()
	if countedDelivery && o.delivered[rootID] > 0 {
		o.delivered[rootID]--
	}
	var retryReps []report
	maxAttempt := 0
	for _, r := range reps {
		stillActive := true
		if r.reportID != "" {
			if m := o.inFlight[r.id]; m != nil && m[r.reportID] {
				delete(m, r.reportID)
				if len(m) == 0 {
					delete(o.inFlight, r.id)
				}
			} else {
				stillActive = false
			}
		}
		if retryable && stillActive && r.retries < maxFlushRetries {
			r.retries++
			if r.retries > maxAttempt {
				maxAttempt = r.retries
			}
			retryReps = append(retryReps, r)
		}
	}
	if len(retryReps) == 0 {
		return
	}
	existing := o.pending[parentID]
	o.pending[parentID] = append(retryReps, existing...)
	if len(existing) == 0 {
		delay := flushRetryDelay << min(maxAttempt-1, 3)
		p := parentID
		o.after(delay, func() { o.flush(p) })
	}
}

func (o *Orchestrator) hasPendingReportLocked(parentID, childID, reportID string) bool {
	for _, r := range o.pending[parentID] {
		if r.id == childID && r.reportID == reportID {
			return true
		}
	}
	return false
}

func (o *Orchestrator) hasPendingForLocked(childID string) bool {
	for _, reps := range o.pending {
		for _, r := range reps {
			if r.id == childID {
				return true
			}
		}
	}
	return false
}

// markReported clears the children's debt once their results are durably
// recorded by the parent; until then a restart reports them again.
func (o *Orchestrator) markReported(reps []report) {
	ds, hasDurable := o.s.(durableSessions)
	for _, r := range reps {
		o.mu.Lock()
		if m := o.inFlight[r.id]; m != nil && r.reportID != "" {
			delete(m, r.reportID)
			if len(m) == 0 {
				delete(o.inFlight, r.id)
			}
		}
		stillOwes := o.awaiting[r.id] || len(o.inFlight[r.id]) > 0 || o.hasPendingForLocked(r.id)
		o.mu.Unlock()

		if hasDurable && r.reportID != "" {
			if err := ds.AckPendingReport(r.id, r.reportID, !stillOwes); err != nil {
				o.log.Debug("orchestrator: acking a report failed", "session", r.id, "error", err)
			}
			if o.stillOwesReport(r.id) {
				if err := o.s.Assigned(r.id); err != nil {
					o.log.Debug("orchestrator: noting a debt failed", "session", r.id, "error", err)
				}
			}
			continue
		}
		if stillOwes { // given another task or has another queued report in flight
			continue
		}
		if err := o.s.Reported(r.id); err != nil {
			o.log.Debug("orchestrator: noting a report failed", "session", r.id, "error", err)
		}
		// Another task may have come in meanwhile: its debt must stand.
		if o.stillOwesReport(r.id) {
			if err := o.s.Assigned(r.id); err != nil {
				o.log.Debug("orchestrator: noting a debt failed", "session", r.id, "error", err)
			}
		}
	}
}

func (o *Orchestrator) stillOwesReport(id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.awaiting[id] || len(o.inFlight[id]) > 0 || o.hasPendingForLocked(id)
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

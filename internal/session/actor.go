package session

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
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
	cmdSend             outgoing
	cmdInterruptAndSend struct {
		out      outgoing
		resendID string
	}
	cmdSetModel       struct{ model, effort string }
	cmdSetServiceTier struct{ tier string }
	cmdReported       struct{}
	cmdQueueReport    struct{ rep agent.PendingReport }
	cmdAckReport      struct {
		reportID       string
		clearReporting bool
	}
	cmdCancelDelivery struct{ childIDs []string }
	cmdRename         struct{ title string }
	cmdSetPinned      struct{ pinned bool }
	cmdSetBranch      struct{ branch string }
	cmdHydrate        struct {
		hist       agent.SessionHistory
		replace    bool
		ctx        context.Context
		before     *agent.Snapshot
		providerID string
		result     chan error
	}
	historySyncReply struct {
		result chan error
		err    error
	}
	// cmdSetPermission changes how freely the session's agent works.
	cmdSetPermission struct {
		permission agent.Permission
		seq        uint64
	}
	// cmdSetPlanMode toggles orthogonal read-only planning mode.
	cmdSetPlanMode struct {
		on bool
	}
	// cmdInheritPlan says whether a session above this one plans.
	cmdInheritPlan struct {
		on bool
	}
	cmdAssigned struct{}
	cmdDeliver  struct {
		notes       []agent.Item
		text        string
		onPersisted func()
	}
	cmdInterrupt    struct{}
	cmdCompact      struct{}
	cmdCancelQueued struct{ queueID string }
	// cmdSendQueuedNow sends a queued message now. resendID is the record
	// the manager wrote for it, fresh when this very click made it: only
	// then may the actor forget it as nobody's (resend.go).
	cmdSendQueuedNow struct {
		queueID, resendID string
		fresh             bool
	}
	cmdEvict     struct{ gen int }
	cmdEvictSlot struct {
		gen   int
		reply chan bool
	}
	cmdRespond struct {
		approvalID string
		decision   agent.Decision
	}
	cmdAnswer struct {
		approvalID string
		answers    map[string][]string
	}
	cmdClose struct{}
	// cmdArchive stops the session for good: it is being archived.
	cmdArchive struct{}
	// cmdLoadTranscript hydrates a lazily loaded session's transcript from disk.
	cmdLoadTranscript struct{}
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

	meta, saved   store.SessionMeta
	items         []agent.Item
	itemsUnloaded bool
	// unloaded mirrors itemsUnloaded atomically for lock-free readers (such as
	// HydrateImported) to distinguish lazily unloaded sessions from truly empty ones.
	unloaded atomic.Bool
	ids      map[string]bool
	// unlogged are items shown (in ids) that the transcript could not be
	// written with: appending one again tries to write it again.
	unlogged map[string]bool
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
	// is starting. queued holds the messages, and compactions, that wait
	// for it, in the order they were asked for.
	cancelStart context.CancelFunc
	queued      []outgoing
	// afterTurn holds what waits for the agent's turn to end, in order:
	// a compaction asked while a turn runs, and the messages after one.
	// compacting is set while the agent compacts in a turn of its own.
	afterTurn  []outgoing
	compacting bool
	// pendingQueue holds messages and their transcript items until they can
	// be sent with the current settings. A queued message can be promoted.
	pendingQueue []queuedEntry
	// sendAfterInterrupt holds a queued message promoted to run immediately
	// once the interrupted running turn finishes.
	sendAfterInterrupt *queuedEntry
	// mcpServers holds the latest MCP server statuses reported by the agent.
	mcpServers []agent.MCPStatus
	// steps holds the agent's latest live plan / task checklist.
	steps []agent.Step
	// suggestion is the predicted next user follow-up prompt, if any.
	suggestion string
	// background are the tasks the agent runs in the background, and those
	// that ended since the user's last turn; turns counts the turns its
	// agents started; reportDue is set while the turn that reports the
	// background work that ended has yet to come.
	background []agent.BackgroundTask
	turns      int
	reportDue  bool
	// startedModel is the model and effort the agent was started or last
	// switched with.
	startedModel modelChoice
	// switching is set while a model switch is in flight; switchQueued
	// while a later choice waits for it, queuedPrev being the choice before.
	switching, switchQueued bool
	queuedPrev              modelChoice
	// revokeMCP ends the started agent's access to the MCP server.
	revokeMCP func()
	log       *store.Log
	// A replacement renamed into place but still needs a durable directory entry.
	historyNeedsSync bool
	// Manual requests wait until their transcript and metadata are published.
	historyReplies []historySyncReply
	// archiving is set once the session is being archived: however the
	// actor stops, it writes the session down as archived.
	archiving atomic.Bool
	// pendingWork counts accepted work/assignment messages from queue until
	// the actor publishes the resulting state, eliminating the gap between
	// draining inbox and publishing Working/Reporting.
	pendingWork atomic.Int64
	// pendingReports holds completed delegated results persisted on a child
	// until its parent durably records each one.
	pendingReports []agent.PendingReport
	// staleStart is set when the running agent kept old settings, as a
	// permission or effort it cannot take while it runs: it starts again,
	// with the new ones, before its next turn.
	// startedPermission is what the agent was started with.
	staleStart        bool
	startedPermission agent.Permission
	startedPlanMode   bool
	// inheritedPlan is set while a session above this one plans: this one
	// plans too, whatever its own plan mode and permission say.
	inheritedPlan bool
	// nextTurnSettings is set while the running turn keeps a permission or
	// plan mode the user left, which the agent takes from its next turn:
	// messages wait for that turn rather than steer this one.
	nextTurnSettings bool
	// startedServiceTier is the speed tier the agent was started with.
	startedServiceTier string
	// turnFinishedSent is set once OnTurnFinished saw the turn that ran;
	// a new turn clears it.
	turnFinishedSent bool
	// permitSeq is the last permission change taken up since the last
	// publish, which the manager may forget once it shows.
	permitSeq uint64
	// workingSince is when the agent began the turn it is on.
	workingSince time.Time
	// streamSpans times active streaming replies/thinking blocks for tok/s.
	streamSpans      map[string]*streamSpan
	turnStreamDur    time.Duration
	turnStreamEstTok int64
	lastActivityAt   time.Time
	// idleTimer drops an idle Claude subprocess after IdleTimeout.
	idleTimer *time.Timer
	// procState publishes lock-free subprocess liveness and idle/LRU metadata
	// for Manager.acquireSubprocessSlot.
	procState        atomic.Pointer[actorProcState]
	lastSyncedUpdate time.Time
	lastSyncedStatus agent.Status
	activeSeq        uint64
}

type actorProcState struct {
	liveProc   bool
	evictable  bool
	lastActive time.Time
	activeSeq  uint64
	gen        int
}

// queuedEntry is a message that waits to go out: items are what the
// transcript records of it then, none when it holds it already.
type queuedEntry struct {
	id          string
	out         outgoing
	items       []agent.Item
	onPersisted func()
	// awaitUser marks a message brought back from before agent-desk
	// stopped: it waits for the user, who sends it now or sends a new
	// message; nothing else releases it (releaseHeld passes over it).
	awaitUser bool
}

func newActor(m *Manager, meta, saved store.SessionMeta, items []agent.Item) *actor {
	a := &actor{
		m: m, id: meta.ID, inbox: newInbox(), done: make(chan struct{}),
		meta: meta, saved: saved, items: items, ids: map[string]bool{},
		steps:          decodeStepsJSON(meta.StepsJSON),
		pendingReports: decodePendingReportsJSON(meta.PendingReportsJSON),
	}
	for _, it := range items {
		a.ids[it.ID] = true
	}
	a.pendingQueue = a.restoreResends()
	if len(items) == 0 && meta.ProviderID == "" {
		// A session never started (as one made before ContextPending was
		// kept): its first real message still gets the project's knowledge.
		a.meta.ContextPending = true
	}
	a.syncProcState()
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
			a.closing(ctx)
			return
		}
		var handledWork int64
		done := false
		for round := 0; round < maxRounds && !done; round++ {
			batch := a.inbox.drain()
			if len(batch) == 0 {
				break
			}
			for _, msg := range batch {
				if startsWork(msg) {
					handledWork++
				}
				if a.handle(ctx, msg) {
					done = true
					break
				}
			}
		}
		if !done {
			a.resetIdleTimer()
			a.publish()
		}
		if handledWork > 0 {
			a.pendingWork.Add(-handledWork)
		}
		if done {
			return
		}
	}
}

// closing runs what the inbox already took before the manager closed, as
// a user's message or rename that was accepted, so it is written down; then
// it shuts the session down. Calls out to the agent fail fast on ctx, which
// has ended.
func (a *actor) closing(ctx context.Context) {
	for {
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
	a.shutdown()
}

func (a *actor) ensureTranscriptLoaded() {
	if !a.itemsUnloaded {
		return
	}
	a.itemsUnloaded = false
	items, skipped, err := a.m.opts.Store.Items(a.id)
	if err != nil {
		a.m.opts.Logger.Warn("session: could not read a transcript", "session", a.id, "error", err)
	}
	if skipped > 0 {
		a.m.opts.Logger.Warn("session: skipped unreadable transcript lines", "session", a.id, "lines", skipped)
	}
	a.items = items
	for _, it := range items {
		if it.ID != "" {
			a.ids[it.ID] = true
		}
	}
}

// handle runs one message and reports whether the actor is done.
func (a *actor) handle(ctx context.Context, msg any) bool {
	switch msg.(type) {
	case cmdClose, cmdArchive:
	default:
		a.ensureTranscriptLoaded()
	}
	switch m := msg.(type) {
	case cmdLoadTranscript:
		// ensureTranscriptLoaded above hydrated items; run() publishes after batch.
	case cmdSend:
		a.userSend(ctx, outgoing(m))
	case cmdInterruptAndSend:
		a.interruptAndSend(ctx, m.out, m.resendID)
	case cmdDeliver:
		a.deliverNotes(ctx, m.notes, outgoing{text: m.text}, m.onPersisted)
	case cmdSetModel:
		a.setModel(ctx, m.model, m.effort)
	case cmdSetServiceTier:
		a.meta.ServiceTier = m.tier
		if sw, ok := a.sess.(agent.ServiceTierSwitcher); ok {
			_ = sw.SetServiceTier(ctx, m.tier)
		}
	case cmdReported:
		a.pendingReports = nil
		a.meta.PendingReportsJSON = ""
		a.meta.Reporting = false
	case cmdQueueReport:
		found := false
		for i := range a.pendingReports {
			if a.pendingReports[i].ID == m.rep.ID {
				a.pendingReports[i] = m.rep
				found = true
				break
			}
		}
		if !found {
			a.pendingReports = append(a.pendingReports, m.rep)
		}
		a.meta.PendingReportsJSON = encodePendingReportsJSON(a.pendingReports)
		if a.meta.ParentID != "" {
			a.meta.Reporting = true
		}
	case cmdAckReport:
		kept := a.pendingReports[:0]
		for _, r := range a.pendingReports {
			if r.ID != m.reportID {
				kept = append(kept, r)
			}
		}
		a.pendingReports = kept
		a.meta.PendingReportsJSON = encodePendingReportsJSON(a.pendingReports)
		if m.clearReporting && len(a.pendingReports) == 0 {
			a.meta.Reporting = false
		}
	case cmdCancelDelivery:
		a.cancelPendingDeliveries(m.childIDs)
	case cmdRename:
		a.meta.Title = m.title
	case cmdSetPinned:
		a.meta.Pinned = m.pinned
	case cmdSetBranch:
		a.meta.Branch = m.branch
	case cmdHydrate:
		err := a.hydrateHistory(ctx, m)
		if m.result != nil {
			a.historyReplies = append(a.historyReplies, historySyncReply{result: m.result, err: err})
		} else if err != nil {
			a.m.opts.Logger.Warn("session: loading history into the transcript failed", "session", a.id, "error", err)
		}
	case cmdSetPermission:
		a.setPermission(ctx, m.permission)
		a.permitSeq = m.seq
		a.releaseHeld(ctx)
	case cmdSetPlanMode:
		a.setPlanMode(ctx, m.on)
		a.releaseHeld(ctx)
	case cmdInheritPlan:
		a.inheritPlan(ctx, m.on)
		a.releaseHeld(ctx)
	case cmdAssigned:
		a.meta.Reporting = a.meta.ParentID != ""
	case modelResult:
		a.onModelResult(ctx, m)
	case cmdInterrupt:
		a.interrupt(ctx)
	case cmdCompact:
		if a.sess == nil && a.cancelStart == nil && !a.queuesWhileBusy() {
			a.markStarting()
			a.m.acquireSubprocessSlot(ctx, a.id)
			if ctx.Err() != nil {
				a.syncProcState()
				break
			}
		}
		a.compact(ctx)
	case cmdCancelQueued:
		a.cancelQueued(m.queueID)
	case cmdSendQueuedNow:
		a.sendQueuedNow(ctx, m.queueID, m.resendID, m.fresh)
	case cmdBackgroundSettled:
		a.backgroundSettled(m)
		if !a.releaseHeld(ctx) && a.staleStart && a.sess != nil && !a.meta.Status.Busy() && a.backgroundRunning() == 0 && !a.reportDue {
			a.dropSession()
			a.staleStart = false
		}
	case cmdEvict:
		if m.gen == a.gen && a.canEvictIdle() {
			a.m.opts.Logger.Debug("session: stopping idle Claude process; will resume on next message", "session", a.id)
			a.dropSession()
		}
	case cmdEvictSlot:
		evicted := false
		if m.gen == a.gen && a.canEvictForSlot() {
			a.m.opts.Logger.Debug("session: stopping LRU idle subprocess for concurrency slot", "session", a.id)
			a.dropSession()
			evicted = true
		}
		if m.reply != nil {
			m.reply <- evicted
		}
	case cmdRespond:
		a.respond(m)
	case cmdAnswer:
		a.answer(m)
	case startResult:
		a.onStarted(ctx, m)
	case cmdClose, cmdArchive:
		a.shutdown()
		return true
	case event:
		if m.gen == a.gen {
			a.apply(ctx, m.e)
		}
		a.releaseAfterTurn(ctx)
	}
	return false
}

func (a *actor) queuesWhileBusy() bool {
	return agent.CapabilitiesFor(a.meta.Provider).QueuesWhileBusy
}

func (a *actor) cancelQueued(queueID string) {
	for i, q := range a.pendingQueue {
		if q.id == queueID {
			a.pendingQueue = append(append([]queuedEntry(nil), a.pendingQueue[:i]...), a.pendingQueue[i+1:]...)
			a.dropEntries(q) // the user took it off
			return
		}
	}
}

// sendQueuedNow sends a queued message once the running turn stops. rid is
// the record the manager wrote of it, when it was the user's message: the
// message is then kept until it goes. A message delivered to the session,
// or one kept already, needs no new record.
//
// A click whose message left the queue meanwhile (sent, taken off, or sent
// by an earlier click) forgets the record only when it made it itself
// (fresh): then nothing else had it, and kept, it would come back after a
// restart as a message that already went. A record that was there before
// the click is an earlier click's, of a message on its way, failed, or
// taken by the agent but not yet in the transcript: never this click's to
// forget, whatever is left in memory.
func (a *actor) sendQueuedNow(ctx context.Context, queueID, rid string, fresh bool) {
	idx := -1
	for i, q := range a.pendingQueue {
		if q.id == queueID {
			idx = i
			break
		}
	}
	if idx < 0 {
		if fresh && !a.holdsResend(rid) {
			a.dropResend(rid)
		}
		return
	}
	chosen := a.pendingQueue[idx]
	chosen.awaitUser = false // the user asked for this one, and only this one
	if chosen.out.resendID == "" && rid != "" && userEntry(chosen) {
		chosen = chosen.keep(rid) // the record the manager wrote for it
	} else if fresh && rid != chosen.out.resendID && !a.holdsResend(rid) {
		a.dropResend(rid)
	}
	a.pendingQueue = append(append([]queuedEntry(nil), a.pendingQueue[:idx]...), a.pendingQueue[idx+1:]...)
	a.dispatchAfterInterrupt(ctx, chosen)
}

func (a *actor) interruptAndSend(ctx context.Context, out outgoing, rid string) {
	e := keptEntry(out, rid)
	if !a.meta.Status.Busy() {
		a.postOrHoldEntry(ctx, e)
		return
	}
	a.dispatchAfterInterrupt(ctx, e)
}

func (a *actor) dispatchAfterInterrupt(ctx context.Context, chosen queuedEntry) {
	if !a.meta.Status.Busy() {
		a.pendingQueue = append([]queuedEntry{chosen}, a.pendingQueue...)
		a.releaseHeld(ctx)
		return
	}
	if a.cancelStart != nil {
		waiting := a.queued
		if hasMessage(a.queued) {
			a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteNotSent})
		}
		a.stopStart()
		a.rekeepQueued(waiting) // kept ones still go, after this one
		a.finishInflight()
		a.approvals = nil
	} else if a.sess != nil && a.waitingBetweenTurns() {
		a.stopBetweenTurns()
	}
	if a.sess == nil {
		a.postEntry(ctx, chosen)
		return
	}
	if a.sendAfterInterrupt != nil {
		a.pendingQueue = append([]queuedEntry{*a.sendAfterInterrupt}, a.pendingQueue...)
	}
	a.sendAfterInterrupt = &chosen
	sctx, cancel := context.WithTimeout(ctx, interruptTimeout)
	defer cancel()
	if err := a.sess.Interrupt(sctx); err != nil {
		a.m.opts.Logger.Warn("session: interrupt for send-now failed", "session", a.id, "error", err)
		if errors.Is(err, agent.ErrClosed) {
			a.sendAfterInterrupt = nil
			a.dropSession()
			a.postEntry(ctx, chosen)
		}
	}
}

// post records items in the transcript, then hands the message to the
// agent, unless it is empty.
func (a *actor) post(ctx context.Context, items []agent.Item, out outgoing) {
	a.postWithAck(ctx, items, out, nil)
}

func (a *actor) postWithAck(ctx context.Context, items []agent.Item, out outgoing, onPersisted func()) {
	if a.staleStart && a.sess != nil && !a.meta.Status.Busy() && !out.empty() && a.backgroundRunning() == 0 {
		a.dropSession() // resumed with the permission the user chose
		a.staleStart = false
	}
	running := a.sess != nil && a.meta.Status.Busy()
	if a.meta.Title == "" {
		a.meta.Title = InitialTitle(firstText(items, out.title()))
	}
	carrier := carrierNote(items, out)
	// onDisk: every item is one the transcript already holds (read from
	// disk, or written before), as a kept message posted again.
	onDisk := len(items) > 0
	for _, it := range items {
		if it.ID == "" || !a.ids[it.ID] || a.unlogged[it.ID] {
			onDisk = false
		}
	}
	var writeErr error
	userItem := ""
	for i, it := range items {
		if it.ID == "" {
			it.ID = itemPrefix(it.Kind) + newID()
		}
		if len(items) == 1 && it.Kind == agent.ItemUser {
			userItem = it.ID
		}
		it.Local = it.Kind == agent.ItemNote && i != carrier
		if it.Kind == agent.ItemUser && !out.empty() && it.Checkpoint == "" && a.meta.Cwd != "" && a.m.opts.SaveCheckpoint != nil {
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			if ref, err := a.m.opts.SaveCheckpoint(cctx, a.meta.Cwd, a.id, it.ID); err == nil && ref != "" {
				it.Checkpoint = ref
			}
			cancel()
		}
		if err := a.appendItem(it); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	if out.empty() {
		syncErr := a.syncLog()
		persisted := writeErr == nil && syncErr == nil && (len(items) == 0 || a.log != nil)
		if onPersisted != nil && persisted {
			onPersisted()
		}
		return
	}
	if !running {
		a.clearSteps()
	}
	if a.sess == nil {
		a.background = nil // the user's turn: what ended was shown until now
	}
	if len(a.approvals) > 0 {
		a.beforeWaiting = agent.StatusWorking
		a.setStatus(agent.StatusWaiting)
	} else {
		a.setStatus(agent.StatusWorking)
	}
	// Persist transcript items and publish the Working/Waiting status BEFORE
	// acknowledging child delivery or blocking in a.sess.Send so observers
	// (such as Dot and Archive) never see the child's debt cleared while the
	// parent still appears Done, nor miss an in-flight Send.
	syncErr := a.syncLog()
	a.publish()
	persisted := writeErr == nil && syncErr == nil && (len(items) == 0 || a.log != nil)
	if onPersisted != nil && persisted {
		onPersisted()
	}
	if len(items) > 0 {
		// Whether the transcript holds it on disk, for its kept record
		// (resend.go). Without items, it was recorded when first posted.
		out.logged = writeErr == nil && syncErr == nil && (a.log != nil || onDisk)
		// Whether it is the user's own message, and its row: so it stays
		// the user's if it is held again after this (resend.go).
		out.user = onPersisted == nil && userItem != ""
		out.itemID = userItem
	}
	if a.sess == nil {
		a.queued = append(a.queued, out)
		switch {
		case a.cancelStart != nil:
		case ctx.Err() != nil:
			// Closing: the message is kept, but no agent starts for it.
			a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteNotSent})
		default:
			a.markStarting()
			a.m.acquireSubprocessSlot(ctx, a.id)
			if ctx.Err() != nil {
				a.syncProcState()
				a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteNotSent})
				return
			}
			a.beginStart(ctx)
			a.syncProcState()
		}
		return
	}
	if a.compacting || len(a.afterTurn) > 0 {
		a.afterTurn = append(a.afterTurn, out) // a compaction takes no steer
		return
	}
	a.deliver(ctx, out, running)
}

// deliver hands a message to the agent. When that fails while a turn runs,
// the turn goes on and only the message is noted as lost.
func (a *actor) deliver(ctx context.Context, out outgoing, running bool) bool {
	sctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	out = a.withContext(out)
	err := out.sendTo(sctx, a.sess)
	switch {
	case err == nil:
		a.resendTaken(out) // the agent has it: its record may go
		if out.real() {
			// The agent took the session's first real message, with the
			// project's knowledge: no later one gets it.
			a.meta.ContextPending = false
		}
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

// withContext puts the project's knowledge in front of out, on the wire
// only, when out is the session's first real message to reach the agent:
// not a control command ("/compact"), which goes byte for byte, and only
// until the agent took one (see deliver). A message waiting for the agent
// to start, held, or one whose start or send failed uses nothing up, so of
// several waiting for a start only the first the agent takes gets it.
//
// The agent taking it and ContextPending being written down are not one
// step: should agent-desk stop between them, or a send fail after the agent
// got it, the next real message carries the knowledge once more.
func (a *actor) withContext(out outgoing) outgoing {
	if !a.meta.ContextPending || !out.real() || out.prefix != "" || a.m.opts.PromptContext == nil {
		return out
	}
	projDir := a.meta.Repo
	if projDir == "" {
		projDir = a.meta.Cwd
	}
	if projDir != "" {
		out.prefix = strings.TrimSpace(a.m.opts.PromptContext(projDir, out.text, out.files))
	}
	return out
}

func (a *actor) interrupt(ctx context.Context) {
	// Persist any child-result notes waiting in the in-memory queue so
	// stopping the parent keeps those results as notes instead of losing them.
	// The user's own messages waiting go: stopping drops them, kept or not.
	for _, q := range a.pendingQueue {
		if q.onPersisted != nil {
			a.postWithAck(ctx, q.items, outgoing{}, q.onPersisted)
		}
	}
	a.dropEntries(a.pendingQueue...)
	a.pendingQueue = nil
	if a.sendAfterInterrupt != nil && a.sendAfterInterrupt.onPersisted != nil {
		a.postWithAck(ctx, a.sendAfterInterrupt.items, outgoing{}, a.sendAfterInterrupt.onPersisted)
	}
	if a.sendAfterInterrupt != nil {
		a.dropEntries(*a.sendAfterInterrupt)
	}
	a.sendAfterInterrupt = nil
	a.dropKept(a.afterTurn...)
	a.dropAfterTurn()
	if a.cancelStart != nil {
		a.dropKept(a.queued...)
		if hasMessage(a.queued) {
			a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteNotSent})
		}
		a.stopStart()
		a.finishInflight()
		a.approvals = nil
		a.setStatus(agent.StatusInterrupted)
		a.turnOver()
		return
	}
	if a.sess == nil {
		return
	}
	if a.waitingBetweenTurns() || ((a.backgroundRunning() > 0 || a.reportDue) && !a.meta.Status.Busy()) {
		a.stopBetweenTurns()
		return
	}
	sctx, cancel := context.WithTimeout(ctx, interruptTimeout)
	defer cancel()
	if err := a.sess.Interrupt(sctx); err != nil {
		a.m.opts.Logger.Warn("session: interrupt failed", "session", a.id, "error", err)
	}
}

// stopBetweenTurns stops what asks while no turn runs, as Claude's
// background agents do after the turn that started them ended: there is no
// turn to interrupt, so the agent's process goes, and they with it. The
// next message starts the agent again.
func (a *actor) stopBetweenTurns() {
	a.dropSession()
	a.background = nil // the user stopped them
	a.finishInflight()
	a.approvals = nil
	a.setStatus(agent.StatusInterrupted)
	a.syncLog()
	a.turnOver()
}

// waitingBetweenTurns reports whether what waits on the user asked after
// the agent's turn ended.
func (a *actor) waitingBetweenTurns() bool {
	return a.meta.Status == agent.StatusWaiting && !a.beforeWaiting.Busy()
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
	if c.decision == agent.DenyAndStop && a.waitingBetweenTurns() {
		// No turn to stop: the work that asked goes, as a stop takes it.
		a.stopBetweenTurns()
	}
}

func (a *actor) answer(c cmdAnswer) {
	if a.sess == nil {
		a.approvals = nil
		return
	}
	ar, ok := a.sess.(agent.AnswerResponder)
	if !ok {
		a.m.opts.Logger.Warn("session: agent does not support answering questions", "session", a.id)
		return
	}
	err := ar.Answer(c.approvalID, c.answers)
	if errors.Is(err, agent.ErrNoApproval) {
		a.approvals = agent.Snapshot{Approvals: a.approvals}.WithoutApproval(c.approvalID).Approvals
		return
	}
	if err != nil {
		a.m.opts.Logger.Warn("session: answering a question failed", "session", a.id, "error", err)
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
	a.turnOver()
}

// turnFinished tells OnTurnFinished, once per turn, that the turn that ran
// ended, with its snapshot: before what waits starts the next turn.
func (a *actor) turnFinished() {
	if a.turnFinishedSent {
		return
	}
	a.turnFinishedSent = true
	if a.m.opts.OnTurnFinished != nil {
		a.m.opts.OnTurnFinished(a.snapshot())
	}
}

// turnOver tells whoever watches turns that this session's turn is over.
func (a *actor) turnOver() {
	a.turnFinished()
	if a.m.opts.OnTurnEnded != nil {
		a.m.opts.OnTurnEnded(a.snapshot())
	}
}

func (a *actor) noteSendFailed(ctx context.Context, what string, err error) {
	if ctx.Err() != nil {
		return
	}
	code := agent.NoteSendFailed
	var detail string
	switch {
	case errors.Is(err, agent.ErrPermissionUnsupported):
		// Not a failure to reach it: the agent cannot work as the user
		// chose, which they must see to choose another mode.
		code, detail = agent.NoteAgentError, head(err.Error(), maxNoteText)
	case errors.Is(err, agent.ErrHeldElsewhere):
		code = agent.NoteHeldElsewhere // trying again fails until that client lets go
	case agent.IsProviderQuotaError(err):
		code, err = agent.NoteSendRateLimited, agent.ErrProviderQuota
	}
	a.m.opts.Logger.Warn("session: could not reach the agent", "session", a.id, "step", what, "error", err)
	a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: code, Text: detail})
}

// shutdown persists the session's final state first, then closes the agent's
// subprocess so a slow child exit can never lose transcript or status updates.
func (a *actor) shutdown() {
	if a.archiving.Load() {
		// Put away, nothing of it waits to be sent.
		if err := a.m.opts.Store.DropResends(a.id); err != nil {
			a.m.opts.Logger.Warn("session: forgetting the messages to send failed", "session", a.id, "error", err)
		}
	}
	// Kept messages stay in the store, and come back queued at the next
	// start; the rest go.
	a.pendingQueue, a.sendAfterInterrupt = nil, nil
	a.afterTurn, a.compacting = nil, false
	a.stopStart()
	a.approvals = nil
	if a.meta.Status.Busy() || a.backgroundRunning() > 0 { // its background work goes with it
		a.finishInflight()
		a.setStatus(agent.StatusInterrupted)
	}
	if a.archiving.Load() {
		// Put away, it owes no one a result.
		a.pendingReports = nil
		a.meta.PendingReportsJSON = ""
		a.meta.Archived, a.meta.Reporting = true, false
	}
	a.publish()
	a.closeLog()
	a.dropSession()
}

func (a *actor) closeLog() {
	if a.log == nil {
		return
	}
	if err := a.log.Close(); err != nil {
		a.m.opts.Logger.Warn("session: closing the transcript failed", "session", a.id, "error", err)
	}
	a.log = nil
}

// discardLeftovers takes no more messages once the actor is done, and
// closes any session whose start finished meanwhile.
func (a *actor) discardLeftovers() {
	a.inbox.close()
	for _, msg := range a.inbox.drain() {
		switch r := msg.(type) {
		case startResult:
			if r.sess != nil {
				_ = r.sess.Close()
			}
		case cmdEvictSlot:
			if r.reply != nil {
				r.reply <- false
			}
		}
	}
}

// dropSession closes the agent's session and releases its transcript file
// descriptor; late events from the old session are ignored.
func (a *actor) dropSession() {
	a.stopIdleTimer()
	a.closeLog()
	if a.sess == nil {
		return
	}
	if err := a.sess.Close(); err != nil {
		a.m.opts.Logger.Debug("session: closing the agent's session failed", "session", a.id, "error", err)
	}
	a.sess = nil
	a.background = stopBackground(a.background) // they went with the agent's process
	a.reportDue = false                         // nor will a report come
	a.gen++
	a.releaseMCP()
	a.syncProcState()
}

func (a *actor) canEvictForSlot() bool {
	return a.sess != nil && a.meta.ProviderID != "" &&
		!a.meta.Status.Busy() && len(a.approvals) == 0 && len(a.pendingQueue) == 0 &&
		len(a.afterTurn) == 0 && !a.compacting &&
		a.backgroundRunning() == 0 && // letting it go would end its background tasks
		!a.reportDue // or the turn that reports them
}

func (a *actor) canEvictIdle() bool {
	caps := agent.CapabilitiesFor(a.meta.Provider)
	return caps.PerSessionProcess && caps.SupportsResume && a.m.opts.IdleTimeout > 0 && a.canEvictForSlot()
}

func (a *actor) syncProcState() {
	lastActive := a.meta.UpdatedAt
	if a.lastActivityAt.After(lastActive) {
		lastActive = a.lastActivityAt
	}
	if a.activeSeq == 0 || !lastActive.Equal(a.lastSyncedUpdate) || a.meta.Status != a.lastSyncedStatus {
		a.activeSeq = a.m.activitySeq.Add(1)
		a.lastSyncedUpdate = lastActive
		a.lastSyncedStatus = a.meta.Status
	}
	a.procState.Store(&actorProcState{
		liveProc:   a.sess != nil || a.cancelStart != nil,
		evictable:  a.canEvictForSlot(),
		lastActive: lastActive,
		activeSeq:  a.activeSeq,
		gen:        a.gen,
	})
}

func (a *actor) markStarting() {
	lastActive := a.meta.UpdatedAt
	if a.lastActivityAt.After(lastActive) {
		lastActive = a.lastActivityAt
	}
	if a.activeSeq == 0 || !lastActive.Equal(a.lastSyncedUpdate) || a.meta.Status != a.lastSyncedStatus {
		a.activeSeq = a.m.activitySeq.Add(1)
		a.lastSyncedUpdate = lastActive
		a.lastSyncedStatus = a.meta.Status
	}
	a.procState.Store(&actorProcState{
		liveProc:   true,
		evictable:  false,
		lastActive: lastActive,
		activeSeq:  a.activeSeq,
		gen:        a.gen,
	})
}

func (a *actor) hasLiveProc() bool {
	st := a.procState.Load()
	return st != nil && st.liveProc
}

func (a *actor) isIdle() bool {
	st := a.procState.Load()
	return st != nil && st.evictable && a.pendingWork.Load() == 0
}

func (a *actor) lastActivity() time.Time {
	st := a.procState.Load()
	if st == nil {
		return time.Time{}
	}
	return st.lastActive
}

func (a *actor) evictIfIdle(ctx context.Context) bool {
	st := a.procState.Load()
	if st == nil || !st.evictable || a.pendingWork.Load() > 0 {
		return false
	}
	reply := make(chan bool, 1)
	if !a.inbox.push(cmdEvictSlot{gen: st.gen, reply: reply}) {
		return false
	}
	timer := time.NewTimer(evictSlotTimeout)
	defer timer.Stop()
	select {
	case evicted := <-reply:
		return evicted
	case <-a.done:
		return false
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	}
}

func (a *actor) stopIdleTimer() {
	if a.idleTimer != nil {
		a.idleTimer.Stop()
		a.idleTimer = nil
	}
}

func (a *actor) resetIdleTimer() {
	a.stopIdleTimer()
	if !a.canEvictIdle() {
		return
	}
	gen := a.gen
	a.idleTimer = time.AfterFunc(a.m.opts.IdleTimeout, func() {
		a.inbox.push(cmdEvict{gen: gen})
	})
}

// publish writes changed metadata, then shows the session as it is now.
func (a *actor) publish() {
	var persistErr error
	if a.meta != a.saved {
		if persistErr = a.m.opts.Store.Put(a.meta); persistErr != nil {
			a.m.opts.Logger.Warn("session: saving the session failed", "session", a.id, "error", persistErr)
		} else {
			a.saved = a.meta
		}
	}
	a.syncProcState()
	snap := a.snapshot()
	if a.itemsUnloaded {
		a.unloaded.Store(true)
		a.published.Store(&snap)
	} else {
		a.published.Store(&snap)
		a.unloaded.Store(false)
	}
	for _, reply := range a.historyReplies {
		if persistErr != nil {
			reply.err = errors.Join(reply.err, persistErr)
		}
		reply.result <- reply.err
	}
	a.historyReplies = nil
	if a.permitSeq != 0 {
		a.m.donePermit(a.id, a.permitSeq)
		a.permitSeq = 0
	}
	a.m.changes.Notify()
}

func (a *actor) snapshot() agent.Snapshot {
	n := len(a.items)
	s := agent.Snapshot{
		ID: a.meta.ID, Title: a.meta.Title, Provider: a.meta.Provider, ProviderID: a.meta.ProviderID, Model: a.meta.Model,
		Status: a.meta.Status, Items: a.items[:n:n], Approvals: a.approvals,
		Cwd: a.meta.Cwd, ParentID: a.meta.ParentID, WorkflowRunID: a.meta.WorkflowRunID, WorkflowNodeID: a.meta.WorkflowNodeID, UpdatedAt: a.meta.UpdatedAt,
		ModelChoice: a.meta.ModelChoice, Effort: a.meta.Effort, ServiceTier: a.meta.ServiceTier,
		Permission: a.meta.Permission, PlanMode: a.effectivePlanMode(), Reporting: a.meta.Reporting, Pinned: a.meta.Pinned,
		Worktree: a.meta.Worktree, Branch: a.meta.Branch, Base: a.meta.Base, Repo: a.meta.Repo,
		Env:        splitEnvText(a.meta.EnvText),
		Usage:      a.meta.Usage,
		Suggestion: a.suggestion,
		Background: a.background,
		ReportDue:  a.reportDue,
	}
	if n := len(a.pendingQueue); n > 0 {
		s.Queued = make([]agent.QueuedMessage, n)
		for i, q := range a.pendingQueue {
			s.Queued[i] = agent.QueuedMessage{ID: q.id, Text: q.out.text, Files: q.out.files,
				FromUser: userEntry(q), Kept: q.out.resendID != ""}
			if len(q.items) == 0 {
				s.Queued[i].ItemID = q.out.itemID // recorded already
			}
		}
	}
	if len(a.mcpServers) > 0 {
		s.MCPServers = append([]agent.MCPStatus(nil), a.mcpServers...)
	}
	if len(a.steps) > 0 {
		s.Steps = append([]agent.Step(nil), a.steps...)
	}
	if len(a.pendingReports) > 0 {
		s.PendingReports = append([]agent.PendingReport(nil), a.pendingReports...)
	}
	if n := len(a.inflight); n > 0 {
		live := a.inflight[n-1]
		s.Live = &live
	}
	return s
}

func encodePendingReportsJSON(reps []agent.PendingReport) string {
	if len(reps) == 0 {
		return ""
	}
	b, err := json.Marshal(reps)
	if err != nil {
		return ""
	}
	return string(b)
}

func decodePendingReportsJSON(raw string) []agent.PendingReport {
	if raw == "" {
		return nil
	}
	var out []agent.PendingReport
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func (a *actor) cancelPendingDeliveries(childIDs []string) {
	if len(childIDs) == 0 {
		return
	}
	cancelled := make(map[string]bool, len(childIDs))
	for _, id := range childIDs {
		cancelled[id] = true
	}
	filterEntry := func(q queuedEntry) (queuedEntry, bool) {
		hasResult := false
		var kept []agent.Item
		for _, it := range q.items {
			if it.Code == agent.NoteChildResult {
				hasResult = true
				if cancelled[it.Ref] {
					continue
				}
			}
			kept = append(kept, it)
		}
		if !hasResult {
			return q, true
		}
		if len(kept) == 0 {
			return queuedEntry{}, false
		}
		q.items = kept
		for id := range cancelled {
			q.out.text = stripChildResultBlock(q.out.text, id)
		}
		return q, true
	}
	var nextQueue []queuedEntry
	for _, q := range a.pendingQueue {
		if updated, keep := filterEntry(q); keep {
			nextQueue = append(nextQueue, updated)
		}
	}
	a.pendingQueue = nextQueue
	if a.sendAfterInterrupt != nil {
		if updated, keep := filterEntry(*a.sendAfterInterrupt); keep {
			a.sendAfterInterrupt = &updated
		} else {
			a.sendAfterInterrupt = nil
		}
	}
}

func stripChildResultBlock(text, childID string) string {
	re := regexp.MustCompile(`(?s)<agent-result-[^>]*\bid="` + regexp.QuoteMeta(childID) + `"[^>]*>.*?</agent-result-[^>]*>\s*`)
	return re.ReplaceAllString(text, "")
}

// splitEnvText decodes a session's stored newline-separated KEY=VALUE
// overrides into a non-nil slice so callers can distinguish an authoritative
// empty session environment from an unset test snapshot.
func splitEnvText(text string) []string {
	if text == "" {
		return []string{}
	}
	return strings.Split(text, "\n")
}

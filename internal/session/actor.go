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
	cmdSend           outgoing
	cmdSetModel       struct{ model, effort string }
	cmdSetServiceTier struct{ tier string }
	cmdReported       struct{}
	cmdRename         struct{ title string }
	cmdSetPinned      struct{ pinned bool }
	cmdSetBranch      struct{ branch string }
	cmdHydrate        struct {
		hist    agent.SessionHistory
		replace bool
	}
	// cmdSetPermission changes how freely the session's agent works.
	cmdSetPermission struct {
		permission agent.Permission
		seq        uint64
	}
	cmdAssigned struct{}
	cmdDeliver  struct {
		notes []agent.Item
		text  string
	}
	cmdInterrupt     struct{}
	cmdCompact       struct{}
	cmdCancelQueued  struct{ queueID string }
	cmdSendQueuedNow struct{ queueID string }
	cmdEvict         struct{ gen int }
	cmdRespond      struct {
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
	cancelStart    context.CancelFunc
	queued         []outgoing
	pendingCompact bool
	// pendingQueue holds user messages waiting for a busy turn to finish so
	// the UI can show, edit, send immediately, or cancel them before they go out.
	pendingQueue []queuedEntry
	// sendAfterInterrupt holds a queued message promoted to run immediately
	// once the interrupted running turn finishes.
	sendAfterInterrupt *outgoing
	// mcpServers holds the latest MCP server statuses reported by the agent.
	mcpServers []agent.MCPStatus
	// steps holds the agent's latest live plan / task checklist.
	steps []agent.Step
	// suggestion is the predicted next user follow-up prompt, if any.
	suggestion string
	// background are the tasks the agent runs in the background, and those
	// that ended since the user's last turn; turns counts the turns its
	// agents started.
	background []agent.BackgroundTask
	turns      int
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
	// archiving is set once the session is being archived: however the
	// actor stops, it writes the session down as archived.
	archiving atomic.Bool
	// staleStart is set when the running agent kept old settings, as a
	// permission or effort it cannot take while it runs: it starts again,
	// with the new ones, before its next turn.
	// startedPermission is what the agent was started with.
	staleStart        bool
	startedPermission agent.Permission
	// startedServiceTier is the speed tier the agent was started with.
	startedServiceTier string
	// permitSeq is the last permission change taken up since the last
	// publish, which the manager may forget once it shows.
	permitSeq uint64
	// workingSince is when the agent began the turn it is on.
	workingSince time.Time
	// streamSpans times active streaming replies/thinking blocks for tok/s.
	streamSpans      map[string]*streamSpan
	turnStreamDur    time.Duration
	turnStreamEstTok int64
	// idleTimer drops an idle Claude subprocess after IdleTimeout.
	idleTimer *time.Timer
}

type queuedEntry struct {
	id  string
	out outgoing
}

func newActor(m *Manager, meta, saved store.SessionMeta, items []agent.Item) *actor {
	a := &actor{
		m: m, id: meta.ID, inbox: newInbox(), done: make(chan struct{}),
		meta: meta, saved: saved, items: items, ids: map[string]bool{},
		steps: decodeStepsJSON(meta.StepsJSON),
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
			a.closing(ctx)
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
		a.resetIdleTimer()
		a.publish()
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

// handle runs one message and reports whether the actor is done.
func (a *actor) handle(ctx context.Context, msg any) bool {
	switch m := msg.(type) {
	case cmdSend:
		a.send(ctx, outgoing(m))
	case cmdDeliver:
		a.post(ctx, m.notes, outgoing{text: m.text})
	case cmdSetModel:
		a.setModel(ctx, m.model, m.effort)
	case cmdSetServiceTier:
		a.meta.ServiceTier = m.tier
		if sw, ok := a.sess.(agent.ServiceTierSwitcher); ok {
			_ = sw.SetServiceTier(ctx, m.tier)
		}
	case cmdReported:
		a.meta.Reporting = false
	case cmdRename:
		a.meta.Title = m.title
	case cmdSetPinned:
		a.meta.Pinned = m.pinned
	case cmdSetBranch:
		a.meta.Branch = m.branch
	case cmdHydrate:
		if len(a.items) == 0 || m.replace {
			add, skipped := historyToAdd(historyHave(a.items), a.meta.HistorySkipped, m.hist)
			a.meta.HistorySkipped = skipped
			for _, it := range add {
				a.appendItem(it)
			}
			a.syncLog()
		}
		if m.hist.Model != "" && (a.meta.Model == "" || m.replace) {
			a.meta.Model = m.hist.Model
		}
		if m.hist.Usage.ContextWindow > 0 && (a.meta.Usage.ContextWindow == 0 || m.replace) {
			a.meta.Usage.ContextUsed = m.hist.Usage.ContextUsed
			a.meta.Usage.ContextWindow = m.hist.Usage.ContextWindow
		}
		if m.hist.Usage.Tokens() > 0 && (a.meta.Usage.Tokens() == 0 || m.replace) {
			a.meta.Usage.Input = m.hist.Usage.Input
			a.meta.Usage.Cached = m.hist.Usage.Cached
			a.meta.Usage.Output = m.hist.Usage.Output
		}
		if len(m.hist.Steps) > 0 && (len(a.steps) == 0 || m.replace) {
			a.steps = append([]agent.Step(nil), m.hist.Steps...)
			a.meta.StepsJSON = encodeStepsJSON(a.steps)
		}
	case cmdSetPermission:
		a.setPermission(ctx, m.permission)
		a.permitSeq = m.seq
	case cmdAssigned:
		a.meta.Reporting = a.meta.ParentID != ""
	case modelResult:
		a.onModelResult(ctx, m)
	case cmdInterrupt:
		a.interrupt(ctx)
	case cmdCompact:
		a.compact(ctx)
	case cmdCancelQueued:
		a.cancelQueued(m.queueID)
	case cmdSendQueuedNow:
		a.sendQueuedNow(ctx, m.queueID)
	case cmdBackgroundSettled:
		a.backgroundSettled(m)
	case cmdEvict:
		if m.gen == a.gen && a.canEvictIdle() {
			a.m.opts.Logger.Debug("session: stopping idle Claude process; will resume on next message", "session", a.id)
			a.dropSession()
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
	}
	return false
}

func (a *actor) queuesWhileBusy() bool {
	return a.meta.Provider == agent.Claude || a.meta.Provider == agent.Antigravity
}

func (a *actor) send(ctx context.Context, out outgoing) {
	// Claude and Antigravity run one turn at a time (no mid-turn steering), so
	// keep follow-up user messages in a visible queue until the turn finishes.
	if a.queuesWhileBusy() && a.meta.Status.Busy() {
		a.pendingQueue = append(a.pendingQueue, queuedEntry{id: "q-" + newID(), out: out})
		return
	}
	a.post(ctx, []agent.Item{{Kind: agent.ItemUser, Text: out.text, Files: out.files}}, out)
}

func (a *actor) cancelQueued(queueID string) {
	for i, q := range a.pendingQueue {
		if q.id == queueID {
			a.pendingQueue = append(append([]queuedEntry(nil), a.pendingQueue[:i]...), a.pendingQueue[i+1:]...)
			return
		}
	}
}

func (a *actor) sendQueuedNow(ctx context.Context, queueID string) {
	idx := -1
	for i, q := range a.pendingQueue {
		if q.id == queueID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	chosen := a.pendingQueue[idx]
	a.pendingQueue = append(append([]queuedEntry(nil), a.pendingQueue[:idx]...), a.pendingQueue[idx+1:]...)
	if !a.meta.Status.Busy() {
		a.post(ctx, []agent.Item{{Kind: agent.ItemUser, Text: chosen.out.text, Files: chosen.out.files}}, chosen.out)
		return
	}
	if a.cancelStart != nil {
		if len(a.queued) > 0 {
			a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteNotSent})
		}
		a.stopStart()
		a.finishInflight()
		a.approvals = nil
		a.post(ctx, []agent.Item{{Kind: agent.ItemUser, Text: chosen.out.text, Files: chosen.out.files}}, chosen.out)
		return
	}
	if a.sess == nil {
		a.post(ctx, []agent.Item{{Kind: agent.ItemUser, Text: chosen.out.text, Files: chosen.out.files}}, chosen.out)
		return
	}
	if a.waitingBetweenTurns() || (a.backgroundRunning() > 0 && !a.meta.Status.Busy()) {
		a.stopBetweenTurns()
		a.post(ctx, []agent.Item{{Kind: agent.ItemUser, Text: chosen.out.text, Files: chosen.out.files}}, chosen.out)
		return
	}
	if a.sendAfterInterrupt != nil {
		prev := *a.sendAfterInterrupt
		a.pendingQueue = append([]queuedEntry{{id: "q-" + newID(), out: prev}}, a.pendingQueue...)
	}
	out := chosen.out
	a.sendAfterInterrupt = &out
	sctx, cancel := context.WithTimeout(ctx, interruptTimeout)
	defer cancel()
	if err := a.sess.Interrupt(sctx); err != nil {
		a.m.opts.Logger.Warn("session: interrupt for send-now failed", "session", a.id, "error", err)
		if errors.Is(err, agent.ErrClosed) {
			a.sendAfterInterrupt = nil
			a.dropSession()
			a.post(ctx, []agent.Item{{Kind: agent.ItemUser, Text: out.text, Files: out.files}}, out)
		}
	}
}

// post records items in the transcript, then hands the message to the
// agent, unless it is empty.
func (a *actor) post(ctx context.Context, items []agent.Item, out outgoing) {
	if a.staleStart && a.sess != nil && !a.meta.Status.Busy() && !out.empty() && a.backgroundRunning() == 0 {
		a.dropSession() // resumed with the permission the user chose
		a.staleStart = false
	}
	running := a.sess != nil && a.meta.Status.Busy()
	if a.meta.Title == "" {
		a.meta.Title = titleFrom(firstText(items, out.title()))
	}
	carrier := carrierNote(items, out)
	for i, it := range items {
		it.ID = itemPrefix(it.Kind) + newID()
		it.Local = it.Kind == agent.ItemNote && i != carrier
		if it.Kind == agent.ItemUser && !out.empty() && it.Checkpoint == "" && a.meta.Cwd != "" && a.m.opts.SaveCheckpoint != nil {
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			if ref, err := a.m.opts.SaveCheckpoint(cctx, a.meta.Cwd, a.id, it.ID); err == nil && ref != "" {
				it.Checkpoint = ref
			}
			cancel()
		}
		a.appendItem(it)
	}
	if out.empty() {
		a.syncLog()
		return
	}
	if len(a.approvals) > 0 {
		a.beforeWaiting = agent.StatusWorking
		a.setStatus(agent.StatusWaiting)
	} else {
		a.setStatus(agent.StatusWorking)
	}
	if a.sess == nil {
		a.queued = append(a.queued, out)
		switch {
		case a.cancelStart != nil:
		case ctx.Err() != nil:
			// Closing: the message is kept, but no agent starts for it.
			a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteNotSent})
		default:
			a.beginStart(ctx)
		}
		return
	}
	a.deliver(ctx, out, running)
}

// deliver hands a message to the agent. When that fails while a turn runs,
// the turn goes on and only the message is noted as lost.
func (a *actor) deliver(ctx context.Context, out outgoing, running bool) bool {
	sctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	err := out.sendTo(sctx, a.sess)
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

func (a *actor) interrupt(ctx context.Context) {
	a.pendingQueue = nil
	a.sendAfterInterrupt = nil
	if a.cancelStart != nil {
		if len(a.queued) > 0 {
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
	if a.waitingBetweenTurns() || (a.backgroundRunning() > 0 && !a.meta.Status.Busy()) {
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

func (a *actor) compact(ctx context.Context) {
	if a.sess != nil {
		if c, ok := a.sess.(agent.Compacter); ok {
			a.runCompact(ctx, c)
			return
		}
		a.send(ctx, outgoing{text: "/compact"})
		return
	}
	if a.meta.Provider == agent.Claude || a.meta.Provider == agent.Antigravity {
		a.send(ctx, outgoing{text: "/compact"})
		return
	}
	// Codex compacts via an RPC on the resumed thread: start/resume first,
	// then invoke Compact once the session is attached.
	a.pendingCompact = true
	a.setStatus(agent.StatusWorking)
	if a.cancelStart == nil {
		a.beginStart(ctx)
	}
}

func (a *actor) runCompact(ctx context.Context, c agent.Compacter) {
	cctx, cancel := context.WithTimeout(ctx, interruptTimeout)
	defer cancel()
	if err := c.Compact(cctx); err != nil {
		a.m.opts.Logger.Warn("session: compact failed", "session", a.id, "error", err)
		a.noteAgentError(err.Error())
		if a.meta.Status.Busy() {
			a.setStatus(agent.StatusFailed)
		}
	}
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

// turnOver tells whoever watches turns that this session's turn is over.
func (a *actor) turnOver() {
	if a.m.opts.OnTurnEnded != nil {
		a.m.opts.OnTurnEnded(a.snapshot())
	}
}

func (a *actor) noteSendFailed(ctx context.Context, what string, err error) {
	if ctx.Err() != nil {
		return
	}
	a.m.opts.Logger.Warn("session: could not reach the agent", "session", a.id, "step", what, "error", err)
	code := agent.NoteSendFailed
	if errors.Is(err, agent.ErrHeldElsewhere) {
		code = agent.NoteHeldElsewhere // trying again fails until that client lets go
	}
	a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: code})
}

// shutdown persists the session's final state first, then closes the agent's
// subprocess so a slow child exit can never lose transcript or status updates.
func (a *actor) shutdown() {
	a.pendingQueue = nil
	a.stopStart()
	a.approvals = nil
	if a.meta.Status.Busy() {
		a.finishInflight()
		a.setStatus(agent.StatusInterrupted)
	}
	if a.archiving.Load() {
		// Put away, it owes no one a result.
		a.meta.Archived, a.meta.Reporting = true, false
	}
	a.publish()
	if a.log != nil {
		if err := a.log.Close(); err != nil {
			a.m.opts.Logger.Warn("session: closing the transcript failed", "session", a.id, "error", err)
		}
		a.log = nil
	}
	a.dropSession()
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
	a.stopIdleTimer()
	if a.sess == nil {
		return
	}
	if err := a.sess.Close(); err != nil {
		a.m.opts.Logger.Debug("session: closing the agent's session failed", "session", a.id, "error", err)
	}
	a.sess = nil
	a.background = nil // they went with the agent's process
	a.gen++
	a.releaseMCP()
}

func (a *actor) canEvictIdle() bool {
	return a.meta.Provider == agent.Claude && a.sess != nil && a.meta.ProviderID != "" &&
		!a.meta.Status.Busy() && len(a.approvals) == 0 && len(a.pendingQueue) == 0 && a.m.opts.IdleTimeout > 0 &&
		a.backgroundRunning() == 0 // letting it go would end its background tasks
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
	if a.meta != a.saved {
		if err := a.m.opts.Store.Put(a.meta); err != nil {
			a.m.opts.Logger.Warn("session: saving the session failed", "session", a.id, "error", err)
		} else {
			a.saved = a.meta
		}
	}
	snap := a.snapshot()
	a.published.Store(&snap)
	if a.permitSeq != 0 {
		a.m.donePermit(a.id, a.permitSeq)
		a.permitSeq = 0
	}
	a.m.changes.Notify()
}

func (a *actor) snapshot() agent.Snapshot {
	n := len(a.items)
	s := agent.Snapshot{
		ID: a.meta.ID, Title: a.meta.Title, Provider: a.meta.Provider, Model: a.meta.Model,
		Status: a.meta.Status, Items: a.items[:n:n], Approvals: a.approvals,
		Cwd: a.meta.Cwd, ParentID: a.meta.ParentID, UpdatedAt: a.meta.UpdatedAt,
		ModelChoice: a.meta.ModelChoice, Effort: a.meta.Effort, ServiceTier: a.meta.ServiceTier,
		Permission: a.meta.Permission, Reporting: a.meta.Reporting, Pinned: a.meta.Pinned,
		Worktree: a.meta.Worktree, Branch: a.meta.Branch, Base: a.meta.Base, Repo: a.meta.Repo,
		Usage:      a.meta.Usage,
		Suggestion: a.suggestion,
		Background: a.background,
	}
	if n := len(a.pendingQueue); n > 0 {
		s.Queued = make([]agent.QueuedMessage, n)
		for i, q := range a.pendingQueue {
			s.Queued[i] = agent.QueuedMessage{ID: q.id, Text: q.out.text, Files: q.out.files}
		}
	}
	if len(a.mcpServers) > 0 {
		s.MCPServers = append([]agent.MCPStatus(nil), a.mcpServers...)
	}
	if len(a.steps) > 0 {
		s.Steps = append([]agent.Step(nil), a.steps...)
	}
	if n := len(a.inflight); n > 0 {
		live := a.inflight[n-1]
		s.Live = &live
	}
	return s
}

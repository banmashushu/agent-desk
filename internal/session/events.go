package session

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"agent-desk/internal/agent"
)

const (
	// maxLiveText bounds the text of an item being written; its tail shows,
	// as that is where a command's output moves. The finished item has it all.
	maxLiveText = 64 << 10
	// maxNoteText bounds an agent's error as noted; its start says what
	// went wrong.
	maxNoteText = 2 << 10
)

// approvalRequested waits for the user on another action.
func (a *actor) approvalRequested(ap agent.Approval) {
	a.approvals = agent.Snapshot{Approvals: a.approvals}.WithApproval(ap).Approvals
	if a.meta.Status != agent.StatusWaiting {
		a.beforeWaiting = a.meta.Status
	}
	a.setStatus(agent.StatusWaiting)
}

// approvalResolved stops waiting on an action; with none left, the
// session goes back to what it was doing.
func (a *actor) approvalResolved(id string) {
	a.approvals = agent.Snapshot{Approvals: a.approvals}.WithoutApproval(id).Approvals
	if len(a.approvals) == 0 && a.meta.Status == agent.StatusWaiting {
		a.setStatus(a.beforeWaiting)
		if !a.beforeWaiting.Busy() {
			a.turnOver() // a wait between turns is over, as a turn is
		}
	}
}

// apply folds one of the agent's events into the session.
func (a *actor) apply(ctx context.Context, e agent.Event) {
	switch e := e.(type) {
	case agent.SessionStarted:
		if e.ProviderID != "" {
			a.meta.ProviderID = e.ProviderID
			a.meta.ForkFrom = ""
		}
		if e.Model != "" {
			a.meta.Model = e.Model
		}
		if e.ServiceTier != "" && a.meta.ServiceTier == "" {
			a.meta.ServiceTier = e.ServiceTier
		}
	case agent.PermissionChanged:
		a.onPermissionChanged(e)
	case agent.UsageReported:
		a.addUsage(e)
	case agent.TurnStarted:
		a.turns++
		a.reportDue = false
		a.turnError = ""
		a.suggestion = ""
		a.clearSteps()
		a.resetStreamTiming()
		a.lastActivityAt = a.m.opts.Now()
		if a.meta.Status == agent.StatusWaiting {
			if !a.beforeWaiting.Busy() {
				// The agent's own turn starts while an approval from
				// between turns waits: a new turn, to be told when it ends.
				a.turnFinishedSent = false
			}
			a.beforeWaiting = agent.StatusWorking
		} else {
			a.setStatus(agent.StatusWorking)
		}
	case agent.ItemStarted:
		a.startItem(e.Item)
	case agent.ItemDelta:
		a.growItem(e.ID, e.Delta)
	case agent.ItemCompleted:
		a.inflight = slices.DeleteFunc(slices.Clone(a.inflight), func(it agent.Item) bool { return it.ID == e.Item.ID })
		a.finishStreamSpan(&e.Item)
		a.lastActivityAt = a.m.opts.Now()
		a.appendItem(e.Item)
	case agent.ApprovalRequested:
		a.approvalRequested(e.Approval)
	case agent.ApprovalResolved:
		a.lastActivityAt = a.m.opts.Now()
		a.approvalResolved(e.ID)
	case agent.TurnEnded:
		a.endTurn(ctx, e)
	case agent.Notice:
		// A retry is the agent's business; a give-up or warning is the user's.
		if !e.Retrying {
			if e.Warning {
				a.noteAgentWarning(e.Message)
			} else {
				a.noteAgentError(e.Message)
			}
		}
	case agent.Disconnected:
		a.disconnected(e)
	case agent.Dropped:
		if e.Count > 0 {
			a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteNotSent})
		}
	case agent.MCPStatusUpdated:
		a.updateMCP(e)
	case agent.PlanUpdated:
		a.steps = slices.Clone(e.Steps)
		a.meta.StepsJSON = encodeStepsJSON(a.steps)
	case agent.PromptSuggestion:
		a.suggestion = strings.TrimSpace(e.Text)
	case agent.BackgroundTasks:
		a.backgroundChanged(e.Tasks)
	}
}

func (a *actor) clearSteps() {
	if len(a.steps) == 0 && a.meta.StepsJSON == "" {
		return
	}
	a.steps = nil
	a.meta.StepsJSON = ""
}

func encodeStepsJSON(steps []agent.Step) string {
	if len(steps) == 0 {
		return ""
	}
	b, err := json.Marshal(steps)
	if err != nil {
		return ""
	}
	return string(b)
}

func decodeStepsJSON(raw string) []agent.Step {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []agent.Step
	if json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}

func (a *actor) updateMCP(e agent.MCPStatusUpdated) {
	if e.Replace {
		a.mcpServers = slices.Clone(e.Servers)
	} else {
		next := slices.Clone(a.mcpServers)
		for _, srv := range e.Servers {
			i := slices.IndexFunc(next, func(x agent.MCPStatus) bool { return x.Name == srv.Name })
			if i >= 0 {
				next[i] = srv
			} else {
				next = append(next, srv)
			}
		}
		a.mcpServers = next
	}
	slices.SortFunc(a.mcpServers, func(x, y agent.MCPStatus) int {
		return cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
	})
}

// startItem shows an item being written. Items can overlap, as commands
// that run side by side do; each keeps its own text until it finishes.
func (a *actor) startItem(it agent.Item) {
	it.Text = tail(it.Text)
	a.beginStreamSpan(it)
	out := slices.DeleteFunc(slices.Clone(a.inflight), func(x agent.Item) bool { return x.ID == it.ID })
	a.inflight = append(out, it)
}

func (a *actor) growItem(id, delta string) {
	i := slices.IndexFunc(a.inflight, func(it agent.Item) bool { return it.ID == id })
	if i < 0 {
		return
	}
	out := slices.Clone(a.inflight)
	out[i].Text = tail(out[i].Text + delta)
	if toks, ms := a.touchStreamSpan(id, out[i].Text); toks > 0 {
		out[i].GenTokens = toks
		out[i].GenDurationMs = ms
	}
	a.inflight = out
}

// tail keeps the end of s within maxLiveText, cut at a character.
func tail(s string) string {
	if len(s) <= maxLiveText {
		return s
	}
	cut := len(s) - maxLiveText
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return "…" + s[cut:]
}

func (a *actor) endTurn(ctx context.Context, e agent.TurnEnded) {
	a.finishInflight()
	a.flushStreamSpeed(0)
	a.resetStreamTiming()
	if e.Message != "" {
		a.noteAgentError(e.Message)
	}
	a.approvals = nil
	status := e.Status
	if status.Busy() || status == agent.StatusIdle {
		status = agent.StatusDone
	}
	if status == agent.StatusInterrupted && !a.turnHasTerminalNote() {
		reason := ""
		if a.sendAfterInterrupt != nil {
			reason = "replaced"
		}
		a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteInterrupted, Text: reason})
	}
	a.setStatus(status)
	a.syncLog()
	if a.sendAfterInterrupt != nil {
		a.pendingQueue = append([]queuedEntry{*a.sendAfterInterrupt}, a.pendingQueue...)
		a.sendAfterInterrupt = nil
	} else if status != agent.StatusDone {
		// Persist any held child-result deliveries as notes before discarding
		// user follow-ups on a failed/interrupted parent turn so child reports
		// are neither lost nor left orphaned with permanent debt. Messages the
		// user accepted to send once a turn stopped stay: only Stop, or
		// taking them off the queue, drops them.
		var kept []queuedEntry
		for _, q := range a.pendingQueue {
			switch {
			case q.onPersisted != nil:
				a.postWithAck(ctx, q.items, outgoing{}, q.onPersisted)
			case q.out.resendID != "":
				kept = append(kept, q)
			}
		}
		a.pendingQueue = kept
	}
	a.turnFinished() // before a follow-up starts the next turn
	if a.releaseHeld(ctx) {
		return
	}
	a.turnOver()
}

// turnHasTerminalNote reports whether the current turn already ended with a
// local interruption/cancellation/disconnect note so we do not append a
// redundant NoteInterrupted.
func (a *actor) turnHasTerminalNote() bool {
	for i := len(a.items) - 1; i >= 0; i-- {
		it := a.items[i]
		if it.Kind == agent.ItemUser || it.Code == agent.NoteTask {
			return false
		}
		if it.Kind == agent.ItemNote {
			switch it.Code {
			case agent.NoteNotSent, agent.NoteDisconnected, agent.NoteCancelled, agent.NoteInterrupted:
				return true
			}
		}
	}
	return false
}

// itemPrefix starts the ID of an item agent-desk records.
func itemPrefix(k agent.ItemKind) string {
	if k == agent.ItemUser {
		return "u-"
	}
	return "n-"
}

// firstText is what names a session: its first item's text, or the text.
func firstText(items []agent.Item, text string) string {
	if len(items) > 0 && items[0].Text != "" {
		return items[0].Text
	}
	return text
}

// noteAgentError notes an error the agent gave up on, once per turn: it
// tends to report one as an error and again as the turn's end.
func (a *actor) noteAgentError(msg string) {
	if msg == "" || msg == a.turnError {
		return
	}
	a.turnError = msg
	a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteAgentError, Text: head(msg, maxNoteText)})
}

// noteAgentWarning records a non-fatal advisory warning from the agent without
// marking it as a hard agent error.
func (a *actor) noteAgentWarning(msg string) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	trimmed := head(msg, maxNoteText)
	if len(a.items) > 0 {
		last := a.items[len(a.items)-1]
		if last.Kind == agent.ItemNote && last.Code == agent.NoteWarning && last.Text == trimmed {
			return
		}
	}
	a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteWarning, Text: trimmed})
}

// head keeps the start of s within n bytes, cut at a character.
func head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func (a *actor) disconnected(e agent.Disconnected) {
	a.m.opts.Logger.Warn("session: the agent went away", "session", a.id, "error", e.Err)
	inBackground := a.backgroundRunning() > 0 // its background work went with it
	// Work that ended waits on a report no turn will now give.
	reportDue := a.reportDue
	a.reportDue = false
	// The user's messages accepted to go once the turn stopped still go:
	// the agent going away stopped it. Other follow-ups are dropped.
	var keep []queuedEntry
	if q := a.sendAfterInterrupt; q != nil {
		if q.out.resendID != "" {
			keep = append(keep, *q)
		} else if q.onPersisted != nil {
			a.postWithAck(a.m.ctx, q.items, outgoing{}, q.onPersisted)
		}
	}
	a.sendAfterInterrupt = nil
	for _, q := range a.pendingQueue {
		switch {
		case q.out.resendID != "":
			keep = append(keep, q)
		case q.onPersisted != nil:
			a.postWithAck(a.m.ctx, q.items, outgoing{}, q.onPersisted)
		}
	}
	a.pendingQueue = nil
	for _, o := range a.queued { // waiting for a start that goes too
		if o.resendID != "" {
			keep = append(keep, keptEntry(o, o.resendID))
		}
	}
	a.resetStreamTiming()
	a.stopStart()
	a.dropSession()
	a.approvals = nil
	if a.meta.Status.Busy() {
		a.finishInflight()
		a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteDisconnected})
		a.setStatus(agent.StatusInterrupted)
		a.syncLog()
		a.pendingQueue = keep
		a.turnFinished() // before the kept message starts the next turn
		if a.releaseHeld(a.m.ctx) {
			return // the message the user asked for starts the agent again
		}
		a.turnOver()
		return
	}
	a.pendingQueue = keep
	if inBackground {
		// Its tasks were lost, not done: dropSession noted them stopped.
		a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteDisconnected})
		a.setStatus(agent.StatusInterrupted)
	}
	a.syncLog()
	if inBackground || reportDue {
		a.turnOver()
	}
}

// finishInflight keeps the items being written as they stand, when the
// turn ends before they do.
func (a *actor) finishInflight() {
	pending := a.inflight
	a.inflight = nil
	for _, it := range pending {
		a.finishStreamSpan(&it)
		a.appendItem(it)
	}
}

// appendItem adds a finished item and writes it to the transcript. An item
// seen before is ignored, as item IDs key the interface's rows.
// An item shown before whose write failed is written again, without a
// second row: so a message posted again has its one row on disk.
func (a *actor) appendItem(it agent.Item) error {
	if a.ids[it.ID] {
		if !a.unlogged[it.ID] {
			return nil
		}
	} else {
		a.ids[it.ID] = true
		a.items = append(a.items, it)
	}
	err := a.writeItem(it)
	if err != nil {
		if a.unlogged == nil {
			a.unlogged = map[string]bool{}
		}
		a.unlogged[it.ID] = true
	} else {
		delete(a.unlogged, it.ID)
	}
	return err
}

func (a *actor) writeItem(it agent.Item) error {
	if a.log == nil {
		log, err := a.m.opts.Store.OpenLog(a.id)
		if err != nil {
			a.m.opts.Logger.Warn("session: opening the transcript failed", "session", a.id, "error", err)
			return err
		}
		a.log = log
	}
	if err := a.log.Append(it); err != nil {
		a.m.opts.Logger.Warn("session: writing the transcript failed", "session", a.id, "error", err)
		return err
	}
	return nil
}

func (a *actor) syncLog() error {
	if a.log == nil {
		return nil
	}
	if err := a.log.Sync(); err != nil {
		a.m.opts.Logger.Warn("session: syncing the transcript failed", "session", a.id, "error", err)
		return err
	}
	return nil
}

func (a *actor) setStatus(st agent.Status) {
	if !st.Busy() {
		a.nextTurnSettings = false // the turn that kept the old settings is over
	} else if !a.meta.Status.Busy() && (st == agent.StatusWorking || a.beforeWaiting.Busy()) {
		// A new turn: its end is to be told. Waiting on an approval between
		// turns (Done -> Waiting -> Done, beforeWaiting not busy) is no
		// turn: the one before was told already.
		a.turnFinishedSent = false
	}
	now := a.m.opts.Now()
	a.timeWork(st, now)
	a.meta.Status = st
	a.meta.UpdatedAt = now
}

package session

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"agent-desk/internal/agent"
)

const (
	// modelRetry is how soon a failed model list is asked for again.
	modelRetry    = 30 * time.Second
	modelsTimeout = time.Minute
)

var (
	modelRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\[\]-]{0,99}$`)
	effortRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,19}$`)
)

// SetModel chooses a session's model and reasoning effort, "" for the
// agent's defaults. A running agent switches from its next turn on; else
// the agent starts with them.
func (m *Manager) SetModel(sessionID, model, effort string) error {
	if model != "" && !modelRE.MatchString(model) {
		return fmt.Errorf("session: %q is not a model name", model)
	}
	if effort != "" && !effortRE.MatchString(effort) {
		return fmt.Errorf("session: %q is not a reasoning effort", effort)
	}
	return m.queue(sessionID, cmdSetModel{model: model, effort: effort})
}

// SetServiceTier chooses a session's speed tier (e.g. "priority"/"fast" for
// Codex Fast Mode or "default" for standard speed).
func (m *Manager) SetServiceTier(sessionID, tier string) error {
	if tier != "" && !effortRE.MatchString(tier) {
		return fmt.Errorf("session: %q is not a service tier", tier)
	}
	return m.queue(sessionID, cmdSetServiceTier{tier: tier})
}

// Models returns a provider's models as far as they are known. The first
// call starts reading them in the background; subscribers hear when they
// arrive.
func (m *Manager) Models(p agent.Provider) []agent.Model {
	m.mu.Lock()
	defer m.mu.Unlock()
	if list, ok := m.models[p]; ok {
		return slices.Clone(list)
	}
	lister, ok := m.opts.Drivers[p].(agent.ModelLister)
	if !ok || m.closed || m.fetching[p] || m.opts.Now().Sub(m.modelTried[p]) < modelRetry {
		return nil
	}
	m.fetching[p] = true
	go m.fetchModels(p, lister)
	return nil
}

func (m *Manager) fetchModels(p agent.Provider, lister agent.ModelLister) {
	ctx, cancel := context.WithTimeout(m.ctx, modelsTimeout)
	defer cancel()
	list, err := lister.Models(ctx)
	m.mu.Lock()
	m.fetching[p] = false
	m.modelTried[p] = m.opts.Now() // a failure waits from when it was known
	if err == nil && len(list) > 0 {
		m.models[p] = list
	}
	m.mu.Unlock()
	if err != nil {
		m.opts.Logger.Warn("session: listing models failed", "provider", p, "error", err)
		return
	}
	m.changes.Notify()
}

// modelResult is how switching the agent's model went.
type modelResult struct {
	gen int
	// tried is the choice asked for, prev the one before it.
	tried, prev modelChoice
	err         error
}

// modelChoice is a model and reasoning effort, "" for the defaults.
type modelChoice struct{ model, effort string }

// setModel keeps the choice and switches a running agent to it. What the
// agent runs shows once it says so.
func (a *actor) setModel(ctx context.Context, model, effort string) {
	prev := a.choice()
	a.meta.ModelChoice, a.meta.Effort = model, effort
	if a.sess != nil {
		a.switchModel(ctx, prev)
	}
}

func (a *actor) choice() modelChoice { return modelChoice{a.meta.ModelChoice, a.meta.Effort} }

// switchModel asks the running agent for the chosen model in the
// background, so a slow answer never holds the session up. One switch is
// in flight at a time, so the agent ends on the latest choice.
func (a *actor) switchModel(ctx context.Context, prev modelChoice) {
	sw, ok := a.sess.(agent.ModelSwitcher)
	if !ok {
		return
	}
	if a.switching {
		if !a.switchQueued {
			a.queuedPrev = prev
		}
		a.switchQueued = true
		return
	}
	a.switching = true
	tried, gen := a.choice(), a.gen
	a.startedModel = tried
	go func() {
		sctx, cancel := context.WithTimeout(ctx, interruptTimeout)
		defer cancel()
		err := sw.SetModel(sctx, tried.model, tried.effort)
		a.inbox.push(modelResult{gen: gen, tried: tried, prev: prev, err: err})
	}()
}

// onModelResult ends a switch, notes it if it failed, and starts the one
// that waited for it.
func (a *actor) onModelResult(ctx context.Context, r modelResult) {
	a.switching = false
	if r.gen == a.gen && errors.Is(r.err, agent.ErrNeedsRestart) {
		if !a.switchQueued {
			a.restartForSettings() // a later choice, waiting, decides instead
		}
		r.err = nil
	}
	refused := r.gen == a.gen && r.err != nil && !undecided(r.err)
	if r.gen == a.gen && r.err != nil {
		a.noteFailedSwitch(r, refused)
	}
	if !a.switchQueued {
		return
	}
	a.switchQueued = false
	prev := a.queuedPrev
	if refused && prev == r.tried {
		prev = r.prev
	}
	if a.sess != nil {
		a.switchModel(ctx, prev)
	}
}

// noteFailedSwitch notes a failed switch. A model the agent refused is not
// kept as the choice; one it may still take, after a timeout or a lost
// connection, is.
func (a *actor) noteFailedSwitch(r modelResult, refused bool) {
	a.m.opts.Logger.Warn("session: switching the model failed", "session", a.id, "error", r.err)
	a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteModelFailed})
	if refused && a.choice() == r.tried {
		a.meta.ModelChoice, a.meta.Effort = r.prev.model, r.prev.effort
		a.startedModel = r.prev
	}
}

// restartForSettings has the agent start again with the session's
// settings: now when it is idle, otherwise before its next turn, and
// never while tasks of its run in the background or their report grace runs:
// dropping the process would end them or orphan the report.
func (a *actor) restartForSettings() {
	if a.sess != nil && !a.meta.Status.Busy() && a.backgroundRunning() == 0 && !a.reportDue {
		a.dropSession()
		return
	}
	a.staleStart = true
}

func undecided(err error) bool {
	return errors.Is(err, agent.ErrClosed) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

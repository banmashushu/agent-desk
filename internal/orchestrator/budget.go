package orchestrator

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/router"
)

// MaxTreeTime is an optional duration callers may pass to Options.MaxTreeTime
// to cap autonomous work in one session tree. By default (Options.MaxTreeTime <= 0)
// session trees have no time limit and run until finished or cancelled.
const MaxTreeTime = 2 * time.Hour

// ErrOutOfTime is returned when a tree's agents used up their time.
var ErrOutOfTime = errors.New("orchestrator: the agents of this session tree have used up their time; " +
	"they may hand on more work once the user writes to a session")

// ErrBudgetExceeded is returned when a tree reached its configured estimated
// USD spend guardrail.
var ErrBudgetExceeded = errors.New("orchestrator: this session tree reached its estimated USD budget")

// checkTreeSpend checks the root's recorded spend before another task is assigned.
func (o *Orchestrator) checkTreeSpend(rootID string) error {
	if o.treeMaxCost == nil {
		return nil
	}
	limit := o.treeMaxCost()
	if limit > 0 {
		if spent := router.TreeSpendUSD(o.s.UsageSnapshots(), rootID); spent >= limit {
			return fmt.Errorf("%w (%s / %s)", ErrBudgetExceeded, agent.FormatCostUSD(spent), agent.FormatCostUSD(limit))
		}
	}
	return nil
}

// budget is a tree's clock. gen tells its timers apart, so one set before
// the user wound the clock back does nothing.
type budget struct {
	gen              int
	running, expired bool
}

// startClockLocked starts a tree's clock when an explicit MaxTreeTime is
// configured, unless it runs already.
func (o *Orchestrator) startClockLocked(rootID string) {
	if o.maxTreeTime <= 0 {
		return
	}
	b := o.budgets[rootID]
	if b.running || b.expired {
		return
	}
	gen := b.gen + 1
	o.budgets[rootID] = budget{gen: gen, running: true}
	o.after(o.maxTreeTime, func() { o.timeUp(rootID, gen) })
}

// renewLocked gives a tree its whole budget again, time and deliveries: the
// clock starts over if its agents still owe results.
func (o *Orchestrator) renewLocked(rootID string, tree map[string]agent.Snapshot) {
	o.budgets[rootID] = budget{gen: o.budgets[rootID].gen + 1}
	delete(o.delivered, rootID)
	for child := range o.awaiting {
		if root(tree, child) == rootID {
			o.startClockLocked(rootID)
			return
		}
	}
}

// timeUp ends a tree's time. A quiet tree just stops its clock; in one
// still at work the agents stop, and may hand on no more work until the
// user writes to the tree again.
func (o *Orchestrator) timeUp(rootID string, gen int) {
	tree := index(o.s.Sessions())
	subtree := descendants(tree, rootID)
	o.mu.Lock()
	b := o.budgets[rootID]
	if b.gen != gen || !b.running {
		o.mu.Unlock()
		return
	}
	if !o.atWorkLocked(tree, rootID, subtree) {
		o.budgets[rootID] = budget{gen: gen}
		o.mu.Unlock()
		return
	}
	o.budgets[rootID] = budget{gen: gen, expired: true}
	// Results now reach the tree as notes: none wakes a session in it.
	o.muteLocked(subtree)
	stop := o.claimBusyLocked(tree, subtree)
	o.mu.Unlock()
	o.log.Warn("orchestrator: a session tree's agents ran out of time; stopping them", "root", rootID, "stopping", len(stop))
	limit := o.maxTreeTime
	if limit <= 0 {
		limit = MaxTreeTime
	}
	hours := strconv.Itoa(max(1, int(limit/time.Hour)))
	note := agent.Item{Kind: agent.ItemNote, Code: agent.NoteOutOfTime, Text: hours}
	if err := o.s.Record(rootID, []agent.Item{note}); err != nil {
		o.log.Warn("orchestrator: noting the time running out failed", "root", rootID, "error", err)
	}
	o.interruptAll(stop)
}

// atWorkLocked reports whether a tree is busy with handed-on work: a
// session in it works, or a child still owes its result.
func (o *Orchestrator) atWorkLocked(tree map[string]agent.Snapshot, rootID string, subtree []string) bool {
	if tree[rootID].AtWork() {
		return true
	}
	for _, id := range subtree {
		if o.awaiting[id] || tree[id].AtWork() {
			return true
		}
	}
	return false
}

package desktop

import (
	"sync/atomic"

	"agent-desk/internal/agent"
)

// quitGuard asks before a quit, or a restart, stops sessions at work. The
// question is a system dialog, shown off the main thread, which the quit
// waits for.
type quitGuard struct {
	// busy counts the sessions at work.
	busy func() int
	// ask asks whether to quit, or restart, anyway, and waits for the
	// answer.
	ask func(busy int, restart bool) bool
	// quit and relaunch start the quit, or the restart, again.
	quit, relaunch func()

	confirmed atomic.Bool
	asking    atomic.Bool
	// restarting is set while the quit under way is a restart.
	restarting atomic.Bool
}

// restart quits and starts agent-desk again, asking first as a quit does.
// A quit held for the question forgets it was a restart, so the guard
// remembers.
func (g *quitGuard) restart() {
	g.restarting.Store(true)
	g.relaunch()
}

// canceled forgets a restart whose quit something else canceled; one held
// for the question is remembered until the answer.
func (g *quitGuard) canceled() {
	if !g.asking.Load() {
		g.restarting.Store(false)
	}
}

type preventer interface{ PreventDefault() }

// before decides on a quit that started: it goes on when nothing is at
// work, the user said yes, or the system ends the session; otherwise it is
// held while the user is asked.
func (g *quitGuard) before(e preventer, sessionEnding bool) {
	if sessionEnding || g.confirmed.Load() {
		return
	}
	n := g.busy()
	if n == 0 {
		return
	}
	e.PreventDefault()
	if !g.asking.CompareAndSwap(false, true) {
		return // the question is already up
	}
	restart := g.restarting.Load()
	go func() {
		defer g.asking.Store(false)
		if !g.ask(n, restart) {
			g.restarting.Store(false)
			return
		}
		g.confirmed.Store(true)
		if restart {
			g.relaunch()
			return
		}
		g.quit()
	}()
}

// busySessions counts the sessions at work: in a turn, or in the background.
func busySessions(sessions []agent.Snapshot) int {
	n := 0
	for _, s := range sessions {
		if s.AtWork() {
			n++
		}
	}
	return n
}

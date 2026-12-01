package app

import (
	"errors"
	"fmt"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/orchestrator"
)

// ErrNoOrchestration is returned when agents cannot hand work on yet.
var ErrNoOrchestration = errors.New("app: handing work on is not running")

// Delegator hands the user's tasks to other agents; see
// orchestrator.Orchestrator.Delegate.
type Delegator interface {
	Delegate(parentID string, req orchestrator.CreateRequest) (orchestrator.CreateResult, error)
}

// WithDelegator returns d, handing tasks on through del.
func (d *Desk) WithDelegator(del Delegator) *Desk {
	c := *d
	c.delegator = del
	return &c
}

func (d *Desk) Delegate(sessionID string, agents []agent.Provider, task string) ([]agent.Provider, error) {
	if d.delegator == nil {
		return nil, ErrNoOrchestration
	}
	var went []agent.Provider
	var errs []error
	for _, p := range agents {
		title := ""
		if len(agents) > 1 {
			// Side by side, the children say whose each is.
			title = firstLine(task) + " · " + providerTitle(p)
		}
		if _, err := d.delegator.Delegate(sessionID, orchestrator.CreateRequest{Agent: string(p), Prompt: task, Title: title, CarryDirty: true}); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
			continue
		}
		went = append(went, p)
	}
	return went, errors.Join(errs...)
}

func providerTitle(p agent.Provider) string {
	switch p {
	case agent.Claude:
		return "Claude"
	case agent.Antigravity:
		return "Antigravity"
	default:
		return "Codex"
	}
}

// firstLine is the start of a task, short enough for a title.
func firstLine(text string) string {
	const maxTitle = 48
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > maxTitle {
		return string(r[:maxTitle]) + "…"
	}
	return line
}

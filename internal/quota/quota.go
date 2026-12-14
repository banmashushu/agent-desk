// Package quota tracks how much of each agent's plan is used, and the Codex
// reset credits that restore it.
package quota

import (
	"math"
	"slices"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/claude"
	"agent-desk/internal/codex"
)

// WindowKind is the length of a usage window.
type WindowKind int

const (
	OtherWindow WindowKind = iota
	FiveHour
	Weekly
)

func kindFor(minutes int) WindowKind {
	switch minutes {
	case 300:
		return FiveHour
	case 10080:
		return Weekly
	default:
		return OtherWindow
	}
}

// Window is one usage window of a plan.
type Window struct {
	Kind WindowKind
	// Label names a window that covers only part of the plan, such as one
	// model's own weekly limit; "" for the plan's main windows.
	Label       string
	UsedPercent float64
	// ResetsAt is when the window starts over; zero when unknown.
	ResetsAt time.Time
}

// CardState is where a reset credit stands for the interface.
type CardState int

const (
	CardAvailable CardState = iota
	// CardRedeeming means a use of the credit is under way.
	CardRedeeming
	// CardUnknown means a use was sent but its answer was lost: the user can
	// retry it, with the same idempotency key, to learn the outcome.
	CardUnknown
	// CardUnavailable means the server reports the credit in a state that
	// cannot be used now, and agent-desk holds no key to retry it with.
	CardUnavailable
)

// usable reports whether the user may use a card in this state: a fresh
// card, or a lost answer retried with its recorded key.
func (s CardState) usable() bool {
	return s == CardAvailable || s == CardUnknown
}

// Card is a Codex reset credit.
type Card struct {
	ID    string
	Title string
	// ExpiresAt is the last moment the credit can be used; zero if never.
	ExpiresAt time.Time
	State     CardState
}

// Result is the outcome of the latest use of a reset credit.
type Result struct {
	// Seq grows with each use, so the interface can tell a new result.
	Seq      int
	CreditID string
	Outcome  codex.Outcome
	Failed   bool
}

// Snapshot is one agent's quota as of one moment. Holders treat it as
// read-only; the service hands out copies.
type Snapshot struct {
	Provider agent.Provider
	// Configured means a source of this agent's quota is set up.
	Configured bool
	// Available means the quota was read at least once.
	Available bool
	// Failed means the latest read failed; the data shown is older.
	Failed    bool
	Plan      string
	Windows   []Window
	Cards     []Card
	UpdatedAt time.Time
	Result    *Result
	// disabled lists the windows a read reported as explicitly switched
	// off, as opposed to windows it simply left out. Only a source's own
	// read sets it; the service uses it to drop those windows instead of
	// keeping older readings of them, and never hands it out.
	disabled []windowKey
}

// windowKey names one bucket of a plan: its length and the part of the
// plan it covers.
type windowKey struct {
	Kind  WindowKind
	Label string
}

func keyOf(w Window) windowKey { return windowKey{Kind: w.Kind, Label: w.Label} }

func (s Snapshot) clone() Snapshot {
	s.Windows = slices.Clone(s.Windows)
	s.Cards = slices.Clone(s.Cards)
	s.disabled = slices.Clone(s.disabled)
	if s.Result != nil {
		r := *s.Result
		s.Result = &r
	}
	return s
}

// PrimaryWindows returns the windows representing an agent's primary quota.
// Antigravity exposes both native Gemini buckets and third-party Claude/GPT
// buckets; when Gemini buckets are present, PrimaryWindows returns only Gemini
// so summaries, tray meters, headroom routing, and alerts stay Gemini-first.
func (s Snapshot) PrimaryWindows() []Window {
	if s.Provider != agent.Antigravity || len(s.Windows) == 0 {
		return s.Windows
	}
	var gemini []Window
	for _, w := range s.Windows {
		if strings.Contains(strings.ToLower(w.Label), "gemini") {
			gemini = append(gemini, w)
		}
	}
	if len(gemini) > 0 {
		return gemini
	}
	return s.Windows
}

func codexWindows(snap codex.Snapshot) []Window {
	var out []Window
	for _, w := range []*codex.Window{snap.Primary, snap.Secondary} {
		if w == nil {
			continue
		}
		win := Window{Kind: kindFor(w.WindowDurationMins), UsedPercent: w.UsedPercent}
		if w.ResetsAt > 0 {
			win.ResetsAt = time.Unix(w.ResetsAt, 0).UTC()
		}
		out = append(out, win)
	}
	return out
}

// claudeWindows turns Claude's windows, whose use is a share, into percent.
func claudeWindows(rl claude.RateLimits) []Window {
	var out []Window
	for _, w := range []struct {
		kind WindowKind
		win  *claude.Window
	}{{FiveHour, rl.FiveHour}, {Weekly, rl.SevenDay}} {
		if w.win == nil {
			continue
		}
		pct := math.Round(w.win.Utilization*10000) / 100
		if math.IsNaN(pct) || pct < 0 {
			pct = 0
		} else if pct > 100 {
			pct = 100
		}
		win := Window{Kind: w.kind, UsedPercent: pct}
		if !w.win.ResetsAt.IsZero() {
			win.ResetsAt = w.win.ResetsAt.UTC()
		}
		out = append(out, win)
	}
	return out
}

// mergeWindows applies a sparse update: each window in update replaces the
// window of the same kind, and windows the update leaves out stay.
func mergeWindows(current, update []Window) []Window {
	out := slices.Clone(current)
	for _, w := range update {
		i := slices.IndexFunc(out, func(o Window) bool { return o.Kind == w.Kind && o.Label == w.Label })
		if i >= 0 {
			out[i] = w
		} else {
			out = append(out, w)
		}
	}
	return out
}

// codexCards lists the credits stateOf keeps, soonest to expire first.
func codexCards(credits []codex.ResetCredit, stateOf func(codex.ResetCredit) (CardState, bool)) []Card {
	cards := make([]Card, 0, len(credits))
	for _, c := range credits {
		state, shown := stateOf(c)
		if !shown {
			continue
		}
		card := Card{ID: c.ID, Title: c.Title, State: state}
		if c.ExpiresAt != nil {
			card.ExpiresAt = time.Unix(*c.ExpiresAt, 0).UTC()
		}
		cards = append(cards, card)
	}
	slices.SortStableFunc(cards, func(a, b Card) int {
		switch {
		case a.ExpiresAt.IsZero() && b.ExpiresAt.IsZero():
			return 0
		case a.ExpiresAt.IsZero():
			return 1
		case b.ExpiresAt.IsZero():
			return -1
		}
		return a.ExpiresAt.Compare(b.ExpiresAt)
	})
	return cards
}

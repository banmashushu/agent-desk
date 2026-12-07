package config

import (
	"math"
	"slices"

	"agent-desk/internal/agent"
)

const (
	DefaultMinHeadroomPercent       = 5
	DefaultBackgroundReservePercent = 15
	maxReservePercent               = 95
)

// RoutingSettings controls quota-aware automatic engine selection, fallback
// chains, and optional estimated USD budget guardrails.
type RoutingSettings struct {
	// AutoFallback switches to the next healthy provider in FallbackOrder when
	// the preferred engine's remaining quota drops at or below the threshold
	// (or after a rate-limit error in workflows).
	AutoFallback bool `json:"autoFallback"`
	// AutoFailoverAccount automatically switches to a backup account for the
	// same provider and resumes the turn when a 429 / quota limit occurs.
	AutoFailoverAccount bool `json:"autoFailoverAccount,omitempty"`
	// FallbackOrder is the ordered priority chain across built-in, discovered,
	// and custom agents used by @auto and quota fallback.
	FallbackOrder []agent.Provider `json:"fallbackOrder,omitempty"`
	// MinHeadroomPercent is the minimum remaining quota % before interactive /
	// delegated auto-routing treats an engine as exhausted (0..95).
	MinHeadroomPercent int `json:"minHeadroomPercent"`
	// BackgroundReservePercent is the remaining quota % kept in reserve for
	// interactive sessions so cron/CI jobs switch away earlier (0..95).
	BackgroundReservePercent int `json:"backgroundReservePercent"`
	// TreeMaxCostUSD optionally caps estimated USD spend across a single
	// delegated session tree (0 disables the cap).
	TreeMaxCostUSD float64 `json:"treeMaxCostUSD,omitempty"`
	// DailyBudgetUSD optionally caps rolling local daily estimated USD spend
	// for unattended background runs (0 disables the cap).
	DailyBudgetUSD float64 `json:"dailyBudgetUSD,omitempty"`
}

// DefaultRoutingSettings returns sensible out-of-the-box quota routing defaults.
func DefaultRoutingSettings() RoutingSettings {
	return RoutingSettings{
		AutoFallback: true,
		FallbackOrder: []agent.Provider{
			agent.Claude,
			agent.Codex,
			agent.Antigravity,
		},
		MinHeadroomPercent:       DefaultMinHeadroomPercent,
		BackgroundReservePercent: DefaultBackgroundReservePercent,
	}
}

// Clone returns a copy of r whose FallbackOrder slice can be edited safely.
func (r RoutingSettings) Clone() RoutingSettings {
	if len(r.FallbackOrder) > 0 {
		r.FallbackOrder = slices.Clone(r.FallbackOrder)
	} else {
		r.FallbackOrder = nil
	}
	return r
}

// Equal reports whether r and other represent the same routing settings.
func (r RoutingSettings) Equal(other RoutingSettings) bool {
	return r.AutoFallback == other.AutoFallback &&
		r.AutoFailoverAccount == other.AutoFailoverAccount &&
		r.MinHeadroomPercent == other.MinHeadroomPercent &&
		r.BackgroundReservePercent == other.BackgroundReservePercent &&
		r.TreeMaxCostUSD == other.TreeMaxCostUSD &&
		r.DailyBudgetUSD == other.DailyBudgetUSD &&
		slices.Equal(r.FallbackOrder, other.FallbackOrder)
}

// Normalized returns r with clamped thresholds, deduplicated valid providers,
// and non-negative budgets.
func (r RoutingSettings) Normalized() RoutingSettings {
	out := r.Clone()
	if out.MinHeadroomPercent < 0 {
		out.MinHeadroomPercent = 0
	}
	if out.MinHeadroomPercent > maxReservePercent {
		out.MinHeadroomPercent = maxReservePercent
	}
	if out.BackgroundReservePercent < out.MinHeadroomPercent {
		out.BackgroundReservePercent = out.MinHeadroomPercent
	}
	if out.BackgroundReservePercent > maxReservePercent {
		out.BackgroundReservePercent = maxReservePercent
	}
	if math.IsNaN(out.TreeMaxCostUSD) || math.IsInf(out.TreeMaxCostUSD, 0) || out.TreeMaxCostUSD < 0 {
		out.TreeMaxCostUSD = 0
	}
	if math.IsNaN(out.DailyBudgetUSD) || math.IsInf(out.DailyBudgetUSD, 0) || out.DailyBudgetUSD < 0 {
		out.DailyBudgetUSD = 0
	}
	seen := map[agent.Provider]bool{}
	var order []agent.Provider
	for _, p := range out.FallbackOrder {
		if !p.Valid() || seen[p] {
			continue
		}
		seen[p] = true
		order = append(order, p)
	}
	if len(order) == 0 {
		order = DefaultRoutingSettings().FallbackOrder
	}
	out.FallbackOrder = order
	return out
}

// EffectiveOrder merges the user's FallbackOrder with any newly discovered or
// enabled providers in available so every active engine participates in routing.
func (r RoutingSettings) EffectiveOrder(available []agent.Provider) []agent.Provider {
	norm := r.Normalized()
	availSet := make(map[agent.Provider]bool, len(available))
	for _, p := range available {
		if p.Valid() {
			availSet[p] = true
		}
	}
	seen := map[agent.Provider]bool{}
	var out []agent.Provider
	for _, p := range norm.FallbackOrder {
		if availSet[p] && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, p := range available {
		if p.Valid() && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// Package router selects the best available AI coding agent using live quota
// headroom, ordered fallback chains, and optional estimated USD budget limits.
package router

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/quota"
)

// AutoProvider is the sentinel provider slug requesting automatic selection
// of the healthiest available engine.
const AutoProvider agent.Provider = "auto"

// Reason explains why Select chose a particular provider.
type Reason string

const (
	ReasonRequested         Reason = "requested"
	ReasonBestHeadroom      Reason = "best_headroom"
	ReasonQuotaFallback     Reason = "quota_fallback"
	ReasonReserveFallback   Reason = "reserve_fallback"
	ReasonRateLimitFallback Reason = "rate_limit_fallback"
	ReasonDefaultFallback   Reason = "default_fallback"
	ReasonAllExhausted      Reason = "all_exhausted"
)

var (
	// ErrNoAvailableProvider is returned when no eligible active engine exists.
	ErrNoAvailableProvider = errors.New("router: no available agent provider")
	// ErrDailyBudgetExceeded is returned when an unattended background run
	// would exceed the configured rolling daily USD spend cap.
	ErrDailyBudgetExceeded = errors.New("router: daily estimated USD budget reached")
)

// Request describes one routing decision.
type Request struct {
	// Preferred is "" or "auto" to pick the best available provider, or a
	// specific provider slug to prefer unless exhausted and AllowFallback is true.
	Preferred agent.Provider
	// AllowFallback permits switching away from Preferred when exhausted,
	// unavailable, or excluded after a rate-limit failure. Set false for
	// explicit user-pinned provider choices.
	AllowFallback bool
	// Background marks unattended jobs (cron automations, CI auto-fix) so they
	// respect BackgroundReservePercent and DailyBudgetUSD.
	Background bool
	// Exclude omits specific providers (for example one that just returned 429).
	Exclude []agent.Provider
	// Available lists currently active/registered providers.
	Available []agent.Provider
	// Quotas holds the latest live quota snapshots.
	Quotas []quota.Snapshot
	// Settings configures thresholds, fallback order, and budgets.
	Settings config.RoutingSettings
	// DailySpendUSD is the estimated local USD spend recorded for today.
	DailySpendUSD float64
}

// Decision is the result of Select.
type Decision struct {
	Provider     agent.Provider
	FallbackFrom agent.Provider
	Reason       Reason
	Headroom     int
	HasQuota     bool
	Exhausted    bool
}

// Summary returns a concise, human-readable explanation when a fallback or
// auto-selection happened.
func (d Decision) Summary() string {
	name := agent.ProviderDisplayName(d.Provider)
	if d.FallbackFrom != "" && d.FallbackFrom != d.Provider {
		from := agent.ProviderDisplayName(d.FallbackFrom)
		if d.HasQuota {
			return fmt.Sprintf("%s → %s (%d%% left)", from, name, d.Headroom)
		}
		return fmt.Sprintf("%s → %s", from, name)
	}
	if d.HasQuota {
		return fmt.Sprintf("%s (%d%% left)", name, d.Headroom)
	}
	return name
}

// Headroom returns the tightest remaining quota percentage (0..100) among the
// primary live quota windows for provider p, and reports whether live quota
// data is available.
func Headroom(p agent.Provider, quotas []quota.Snapshot) (int, bool) {
	for _, snap := range quotas {
		wins := snap.PrimaryWindows()
		if snap.Provider != p || !snap.Available || len(wins) == 0 {
			continue
		}
		minRem := 100.0
		for _, w := range wins {
			rem := 100.0 - w.UsedPercent
			if rem < 0 {
				rem = 0
			}
			if rem < minRem {
				minRem = rem
			}
		}
		return int(math.Round(minRem)), true
	}
	return 0, false
}

// Select chooses the best provider for req.
func Select(req Request) (Decision, error) {
	cfg := req.Settings.Normalized()
	if req.Background && cfg.DailyBudgetUSD > 0 && req.DailySpendUSD >= cfg.DailyBudgetUSD {
		return Decision{}, fmt.Errorf("%w (spent %s / limit %s)", ErrDailyBudgetExceeded, agent.FormatCostUSD(req.DailySpendUSD), agent.FormatCostUSD(cfg.DailyBudgetUSD))
	}

	var eligible []agent.Provider
	for _, p := range req.Available {
		if !p.Valid() || slices.Contains(req.Exclude, p) {
			continue
		}
		if !slices.Contains(eligible, p) {
			eligible = append(eligible, p)
		}
	}
	if len(eligible) == 0 {
		return Decision{}, ErrNoAvailableProvider
	}

	ordered := cfg.EffectiveOrder(eligible)
	threshold := cfg.MinHeadroomPercent
	if req.Background {
		threshold = cfg.BackgroundReservePercent
	}

	preferred := agent.Provider(strings.ToLower(strings.TrimSpace(string(req.Preferred))))
	if preferred != "" && preferred != AutoProvider {
		if slices.Contains(ordered, preferred) {
			rem, hasQuota := Headroom(preferred, req.Quotas)
			if !req.AllowFallback || !cfg.AutoFallback || !hasQuota || rem > threshold {
				return Decision{
					Provider:  preferred,
					Reason:    ReasonRequested,
					Headroom:  rem,
					HasQuota:  hasQuota,
					Exhausted: hasQuota && rem <= threshold,
				}, nil
			}
			// Preferred is at or below threshold and fallback is allowed.
			others := slices.DeleteFunc(slices.Clone(ordered), func(p agent.Provider) bool { return p == preferred })
			if alt, ok := pickHealthy(others, req.Quotas, threshold); ok {
				reason := ReasonQuotaFallback
				if req.Background && rem > cfg.MinHeadroomPercent {
					reason = ReasonReserveFallback
				}
				alt.FallbackFrom = preferred
				alt.Reason = reason
				return alt, nil
			}
			// Every provider is exhausted; pick the one with highest remaining headroom.
			best := pickLeastExhausted(ordered, req.Quotas, preferred)
			if best.Provider != preferred {
				best.FallbackFrom = preferred
			}
			best.Reason = ReasonAllExhausted
			best.Exhausted = true
			return best, nil
		}

		// Preferred is unavailable or excluded (e.g. just hit 429).
		if !req.AllowFallback || !cfg.AutoFallback {
			return Decision{}, fmt.Errorf("%w: %q", ErrNoAvailableProvider, preferred)
		}
		reason := ReasonDefaultFallback
		if slices.Contains(req.Exclude, preferred) {
			reason = ReasonRateLimitFallback
		}
		if alt, ok := pickHealthy(ordered, req.Quotas, threshold); ok {
			alt.FallbackFrom = preferred
			alt.Reason = reason
			return alt, nil
		}
		best := pickLeastExhausted(ordered, req.Quotas, ordered[0])
		best.FallbackFrom = preferred
		best.Reason = ReasonAllExhausted
		best.Exhausted = true
		return best, nil
	}

	// Auto selection: prefer highest headroom above threshold, then non-quota fallback.
	if best, ok := pickHealthy(ordered, req.Quotas, threshold); ok {
		best.Reason = ReasonBestHeadroom
		return best, nil
	}
	best := pickLeastExhausted(ordered, req.Quotas, ordered[0])
	best.Reason = ReasonAllExhausted
	best.Exhausted = true
	return best, nil
}

// pickHealthy chooses the best provider strictly above threshold.
// Providers with live quota > threshold are ranked by highest remaining headroom
// (breaking ties by FallbackOrder). If no quota-reporting provider is above
// threshold, falls back to the first non-quota provider (e.g. discovered CLI)
// in FallbackOrder.
func pickHealthy(ordered []agent.Provider, quotas []quota.Snapshot, threshold int) (Decision, bool) {
	bestQuota := Decision{}
	bestRem := -1
	var firstNoQuota agent.Provider

	for _, p := range ordered {
		rem, hasQuota := Headroom(p, quotas)
		if !hasQuota {
			if firstNoQuota == "" {
				firstNoQuota = p
			}
			continue
		}
		if rem > threshold && rem > bestRem {
			bestRem = rem
			bestQuota = Decision{
				Provider: p,
				Headroom: rem,
				HasQuota: true,
			}
		}
	}
	if bestRem >= 0 {
		return bestQuota, true
	}
	if firstNoQuota != "" {
		return Decision{Provider: firstNoQuota}, true
	}
	return Decision{}, false
}

func pickLeastExhausted(ordered []agent.Provider, quotas []quota.Snapshot, tieDefault agent.Provider) Decision {
	bestP := tieDefault
	bestRem, bestHas := Headroom(tieDefault, quotas)
	if !bestHas {
		bestRem = -1
	}
	for _, p := range ordered {
		rem, has := Headroom(p, quotas)
		if has && rem > bestRem {
			bestP, bestRem, bestHas = p, rem, true
		}
	}
	if !bestHas {
		bestRem = 0
	}
	return Decision{
		Provider:  bestP,
		Headroom:  bestRem,
		HasQuota:  bestHas,
		Exhausted: bestHas,
	}
}

// IsQuotaError reports whether err text looks like a provider rate limit or
// quota exhaustion error suitable for automatic fallback retry.
func IsQuotaError(err error) bool {
	if err == nil {
		return false
	}
	return IsQuotaErrorText(err.Error())
}

// IsQuotaErrorText reports whether msg indicates a quota/rate-limit failure.
func IsQuotaErrorText(msg string) bool {
	s := strings.ToLower(strings.TrimSpace(msg))
	if s == "" {
		return false
	}
	markers := []string{
		"429",
		"rate limit",
		"rate_limit",
		"too many requests",
		"quota exceeded",
		"quota_exceeded",
		"usage limit",
		"limit reached",
		"credit balance",
		"insufficient_quota",
		"overloaded_error",
		"resource_exhausted",
	}
	for _, m := range markers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// DailySpendUSD sums estimated USD spend across sessions for the calendar day
// of now (in now's location). Uses per-day token buckets from Usage.Daily
// proportioned against total estimated session cost, and falls back to total
// session cost when UpdatedAt is today and Daily is empty.
func DailySpendUSD(sessions []agent.Snapshot, now time.Time) float64 {
	dayKey := now.Format(agent.DayLayout)
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var total float64
	for _, s := range sessions {
		cost := agent.EstimateCostUSD(s.Provider, s.Model, s.Usage)
		if cost <= 0 {
			continue
		}
		days := s.Usage.DailyTokens()
		if len(days) > 0 {
			todayTok := days[dayKey]
			if todayTok <= 0 {
				continue
			}
			allTok := s.Usage.Tokens()
			if allTok <= 0 || todayTok >= allTok {
				total += cost
			} else {
				total += cost * (float64(todayTok) / float64(allTok))
			}
			continue
		}
		if !s.UpdatedAt.IsZero() && !s.UpdatedAt.Before(startOfDay) {
			total += cost
		}
	}
	return total
}

// TreeSpendUSD sums estimated USD spend across a root session and all of its
// descendants.
func TreeSpendUSD(sessions []agent.Snapshot, rootID string) float64 {
	if rootID == "" {
		return 0
	}
	byID := make(map[string]agent.Snapshot, len(sessions))
	for _, s := range sessions {
		byID[s.ID] = s
	}
	belongsToRoot := func(id string) bool {
		cur := id
		for range 12 {
			if cur == rootID {
				return true
			}
			s, ok := byID[cur]
			if !ok || s.ParentID == "" {
				return false
			}
			cur = s.ParentID
		}
		return false
	}
	var total float64
	for _, s := range sessions {
		if belongsToRoot(s.ID) {
			total += agent.EstimateCostUSD(s.Provider, s.Model, s.Usage)
		}
	}
	return total
}

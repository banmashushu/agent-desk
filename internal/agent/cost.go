package agent

import (
	"fmt"
	"strings"
)

type modelRates struct {
	inputPerM  float64
	cachedPerM float64
	outputPerM float64
}

// EstimateCostUSD returns an approximate API-equivalent USD cost for u on
// provider/model. It is an estimate for user visibility, not billing truth.
func EstimateCostUSD(p Provider, model string, u Usage) float64 {
	if u.Input <= 0 && u.Output <= 0 && u.Cached <= 0 {
		return 0
	}
	r := ratesFor(p, model)
	// Some providers include cached tokens inside Input, others report separately;
	// clamp billable non-cached input at 0.
	uncached := u.Input - u.Cached
	if uncached < 0 {
		uncached = 0
	}
	cost := (float64(uncached)*r.inputPerM + float64(u.Cached)*r.cachedPerM + float64(u.Output)*r.outputPerM) / 1_000_000
	if cost < 0 {
		return 0
	}
	return cost
}

// EstimateCacheSavingsUSD estimates how much USD prompt caching saved compared
// to paying full uncached input token rates for the cached tokens.
func EstimateCacheSavingsUSD(p Provider, model string, u Usage) float64 {
	if u.Cached <= 0 {
		return 0
	}
	r := ratesFor(p, model)
	diff := r.inputPerM - r.cachedPerM
	if diff <= 0 {
		return 0
	}
	return float64(u.Cached) * diff / 1_000_000
}

// CacheHitPercent returns the percentage of input tokens served from cache
// (0..100), and reports whether cached input data is present.
func CacheHitPercent(u Usage) (int, bool) {
	if u.Input <= 0 || u.Cached <= 0 {
		return 0, false
	}
	total := u.Input
	if u.Cached > total {
		total = u.Cached
	}
	pct := int((u.Cached*100 + total/2) / total)
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

// FormatCostUSD formats an estimated USD cost compactly (e.g. "~$0.14").
func FormatCostUSD(usd float64) string {
	switch {
	case usd <= 0:
		return "$0.00"
	case usd < 0.01:
		return "<$0.01"
	case usd < 10:
		return fmt.Sprintf("~$%.2f", usd)
	default:
		return fmt.Sprintf("~$%.1f", usd)
	}
}

func ratesFor(p Provider, model string) modelRates {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "opus"):
		return modelRates{inputPerM: 15.0, cachedPerM: 1.5, outputPerM: 75.0}
	case strings.Contains(m, "haiku"):
		return modelRates{inputPerM: 0.8, cachedPerM: 0.08, outputPerM: 4.0}
	case strings.Contains(m, "sonnet"):
		return modelRates{inputPerM: 3.0, cachedPerM: 0.3, outputPerM: 15.0}
	case strings.Contains(m, "flash"):
		return modelRates{inputPerM: 0.3, cachedPerM: 0.075, outputPerM: 2.5}
	case strings.Contains(m, "gemini"):
		return modelRates{inputPerM: 1.25, cachedPerM: 0.31, outputPerM: 10.0}
	case strings.Contains(m, "gpt-5") || strings.Contains(m, "codex") || strings.Contains(m, "o3") || strings.Contains(m, "o4"):
		return modelRates{inputPerM: 2.5, cachedPerM: 0.25, outputPerM: 10.0}
	case p == Claude:
		return modelRates{inputPerM: 3.0, cachedPerM: 0.3, outputPerM: 15.0}
	case p == Antigravity:
		return modelRates{inputPerM: 1.25, cachedPerM: 0.31, outputPerM: 10.0}
	default:
		return modelRates{inputPerM: 2.5, cachedPerM: 0.25, outputPerM: 10.0}
	}
}

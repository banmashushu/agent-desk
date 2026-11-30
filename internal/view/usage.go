package view

import (
	"strconv"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// compactCount writes a token count short: 950, 12k, 3.4M.
func compactCount(n int64) string {
	switch {
	case n >= 10_000_000:
		return strconv.FormatInt(n/1_000_000, 10) + "M"
	case n >= 1_000_000:
		return strconv.FormatFloat(float64(n)/1_000_000, 'f', 1, 64) + "M"
	case n >= 10_000:
		return strconv.FormatInt(n/1000, 10) + "k"
	case n >= 1000:
		return strconv.FormatFloat(float64(n)/1000, 'f', 1, 64) + "k"
	}
	return strconv.FormatInt(n, 10)
}

// usageText says what a session, or a tree, used; "" before any tokens were
// recorded so zero-token counters never clutter the UI.
func usageText(u agent.Usage) string {
	if u.Tokens() == 0 {
		return ""
	}
	work := locales.WorkLessThanMinute()
	if u.Work >= time.Minute {
		work = humanDuration(u.Work)
	}
	return locales.TokenUsage(compactCount(u.Input), compactCount(u.Output), work)
}

// treeUsage adds up what the sessions of a tree used.
func treeUsage(t tree) agent.Usage {
	var total agent.Usage
	for _, r := range t.rows {
		total = total.Plus(r.Usage)
	}
	return total
}

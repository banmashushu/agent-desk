package view

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// formatSpeed formats output generation throughput as "≈110 tok/s".
func formatSpeed(tps float64) string {
	if tps >= 10 {
		return fmt.Sprintf("≈%d tok/s", int64(math.Round(tps)))
	}
	return fmt.Sprintf("≈%.1f tok/s", tps)
}

// commaCount formats an integer with thousands separators, e.g. 7,539.
func commaCount(n int64) string {
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
	}
	for i := rem; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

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
	base := locales.TokenUsage(compactCount(u.Input), compactCount(u.Output), work)
	if tps, ok := u.TokensPerSecond(); ok {
		return base + " · " + formatSpeed(tps)
	}
	return base
}

// treeUsage adds up what the sessions of a tree used.
func treeUsage(t tree) agent.Usage {
	var total agent.Usage
	for _, r := range t.rows {
		total = total.Plus(r.Usage)
	}
	return total
}

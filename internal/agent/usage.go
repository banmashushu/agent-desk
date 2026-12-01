package agent

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DayLayout is how a day is written in Usage.Daily: the local date.
const DayLayout = "2006-01-02"

// dailyKeep is how many of the latest days Usage.Daily keeps.
const dailyKeep = 62

// Usage is what a session used: tokens in, of which read from the cache,
// tokens out, how long its agent worked, and the latest context window fill.
// Input includes the cached tokens, so Input+Output is every token.
type Usage struct {
	Input, Cached, Output      int64
	Work                       time.Duration
	ContextUsed, ContextWindow int64
	// Daily is the tokens (in and out) used on each local day, as
	// "2006-01-02=N" entries joined by ";", oldest first. A string keeps
	// Usage comparable and safe to share. Usage kept before it, or taken
	// whole from an agent's history, is on no day.
	Daily string
}

// DailyTokens returns the tokens used per day (DayLayout), skipping any
// broken entry.
func (u Usage) DailyTokens() map[string]int64 {
	out := map[string]int64{}
	for _, part := range strings.Split(u.Daily, ";") {
		day, num, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		if _, err := time.Parse(DayLayout, day); err != nil {
			continue
		}
		n, err := strconv.ParseInt(num, 10, 64)
		if err != nil || n <= 0 {
			continue
		}
		out[day] += n
	}
	return out
}

// WithDaily returns u with n tokens added to day (DayLayout), keeping only
// the latest days.
func (u Usage) WithDaily(day string, n int64) Usage {
	if n <= 0 {
		return u
	}
	days := u.DailyTokens()
	days[day] += n
	keys := slices.Sorted(maps.Keys(days))
	if len(keys) > dailyKeep {
		keys = keys[len(keys)-dailyKeep:]
	}
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + strconv.FormatInt(days[k], 10)
	}
	u.Daily = strings.Join(parts, ";")
	return u
}

// Plus adds u and v.
func (u Usage) Plus(v Usage) Usage {
	return Usage{Input: u.Input + v.Input, Cached: u.Cached + v.Cached, Output: u.Output + v.Output, Work: u.Work + v.Work}
}

// Tokens are the tokens in and out.
func (u Usage) Tokens() int64 { return u.Input + u.Output }

// ContextPercent returns the percentage of the context window used (0..100),
// and reports whether a context window size is known.
func (u Usage) ContextPercent() (int, bool) {
	if u.ContextWindow <= 0 {
		return 0, false
	}
	pct := int((u.ContextUsed*100 + u.ContextWindow/2) / u.ContextWindow)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

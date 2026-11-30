package agent

import "time"

// Usage is what a session used: tokens in, of which read from the cache,
// tokens out, how long its agent worked, and the latest context window fill.
type Usage struct {
	Input, Cached, Output      int64
	Work                       time.Duration
	ContextUsed, ContextWindow int64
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

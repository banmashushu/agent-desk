package agent

import "time"

// Usage is what a session used: tokens in, of which read from the cache,
// tokens out, and how long its agent worked.
type Usage struct {
	Input, Cached, Output int64
	Work                  time.Duration
}

// Plus adds u and v.
func (u Usage) Plus(v Usage) Usage {
	return Usage{Input: u.Input + v.Input, Cached: u.Cached + v.Cached, Output: u.Output + v.Output, Work: u.Work + v.Work}
}

// Tokens are the tokens in and out.
func (u Usage) Tokens() int64 { return u.Input + u.Output }

package session

import (
	"time"

	"agent-desk/internal/agent"
)

type streamSpan struct {
	startedAt   time.Time
	lastDeltaAt time.Time
	deltas      int
	kind        agent.ItemKind
}

func (a *actor) beginStreamSpan(it agent.Item) {
	if it.Kind != agent.ItemAgent && it.Kind != agent.ItemThinking {
		return
	}
	if a.streamSpans == nil {
		a.streamSpans = map[string]*streamSpan{}
	}
	sp := &streamSpan{kind: it.Kind}
	if it.Text != "" {
		now := a.m.opts.Now()
		sp.startedAt = now
		sp.lastDeltaAt = now
		sp.deltas = 1
	}
	a.streamSpans[it.ID] = sp
}

func (a *actor) touchStreamSpan(id string, fullText string) (tokens, durationMs int64) {
	sp, ok := a.streamSpans[id]
	if !ok {
		return 0, 0
	}
	now := a.m.opts.Now()
	if sp.startedAt.IsZero() {
		sp.startedAt = now
	}
	sp.lastDeltaAt = now
	sp.deltas++
	dur := now.Sub(sp.startedAt)
	if sp.deltas < 2 || dur < 250*time.Millisecond {
		return 0, 0
	}
	return agent.EstimateTokens(fullText), dur.Milliseconds()
}

func (a *actor) finishStreamSpan(it *agent.Item) {
	if it.Kind != agent.ItemAgent && it.Kind != agent.ItemThinking {
		return
	}
	var sp *streamSpan
	if a.streamSpans != nil {
		sp = a.streamSpans[it.ID]
		delete(a.streamSpans, it.ID)
	}
	var dur time.Duration
	usedFallback := false
	if sp != nil && !sp.startedAt.IsZero() && sp.deltas >= 2 {
		dur = sp.lastDeltaAt.Sub(sp.startedAt)
	}
	if dur < 250*time.Millisecond && !a.lastActivityAt.IsZero() {
		if cand := a.m.opts.Now().Sub(a.lastActivityAt); cand >= 250*time.Millisecond && cand <= 120*time.Second {
			dur = cand
			usedFallback = true
		}
	}
	if dur < 250*time.Millisecond {
		return
	}
	est := agent.EstimateTokens(it.Text)
	minTok := int64(10)
	if usedFallback {
		minTok = 20
	}
	if est < minTok {
		return
	}
	tps := float64(est) / dur.Seconds()
	if tps < 1 || tps > 3000 {
		return
	}
	it.GenTokens = est
	it.GenDurationMs = dur.Milliseconds()
	a.turnStreamDur += dur
	a.turnStreamEstTok += est
}

func (a *actor) flushStreamSpeed(exactOutDelta int64) {
	if a.turnStreamDur < 300*time.Millisecond {
		return
	}
	toks := exactOutDelta
	if toks <= 0 {
		toks = a.turnStreamEstTok
	}
	if toks >= 20 {
		tps := float64(toks) / a.turnStreamDur.Seconds()
		if tps >= 1 && tps <= 3000 {
			a.meta.Usage.StreamOutput += toks
			a.meta.Usage.StreamDuration += a.turnStreamDur
		}
	}
	a.turnStreamDur = 0
	a.turnStreamEstTok = 0
}

func (a *actor) resetStreamTiming() {
	a.streamSpans = nil
	a.turnStreamDur = 0
	a.turnStreamEstTok = 0
	a.lastActivityAt = time.Time{}
}

// timeWork adds up how long the agent works: while it is working, not
// while it waits for the user.
func (a *actor) timeWork(next agent.Status, now time.Time) {
	working, was := next == agent.StatusWorking, a.meta.Status == agent.StatusWorking
	switch {
	case working && !was:
		a.workingSince = now
	case !working && was && !a.workingSince.IsZero():
		a.meta.Usage.Work += now.Sub(a.workingSince)
		a.workingSince = time.Time{}
	}
}

// addUsage adds a turn's tokens, or takes the session's whole as the
// agent counts it, and records the latest context window fill. What the
// session newly used is put on today, for the daily trend.
func (a *actor) addUsage(e agent.UsageReported) {
	before := a.meta.Usage.Tokens()
	beforeOut := a.meta.Usage.Output
	a.foldUsage(e)
	if outDelta := a.meta.Usage.Output - beforeOut; outDelta > 0 {
		a.flushStreamSpeed(outDelta)
	}
	if used := a.meta.Usage.Tokens() - before; used > 0 {
		today := a.m.opts.Now().Format(agent.DayLayout)
		a.meta.Usage = a.meta.Usage.WithDaily(today, used)
	}
}

func (a *actor) foldUsage(e agent.UsageReported) {
	u := e.Usage
	if u.ContextWindow > 0 {
		a.meta.Usage.ContextUsed = u.ContextUsed
		a.meta.Usage.ContextWindow = u.ContextWindow
	}
	if e.Total {
		// The agent's own count; never less than kept, as one that starts
		// again may count from nothing.
		a.meta.Usage.Input = max(a.meta.Usage.Input, u.Input)
		a.meta.Usage.Cached = max(a.meta.Usage.Cached, u.Cached)
		a.meta.Usage.Output = max(a.meta.Usage.Output, u.Output)
		return
	}
	a.meta.Usage.Input += u.Input
	a.meta.Usage.Cached += u.Cached
	a.meta.Usage.Output += u.Output
}

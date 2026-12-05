package claude

import (
	"testing"

	"agent-desk/internal/agent"
)

func TestATurnsTokensAreReported(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	go func() { _ = s.Send(ctxT(t), "hi") }()
	p.read()
	rec.next(t, is[agent.TurnStarted])
	p.send(`{"type":"result","subtype":"success","is_error":false,"result":"ok","usage":{"input_tokens":2,"cache_creation_input_tokens":300,"cache_read_input_tokens":7000,"output_tokens":32}}`)
	got := rec.next(t, is[agent.UsageReported]).(agent.UsageReported)
	if got.Total || got.Usage != (agent.Usage{Input: 7302, Cached: 7000, Output: 32}) {
		t.Fatalf("usage = %+v", got)
	}
	rec.next(t, is[agent.TurnEnded])
}

func TestMultiStepTurnReportsLastRequestContextUsed(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	go func() { _ = s.Send(ctxT(t), "investigate") }()
	p.read()
	rec.next(t, is[agent.TurnStarted])

	// Step 1: main-thread API call (50k context).
	p.send(`{"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}],"usage":{"input_tokens":10,"cache_creation_input_tokens":9990,"cache_read_input_tokens":40000,"output_tokens":20}}}`)
	// Subagent API call with smaller context must not overwrite main-thread context.
	p.send(`{"type":"assistant","parent_tool_use_id":"t1","message":{"id":"sub1","content":[{"type":"text","text":"sub"}],"usage":{"input_tokens":5,"cache_creation_input_tokens":1000,"cache_read_input_tokens":5000,"output_tokens":10}}}`)
	// Step 2: main-thread API call (118k context).
	p.send(`{"type":"assistant","message":{"id":"m2","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":2,"cache_creation_input_tokens":1517,"cache_read_input_tokens":116219,"output_tokens":400}}}`)
	// Result sums all steps in the turn (~2.1M) without iterations.
	p.send(`{"type":"result","subtype":"success","is_error":false,"result":"done","usage":{"input_tokens":44,"cache_creation_input_tokens":78367,"cache_read_input_tokens":2000000,"output_tokens":3000},"modelUsage":{"claude-opus-5-5":{"contextWindow":1000000}}}`)

	got := rec.next(t, is[agent.UsageReported]).(agent.UsageReported)
	want := agent.Usage{
		Input:         2078411,
		Cached:        2000000,
		Output:        3000,
		ContextUsed:   117738,
		ContextWindow: 1000000,
	}
	if got.Usage != want {
		t.Fatalf("usage = %+v, want %+v", got.Usage, want)
	}
	rec.next(t, is[agent.TurnEnded])
}

func TestResultIterationsOverridesCumulativeInput(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	go func() { _ = s.Send(ctxT(t), "check") }()
	p.read()
	rec.next(t, is[agent.TurnStarted])
	// Simulate server-side compaction: initial iteration was 180k, final iteration 42k,
	// while top-level result.usage sums both.
	p.send(`{"type":"result","subtype":"success","is_error":false,"result":"ok","usage":{"input_tokens":10,"cache_creation_input_tokens":20000,"cache_read_input_tokens":202000,"output_tokens":100,"iterations":[{"input_tokens":5,"cache_creation_input_tokens":10000,"cache_read_input_tokens":170000,"output_tokens":50},{"input_tokens":5,"cache_creation_input_tokens":10000,"cache_read_input_tokens":32000,"output_tokens":50}]},"modelUsage":{"claude-opus-5-5":{"contextWindow":1000000}}}`)

	got := rec.next(t, is[agent.UsageReported]).(agent.UsageReported)
	if got.Usage.ContextUsed != 42005 || got.Usage.ContextWindow != 1000000 || got.Usage.Input != 222010 {
		t.Fatalf("usage = %+v", got.Usage)
	}
	rec.next(t, is[agent.TurnEnded])
}

func TestZeroResultDoesNotWipeContextWindow(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	go func() { _ = s.Send(ctxT(t), "fail") }()
	p.read()
	rec.next(t, is[agent.TurnStarted])
	p.send(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["boom"],"usage":{"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0},"modelUsage":{"claude-opus-5-5":{"contextWindow":1000000}}}`)

	got := rec.next(t, is[agent.UsageReported]).(agent.UsageReported)
	if got.Usage.ContextWindow != 0 || got.Usage.ContextUsed != 0 {
		t.Fatalf("usage = %+v, want zero context window on empty error result", got.Usage)
	}
	rec.next(t, is[agent.TurnEnded])
}

func TestRecordedMultiStepTurnReportsLastStepContext(t *testing.T) {
	s, _, rec, _ := replaySession(t, "tool_approval_allow.jsonl")
	if err := s.Send(ctxT(t), "Run the shell command `echo agent-desk-probe` with the Bash tool, then reply with exactly: done"); err != nil {
		t.Fatal(err)
	}
	got := rec.next(t, is[agent.UsageReported]).(agent.UsageReported)
	// Fixture has 2 API calls: 48,612 then 55,740 (sum 104,352).
	if got.Usage.Input != 104352 || got.Usage.ContextUsed != 55740 || got.Usage.ContextWindow != 1000000 {
		t.Fatalf("usage = %+v, want input=104352 context=55740/1000000", got.Usage)
	}
	rec.next(t, is[agent.TurnEnded])
}

func TestRecordedInterruptPreservesStreamContext(t *testing.T) {
	s, _, rec, _ := replaySession(t, "interrupt.jsonl")
	if err := s.Send(ctxT(t), "count to 300"); err != nil {
		t.Fatal(err)
	}
	rec.next(t, is[agent.ItemDelta])
	if err := s.Interrupt(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	got := rec.next(t, is[agent.UsageReported]).(agent.UsageReported)
	// Fixture's assistant message had 4 + 112 + 77588 = 77704 input tokens,
	// while result.usage was zeroed out on interrupt.
	if got.Usage.ContextUsed != 77704 || got.Usage.ContextWindow != 1000000 {
		t.Fatalf("usage = %+v, want context=77704/1000000", got.Usage)
	}
	rec.next(t, is[agent.TurnEnded])
}

func TestModelUsagePrefersSessionModelContextWindow(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	p.send(`{"type":"system","subtype":"init","session_id":"sid","model":"claude-sonnet-4-5"}`)
	rec.next(t, is[agent.SessionStarted])
	go func() { _ = s.Send(ctxT(t), "hi") }()
	p.read()
	rec.next(t, is[agent.TurnStarted])
	p.send(`{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":100,"cache_creation_input_tokens":0,"cache_read_input_tokens":19900,"output_tokens":20}}}`)
	p.send(`{"type":"result","subtype":"success","is_error":false,"result":"ok","usage":{"input_tokens":100,"cache_creation_input_tokens":0,"cache_read_input_tokens":19900,"output_tokens":20},"modelUsage":{"claude-sonnet-4-5":{"contextWindow":200000},"claude-opus-5-5":{"contextWindow":1000000}}}`)

	got := rec.next(t, is[agent.UsageReported]).(agent.UsageReported)
	if got.Usage.ContextUsed != 20000 || got.Usage.ContextWindow != 200000 {
		t.Fatalf("usage = %+v, want context=20000/200000", got.Usage)
	}
	rec.next(t, is[agent.TurnEnded])
}

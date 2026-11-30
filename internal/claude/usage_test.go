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

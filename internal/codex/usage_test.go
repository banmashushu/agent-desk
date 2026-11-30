package codex

import (
	"testing"

	"agent-desk/internal/agent"
)

func TestTheThreadsTokensAreReported(t *testing.T) {
	_, s, rec := openThread(t)
	s.notify("thread/tokenUsage/updated", `{"threadId":"th-1","turnId":"t1","tokenUsage":{"total":{"inputTokens":5000,"cachedInputTokens":4000,"outputTokens":120,"reasoningOutputTokens":40,"totalTokens":5120},"last":{"inputTokens":1,"cachedInputTokens":0,"outputTokens":1,"reasoningOutputTokens":0,"totalTokens":2}}}`)
	got := rec.next(t, is[agent.UsageReported]).(agent.UsageReported)
	if !got.Total || got.Usage != (agent.Usage{Input: 5000, Cached: 4000, Output: 120}) {
		t.Fatalf("usage = %+v", got)
	}
}

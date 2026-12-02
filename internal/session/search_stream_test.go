package session

import (
	"testing"

	"agent-desk/internal/agent"
)

func TestReviewStreamingResult(t *testing.T) {
	h := newHarness(t)
	sid := h.newSession()
	actor := h.sendAndStart(sid, "investigate needle")
	actor.emit(
		agent.TurnStarted{TurnID: "turn"},
		agent.ItemStarted{Item: agent.Item{ID: "live", Kind: agent.ItemAgent}},
		agent.ItemDelta{ID: "live", Delta: "current reply to needle: 明天🌏"},
	)
	h.session(sid, func(s agent.Snapshot) bool {
		return s.Live != nil && s.Live.Text == "current reply to needle: 明天🌏"
	})
	onlyLive := h.m.SearchSessions("明天🌏", false, 80)
	if len(onlyLive) != 1 || onlyLive[0].ItemID != "live" || onlyLive[0].MatchCount != 1 {
		t.Fatalf("only-streaming query returned %+v", onlyLive)
	}
	both := h.m.SearchSessions("needle", false, 80)
	actor.emit(
		agent.ItemCompleted{Item: agent.Item{ID: "live", Kind: agent.ItemAgent, Text: "current reply to needle: 明天🌏"}},
		agent.TurnEnded{Status: agent.StatusDone},
	)
	h.session(sid, status(agent.StatusDone))
	finished := h.m.SearchSessions("needle", false, 80)
	if len(both) != 1 || len(finished) != 1 {
		t.Fatalf("shared query: streaming=%v finished=%v", both, finished)
	}
	t.Logf("same reply before/after completion: while streaming matched count=%d preview=%q id=%s; finished matched count=%d preview=%q id=%s; query unique to live item found it", both[0].MatchCount, both[0].Snippet, both[0].ItemID, finished[0].MatchCount, finished[0].Snippet, finished[0].ItemID)
	if both[0].ItemID != "live" {
		t.Fatal("newest item is ignored as the result preview while it streams")
	}
}

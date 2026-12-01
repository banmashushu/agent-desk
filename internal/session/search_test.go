package session

import (
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func TestSearchSessionsCoversActiveAndArchived(t *testing.T) {
	h := newHarness(t)
	s1 := h.newSession()
	a1 := h.sendAndStart(s1, "investigate redis timeout")
	a1.emit(agent.ItemCompleted{Item: agent.Item{ID: "r1", Kind: agent.ItemAgent, Text: "Found stale connection pool in redis_client.go"}})
	a1.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(s1, status(agent.StatusDone))

	s2 := h.newSession()
	a2 := h.sendAndStart(s2, "migrate billing webhooks")
	a2.emit(agent.ItemCompleted{Item: agent.Item{ID: "r2", Kind: agent.ItemAgent, Text: "Updated redis_client.go cache key prefix for billing"}})
	a2.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(s2, status(agent.StatusDone))

	if err := h.m.Archive(s2); err != nil {
		t.Fatalf("Archive(%s): %v", s2, err)
	}
	h.archivedIDs(s2)

	// Active-only search finds s1 only.
	activeHits := h.m.SearchSessions("redis_client.go", false, 20)
	if len(activeHits) != 1 || activeHits[0].SessionID != s1 || activeHits[0].Archived {
		t.Fatalf("active-only hits = %+v, want only %s", activeHits, s1)
	}
	if !strings.Contains(activeHits[0].Snippet, "redis_client.go") {
		t.Fatalf("snippet = %q", activeHits[0].Snippet)
	}

	// Include-archived search finds both s1 (active first) and s2 (archived).
	allHits := h.m.SearchSessions("redis_client.go", true, 20)
	if len(allHits) != 2 || allHits[0].SessionID != s1 || allHits[1].SessionID != s2 || !allHits[1].Archived {
		t.Fatalf("all hits = %+v, want [%s(active), %s(archived)]", allHits, s1, s2)
	}
}

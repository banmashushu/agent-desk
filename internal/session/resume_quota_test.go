package session

import (
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/jsonrpc"
)

func TestResumeQuotaFailurePersistsOnlyItsClassification(t *testing.T) {
	h := newHarness(t)
	id, err := h.m.Import(agent.ExternalSession{Provider: agent.Codex, ProviderID: "fixture-thread", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	const private = "fixture-provider-request-contents"
	h.driver.startErr = &jsonrpc.Error{Code: 429, Message: private}
	if err := h.m.Send(id, "continue"); err != nil {
		t.Fatal(err)
	}
	h.session(id, status(agent.StatusFailed))
	if starts, resumes := h.driver.counts(); starts != 0 || resumes != 1 {
		t.Fatalf("driver starts=%d, resumes=%d", starts, resumes)
	}
	items, _, err := h.store.Items(id)
	if err != nil || len(items) == 0 {
		t.Fatalf("stored items=%+v error=%v", items, err)
	}
	last := items[len(items)-1]
	if !last.Local || last.Code != agent.NoteSendRateLimited || last.Text != "" {
		t.Fatalf("persisted quota note = %+v", last)
	}
	for _, item := range items {
		if strings.Contains(item.Text, private) {
			t.Fatal("raw provider message was persisted")
		}
	}
}

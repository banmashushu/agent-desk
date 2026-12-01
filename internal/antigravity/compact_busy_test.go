package antigravity

import (
	"context"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/session"
	"agent-desk/internal/store"
)

// promptText is the text an ACP session/prompt request carries.
func promptText(t *testing.T, req map[string]any) string {
	t.Helper()
	params, _ := req["params"].(map[string]any)
	blocks, _ := params["prompt"].([]any)
	for _, b := range blocks {
		if m, ok := b.(map[string]any); ok && m["type"] == "text" {
			s, _ := m["text"].(string)
			return s
		}
	}
	t.Fatalf("prompt without text: %+v", req)
	return ""
}

func TestCompactWhileBusyWaitsBehindTheRunningTurn(t *testing.T) {
	c, srv := newMockPair(t)
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := session.NewManager(session.Options{Store: st, Drivers: map[agent.Provider]agent.Driver{
		agent.Antigravity: NewDriver(func(context.Context) (*Client, error) { return c, nil }),
	}})
	defer m.Close()
	id, err := m.NewSession(agent.Antigravity, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	req := func(method string) map[string]any {
		t.Helper()
		r := srv.read()
		if r["method"] != method {
			t.Fatalf("got %v, expected %s", r, method)
		}
		return r
	}
	snap := func(f func(agent.Snapshot) bool) agent.Snapshot {
		t.Helper()
		var last agent.Snapshot
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			for _, s := range m.Sessions() {
				if s.ID == id {
					last = s
					if f(s) {
						return s
					}
				}
			}
		}
		t.Fatalf("session never got there; last = %+v", last)
		return agent.Snapshot{}
	}

	if err := m.Send(id, "long running prompt"); err != nil {
		t.Fatal(err)
	}
	srv.reply(req("session/new"), map[string]any{"sessionId": "acp-test"})
	srv.reply(req("session/set_mode"), map[string]any{})
	running := req("session/prompt")
	snap(func(s agent.Snapshot) bool { return s.Status == agent.StatusWorking })

	// /compact and a later message queue behind the running turn, which
	// goes on as it was.
	if err := m.Compact(id); err != nil {
		t.Fatal(err)
	}
	if err := m.Send(id, "next prompt"); err != nil {
		t.Fatal(err)
	}
	s := snap(func(s agent.Snapshot) bool { return len(s.Queued) == 2 })
	if s.Status != agent.StatusWorking || !s.AtWork() {
		t.Fatalf("running turn's state changed: status = %v", s.Status)
	}
	if s.Queued[0].Text != "/compact" || s.Queued[1].Text != "next prompt" {
		t.Fatalf("queued = %+v, want /compact then next prompt", s.Queued)
	}
	for _, it := range s.Items {
		if it.Code == agent.NoteSendFailed || it.Code == agent.NoteAgentError {
			t.Fatalf("a queued message failed; items = %+v", s.Items)
		}
	}

	// Each goes out in its turn once the one before ends.
	srv.reply(running, map[string]any{"stopReason": "end_turn"})
	compact := req("session/prompt")
	if got := promptText(t, compact); got != "/compact" {
		t.Fatalf("first queued prompt = %q, want /compact", got)
	}
	srv.reply(compact, map[string]any{"stopReason": "end_turn"})
	next := req("session/prompt")
	if got := promptText(t, next); got != "next prompt" {
		t.Fatalf("second queued prompt = %q, want next prompt", got)
	}
	srv.reply(next, map[string]any{"stopReason": "end_turn"})
	snap(func(s agent.Snapshot) bool { return s.Status == agent.StatusDone && len(s.Queued) == 0 })
}

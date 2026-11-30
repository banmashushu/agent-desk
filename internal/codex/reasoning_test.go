package codex

import (
	"testing"

	"agent-desk/internal/agent"
)

func TestReasoningStreamsAndCompletes(t *testing.T) {
	th, s, rec := openThread(t)
	defer th.Close()

	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"turn1"}}`)
	s.notify("item/started", `{"threadId":"th-1","item":{"type":"reasoning","id":"rs_1","summary":[],"content":[]}}`)
	s.notify("item/reasoning/summaryTextDelta", `{"threadId":"th-1","turnId":"turn1","itemId":"rs_1","summaryIndex":0,"delta":"Checking files"}`)
	s.notify("item/reasoning/summaryPartAdded", `{"threadId":"th-1","turnId":"turn1","itemId":"rs_1","summaryIndex":1}`)
	s.notify("item/reasoning/summaryTextDelta", `{"threadId":"th-1","turnId":"turn1","itemId":"rs_1","summaryIndex":1,"delta":"Planning fix"}`)
	s.notify("item/completed", `{"threadId":"th-1","item":{"type":"reasoning","id":"rs_1","summary":["Checking files","Planning fix"],"content":[]}}`)
	s.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"turn1","status":"completed"}}`)

	started := rec.next(t, is[agent.ItemStarted]).(agent.ItemStarted)
	if started.Item.Kind != agent.ItemThinking || started.Item.ID != "rs_1" || started.Item.Text != "Checking files" {
		t.Fatalf("started = %+v", started)
	}
	d1 := rec.next(t, is[agent.ItemDelta]).(agent.ItemDelta)
	if d1.ID != "rs_1" || d1.Delta != "\n\n" {
		t.Fatalf("part separator delta = %+v", d1)
	}
	d2 := rec.next(t, is[agent.ItemDelta]).(agent.ItemDelta)
	if d2.ID != "rs_1" || d2.Delta != "Planning fix" {
		t.Fatalf("second delta = %+v", d2)
	}
	done := rec.next(t, is[agent.ItemCompleted]).(agent.ItemCompleted)
	if done.Item.Kind != agent.ItemThinking || done.Item.ID != "rs_1" || done.Item.Text != "Checking files\n\nPlanning fix" {
		t.Fatalf("completed = %+v", done)
	}
	rec.next(t, is[agent.TurnEnded])
}

func TestEmptyReasoningIsSkipped(t *testing.T) {
	th, s, rec := openThread(t)
	defer th.Close()

	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"turn1"}}`)
	s.notify("item/started", `{"threadId":"th-1","item":{"type":"reasoning","id":"rs_empty","summary":[],"content":[]}}`)
	s.notify("item/completed", `{"threadId":"th-1","item":{"type":"reasoning","id":"rs_empty","summary":[],"content":[]}}`)
	s.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"turn1","status":"completed"}}`)
	rec.next(t, is[agent.TurnEnded])

	for _, e := range rec.all() {
		if st, ok := e.(agent.ItemStarted); ok && st.Item.Kind == agent.ItemThinking {
			t.Fatalf("unexpected empty reasoning started: %+v", st)
		}
		if dn, ok := e.(agent.ItemCompleted); ok && dn.Item.Kind == agent.ItemThinking {
			t.Fatalf("unexpected empty reasoning completed: %+v", dn)
		}
	}
}

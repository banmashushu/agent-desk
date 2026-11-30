package claude

import (
	"testing"

	"agent-desk/internal/agent"
)

func TestThinkingBlocksStreamAndComplete(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	go func() { _ = s.Send(ctxT(t), "think hard") }()
	p.read()
	rec.next(t, is[agent.TurnStarted])

	p.send(`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_1"}}}`)
	p.send(`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}}`)
	p.send(`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"First "}}}`)
	p.send(`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"step."}}}`)
	p.send(`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"thinking","thinking":"First step."},{"type":"text","text":"Answer."}]}}`)
	p.send(`{"type":"result","subtype":"success","is_error":false,"result":"Answer."}`)

	started := rec.next(t, is[agent.ItemStarted]).(agent.ItemStarted)
	if started.Item.Kind != agent.ItemThinking || started.Item.Text != "First " {
		t.Fatalf("started = %+v", started)
	}
	delta := rec.next(t, is[agent.ItemDelta]).(agent.ItemDelta)
	if delta.ID != started.Item.ID || delta.Delta != "step." {
		t.Fatalf("delta = %+v", delta)
	}
	done := rec.next(t, is[agent.ItemCompleted]).(agent.ItemCompleted)
	if done.Item.Kind != agent.ItemThinking || done.Item.ID != started.Item.ID || done.Item.Text != "First step." {
		t.Fatalf("completed thinking = %+v", done)
	}
	reply := rec.next(t, is[agent.ItemCompleted]).(agent.ItemCompleted)
	if reply.Item.Kind != agent.ItemAgent || reply.Item.Text != "Answer." {
		t.Fatalf("reply = %+v", reply)
	}
	rec.next(t, is[agent.TurnEnded])
}

func TestEmptyRedactedThinkingIsSkipped(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	go func() { _ = s.Send(ctxT(t), "hi") }()
	p.read()
	rec.next(t, is[agent.TurnStarted])

	p.send(`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_2"}}}`)
	p.send(`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}}`)
	p.send(`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":""}}}`)
	p.send(`{"type":"assistant","message":{"id":"msg_2","content":[{"type":"thinking","thinking":"","signature":"sig"},{"type":"text","text":"Done"}]}}`)
	p.send(`{"type":"result","subtype":"success","is_error":false,"result":"Done"}`)

	rec.next(t, is[agent.TurnEnded])
	for _, e := range rec.all() {
		if st, ok := e.(agent.ItemStarted); ok && st.Item.Kind == agent.ItemThinking {
			t.Fatalf("unexpected empty thinking started: %+v", st)
		}
		if dn, ok := e.(agent.ItemCompleted); ok && dn.Item.Kind == agent.ItemThinking {
			t.Fatalf("unexpected empty thinking completed: %+v", dn)
		}
	}
}

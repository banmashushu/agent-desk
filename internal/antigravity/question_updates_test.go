package antigravity

import (
	"context"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestAskQuestionMergesSparseToolUpdates(t *testing.T) {
	for _, status := range []string{"pending", "completed", "failed"} {
		t.Run(status, func(t *testing.T) {
			sess, srv, events := startTestACPSession(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := sess.Send(ctx, "Review the fixture"); err != nil {
				t.Fatal(err)
			}
			req := srv.read()
			input := map[string]any{"questions": []map[string]any{{"id": "scope", "question": "Which folder?"}}}
			start := map[string]any{
				"sessionUpdate": "tool_call", "toolCallId": "tool-1", "name": "ask_question",
				"title": "Choose a folder", "status": "in_progress",
			}
			update := map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tool-1", "status": status}
			if status == "pending" {
				update["rawInput"] = input
			} else {
				start["rawInput"] = input
			}
			srv.notify("session/update", map[string]any{"sessionId": "sid-q", "update": start})
			srv.notify("session/update", map[string]any{"sessionId": "sid-q", "update": update})
			srv.reply(req, map[string]any{"stopReason": "end_turn"})

			var asked bool
			for {
				select {
				case <-ctx.Done():
					t.Fatal("timed out waiting for the turn")
				case ev := <-events:
					switch e := ev.(type) {
					case agent.ApprovalRequested:
						if status != "pending" || asked || e.Approval.Kind != agent.ApprovalQuestion || len(e.Approval.Questions) != 1 || e.Approval.Questions[0].ID != "scope" {
							t.Fatalf("unexpected question after %s: %+v", status, e.Approval)
						}
						asked = true
						if err := sess.Answer(e.Approval.ID, map[string][]string{"scope": {"fixtures"}}); err != nil {
							t.Fatal(err)
						}
						reply := srv.read()
						params := reply["params"].(map[string]any)
						prompt := params["prompt"].([]any)
						if reply["method"] != "session/prompt" || prompt[0].(map[string]any)["text"] != "fixtures" {
							t.Fatalf("answer sent = %+v", reply)
						}
						srv.reply(reply, map[string]any{"stopReason": "end_turn"})
					case agent.TurnEnded:
						if e.Status != agent.StatusDone || asked != (status == "pending") {
							t.Fatalf("turn after %s: %+v, question=%v", status, e, asked)
						}
						return
					}
				}
			}
		})
	}
}

func TestAskQuestionWithMixedIDsKeepsBothAnswers(t *testing.T) {
	for _, tt := range []struct {
		name string
		ids  [2]string
		keep int
	}{
		{"explicit first", [2]string{"q-2", ""}, 0},
		{"explicit second", [2]string{"", "q-1"}, 1},
		{"repeated explicit", [2]string{"q-2", "q-2"}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sess, srv, events := startTestACPSession(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := sess.Send(ctx, "Choose two values"); err != nil {
				t.Fatal(err)
			}
			req := srv.read()
			srv.notify("session/update", map[string]any{
				"sessionId": "sid-q", "update": map[string]any{
					"sessionUpdate": "tool_call", "toolCallId": "two", "name": "ask_question", "status": "pending",
					"rawInput": map[string]any{"questions": []map[string]string{
						{"id": tt.ids[0], "question": "First?"}, {"id": tt.ids[1], "question": "Second?"},
					}},
				},
			})
			srv.reply(req, map[string]any{"stopReason": "end_turn"})
			for {
				select {
				case <-ctx.Done():
					t.Fatal("timed out waiting for the question")
				case ev := <-events:
					asked, ok := ev.(agent.ApprovalRequested)
					if !ok {
						continue
					}
					qs := asked.Approval.Questions
					if len(qs) != 2 || qs[tt.keep].ID != tt.ids[tt.keep] || qs[0].ID == qs[1].ID {
						t.Fatalf("question identities = %+v", qs)
					}
					if err := sess.Answer(asked.Approval.ID, map[string][]string{qs[0].ID: {"left"}, qs[1].ID: {"right"}}); err != nil {
						t.Fatal(err)
					}
					reply := srv.read()
					params := reply["params"].(map[string]any)
					block := params["prompt"].([]any)[0].(map[string]any)
					if block["text"] != "1. First?: left\n2. Second?: right" {
						t.Fatalf("answers sent = %v", block["text"])
					}
					srv.reply(reply, map[string]any{"stopReason": "end_turn"})
					return
				}
			}
		})
	}
}

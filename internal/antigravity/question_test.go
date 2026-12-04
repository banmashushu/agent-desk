package antigravity

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestParseACPQuestionsSchemas(t *testing.T) {
	// Antigravity ask_question schema: string options + is_multi_select.
	raw := json.RawMessage(`{"questions":[
		{"question":"Pick a fruit","is_multi_select":false,"options":["(Recommended) Apple","Mango","Mango"]},
		{"question":"Pick colors","is_multi_select":true,"options":["Red","Blue","Green"]}
	]}`)
	qs, ok := parseACPQuestions(raw, nil)
	if !ok || len(qs) != 2 {
		t.Fatalf("parseACPQuestions = %+v, %v", qs, ok)
	}
	if qs[0].ID != "q-1" || qs[0].MultiSelect || !qs[0].AllowOther || len(qs[0].Options) != 2 {
		t.Fatalf("q0 = %+v", qs[0])
	}
	if qs[1].ID != "q-2" || !qs[1].MultiSelect || len(qs[1].Options) != 3 {
		t.Fatalf("q1 = %+v", qs[1])
	}

	// Double-encoded questions JSON string in args fallback.
	args := json.RawMessage(`{"questions":"[{\"question\":\"Continue?\",\"is_multi_select\":false,\"options\":[\"Yes\",\"No\"]}]"}`)
	qs2, ok := parseACPQuestions(nil, args)
	if !ok || len(qs2) != 1 || qs2[0].Text != "Continue?" || len(qs2[0].Options) != 2 {
		t.Fatalf("double-encoded parseACPQuestions = %+v, %v", qs2, ok)
	}

	// Object-option schema (Claude/Codex/generic ACP style).
	objRaw := json.RawMessage(`{"questions":[{"id":"db","header":"DB","question":"Which DB?","multiSelect":true,"options":[{"label":"Postgres","description":"Relational"},{"label":"SQLite","description":"Embedded"}]}]}`)
	qs3, ok := parseACPQuestions(objRaw, nil)
	if !ok || len(qs3) != 1 || qs3[0].ID != "db" || qs3[0].Header != "DB" || !qs3[0].MultiSelect || len(qs3[0].Options) != 2 || qs3[0].Options[0].Description != "Relational" {
		t.Fatalf("object-option parseACPQuestions = %+v, %v", qs3, ok)
	}
}

func startTestACPSession(t *testing.T) (*acpSession, *mockACP, chan agent.Event) {
	t.Helper()
	c, srv := newMockPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	initDone := make(chan error, 1)
	go func() { initDone <- c.Initialize(ctx, "0.6.6") }()
	req := srv.read()
	srv.reply(req, map[string]any{"protocolVersion": 1})
	if err := <-initDone; err != nil {
		t.Fatal(err)
	}

	drv := NewDriver(func(context.Context) (*Client, error) { return c, nil })
	events := make(chan agent.Event, 64)
	started := make(chan agent.Session, 1)
	startErr := make(chan error, 1)
	go func() {
		s, err := drv.Start(ctx, agent.StartOptions{
			Cwd:     "/repo/app",
			OnEvent: func(ev agent.Event) { events <- ev },
		})
		if err != nil {
			startErr <- err
			return
		}
		started <- s
	}()
	req = srv.read()
	if req["method"] != "session/new" {
		t.Fatalf("method = %v", req["method"])
	}
	srv.reply(req, map[string]any{"sessionId": "sid-q"})
	select {
	case err := <-startErr:
		t.Fatal(err)
		return nil, nil, nil
	case s := <-started:
		return s.(*acpSession), srv, events
	}
}

func TestACPSessionAskQuestionSubmitsStructuredAnswerAndContinuesTurn(t *testing.T) {
	sess, srv, events := startTestACPSession(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := sess.Send(ctx, "Help me choose"); err != nil {
		t.Fatal(err)
	}

	req1 := srv.read()
	if req1["method"] != "session/prompt" {
		t.Fatalf("req1 method = %v", req1["method"])
	}

	// Exact agy acp wire sequence for ask_question: tool_call -> pending update -> text -> end_turn.
	qInput := map[string]any{
		"questions": []map[string]any{
			{"question": "Pick a fruit", "is_multi_select": false, "options": []string{"(Recommended) Apple", "Mango"}},
			{"question": "Pick colors", "is_multi_select": true, "options": []string{"Red", "Blue", "Green"}},
		},
	}
	srv.notify("session/update", map[string]any{
		"sessionId": "sid-q",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call-q1",
			"name":          "ask_question",
			"title":         "Run ask_question",
			"status":        "in_progress",
			"rawInput":      qInput,
		},
	})
	srv.notify("session/update", map[string]any{
		"sessionId": "sid-q",
		"update": map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "call-q1",
			"name":          "ask_question",
			"title":         "Run ask_question",
			"status":        "pending",
			"rawInput":      qInput,
		},
	})
	srv.notify("session/update", map[string]any{
		"sessionId": "sid-q",
		"update": map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "\nPick a fruit\n- [1] (Recommended) Apple\n- [2] Mango\n"},
		},
	})
	srv.reply(req1, map[string]any{"stopReason": "end_turn"})

	// Session must NOT end the turn; it must surface an ApprovalQuestion.
	var ap agent.Approval
	deadline := time.After(3 * time.Second)
	for ap.ID == "" {
		select {
		case ev := <-events:
			switch e := ev.(type) {
			case agent.ApprovalRequested:
				ap = e.Approval
			case agent.TurnEnded:
				t.Fatalf("turn ended prematurely before question was answered: %+v", e)
			}
		case <-deadline:
			t.Fatal("timed out waiting for ApprovalQuestion")
		}
	}
	if ap.Kind != agent.ApprovalQuestion || len(ap.Questions) != 2 {
		t.Fatalf("approval = %+v", ap)
	}
	if ap.Questions[0].MultiSelect || !ap.Questions[1].MultiSelect {
		t.Fatalf("multiSelect flags wrong: %+v", ap.Questions)
	}

	// Empty answer must be rejected without consuming the question.
	if err := sess.Answer(ap.ID, map[string][]string{"q-1": {"   "}}); err == nil {
		t.Fatal("expected empty answer to fail")
	}

	// Submit structured answers.
	if err := sess.Answer(ap.ID, map[string][]string{
		"q-1": {"Mango"},
		"q-2": {"Red", "Green"},
	}); err != nil {
		t.Fatalf("Answer: %v", err)
	}

	// Expect follow-up session/prompt carrying the formatted answer.
	req2 := srv.read()
	if req2["method"] != "session/prompt" {
		t.Fatalf("req2 method = %v", req2["method"])
	}
	params := req2["params"].(map[string]any)
	promptBlocks := params["prompt"].([]any)
	gotText := promptBlocks[0].(map[string]any)["text"].(string)
	wantText := "1. Pick a fruit: Mango\n2. Pick colors: Red, Green"
	if gotText != wantText {
		t.Fatalf("answer prompt = %q, want %q", gotText, wantText)
	}

	// Server completes ask_question and finishes the turn.
	srv.notify("session/update", map[string]any{
		"sessionId": "sid-q",
		"update": map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "call-q1",
			"name":          "ask_question",
			"title":         "Run ask_question",
			"status":        "completed",
		},
	})
	srv.notify("session/update", map[string]any{
		"sessionId": "sid-q",
		"update": map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Great, Mango + Red, Green!"},
		},
	})
	srv.reply(req2, map[string]any{"stopReason": "end_turn"})

	var resolved, ended bool
	deadline = time.After(3 * time.Second)
	for !ended {
		select {
		case ev := <-events:
			switch e := ev.(type) {
			case agent.ApprovalResolved:
				if e.ID == ap.ID {
					resolved = true
				}
			case agent.TurnEnded:
				if e.Status != agent.StatusDone {
					t.Fatalf("turn status = %v", e.Status)
				}
				ended = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for TurnEnded")
		}
	}
	if !resolved {
		t.Fatal("expected ApprovalResolved before TurnEnded")
	}
}

func TestACPSessionAskQuestionDismissAndInterrupt(t *testing.T) {
	for _, mode := range []string{"dismiss", "interrupt"} {
		t.Run(mode, func(t *testing.T) {
			sess, srv, events := startTestACPSession(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			if err := sess.Send(ctx, "Ask me"); err != nil {
				t.Fatal(err)
			}
			req := srv.read()
			srv.notify("session/update", map[string]any{
				"sessionId": "sid-q",
				"update": map[string]any{
					"sessionUpdate": "tool_call",
					"toolCallId":    "call-q2",
					"name":          "ask_question",
					"status":        "pending",
					"rawInput": map[string]any{
						"questions": []map[string]any{
							{"question": "Proceed?", "options": []string{"Yes", "No"}},
						},
					},
				},
			})
			srv.reply(req, map[string]any{"stopReason": "end_turn"})

			var aid string
			deadline := time.After(3 * time.Second)
			for aid == "" {
				select {
				case ev := <-events:
					if e, ok := ev.(agent.ApprovalRequested); ok {
						aid = e.Approval.ID
					}
				case <-deadline:
					t.Fatal("timed out waiting for ApprovalRequested")
				}
			}

			wantStatus := agent.StatusDone
			if mode == "dismiss" {
				if err := sess.Respond(aid, agent.Deny); err != nil {
					t.Fatalf("Respond(Deny): %v", err)
				}
			} else {
				wantStatus = agent.StatusInterrupted
				if err := sess.Interrupt(ctx); err != nil {
					t.Fatalf("Interrupt: %v", err)
				}
			}

			var resolved, ended bool
			deadline = time.After(3 * time.Second)
			for !ended {
				select {
				case ev := <-events:
					switch e := ev.(type) {
					case agent.ApprovalResolved:
						if e.ID == aid {
							resolved = true
						}
					case agent.TurnEnded:
						if e.Status != wantStatus {
							t.Fatalf("status = %v, want %v", e.Status, wantStatus)
						}
						ended = true
					}
				case <-deadline:
					t.Fatal("timed out waiting for TurnEnded")
				}
			}
			if !resolved {
				t.Fatal("expected ApprovalResolved")
			}
		})
	}
}

func TestListExternalPaginatesAndFiltersSuggestionNoise(t *testing.T) {
	c, srv := newMockPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	initDone := make(chan error, 1)
	go func() { initDone <- c.Initialize(ctx, "0.6.6") }()
	srv.reply(srv.read(), map[string]any{"protocolVersion": 1})
	if err := <-initDone; err != nil {
		t.Fatal(err)
	}

	gotCh := make(chan []agent.ExternalSession, 1)
	errCh := make(chan error, 1)
	go func() {
		list, err := c.ListExternal(ctx)
		if err != nil {
			errCh <- err
			return
		}
		gotCh <- list
	}()

	req1 := srv.read()
	if req1["method"] != "session/list" {
		t.Fatalf("req1 method = %v", req1["method"])
	}
	srv.reply(req1, map[string]any{
		"sessions": []map[string]any{
			{"sessionId": "noise-1", "cwd": "/", "title": "You predict the user's single most likely next message in a coding assistant cha...", "updatedAt": "2026-12-04T09:57:06Z"},
			{"sessionId": "real-1", "cwd": "/repo/a", "title": "Real chat 1", "updatedAt": "2026-12-04T09:50:00Z"},
		},
		"nextCursor": "c2",
	})

	req2 := srv.read()
	params2, _ := req2["params"].(map[string]any)
	if params2["cursor"] != "c2" {
		t.Fatalf("req2 cursor = %v, want c2", params2["cursor"])
	}
	srv.reply(req2, map[string]any{
		"sessions": []map[string]any{
			{"sessionId": "real-1", "cwd": "/repo/a", "title": "Real chat 1 dup", "updatedAt": "2026-12-04T09:50:00Z"},
			{"sessionId": "real-2", "cwd": "/repo/b", "title": "Real chat 2", "updatedAt": "2026-12-04T09:40:00Z"},
		},
	})

	select {
	case err := <-errCh:
		t.Fatal(err)
	case got := <-gotCh:
		if len(got) != 2 || got[0].ProviderID != "real-1" || got[1].ProviderID != "real-2" {
			t.Fatalf("ListExternal = %+v", got)
		}
	}
}

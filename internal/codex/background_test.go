package codex

import (
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func TestCollabAgentToolCallAndSubAgentActivityTrackBackgroundTasks(t *testing.T) {
	th, s, rec := openThread(t)
	defer th.Close()

	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"turn-1","status":"inProgress"}}`)
	_ = rec.next(t, is[agent.TurnStarted])

	// Spawn a native Codex collaboration sub-agent.
	s.notify("item/started", `{"threadId":"th-1","item":{"type":"collabAgentToolCall","id":"collab-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"th-1","receiverThreadIds":["sub-1"],"prompt":"Audit router fallback and fix bugs","model":"gpt-6.2-astra","agentsStates":{"sub-1":{"status":"running","message":null}}}}`)
	bg := rec.next(t, is[agent.BackgroundTasks]).(agent.BackgroundTasks)
	if len(bg.Tasks) != 1 || bg.Tasks[0].ID != "sub-1" || bg.Tasks[0].Status != "running" || bg.Tasks[0].Kind != "gpt-6.2-astra" {
		t.Fatalf("started background tasks = %+v", bg.Tasks)
	}
	started := rec.next(t, is[agent.ItemStarted]).(agent.ItemStarted)
	if started.Item.Kind != agent.ItemTool || !strings.Contains(started.Item.Title, "Spawn sub-agent") {
		t.Fatalf("started collab item = %+v", started.Item)
	}

	// Sub-agent activity gives it its human-readable agentPath name.
	s.notify("item/completed", `{"threadId":"th-1","item":{"type":"subAgentActivity","id":"act-1","agentPath":"/root/routing_review_fix","agentThreadId":"sub-1","kind":"started","model":"gpt-6.2-astra"}}`)
	bg = rec.next(t, is[agent.BackgroundTasks]).(agent.BackgroundTasks)
	if len(bg.Tasks) != 1 || bg.Tasks[0].Description != "routing_review_fix" || bg.Tasks[0].Status != "running" {
		t.Fatalf("named background tasks = %+v", bg.Tasks)
	}
	actItem := rec.next(t, is[agent.ItemCompleted]).(agent.ItemCompleted)
	if actItem.Item.Title != "Sub-agent routing_review_fix (started)" {
		t.Fatalf("activity item = %+v", actItem.Item)
	}

	// Wait completes with sub-agent's completed status and summary message.
	s.notify("item/completed", `{"threadId":"th-1","item":{"type":"collabAgentToolCall","id":"collab-2","tool":"wait","status":"completed","senderThreadId":"th-1","receiverThreadIds":["sub-1"],"agentsStates":{"sub-1":{"status":"completed","message":"Fixed archived budget accounting"}}}}`)
	bg = rec.next(t, is[agent.BackgroundTasks]).(agent.BackgroundTasks)
	if len(bg.Tasks) != 1 || bg.Tasks[0].Status != "completed" || bg.Tasks[0].Summary != "Fixed archived budget accounting" {
		t.Fatalf("completed background tasks = %+v", bg.Tasks)
	}
	waitItem := rec.next(t, is[agent.ItemCompleted]).(agent.ItemCompleted)
	if !strings.Contains(waitItem.Item.Text, "Fixed archived budget accounting") {
		t.Fatalf("wait item = %+v", waitItem.Item)
	}

	s.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"turn-1","status":"completed"}}`)
	_ = rec.next(t, is[agent.TurnEnded])

	// Next turn drops finished sub-agents from the previous turn.
	s.notify("turn/started", `{"threadId":"th-1","turn":{"id":"turn-2","status":"inProgress"}}`)
	bg = rec.next(t, is[agent.BackgroundTasks]).(agent.BackgroundTasks)
	if len(bg.Tasks) != 0 {
		t.Fatalf("expected finished sub-agents cleared on next turn, got %+v", bg.Tasks)
	}
}

func TestCodexLoadBackgroundTaskReadsSubAgentThread(t *testing.T) {
	th, s, _ := openThread(t)
	defer th.Close()

	d := driverFor(th.client)
	detailCh := make(chan agent.BackgroundTaskDetail, 1)
	errCh := make(chan error, 1)
	go func() {
		det, err := d.LoadBackgroundTask(testCtx(t), "/repo/app", "th-1", agent.BackgroundTask{
			ID:     "sub-th-9",
			Prompt: "Fix routing bug",
		})
		if err != nil {
			errCh <- err
			return
		}
		detailCh <- det
	}()

	req := s.expect("thread/read")
	params, _ := req["params"].(map[string]any)
	if params["threadId"] != "sub-th-9" || params["includeTurns"] != true {
		t.Fatalf("thread/read params = %+v", params)
	}
	s.reply(req, `{"thread":{"path":"/tmp/sub.jsonl","model":"gpt-6.2-astra","turns":[{"items":[{"type":"userMessage","id":"u1","content":[{"type":"text","text":"Fix routing bug"}]},{"type":"commandExecution","id":"c1","command":"go test ./internal/router/...","status":"completed","exitCode":0,"aggregatedOutput":"ok"},{"type":"agentMessage","id":"a1","text":"Done fixing router."}]}]}}`)

	select {
	case err := <-errCh:
		t.Fatal(err)
	case det := <-detailCh:
		if det.TaskID != "sub-th-9" || det.Model != "gpt-6.2-astra" || det.Path != "/tmp/sub.jsonl" {
			t.Fatalf("detail meta = %+v", det)
		}
		if len(det.Items) != 3 || det.Items[2].Text != "Done fixing router." {
			t.Fatalf("detail items = %+v", det.Items)
		}
	}
}

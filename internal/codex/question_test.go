package codex

import (
	"testing"

	"agent-desk/internal/agent"
)

func TestRequestUserInputAnswersAndDismiss(t *testing.T) {
	th, s, rec := openThread(t)
	defer th.Close()

	s.send(`{"id":51,"method":"item/tool/requestUserInput","params":{"threadId":"th-1","turnId":"turn-1","itemId":"item-1","isBlocking":true,"questions":[{"id":"db","header":"Storage","question":"Pick storage","isOther":true,"isSecret":false,"options":[{"label":"SQLite","description":"Local file"},{"label":"Postgres","description":"Server"}]}]}}`)

	req := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if req.Kind != agent.ApprovalQuestion || len(req.Questions) != 1 || req.Questions[0].ID != "db" || !req.Questions[0].AllowOther {
		t.Fatalf("approval = %+v", req)
	}

	if err := th.Answer(req.ID, map[string][]string{"db": {"SQLite"}}); err != nil {
		t.Fatal(err)
	}
	rec.next(t, is[agent.ApprovalResolved])

	resp := s.answer(t, "51")
	res := resp["result"].(map[string]any)
	answers := res["answers"].(map[string]any)
	dbAns := answers["db"].(map[string]any)["answers"].([]any)
	if len(dbAns) != 1 || dbAns[0] != "SQLite" {
		t.Fatalf("response = %v", resp)
	}

	// Dismissing sends an empty answers map.
	s.send(`{"id":52,"method":"item/tool/requestUserInput","params":{"threadId":"th-1","turnId":"turn-1","itemId":"item-2","isBlocking":true,"questions":[{"id":"tok","header":"Token","question":"API token?","isOther":true,"isSecret":true}]}}`)
	req2 := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if !req2.Questions[0].Secret {
		t.Fatalf("expected secret question: %+v", req2.Questions[0])
	}
	if err := th.Respond(req2.ID, agent.Deny); err != nil {
		t.Fatal(err)
	}
	resp2 := s.answer(t, "52")
	res2 := resp2["result"].(map[string]any)
	if len(res2["answers"].(map[string]any)) != 0 {
		t.Fatalf("dismissed response = %v", resp2)
	}
}

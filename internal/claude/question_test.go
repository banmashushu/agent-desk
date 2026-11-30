package claude

import (
	"testing"

	"agent-desk/internal/agent"
)

func TestAskUserQuestionSendsStructuredAnswers(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	p.send(`{"type":"control_request","request_id":"q1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Which database?","header":"DB","multiSelect":false,"options":[{"label":"Postgres","description":"Relational"},{"label":"SQLite","description":"Embedded"}]},{"question":"Which features?","header":"Features","multiSelect":true,"options":[{"label":"Auth","description":"JWT"},{"label":"Metrics","description":"Prometheus"}]}]}}}`)

	req := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if req.Kind != agent.ApprovalQuestion || len(req.Questions) != 2 {
		t.Fatalf("approval = %+v", req)
	}
	if req.Questions[0].Header != "DB" || req.Questions[0].MultiSelect || !req.Questions[0].AllowOther || len(req.Questions[0].Options) != 2 {
		t.Fatalf("q0 = %+v", req.Questions[0])
	}
	if !req.Questions[1].MultiSelect {
		t.Fatalf("q1 = %+v", req.Questions[1])
	}

	errs := make(chan error, 1)
	go func() {
		errs <- s.Answer(req.ID, map[string][]string{
			"Which database?": {"Postgres"},
			"Which features?": {"Auth", "Metrics"},
		})
	}()
	reply := p.read()["response"].(map[string]any)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	rec.next(t, is[agent.ApprovalResolved])
	body := reply["response"].(map[string]any)
	if reply["request_id"] != "q1" || body["behavior"] != "allow" {
		t.Fatalf("reply = %v", reply)
	}
	updated := body["updatedInput"].(map[string]any)
	answers := updated["answers"].(map[string]any)
	if answers["Which database?"] != "Postgres" || answers["Which features?"] != "Auth, Metrics" {
		t.Fatalf("answers = %v", answers)
	}
	if _, ok := updated["questions"]; !ok {
		t.Fatalf("original questions lost in updatedInput: %v", updated)
	}
}

func TestAskUserQuestionCanBeDismissed(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	p.send(`{"type":"control_request","request_id":"q2","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Continue?","options":[{"label":"Yes"}]}]}}}`)
	req := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	errs := make(chan error, 1)
	go func() { errs <- s.Respond(req.ID, agent.Deny) }()
	reply := p.read()["response"].(map[string]any)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	body := reply["response"].(map[string]any)
	if body["behavior"] != "deny" {
		t.Fatalf("reply = %v", reply)
	}
}

package view

import (
	"slices"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestQuestionCardSubmitsSingleAndMultiSelectAnswers(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusWaiting
	sessions[0].Approvals = []agent.Approval{{
		ID:      "q-1",
		Kind:    agent.ApprovalQuestion,
		Title:   "Which database?",
		Options: []agent.Decision{agent.Deny, agent.DenyAndStop},
		Questions: []agent.Question{
			{
				ID:         "db",
				Header:     "DB",
				Text:       "Which database?",
				AllowOther: true,
				Options: []agent.QuestionOption{
					{Label: "Postgres", Description: "Relational"},
					{Label: "SQLite", Description: "Embedded"},
				},
			},
			{
				ID:          "feat",
				Header:      "Features",
				Text:        "Which features?",
				MultiSelect: true,
				Options: []agent.QuestionOption{
					{Label: "Auth", Description: "JWT"},
					{Label: "Metrics", Description: "Prometheus"},
				},
			},
		},
	}}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)

	// Submit starts disabled until all questions are answered.
	_ = tt.Click(locales.QuestionSubmit())
	if len(core.control().answers) != 0 {
		t.Fatal("submitted before answers were chosen")
	}

	if err := tt.Click("Postgres"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Auth"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Metrics"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.QuestionSubmit()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	got := core.control().answers
	if len(got) != 1 || got[0].approvalID != "q-1" {
		t.Fatalf("answers = %+v", got)
	}
	if !slices.Equal(got[0].answers["db"], []string{"Postgres"}) {
		t.Errorf("db answer = %v", got[0].answers["db"])
	}
	if !slices.Equal(got[0].answers["feat"], []string{"Auth", "Metrics"}) {
		t.Errorf("feat answer = %v", got[0].answers["feat"])
	}
}

func TestQuestionCardDismisses(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusWaiting
	sessions[0].Approvals = []agent.Approval{{
		ID:      "q-2",
		Kind:    agent.ApprovalQuestion,
		Options: []agent.Decision{agent.Deny},
		Questions: []agent.Question{
			{ID: "x", Text: "Anything else?", AllowOther: true},
		},
	}}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)
	if err := tt.Click(locales.QuestionDismiss()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	resps := core.control().responses
	if len(resps) != 1 || resps[0].approvalID != "q-2" || resps[0].decision != agent.Deny {
		t.Fatalf("responses = %+v", resps)
	}
}

func TestQuestionCardSingleSelectAndMultiSelectAntigravityShape(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Provider = agent.Antigravity
	sessions[0].Status = agent.StatusWaiting
	sessions[0].Approvals = []agent.Approval{{
		ID:      "acp-q-1",
		Kind:    agent.ApprovalQuestion,
		Title:   "你说的「加一下版本号」是指哪种？",
		Options: []agent.Decision{agent.Deny, agent.DenyAndStop},
		Questions: []agent.Question{
			{
				ID:         "q-1",
				Text:       "你说的「加一下版本号」是指哪种？",
				AllowOther: true,
				Options: []agent.QuestionOption{
					{Label: "(Recommended) 两者都做"},
					{Label: "只递增发版版本号"},
				},
			},
		},
	}}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)

	if err := tt.Click("(Recommended) 两者都做"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("只递增发版版本号"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.QuestionSubmit()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	got := core.control().answers
	if len(got) != 1 || got[0].approvalID != "acp-q-1" || !slices.Equal(got[0].answers["q-1"], []string{"只递增发版版本号"}) {
		t.Fatalf("answers = %+v", got)
	}
}

package view

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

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

func TestAsyncQuestionCardFromCodexV2AndMarkdownChoices(t *testing.T) {
	// 1. Structured Codex v2 agentMessage.questions renders clickable options and sends reply via Send.
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Provider = agent.Codex
	sessions[0].Status = agent.StatusDone
	sessions[0].Items = []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "帮我查一下小箭头"},
		{
			ID: "a1", Kind: agent.ItemAgent, Text: "请确认一下现象：",
			Questions: []agent.Question{{
				ID:         "a1-q1",
				Text:       "小箭头还留在屏幕原来的位置吗？",
				AllowOther: true,
				Options: []agent.QuestionOption{
					{Label: "还在屏幕原位"},
					{Label: "只在 Chrome 里，随窗口移动"},
				},
			}},
		},
	}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)
	if err := tt.Click("还在屏幕原位"); err != nil {
		t.Fatalf("click structured option: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.QuestionSubmit()); err != nil {
		t.Fatalf("click submit structured async question: %v", err)
	}
	tt.Frame()
	if sent := core.sent; len(sent) != 1 || sent[0].text != "还在屏幕原位" {
		t.Fatalf("sent = %+v, want 还在屏幕原位", sent)
	}

	// 2. Plain Markdown trailing question + bullet options (Codex non-Plan reply) also renders clickable choices.
	sessions[0].Items = []agent.Item{
		{ID: "u2", Kind: agent.ItemUser, Text: "继续查"},
		{
			ID:   "a2",
			Kind: agent.ItemAgent,
			Text: "切到访达，或者把 Chrome 窗口拖到旁边时，小箭头还留在屏幕原来的位置吗？这能区分桌面浮层和 Chrome 标签页里的标记。\n\n- 还在屏幕原位\n- 只在 Chrome 里，随窗口移动\n- 没留意",
		},
	}
	core.replace(sessions)
	m.Refresh()
	tt.Frame()
	btn, ok := tt.AccessByRole(ui.RoleButton, "只在 Chrome 里，随窗口移动")
	if !ok {
		t.Fatal("expected clickable option button for markdown choice")
	}
	tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
	tt.Frame()
	if err := tt.Click(locales.QuestionSubmit()); err != nil {
		t.Fatalf("click submit markdown choice: %v", err)
	}
	tt.Frame()
	if sent := core.sent; len(sent) != 2 || sent[1].text != "只在 Chrome 里，随窗口移动" {
		t.Fatalf("sent = %+v, want 只在 Chrome 里，随窗口移动", sent)
	}

	// 3. Non-question summary lists and checklists must NOT trigger trailing choice cards.
	for _, nonChoice := range []string{
		"已完成以下改动：\n- 修改 A\n- 修改 B",
		"接下来做什么？\n- [ ] 修 A\n- [ ] 修 B",
		"## 下一步？\n- 选项一\n- 选项二",
	} {
		if qs := extractTrailingChoices("x", nonChoice); len(qs) != 0 {
			t.Fatalf("extractTrailingChoices(%q) = %+v, want nil", nonChoice, qs)
		}
	}
}

func TestAsyncQuestionCardRendersWhileCodexIsWorkingAndAcrossFollowUpCommentary(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Provider = agent.Codex
	sessions[0].Status = agent.StatusWorking
	sessions[0].Items = []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "不搭配 Atlassian Cloud 也没影响吧？"},
		{
			ID: "call-q1", Kind: agent.ItemAgent,
			Text: "不安装 Atlassian 时，你希望从哪里打开甘特图？\n- 直接预览 Markdown 里的 Mermaid 甘特图和 .mmd 文件\n- 打开本地 CSV 排期表",
			Questions: []agent.Question{{
				ID:         "call-q1-q1",
				Text:       "不安装 Atlassian 时，你希望从哪里打开甘特图？",
				AllowOther: true,
				Options: []agent.QuestionOption{
					{Label: "直接预览 Markdown 里的 Mermaid 甘特图和 .mmd 文件"},
					{Label: "打开本地 CSV 排期表"},
				},
			}},
		},
		{ID: "tool-1", Kind: agent.ItemTool, Title: "sed -n '214,245p' internal/ui/plugin_schedule.go"},
		{ID: "a-commentary", Kind: agent.ItemAgent, Text: "我先按常见的 Mermaid 甘特图做本地预览。"},
	}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)

	btn, ok := tt.AccessByRole(ui.RoleButton, "打开本地 CSV 排期表")
	if !ok {
		t.Fatal("expected clickable async question option while Codex is still working")
	}
	tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
	tt.Frame()
	if err := tt.Click(locales.QuestionSubmit()); err != nil {
		t.Fatalf("click submit mid-turn async question: %v", err)
	}
	tt.Frame()
	if sent := core.sent; len(sent) != 1 || sent[0].text != "打开本地 CSV 排期表" {
		t.Fatalf("sent = %+v, want 打开本地 CSV 排期表", sent)
	}
	if _, stillShown := tt.AccessByRole(ui.RoleButton, "打开本地 CSV 排期表"); stillShown {
		t.Fatal("expected async question card to hide immediately after submit")
	}

	// Plain Markdown trailing choices must still stay hidden while streaming/working.
	sessions[0].Items = []agent.Item{
		{ID: "u2", Kind: agent.ItemUser, Text: "问一下"},
		{ID: "a-stream", Kind: agent.ItemAgent, Text: "选哪个？\n- 方案 A\n- 方案 B"},
	}
	core.replace(sessions)
	m.Refresh()
	tt.Frame()
	if _, shown := tt.AccessByRole(ui.RoleButton, "方案 A"); shown {
		t.Fatal("plain Markdown choices must not render while StatusWorking")
	}
}

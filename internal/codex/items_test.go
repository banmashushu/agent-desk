package codex

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"agent-desk/internal/agent"
)

func item(t *testing.T, js string) (agent.Item, bool) {
	t.Helper()
	var w wireItem
	if err := json.Unmarshal([]byte(js), &w); err != nil {
		t.Fatal(err)
	}
	return w.toItem("/repo")
}

func TestToolItems(t *testing.T) {
	cases := []struct {
		js     string
		title  string
		text   string
		failed bool
	}{
		{`{"type":"mcpToolCall","id":"1","server":"gh","tool":"search","status":"completed","result":{"n":1}}`, "gh.search", `{"n":1}`, false},
		{`{"type":"mcpToolCall","id":"2","server":"gh","tool":"search","status":"failed","error":{"message":"boom"}}`, "gh.search", "boom", true},
		{`{"type":"mcpToolCall","id":"3","server":"gh","tool":"x","status":"failed","result":null}`, "gh.x", "", true},
		{`{"type":"dynamicToolCall","id":"4","tool":"lookup","status":"completed","success":false}`, "lookup", "", true},
		{`{"type":"webSearch","id":"5","query":"go 1.27"}`, "go 1.27", "", false},
		{`{"type":"commandExecution","id":"6","command":"bash -lc 'a; b'","commandActions":[{"command":"a"},{"command":"b"}],"status":"declined"}`, "a && b", "", true},
		{`{"type":"fileChange","id":"7","status":"completed","changes":[{"path":"/repo/a.go","diff":"+x"},{"path":"/elsewhere/b.go","diff":"+y\n"}]}`, "a.go, /elsewhere/b.go", "--- a.go\n+x\n--- /elsewhere/b.go\n+y\n", false},
	}
	for _, tc := range cases {
		it, ok := item(t, tc.js)
		if !ok || it.Kind != agent.ItemTool || it.Title != tc.title || it.Text != tc.text || it.Failed != tc.failed {
			t.Errorf("%s -> %+v (ok %v)", tc.js, it, ok)
		}
	}
}

func TestMessagesAndSkippedItems(t *testing.T) {
	if it, ok := item(t, `{"type":"plan","id":"p","text":"1. do it"}`); !ok || it.Kind != agent.ItemAgent || it.Text != "1. do it" {
		t.Fatalf("plan -> %+v", it)
	}
	for _, kind := range []string{"userMessage", "reasoning", "contextCompaction", "hookPrompt"} {
		if _, ok := item(t, `{"type":"`+kind+`","id":"x"}`); ok {
			t.Errorf("%s should stay out of the transcript", kind)
		}
	}
}

func TestRelPathStaysInsideTheWorkspace(t *testing.T) {
	cases := map[string]string{"/repo/x/y": "x/y", "/repo": ".", "/rep/x": "/rep/x", "rel/x": "rel/x"}
	for in, want := range cases {
		if got := relPath(in, "/repo"); got != want {
			t.Errorf("relPath(%q) = %q, want %q", in, got, want)
		}
	}
	if got := relPath("/a/b", ""); got != "/a/b" {
		t.Errorf("without a workspace = %q", got)
	}
}

func TestClipKeepsValidUTF8(t *testing.T) {
	long := strings.Repeat("界", maxToolText) // 3 bytes each
	got := clip(long)
	if len(got) > maxToolText+len("\n…") || !utf8.ValidString(got) || !strings.HasSuffix(got, "\n…") {
		t.Fatalf("clip: len %d, valid %v", len(got), utf8.ValidString(got))
	}
	if clip("short") != "short" {
		t.Fatal("short text is kept")
	}
}

func TestApprovalAnswers(t *testing.T) {
	p := approvalParams{}
	for d, want := range map[agent.Decision]string{agent.Allow: "accept", agent.AllowForSession: "acceptForSession", agent.Deny: "decline", agent.DenyAndStop: "cancel", "bogus": "cancel"} {
		got := approvalAnswer(agent.ApprovalFileChange, p, d).(map[string]string)["decision"]
		if got != want {
			t.Errorf("file change %s -> %s, want %s", d, got, want)
		}
	}
	allow := approvalAnswer(agent.ApprovalPermissions, p, agent.Allow).(map[string]any)
	if string(allow["permissions"].(json.RawMessage)) != "{}" || allow["scope"] != "turn" {
		t.Fatalf("allow without a profile = %v", allow)
	}
	if got := commandDecision(agent.DenyAndStop, []string{"accept", "decline"}); got != "cancel" {
		t.Fatalf("deny and stop always cancels: %s", got)
	}
	if got := commandDecision(agent.Deny, []string{"accept", "decline"}); got != "decline" {
		t.Fatalf("deny = %s", got)
	}
}

func TestCommandApprovalTitles(t *testing.T) {
	var p approvalParams
	js := `{"command":"curl x","networkApprovalContext":{"host":"example.com","protocol":"https"},"availableDecisions":[{"x":1}]}`
	if err := json.Unmarshal([]byte(js), &p); err != nil {
		t.Fatal(err)
	}
	a := newApproval(agent.ApprovalCommand, p, "a1", nil)
	if a.Title != "https://example.com" || len(a.Options) != 4 {
		t.Fatalf("network approval = %+v", a)
	}
}

func TestAgentMessageAsyncQuestions(t *testing.T) {
	js := `{"type":"agentMessage","id":"msg-9","text":"小箭头还在原位吗？","questions":[{"title":"小箭头还留在屏幕原来的位置吗？","options":["还在屏幕原位","只在 Chrome 里，随窗口移动","没留意"]}]}`
	it, ok := item(t, js)
	if !ok || it.Kind != agent.ItemAgent {
		t.Fatalf("item = (%+v, %v)", it, ok)
	}
	if len(it.Questions) != 1 || it.Questions[0].ID != "msg-9-q1" || !it.Questions[0].AllowOther {
		t.Fatalf("questions = %+v", it.Questions)
	}
	if got := len(it.Questions[0].Options); got != 3 || it.Questions[0].Options[0].Label != "还在屏幕原位" {
		t.Fatalf("options = %+v", it.Questions[0].Options)
	}
}

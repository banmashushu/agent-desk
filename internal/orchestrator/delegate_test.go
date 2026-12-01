package orchestrator

import (
	"errors"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func TestTheUserHandsATaskToAnotherAgent(t *testing.T) {
	o, f, tm := newOrch(t)
	res, err := o.Delegate("root", CreateRequest{Agent: "codex", Prompt: "write the parser tests"})
	if err != nil {
		t.Fatal(err)
	}
	notes := f.recorded()
	if len(notes) != 1 || notes[0].id != "root" || notes[0].notes[0].Code != agent.NoteDelegated || notes[0].notes[0].Ref != res.ID {
		t.Fatalf("the parent keeps no note of the hand-off: %+v", notes)
	}
	if f.snaps[res.ID].Permission != agent.PermissionAsk {
		t.Fatalf("a Codex child of a Claude session that asks = %q", f.snaps[res.ID].Permission)
	}
	d := f.deliveries()
	if first := d[0]; first.id != res.ID || !strings.Contains(first.text, "The user hands you") {
		t.Fatalf("the child is told the task is the user's: %+v", first)
	}
	f.finish(o, res.ID, "12 tests added", agent.StatusDone)
	tm.fire()
	d = f.deliveries()
	last := d[len(d)-1]
	if last.id != "root" || !strings.Contains(last.text, "12 tests added") ||
		!strings.Contains(last.text, `this task from this session: "write the parser tests"`) {
		t.Fatalf("the result goes back to the parent with the task it answers: %+v", last)
	}
}

func TestAHandOffKeepsTheLimits(t *testing.T) {
	o, _, _ := newOrch(t)
	if _, err := o.Delegate("root", CreateRequest{Agent: "codex", Prompt: "  "}); err == nil {
		t.Fatal("handed off an empty task")
	}
	c, _ := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "c"})
	g, _ := createID(o, c, CreateRequest{Agent: "codex", Prompt: "g"})
	if _, err := o.Delegate(g, CreateRequest{Agent: "codex", Prompt: "deeper"}); !errors.Is(err, ErrTooDeep) {
		t.Fatalf("too deep = %v", err)
	}
	if _, err := o.Delegate("root", CreateRequest{Agent: "gemini", Prompt: "x"}); err == nil {
		t.Fatal("handed to an agent that is not there")
	}
}

func TestAHandOffWakesAStoppedSession(t *testing.T) {
	o, _, _ := newOrch(t)
	o.Interrupted("root") // the user stopped it
	if _, err := o.Delegate("root", CreateRequest{Agent: "codex", Prompt: "go on"}); err != nil {
		t.Fatalf("the user's own hand-off after a stop = %v", err)
	}
}

func TestUserHandOffIncludesParentConversationContext(t *testing.T) {
	o, f, _ := newOrch(t)
	s := f.snaps["root"]
	s.Title = "Review 当前项目"
	s.Items = []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "请 review 当前项目代码"},
		{ID: "t1", Kind: agent.ItemTool, Title: "git diff", Text: "very noisy raw tool output"},
		{ID: "th1", Kind: agent.ItemThinking, Text: "internal reasoning should not leak"},
		{ID: "a1", Kind: agent.ItemAgent, Text: "发现 2 个问题：\n1. internal/store/log.go 漏存 GenTokens\n2. internal/session/usage.go 未处理单块返回"},
	}
	f.snaps["root"] = s

	res, err := o.Delegate("root", CreateRequest{Agent: "codex", Prompt: "处理一下这些问题"})
	if err != nil {
		t.Fatal(err)
	}
	d := f.deliveries()
	if len(d) != 1 || d[0].id != res.ID {
		t.Fatalf("deliveries = %+v", d)
	}
	msg := d[0].text
	if !strings.Contains(msg, "处理一下这些问题") {
		t.Fatalf("missing user prompt in %q", msg)
	}
	if !strings.Contains(msg, "internal/store/log.go 漏存 GenTokens") || !strings.Contains(msg, "请 review 当前项目代码") {
		t.Fatalf("missing parent conversation context in %q", msg)
	}
	if strings.Contains(msg, "very noisy raw tool output") || strings.Contains(msg, "internal reasoning should not leak") {
		t.Fatalf("tool/thinking noise should be omitted from parent context: %q", msg)
	}

	// Agent-to-agent CreateAgent stays self-contained without duplicating transcript.
	res2, err := o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "independent task"})
	if err != nil {
		t.Fatal(err)
	}
	d = f.deliveries()
	msg2 := d[len(d)-1].text
	if d[len(d)-1].id != res2.ID || strings.Contains(msg2, "internal/store/log.go 漏存 GenTokens") {
		t.Fatalf("agent CreateAgent should not auto-inject parent transcript: %q", msg2)
	}
}

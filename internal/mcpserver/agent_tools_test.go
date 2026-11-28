package mcpserver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agent-desk/internal/orchestrator"
)

var kid = orchestrator.AgentInfo{
	ID: "kid", Title: "tests", ParentID: "sess", Agent: "codex", Status: "waiting for the user's approval",
	Worktree: "/wt/kid", Branch: "agent-desk/tests-kid", Reporting: true, Approvals: 2,
}

func (f *fakeAgents) act(parts ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acts = append(f.acts, strings.Join(parts, " "))
	return f.err
}

func (f *fakeAgents) SendPrompt(caller, id, prompt string) error {
	return f.act("send", caller, id, prompt)
}

func (f *fakeAgents) AgentStatus(caller, id string) (orchestrator.AgentInfo, error) {
	return kid, f.act("status", caller, id)
}

func (f *fakeAgents) AgentResult(caller, id string) (orchestrator.AgentResult, error) {
	return orchestrator.AgentResult{Info: kid, Text: "<agent-reply-x>all done</agent-reply-x>"}, f.act("result", caller, id)
}

func (f *fakeAgents) ListAgents(caller string) ([]orchestrator.AgentInfo, error) {
	if err := f.act("list", caller); err != nil {
		return nil, err
	}
	if caller == "lonely" {
		return nil, nil
	}
	return []orchestrator.AgentInfo{kid, {ID: "kid2", Title: "docs", ParentID: "kid", Agent: "claude", Status: "done"}}, nil
}

func (f *fakeAgents) CancelAgent(caller, id string) (int, error) {
	return 2, f.act("cancel", caller, id)
}

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func session(t *testing.T, s *Server, id string) *mcp.ClientSession {
	t.Helper()
	access, revoke := s.Issue(id)
	t.Cleanup(revoke)
	cs, err := connect(t, access.URL, access.Token)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

func TestAgentToolsActForTheTokensSession(t *testing.T) {
	s, f := start(t)
	cs := session(t, s, "sess")
	res := callTool(t, cs, "send_agent_prompt", map[string]any{"agent_id": "kid", "prompt": "add docs"})
	if res.IsError || !strings.Contains(text(res), "do not wait") {
		t.Fatalf("send = %q", text(res))
	}
	res = callTool(t, cs, "get_agent_status", map[string]any{"agent_id": "kid"})
	out, _ := res.StructuredContent.(map[string]any)
	if out["status"] != kid.Status || out["result_pending"] != true || out["branch"] != kid.Branch ||
		!strings.Contains(text(res), `"tests"`) || !strings.Contains(text(res), "2 actions waiting") {
		t.Fatalf("status = %v / %q", out, text(res))
	}
	res = callTool(t, cs, "get_agent_result", map[string]any{"agent_id": "kid"})
	if out, _ := res.StructuredContent.(map[string]any); !strings.Contains(text(res), "all done") || out["reply"] == nil {
		t.Fatalf("result = %v", res.StructuredContent)
	}
	res = callTool(t, cs, "list_agents", map[string]any{})
	if out, _ := res.StructuredContent.(map[string]any); len(out["agents"].([]any)) != 2 || !strings.Contains(text(res), "kid2") {
		t.Fatalf("list = %v", res.StructuredContent)
	}
	res = callTool(t, cs, "cancel_agent", map[string]any{"agent_id": "kid"})
	if out, _ := res.StructuredContent.(map[string]any); out["stopped"] != float64(2) {
		t.Fatalf("cancel = %v", res.StructuredContent)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	want := []string{"send sess kid add docs", "status sess kid", "result sess kid", "list sess", "cancel sess kid"}
	if strings.Join(f.acts, "|") != strings.Join(want, "|") {
		t.Fatalf("acts = %q", f.acts)
	}
}

func TestAnEmptyListSaysSo(t *testing.T) {
	s, _ := start(t)
	res := callTool(t, session(t, s, "lonely"), "list_agents", map[string]any{})
	if res.IsError || !strings.Contains(text(res), "no agent sessions") {
		t.Fatalf("list = %q", text(res))
	}
}

func TestAgentToolErrorsAreToolErrors(t *testing.T) {
	s, f := start(t)
	f.err = orchestrator.ErrNotYours
	cs := session(t, s, "sess")
	for name, args := range map[string]map[string]any{
		"send_agent_prompt": {"agent_id": "x", "prompt": "y"},
		"get_agent_status":  {"agent_id": "x"},
		"get_agent_result":  {"agent_id": "x"},
		"list_agents":       {},
		"cancel_agent":      {"agent_id": "x"},
	} {
		if res := callTool(t, cs, name, args); !res.IsError || !strings.Contains(text(res), "no such agent session") {
			t.Errorf("%s = %q", name, text(res))
		}
	}
}

func TestAgentToolsRefuseAStoppedSession(t *testing.T) {
	s, f := start(t)
	_, revoke := s.Issue("sess")
	// A request verified just before the revocation reaches the tools after
	// it: they check again.
	srv := s.newServer("sess")
	revoke()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ct, st := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	for name, args := range map[string]map[string]any{
		"create_agent":      {"agent": "codex", "prompt": "y"},
		"send_agent_prompt": {"agent_id": "x", "prompt": "y"},
		"get_agent_status":  {"agent_id": "x"},
		"get_agent_result":  {"agent_id": "x"},
		"list_agents":       {},
		"cancel_agent":      {"agent_id": "x"},
	} {
		if res := callTool(t, cs, name, args); !res.IsError || !strings.Contains(text(res), "stopped") {
			t.Errorf("%s = %q", name, text(res))
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.acts) != 0 || len(f.calls) != 0 {
		t.Fatalf("acts = %v, calls = %v", f.acts, f.calls)
	}
}

package mcpserver

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agent-desk/internal/orchestrator"
)

type call struct {
	caller string
	req    orchestrator.CreateRequest
}

type fakeAgents struct {
	mu    sync.Mutex
	calls []call
	err   error
	// acts are the calls other than create_agent: "name caller id [prompt]".
	acts []string
}

func (f *fakeAgents) CreateAgent(caller string, req orchestrator.CreateRequest) (orchestrator.CreateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{caller, req})
	if f.err != nil {
		return orchestrator.CreateResult{}, f.err
	}
	return orchestrator.CreateResult{ID: "child-1", Worktree: "/wt/child-1", Branch: "agent-desk/t-1", SourceDirty: true}, nil
}

func start(t *testing.T) (*Server, *fakeAgents) {
	t.Helper()
	f := &fakeAgents{}
	s, err := Start(Options{Agents: f, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, f
}

// bearer adds a token to every request.
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.token != "" {
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, endpoint, token string) (*mcp.ClientSession, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	tr := &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &http.Client{Transport: bearer{token}}, MaxRetries: -1}
	cs, err := client.Connect(ctx, tr, nil)
	if err == nil {
		t.Cleanup(func() { cs.Close() })
	}
	return cs, err
}

func callCreate(t *testing.T, cs *mcp.ClientSession, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "create_agent", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestCreateAgentActsForTheTokensSession(t *testing.T) {
	s, f := start(t)
	a, revokeA := s.Issue("sess-a")
	defer revokeA()
	b, revokeB := s.Issue("sess-b")
	defer revokeB()
	if a.Name != Name || a.Token == b.Token || len(a.Token) < 40 {
		t.Fatalf("access = %+v / %+v", a, b)
	}
	if u, err := url.Parse(a.URL); err != nil || u.Hostname() != "127.0.0.1" {
		t.Fatalf("url = %s", a.URL)
	}
	csA, err := connect(t, a.URL, a.Token)
	if err != nil {
		t.Fatal(err)
	}
	tools, err := csA.ListTools(context.Background(), nil)
	if err != nil || len(tools.Tools) != 6 {
		t.Fatalf("tools = %+v, %v", tools, err)
	}
	res := callCreate(t, csA, map[string]any{"agent": "codex", "prompt": "add tests", "title": "tests"})
	if res.IsError || !strings.Contains(text(res), "child-1") {
		t.Fatalf("result = %+v", text(res))
	}
	if out, _ := res.StructuredContent.(map[string]any); out["agent_id"] != "child-1" || out["branch"] != "agent-desk/t-1" ||
		!strings.Contains(out["next"].(string), "do not wait") || !strings.Contains(out["next"].(string), "uncommitted changes are not in it") {
		t.Fatalf("structured output = %v", res.StructuredContent)
	}
	csB, err := connect(t, b.URL, b.Token)
	if err != nil {
		t.Fatal(err)
	}
	callCreate(t, csB, map[string]any{"agent": "claude", "prompt": "review"})
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 2 || f.calls[0].caller != "sess-a" || f.calls[1].caller != "sess-b" {
		t.Fatalf("calls = %+v", f.calls)
	}
	if r := f.calls[0].req; r.Agent != "codex" || r.Prompt != "add tests" || r.Title != "tests" {
		t.Fatalf("request = %+v", r)
	}
}

func TestOrchestratorErrorsAreToolErrors(t *testing.T) {
	s, f := start(t)
	f.err = orchestrator.ErrTooDeep
	access, revoke := s.Issue("sess")
	defer revoke()
	cs, err := connect(t, access.URL, access.Token)
	if err != nil {
		t.Fatal(err)
	}
	res := callCreate(t, cs, map[string]any{"agent": "codex", "prompt": "x"})
	if !res.IsError || !strings.Contains(text(res), "nest") {
		t.Fatalf("result = %+v %q", res.IsError, text(res))
	}
}

func TestOnlyALiveTokenGetsIn(t *testing.T) {
	s, _ := start(t)
	access, revoke := s.Issue("sess")
	if _, err := connect(t, access.URL, ""); err == nil {
		t.Fatal("no token should be refused")
	}
	if _, err := connect(t, access.URL, "not-a-token"); err == nil {
		t.Fatal("a wrong token should be refused")
	}
	revoke()
	revoke() // twice is fine
	if _, err := connect(t, access.URL, access.Token); err == nil {
		t.Fatal("a revoked token should be refused")
	}
}

func TestBrowsersAreRefused(t *testing.T) {
	s, _ := start(t)
	access, revoke := s.Issue("sess")
	defer revoke()
	req, _ := http.NewRequest(http.MethodPost, access.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer "+access.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestCloseStopsServing(t *testing.T) {
	s, _ := start(t)
	access, _ := s.Issue("sess")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := connect(t, access.URL, access.Token); err == nil {
		t.Fatal("a closed server should not answer")
	}
}

func TestACallAfterRevocationIsRefused(t *testing.T) {
	s, f := start(t)
	_, revoke := s.Issue("sess")
	revoke()
	// A request verified just before the revocation reaches the tool after it.
	if _, err := s.createAgent("sess", createAgentInput{Agent: "codex", Prompt: "x"}); err == nil {
		t.Fatal("a session whose agent stopped may not create agents")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 0 {
		t.Fatalf("calls = %+v", f.calls)
	}
}

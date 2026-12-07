package mcpserver

import (
	"testing"
)

func TestCreateAgentPassesProfileToOrchestrator(t *testing.T) {
	s, f := start(t)
	acc, revoke := s.Issue("sess-lead")
	defer revoke()

	cs, err := connect(t, acc.URL, acc.Token)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}

	// Call create_agent with profile and without agent (agent is optional when profile is set).
	res := callCreate(t, cs, map[string]any{
		"profile": "Code Reviewer",
		"prompt":  "Audit the diff for race conditions",
		"title":   "race audit",
	})
	if res.IsError {
		t.Fatalf("create_agent with profile failed: %s", text(res))
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(f.calls))
	}
	got := f.calls[0]
	if got.caller != "sess-lead" {
		t.Fatalf("caller = %q, want sess-lead", got.caller)
	}
	if got.req.Profile != "Code Reviewer" {
		t.Fatalf("req.Profile = %q, want Code Reviewer", got.req.Profile)
	}
	if got.req.Agent != "" {
		t.Fatalf("req.Agent = %q, want empty when omitted", got.req.Agent)
	}
	if got.req.Prompt != "Audit the diff for race conditions" {
		t.Fatalf("req.Prompt = %q", got.req.Prompt)
	}
	if got.req.Title != "race audit" {
		t.Fatalf("req.Title = %q", got.req.Title)
	}
}

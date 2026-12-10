package workflow

import (
	"context"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
)

type fakePRWorktrees struct {
	created   []gitx.CreatePRRequest
	createdAt []string
	prURL     string
}

func (f *fakePRWorktrees) Create(_ context.Context, cwd, title string) (gitx.Worktree, error) {
	return gitx.Worktree{
		Path:   "/wt/run-pr",
		Cwd:    "/wt/run-pr",
		Repo:   cwd,
		Branch: "agent-desk/wf-pr",
		Base:   "main",
	}, nil
}

func (f *fakePRWorktrees) Remove(context.Context, gitx.Worktree) error { return nil }

func (f *fakePRWorktrees) CreatePR(_ context.Context, dir string, req gitx.CreatePRRequest) (string, error) {
	f.createdAt = append(f.createdAt, dir)
	f.created = append(f.created, req)
	return f.prURL, nil
}

func TestWorkflowNodeModelEffortProfileUsageAndCreatePR(t *testing.T) {
	runner := newFakeAgentRunner(func(sessionID, prompt string) (string, agent.Status) {
		return "reviewed cleanly", agent.StatusDone
	})
	wt := &fakePRWorktrees{prURL: "https://github.com/acme/shop/pull/77"}

	eng := NewEngine(EngineOptions{
		Agents:    runner,
		Worktrees: wt,
		ProfileLookup: func(nameOrID string) (config.AgentProfile, bool) {
			if nameOrID == "security-auditor" {
				return config.AgentProfile{
					ID:           "security-auditor",
					Name:         "Security Auditor",
					Provider:     agent.Codex,
					Model:        "o3-mini",
					Permission:   agent.PermissionPlan,
					Instructions: "Check OWASP Top 10 and auth boundaries.",
				}, true
			}
			return config.AgentProfile{}, false
		},
	})
	defer eng.Close()

	// Wrap Send to attach token usage & cost to the session snapshot before completion.
	graph := config.WorkflowGraph{
		ID:       "wf-sec",
		Name:     "Security Review",
		Worktree: true,
		Nodes: []config.WorkflowNode{
			{
				ID:      "audit",
				Kind:    config.NodeAgent,
				Title:   "Audit",
				Profile: "security-auditor",
				Model:   "gpt-5-codex", // overrides profile default model
				Effort:  "high",
				Prompt:  "Review: {{task}}",
			},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rec, err := eng.Start(ctx, RunRequest{
		Graph: graph,
		Task:  "Payment webhook handler",
		Cwd:   "/src/shop",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	done, err := eng.Wait(ctx, rec.ID)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if done.Status != RunDone {
		t.Fatalf("run status = %q, err=%q", done.Status, done.Error)
	}

	runner.mu.Lock()
	reqs := append([]string(nil), runner.prompts...)
	type reqSummary struct {
		Provider   agent.Provider
		Model      string
		Effort     string
		Permission agent.Permission
	}
	var newReqs []reqSummary
	for _, r := range runner.requests {
		newReqs = append(newReqs, reqSummary{r.Provider, r.Model, r.Effort, r.Permission})
	}
	runner.mu.Unlock()

	if len(newReqs) != 1 {
		t.Fatalf("expected 1 agent session request, got %d", len(newReqs))
	}
	gotReq := newReqs[0]
	if gotReq.Provider != agent.Codex {
		t.Errorf("provider = %q, want codex from profile", gotReq.Provider)
	}
	if gotReq.Model != "gpt-5-codex" {
		t.Errorf("model = %q, want node override gpt-5-codex", gotReq.Model)
	}
	if gotReq.Effort != "high" {
		t.Errorf("effort = %q, want high", gotReq.Effort)
	}
	if gotReq.Permission != agent.PermissionPlan {
		t.Errorf("permission = %q, want plan from profile", gotReq.Permission)
	}
	if len(reqs) != 1 || !strings.Contains(reqs[0], "[Agent Profile: Security Auditor]") || !strings.Contains(reqs[0], "Check OWASP Top 10") {
		t.Fatalf("prompt missing profile instructions: %q", reqs)
	}

	// CreateRunPR persists PRURL on the run record.
	url, err := eng.CreateRunPR(ctx, done.ID, gitx.CreatePRRequest{Body: "Automated review"})
	if err != nil {
		t.Fatalf("CreateRunPR: %v", err)
	}
	if url != wt.prURL {
		t.Fatalf("CreateRunPR url = %q, want %q", url, wt.prURL)
	}
	if len(wt.createdAt) != 1 || wt.createdAt[0] != "/wt/run-pr" {
		t.Fatalf("CreatePR dir = %v, want [/wt/run-pr]", wt.createdAt)
	}
	updated, ok := eng.Get(done.ID)
	if !ok || updated.PRURL != wt.prURL {
		t.Fatalf("persisted PRURL = %q (ok=%v), want %q", updated.PRURL, ok, wt.prURL)
	}

	// TotalUsage aggregates usage & cost across all nodes.
	aggRun := RunRecord{
		Nodes: map[string]*NodeState{
			"n1": {Usage: agent.Usage{Input: 1000, Output: 400, Cached: 200}, CostUSD: 0.015},
			"n2": {Usage: agent.Usage{Input: 500, Output: 250, Cached: 100}, CostUSD: 0.025},
		},
	}
	totU, totCost := aggRun.TotalUsage()
	if totU.Input != 1500 || totU.Output != 650 || totU.Cached != 300 {
		t.Fatalf("TotalUsage = %+v", totU)
	}
	if totCost < 0.039 || totCost > 0.041 {
		t.Fatalf("TotalCost = %f, want 0.04", totCost)
	}
}

package workflow

import (
	"context"
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/quota"
	"agent-desk/internal/router"
)

type rateLimitRunner struct {
	*fakeAgentRunner
	failProvider agent.Provider
}

func (r *rateLimitRunner) Send(sessionID, text string) error {
	r.mu.Lock()
	s := r.sessions[sessionID]
	prov := agent.Provider("")
	if s != nil {
		prov = s.Provider
	}
	r.mu.Unlock()
	if prov == r.failProvider {
		return errors.New("HTTP 429 Too Many Requests: rate_limit_exceeded")
	}
	return r.fakeAgentRunner.Send(sessionID, text)
}

func TestWorkflowEngineQuotaRoutingAndRateLimitFallbackRetry(t *testing.T) {
	base := newFakeAgentRunner(func(sessionID, prompt string) (string, agent.Status) {
		return "completed cleanly", agent.StatusDone
	})
	runner := &rateLimitRunner{fakeAgentRunner: base, failProvider: agent.Claude}

	quotas := []quota.Snapshot{
		{Provider: agent.Claude, Configured: true, Available: true, Windows: []quota.Window{{Kind: quota.FiveHour, UsedPercent: 30}}},
		{Provider: agent.Codex, Configured: true, Available: true, Windows: []quota.Window{{Kind: quota.FiveHour, UsedPercent: 20}}},
	}
	eng := NewEngine(EngineOptions{
		Agents: runner,
		Route: func(preferred agent.Provider, background bool, exclude []agent.Provider) (router.Decision, error) {
			return router.Select(router.Request{
				Preferred:     preferred,
				AllowFallback: true,
				Background:    background,
				Exclude:       exclude,
				Available:     runner.Providers(),
				Quotas:        quotas,
				Settings:      config.DefaultRoutingSettings(),
			})
		},
	})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "wf-fallback",
		Name: "Fallback Test",
		Nodes: []config.WorkflowNode{
			{ID: "n1", Kind: config.NodeAgent, Title: "Implement", Provider: string(agent.Claude), Prompt: "Do {{task}}"},
		},
	}

	rec, err := eng.Start(context.Background(), RunRequest{
		Graph: graph,
		Task:  "feature x",
		Cwd:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, ok := eng.Get(rec.ID)
		if ok && cur.Status == RunDone {
			if len(base.requests) != 2 || base.requests[0].Provider != agent.Claude || base.requests[1].Provider != agent.Codex {
				t.Fatalf("requests = %+v, want Claude then Codex fallback", base.requests)
			}
			return
		}
		if ok && cur.Status == RunFailed {
			t.Fatalf("run failed unexpectedly: %+v", cur)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for workflow fallback completion")
}

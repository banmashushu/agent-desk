package orchestrator

import (
	"errors"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/quota"
	"agent-desk/internal/router"
)

func TestCreateAgentSupportsAutoRoutingFallbackAndTreeBudgetGuardrail(t *testing.T) {
	s := newFake()
	s.providers = []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity}

	quotas := []quota.Snapshot{
		{Provider: agent.Claude, Configured: true, Available: true, Windows: []quota.Window{{Kind: quota.FiveHour, UsedPercent: 98}}},
		{Provider: agent.Codex, Configured: true, Available: true, Windows: []quota.Window{{Kind: quota.FiveHour, UsedPercent: 15}}},
		{Provider: agent.Antigravity, Configured: true, Available: true, Windows: []quota.Window{{Kind: quota.FiveHour, UsedPercent: 50}}},
	}
	maxCost := 0.0
	o := New(Options{
		Sessions: s,
		Route: func(preferred agent.Provider, allowFallback bool) (router.Decision, error) {
			return router.Select(router.Request{
				Preferred:     preferred,
				AllowFallback: allowFallback,
				Available:     s.Providers(),
				Quotas:        quotas,
				Settings:      config.DefaultRoutingSettings(),
			})
		},
		TreeMaxCostUSD: func() float64 { return maxCost },
	})

	// 1. Agent-initiated create_agent requesting exhausted Claude auto-falls back to Codex.
	res, err := o.CreateAgent("root", CreateRequest{Agent: "claude", Prompt: "run tests"})
	if err != nil {
		t.Fatalf("CreateAgent fallback: %v", err)
	}
	if res.Provider != agent.Codex || res.RoutedFrom != agent.Claude {
		t.Fatalf("res = %+v, want Codex routed from Claude", res)
	}

	// 2. Explicit user Delegate for Claude respects explicit user choice (no forced switch).
	resUser, err := o.Delegate("root", CreateRequest{Agent: "claude", Prompt: "explicit claude"})
	if err != nil {
		t.Fatalf("Delegate explicit: %v", err)
	}
	if resUser.Provider != agent.Claude || resUser.RoutedFrom != "" {
		t.Fatalf("user explicit res = %+v, want Claude without fallback", resUser)
	}

	// 3. User Delegate with "auto" picks best-headroom Codex.
	resAuto, err := o.Delegate("root", CreateRequest{Agent: "auto", Prompt: "pick best"})
	if err != nil {
		t.Fatalf("Delegate auto: %v", err)
	}
	if resAuto.Provider != agent.Codex {
		t.Fatalf("auto res = %+v, want Codex", resAuto)
	}

	// 4. Tree USD guardrail blocks creating new children once tree spend >= TreeMaxCostUSD.
	s.mu.Lock()
	rootSnap := s.snaps["root"]
	rootSnap.Usage = agent.Usage{Input: 1_000_000, Output: 100_000} // ~$4.50 on Claude
	s.snaps["root"] = rootSnap
	s.mu.Unlock()
	maxCost = 4.00
	_, err = o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "over budget"})
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded, got %v", err)
	}
}

func TestSendPromptChecksSpendAcrossTheCallersTree(t *testing.T) {
	s := newFake()
	s.snaps["parent"] = agent.Snapshot{ID: "parent", ParentID: "root", Provider: agent.Codex}
	s.snaps["leaf"] = agent.Snapshot{ID: "leaf", ParentID: "parent", Provider: agent.Codex}
	s.snaps["sibling"] = agent.Snapshot{
		ID: "sibling", ParentID: "root", Provider: agent.Claude,
		Usage: agent.Usage{Input: 1_000_000}, // $3 on the sibling
	}
	s.snaps["other"] = agent.Snapshot{ID: "other", Provider: agent.Claude}
	s.snaps["other-child"] = agent.Snapshot{ID: "other-child", ParentID: "other", Provider: agent.Codex}
	capUSD := 3.0
	o := New(Options{Sessions: s, After: (&timers{}).after, TreeMaxCostUSD: func() float64 { return capUSD }})

	if err := o.SendPrompt("parent", "leaf", "review the next change"); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("follow-up at the tree cap = %v, want ErrBudgetExceeded", err)
	}
	if s.snaps["leaf"].Reporting || len(s.deliveries()) != 0 {
		t.Fatal("the rejected follow-up assigned work to the child")
	}
	if err := o.SendPrompt("other", "other-child", "continue"); err != nil {
		t.Fatalf("follow-up in a separate tree: %v", err)
	}
	capUSD = 0
	if err := o.SendPrompt("parent", "leaf", "continue"); err != nil {
		t.Fatalf("follow-up with the cap disabled: %v", err)
	}
}

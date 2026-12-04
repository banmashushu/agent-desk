package workflow

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/internal/quota"
	"agent-desk/internal/router"
)

// queuedWorkflowRunner accepts the prompt immediately. Tests deliver the
// eventual provider result separately, as session.Manager does.
type queuedWorkflowRunner struct {
	*fakeAgentRunner
	history []agent.Item
}

func (r *queuedWorkflowRunner) NewSession(req app.NewSessionRequest) (string, error) {
	id, err := r.fakeAgentRunner.NewSession(req)
	r.mu.Lock()
	r.sessions[id].Items = slices.Clone(r.history)
	r.mu.Unlock()
	return id, err
}

func (r *queuedWorkflowRunner) Send(id, prompt string) error {
	r.mu.Lock()
	r.prompts = append(r.prompts, prompt)
	s := r.sessions[id]
	s.Status = agent.StatusWorking
	s.Items = append(s.Items, agent.Item{Kind: agent.ItemUser, Text: prompt})
	r.mu.Unlock()
	r.notify()
	return nil
}

func (r *queuedWorkflowRunner) finish(id string, status agent.Status, items ...agent.Item) {
	r.mu.Lock()
	r.sessions[id].Items = append(r.sessions[id].Items, items...)
	r.sessions[id].Status = status
	r.mu.Unlock()
	r.notify()
}

func TestEngineHandlesQueuedProviderFailuresOncePerTurn(t *testing.T) {
	quotaError := agent.Item{Kind: agent.ItemNote, Code: agent.NoteAgentError, Text: "HTTP 429: too many requests"}
	ordinary := agent.Item{Kind: agent.ItemNote, Code: agent.NoteAgentError, Text: "model not found"}
	tool := agent.Item{Kind: agent.ItemTool, Text: "sample 429 in command output"}
	for _, tc := range []struct {
		name                  string
		history, failed       []agent.Item
		disabled, secondFails bool
		wantRetry             bool
	}{
		{name: "accepted then rate limited", failed: []agent.Item{quotaError}, wantRetry: true},
		{name: "fallback also rate limited", failed: []agent.Item{quotaError}, wantRetry: true, secondFails: true},
		{name: "fallback disabled", failed: []agent.Item{quotaError}, disabled: true},
		{name: "ordinary failure", failed: []agent.Item{ordinary}},
		{name: "old error before this turn", history: []agent.Item{quotaError}, failed: []agent.Item{ordinary}},
		{name: "tool output mentions quota", failed: []agent.Item{tool, ordinary}},
		{name: "tool already ran", failed: []agent.Item{tool, quotaError}},
		{name: "assistant already produced a result", failed: []agent.Item{{Kind: agent.ItemAgent, Text: "Edited the file"}, quotaError}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &queuedWorkflowRunner{fakeAgentRunner: newFakeAgentRunner(nil), history: tc.history}
				cfg := config.DefaultRoutingSettings()
				cfg.AutoFallback = !tc.disabled
				eng := NewEngine(EngineOptions{
					Agents: r,
					DefaultPermission: func(p agent.Provider) agent.Permission {
						if p == agent.Claude {
							return agent.PermissionPlan
						}
						return agent.PermissionAsk
					},
					Route: func(p agent.Provider, bg bool, excluded []agent.Provider) (router.Decision, error) {
						if len(excluded) > 0 && (p != agent.Claude || !slices.Equal(excluded, []agent.Provider{agent.Claude})) {
							t.Errorf("fallback uses preferred %q and excludes %v", p, excluded)
						}
						return router.Select(router.Request{
							Preferred: p, AllowFallback: true, Background: bg, Exclude: excluded,
							Available: []agent.Provider{agent.Claude, agent.Codex}, Settings: cfg,
						})
					},
				})
				defer eng.Close()
				graph := config.WorkflowGraph{Name: "Queued", Nodes: []config.WorkflowNode{
					{ID: "a", Kind: config.NodeAgent, Provider: "auto", Prompt: "Inspect {{task}}", Worktree: true},
				}}
				rec, err := eng.Start(context.Background(), RunRequest{Graph: graph, Cwd: "/synthetic", Task: "file"})
				if err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				r.finish("s-a", agent.StatusFailed, tc.failed...)
				r.notify()
				synctest.Wait()
				want := RunFailed
				if tc.wantRetry {
					if len(r.requests) != 2 || r.requests[1].Provider != agent.Codex || r.requests[1].Permission != agent.PermissionAsk {
						t.Fatalf("fallback requests = %+v", r.requests)
					}
					if !slices.Equal(r.prompts, []string{"Inspect file", "Inspect file"}) {
						t.Fatalf("sent prompts = %v", r.prompts)
					}
					if tc.secondFails {
						r.finish("s-b", agent.StatusFailed, quotaError)
					} else {
						r.finish("s-b", agent.StatusDone, agent.Item{Kind: agent.ItemAgent, Text: "checked"})
						want = RunDone
					}
				} else if len(r.requests) != 1 || len(r.prompts) != 1 {
					t.Fatalf("retried a non-replayable turn: requests=%+v prompts=%v", r.requests, r.prompts)
				}
				synctest.Wait()
				final, _ := eng.Get(rec.ID)
				if tc.wantRetry && (final.Nodes["a"].SessionID != "s-b" || final.Nodes["a"].WorktreeDir != r.sessions["s-b"].Cwd) {
					t.Fatalf("node does not reference the fallback session and its worktree: %+v", final.Nodes["a"])
				}
				if final.Status != want || final.Nodes["a"].Attempts != 1 || len(r.requests) > 2 || r.requests[0].Permission != agent.PermissionPlan {
					t.Fatalf("result=%+v requests=%+v", final, r.requests)
				}
			})
		})
	}
}

func TestStopDuringQuotaRouteNeverSendsTheFallback(t *testing.T) {
	for _, queued := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			base := newFakeAgentRunner(nil)
			queue := &queuedWorkflowRunner{fakeAgentRunner: base}
			var runner AgentRunner = &rateLimitRunner{fakeAgentRunner: base, failProvider: agent.Claude}
			if queued {
				runner = queue
			}
			entered, release := make(chan struct{}), make(chan struct{})
			eng := NewEngine(EngineOptions{Agents: runner, Route: func(p agent.Provider, _ bool, exclude []agent.Provider) (router.Decision, error) {
				if len(exclude) > 0 {
					close(entered)
					<-release
					return router.Decision{Provider: agent.Codex}, nil
				}
				return router.Decision{Provider: p}, nil
			}})
			defer eng.Close()
			graph := config.WorkflowGraph{Name: "stop", Nodes: []config.WorkflowNode{{ID: "a", Kind: config.NodeAgent, Provider: "claude"}}}
			rec, err := eng.Start(context.Background(), RunRequest{Cwd: "/synthetic", Task: "inspect", Graph: graph})
			if err != nil {
				t.Fatal(err)
			}
			if queued {
				synctest.Wait()
				queue.finish("s-a", agent.StatusFailed, agent.Item{Kind: agent.ItemNote, Code: agent.NoteAgentError, Text: "rate limit exceeded"})
			}
			<-entered
			eng.Stop(rec.ID)
			close(release)
			synctest.Wait()
			final, _ := eng.Get(rec.ID)
			if final.Status != RunStopped || len(base.requests) != 1 {
				t.Fatalf("queued=%v result=%+v requests=%+v", queued, final, base.requests)
			}
		})
	}
}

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

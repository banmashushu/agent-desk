package workflow

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/internal/jsonrpc"
	"agent-desk/internal/router"
	"agent-desk/internal/session"
	"agent-desk/internal/store"
)

type quotaFixtureDriver struct {
	startErr error
	sendErr  error
	didWork  bool
}

func (d quotaFixtureDriver) Start(_ context.Context, opts agent.StartOptions) (agent.Session, error) {
	if d.startErr != nil {
		return nil, d.startErr
	}
	return quotaFixtureSession{driver: d, emit: opts.OnEvent}, nil
}

func (d quotaFixtureDriver) Resume(ctx context.Context, _ string, opts agent.StartOptions) (agent.Session, error) {
	return d.Start(ctx, opts)
}

type quotaFixtureSession struct {
	driver quotaFixtureDriver
	emit   func(agent.Event)
}

func (s quotaFixtureSession) Send(context.Context, string) error {
	if s.driver.didWork {
		s.emit(agent.ItemCompleted{Item: agent.Item{ID: "tool", Kind: agent.ItemTool, Text: "sample 429 in a tool result"}})
	}
	if s.driver.sendErr != nil {
		return s.driver.sendErr
	}
	s.emit(agent.TurnStarted{TurnID: "turn"})
	s.emit(agent.ItemCompleted{Item: agent.Item{ID: "reply", Kind: agent.ItemAgent, Text: "done"}})
	s.emit(agent.TurnEnded{Status: agent.StatusDone})
	return nil
}

func (quotaFixtureSession) Interrupt(context.Context) error      { return nil }
func (quotaFixtureSession) Respond(string, agent.Decision) error { return nil }
func (quotaFixtureSession) Close() error                         { return nil }

type observedWorkflowQueue struct {
	*app.Desk
	accepted chan error
}

func (q observedWorkflowQueue) Send(id, prompt string) error {
	err := q.Desk.Send(id, prompt)
	q.accepted <- err
	return err
}

func TestWorkflowHandlesDriverQuotaFailureAfterManagerAcceptedSend(t *testing.T) {
	const private = "fixture-private-prompt-or-token"
	rpcQuota := fmt.Errorf("codex: turn/start: %w", &jsonrpc.Error{Code: 429, Message: private})
	for _, tc := range []struct {
		name                   string
		first, second          quotaFixtureDriver
		disabled, retry, quota bool
	}{
		{name: "start quota", first: quotaFixtureDriver{startErr: rpcQuota}, retry: true, quota: true},
		{name: "send quota", first: quotaFixtureDriver{sendErr: fmt.Errorf("HTTP 429 Too Many Requests: %s", private)}, retry: true, quota: true},
		{name: "fallback quota", first: quotaFixtureDriver{sendErr: rpcQuota}, second: quotaFixtureDriver{sendErr: rpcQuota}, retry: true, quota: true},
		{name: "disabled", first: quotaFixtureDriver{sendErr: rpcQuota}, disabled: true, quota: true},
		{name: "performed a tool action", first: quotaFixtureDriver{didWork: true, sendErr: rpcQuota}, quota: true},
		{name: "unrelated request number", first: quotaFixtureDriver{sendErr: errors.New("transport failure for request 429")}},
		{name: "permission denied", first: quotaFixtureDriver{sendErr: &jsonrpc.Error{Code: 403, Message: "permission denied for rate limit configuration"}}},
		{name: "unsupported mode", first: quotaFixtureDriver{startErr: fmt.Errorf("rate_limit_exceeded: %w", agent.ErrPermissionUnsupported)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, err := store.OpenSessions(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			mgr := session.NewManager(session.Options{
				Store:   st,
				Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
				Drivers: map[agent.Provider]agent.Driver{agent.Codex: tc.first, agent.Claude: tc.second},
			})
			t.Cleanup(mgr.Close)
			q := observedWorkflowQueue{Desk: app.NewDesk(mgr, nil), accepted: make(chan error, 4)}
			eng := NewEngine(EngineOptions{Agents: q, Route: func(_ agent.Provider, _ bool, excluded []agent.Provider) (router.Decision, error) {
				if len(excluded) == 0 {
					return router.Decision{Provider: agent.Codex}, nil
				}
				if tc.disabled || len(excluded) != 1 || excluded[0] != agent.Codex {
					return router.Decision{}, router.ErrNoAvailableProvider
				}
				return router.Decision{Provider: agent.Claude}, nil
			}})
			t.Cleanup(eng.Close)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			graph := config.WorkflowGraph{Name: "quota fixture", Nodes: []config.WorkflowNode{{ID: "step", Kind: config.NodeAgent, Provider: "auto"}}}
			rec, err := eng.Start(ctx, RunRequest{Graph: graph, Cwd: t.TempDir(), Task: "inspect fixture"})
			if err != nil {
				t.Fatal(err)
			}
			final, err := eng.Wait(ctx, rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantCalls, wantStatus := 1, RunFailed
			if tc.retry {
				wantCalls = 2
				if tc.second.sendErr == nil {
					wantStatus = RunDone
				}
			}
			// Completed runs asynchronously auto-archive internal worker sessions,
			// so count all sessions recorded in the store rather than racing with
			// live mgr.Sessions().
			metas := st.List()
			if len(q.accepted) != wantCalls || len(metas) != wantCalls || final.Status != wantStatus {
				t.Fatalf("manager accepted %d sends; sessions=%d status=%v; want %d and %v", len(q.accepted), len(metas), final.Status, wantCalls, wantStatus)
			}
			for range wantCalls {
				if err := <-q.accepted; err != nil {
					t.Fatalf("manager rejected the enqueue: %v", err)
				}
			}
			if strings.Contains(final.Nodes["step"].ErrText, private) {
				t.Fatal("raw provider error reached workflow history")
			}
			liveByID := make(map[string]agent.Snapshot)
			for _, s := range mgr.Sessions() {
				liveByID[s.ID] = s
			}
			for _, meta := range metas {
				if meta.Provider != agent.Codex {
					continue
				}
				var items []agent.Item
				if live, ok := liveByID[meta.ID]; ok {
					items = live.Items
				} else {
					var readErr error
					items, _, readErr = st.Items(meta.ID)
					if readErr != nil {
						t.Fatalf("st.Items(%s): %v", meta.ID, readErr)
					}
				}
				var classified bool
				for _, item := range items {
					if strings.Contains(item.Text, private) {
						t.Fatal("raw provider error reached the session transcript")
					}
					classified = classified || (item.Local && item.Code == agent.NoteSendRateLimited)
				}
				if classified != tc.quota {
					t.Fatalf("classified quota = %v, want %v; transcript: %+v", classified, tc.quota, items)
				}
			}
		})
	}
}

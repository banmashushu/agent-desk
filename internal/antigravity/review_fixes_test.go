package antigravity

import (
	"context"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// startWithModeAnswer starts a session asking for perm, and has the mock
// server refuse the mode switch when refuse is set.
func startWithModeAnswer(t *testing.T, perm agent.Permission, refuse bool) error {
	t.Helper()
	c, srv := newMockPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	initDone := make(chan error, 1)
	go func() { initDone <- c.Initialize(ctx, "0.1.0") }()
	srv.reply(srv.read(), map[string]any{"protocolVersion": 1})
	if err := <-initDone; err != nil {
		t.Fatal(err)
	}
	drv := NewDriver(func(context.Context) (*Client, error) { return c, nil })
	done := make(chan error, 1)
	go func() {
		_, err := drv.Start(ctx, agent.StartOptions{Cwd: "/repo", Permission: perm, OnEvent: func(agent.Event) {}})
		done <- err
	}()
	srv.reply(srv.read(), map[string]any{"sessionId": "acp-1"})
	req := srv.read()
	if req["method"] != "session/set_mode" {
		t.Fatalf("method = %v", req["method"])
	}
	if refuse {
		srv.send(map[string]any{"jsonrpc": "2.0", "id": req["id"], "error": map[string]any{"code": -32601, "message": "no such mode"}})
	} else {
		srv.reply(req, map[string]any{})
	}
	go func() { // whatever the client says next, as it closes
		for srv.r.Scan() {
		}
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the start never ended")
		return nil
	}
}

// TestAPlanModeTheServerRefusesStopsTheStart keeps an agent the user put
// in Plan from running, freer, when the server will not switch to it.
func TestAPlanModeTheServerRefusesStopsTheStart(t *testing.T) {
	if err := startWithModeAnswer(t, agent.PermissionPlan, true); err == nil {
		t.Fatal("a session started outside the Plan mode it asked for")
	}
	if err := startWithModeAnswer(t, agent.PermissionPlan, false); err != nil {
		t.Fatalf("plan taken: %v", err)
	}
	// A looser mode refused leaves the stricter default: safe to go on.
	if err := startWithModeAnswer(t, agent.PermissionEdit, true); err != nil {
		t.Fatalf("an edit mode refused stopped the start: %v", err)
	}
}

// TestTurnIDsDifferFromRunToRun gives a turn an ID no earlier run of
// agent-desk gave, so a reply after a restart is not taken for an old one.
func TestTurnIDsDifferFromRunToRun(t *testing.T) {
	id := nextTurnID()
	if !strings.Contains(id, acpRunID) || len(acpRunID) < 8 {
		t.Fatalf("turn %q, run %q", id, acpRunID)
	}
	if nextTurnID() == id {
		t.Fatal("two turns share an ID")
	}
}

// resumeWithModeRefused resumes a session asking for perm, the server
// telling its mode as current ("" for not at all) and refusing the switch.
func resumeWithModeRefused(t *testing.T, perm agent.Permission, current string) error {
	t.Helper()
	c, srv := newMockPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	initDone := make(chan error, 1)
	go func() { initDone <- c.Initialize(ctx, "0.1.0") }()
	srv.reply(srv.read(), map[string]any{"protocolVersion": 1})
	if err := <-initDone; err != nil {
		t.Fatal(err)
	}
	drv := NewDriver(func(context.Context) (*Client, error) { return c, nil })
	done := make(chan error, 1)
	go func() {
		_, err := drv.Resume(ctx, "acp-old", agent.StartOptions{Cwd: "/repo", Permission: perm, OnEvent: func(agent.Event) {}})
		done <- err
	}()
	req := srv.read()
	if req["method"] != "session/resume" {
		t.Fatalf("method = %v", req["method"])
	}
	res := map[string]any{"sessionId": "acp-old"}
	if current != "" {
		res["modes"] = map[string]any{"currentModeId": current}
	}
	srv.reply(req, res)
	if req = srv.read(); req["method"] != "session/set_mode" {
		t.Fatalf("method = %v", req["method"])
	}
	srv.send(map[string]any{"jsonrpc": "2.0", "id": req["id"], "error": map[string]any{"code": -32601, "message": "no"}})
	go func() {
		for srv.r.Scan() {
		}
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the resume never ended")
		return nil
	}
}

// TestAResumedSessionInAnUnknownModeDoesNotRun keeps a resumed session,
// which may have been left in a freer mode, from running when the server
// will not switch to the one chosen.
func TestAResumedSessionInAnUnknownModeDoesNotRun(t *testing.T) {
	if err := resumeWithModeRefused(t, agent.PermissionAsk, ""); err == nil {
		t.Fatal("a resumed session ran in a mode no one knows")
	}
	if err := resumeWithModeRefused(t, agent.PermissionAsk, "auto"); err == nil {
		t.Fatal("a resumed session ran freer than chosen")
	}
	if err := resumeWithModeRefused(t, agent.PermissionEdit, "plan"); err != nil {
		t.Fatalf("a session stricter than chosen did not run: %v", err)
	}
}

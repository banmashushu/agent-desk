package claude

import (
	"slices"
	"testing"

	"agent-desk/internal/agent"
)

func TestSetPermissionSwitchesTheRunningSession(t *testing.T) {
	s, p, _, _ := openPeerSession(t)
	errs := make(chan error, 1)
	go func() { errs <- s.SetPermission(ctxT(t), agent.PermissionEdit) }()
	req := p.read()
	body := req["request"].(map[string]any)
	if body["subtype"] != "set_permission_mode" || body["mode"] != "acceptEdits" {
		t.Fatalf("request = %v", req)
	}
	p.send(`{"type":"control_response","response":{"subtype":"success","request_id":"` + req["request_id"].(string) + `","response":{}}}`)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	go func() { errs <- s.SetPermission(ctxT(t), agent.PermissionPlan) }()
	req = p.read()
	p.send(`{"type":"control_response","response":{"subtype":"error","request_id":"` + req["request_id"].(string) + `","error":"set_permission_mode: invalid_mode"}}`)
	if err := <-errs; err == nil {
		t.Fatal("a refused switch reported success")
	}
}

func TestOnlyCarefulModesAreEverAskedFor(t *testing.T) {
	for _, p := range []agent.Permission{"", agent.PermissionPlan, agent.PermissionAsk, agent.PermissionEdit, agent.PermissionAuto, "bypassPermissions", "dontAsk"} {
		mode := permissionMode(p)
		if !slices.Contains([]string{"manual", "acceptEdits", "plan", "auto"}, mode) {
			t.Errorf("%q asks for %q", p, mode)
		}
	}
	if permissionMode("bypassPermissions") != "manual" || permissionMode(agent.PermissionAuto) != "auto" {
		t.Fatal("a mode was mapped wrongly")
	}
	if got := modeArgs(agent.PermissionPlan); !slices.Equal(got, []string{"--permission-mode", "plan"}) {
		t.Fatalf("args = %v", got)
	}
}

func TestStartTakesThePermission(t *testing.T) {
	d, f := testDriver(t, "initialize.jsonl")
	sess, err := d.Start(ctxT(t), agent.StartOptions{Cwd: "/repo", Permission: agent.PermissionEdit})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	args := f.specs[0].Args
	i := slices.Index(args, "--permission-mode")
	if i < 0 || args[i+1] != "acceptEdits" || slices.Index(args[i+1:], "--permission-mode") >= 0 {
		t.Fatalf("args = %v", args)
	}
}

func TestTheModeClaudeReportsIsFollowed(t *testing.T) {
	cases := map[string]struct {
		p       agent.Permission
		allowed bool
	}{
		"plan": {agent.PermissionPlan, true}, "acceptEdits": {agent.PermissionEdit, true},
		"default": {agent.PermissionAsk, true}, "manual": {agent.PermissionAsk, true},
		"auto": {agent.PermissionAuto, true}, "bypassPermissions": {"", false}, "dontAsk": {"", false},
	}
	for mode, want := range cases {
		if p, ok := permissionOf(mode); p != want.p || ok != want.allowed {
			t.Errorf("permissionOf(%q) = %q, %v", mode, p, ok)
		}
	}
	s, p, rec, _ := openPeerSession(t)
	_ = s
	p.send(`{"type":"system","subtype":"status","status":null,"permissionMode":"acceptEdits"}`)
	if got := rec.next(t, is[agent.PermissionChanged]).(agent.PermissionChanged); got.Permission != agent.PermissionEdit || !got.Allowed {
		t.Fatalf("event = %+v", got)
	}
	p.send(`{"type":"system","subtype":"status","status":null,"permissionMode":"bypassPermissions"}`)
	if got := rec.next(t, is[agent.PermissionChanged]).(agent.PermissionChanged); got.Allowed {
		t.Fatalf("a forbidden mode passed as allowed: %+v", got)
	}
}

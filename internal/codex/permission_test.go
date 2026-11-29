package codex

import (
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestAChangedPermissionGoesWithTheNextTurns(t *testing.T) {
	th, s, _ := openThread(t)
	go func() { _ = th.Send(testCtx(t), "first") }()
	p := s.expect("turn/start")["params"].(map[string]any)
	if _, ok := p["approvalPolicy"]; ok {
		t.Fatalf("an unchanged permission is asked for: %v", p)
	}
	cases := []struct {
		perm     agent.Permission
		approval string
		sandbox  string
	}{
		{agent.PermissionAsk, "untrusted", "workspaceWrite"},
		{agent.PermissionPlan, "untrusted", "workspaceWrite"},
		{agent.PermissionEdit, "on-request", "workspaceWrite"},
	}
	for _, c := range cases {
		if err := th.SetPermission(testCtx(t), c.perm); err != nil {
			t.Fatal(err)
		}
		params := th.turnParams(nil)
		sb, _ := params["sandboxPolicy"].(map[string]any)
		if params["approvalPolicy"] != c.approval || sb["type"] != c.sandbox {
			t.Errorf("%s: %v", c.perm, params)
		}
	}
	th.Close()
	if err := th.SetPermission(testCtx(t), agent.PermissionAsk); err == nil {
		t.Fatal("a closed thread took a permission")
	}
}

func TestNoPermissionLiftsTheSandbox(t *testing.T) {
	for _, p := range []agent.Permission{"", agent.PermissionPlan, agent.PermissionAsk, agent.PermissionEdit, "bypassPermissions"} {
		approval, sandbox := turnPolicy(p)
		if approval == "never" || sandbox["type"] == "dangerFullAccess" {
			t.Errorf("%q gives %s / %v", p, approval, sandbox)
		}
		params := threadParams(agent.StartOptions{Permission: p})
		if params["approvalPolicy"] == "never" || params["sandbox"] == "danger-full-access" {
			t.Errorf("%q starts with %v", p, params)
		}
	}
}

func TestARunningTurnKeepsItsPermission(t *testing.T) {
	th, s, _ := openThread(t)
	go func() { _ = th.Send(testCtx(t), "first") }()
	s.reply(s.expect("turn/start"), `{"turn":{"id":"t1"}}`)
	waitTurn := func() bool { th.mu.Lock(); defer th.mu.Unlock(); return th.turnID != "" }
	for i := 0; i < 500 && !waitTurn(); i++ {
		time.Sleep(2 * time.Millisecond)
	}
	if err := th.SetPermission(testCtx(t), agent.PermissionAsk); !errors.Is(err, agent.ErrPermissionNextTurn) {
		t.Fatalf("switching in a turn = %v", err)
	}
}

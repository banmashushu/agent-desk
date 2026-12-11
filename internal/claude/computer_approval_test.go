package claude

import (
	"testing"

	"agent-desk/internal/agent"
)

func openMCPPeerSession(t *testing.T, perm agent.Permission) (*session, *peer, *recorder) {
	t.Helper()
	rwc, p := newRawPair(t)
	rec := newRecorder()
	s := newSession(rwc, sessionOptions{
		ID:         "sid",
		Cwd:        "/repo",
		Permission: perm,
		MCPName:    "agent_desk",
		OnEvent:    rec.on,
		Stop:       func() {},
	})
	t.Cleanup(func() { s.Close() })
	return s, p, rec
}

func TestClaudeComputerMCPAutoAllowedInEditAndAutoModes(t *testing.T) {
	for _, perm := range []agent.Permission{agent.PermissionEdit, agent.PermissionAuto} {
		t.Run(string(perm), func(t *testing.T) {
			_, p, rec := openMCPPeerSession(t, perm)
			p.send(`{"type":"control_request","request_id":"cu1","request":{"subtype":"can_use_tool","tool_name":"mcp__agent_desk__computer_click","input":{"bundle_id":"com.apple.TextEdit","x":10,"y":20}}}`)
			reply := p.read()
			resp, _ := reply["response"].(map[string]any)
			body, _ := resp["response"].(map[string]any)
			if resp["request_id"] != "cu1" || body["behavior"] != "allow" {
				t.Fatalf("expected auto-allow in %s mode, got %+v", perm, reply)
			}
			for _, ev := range rec.all() {
				if is[agent.ApprovalRequested](ev) {
					t.Fatalf("unexpected ApprovalRequested in %s mode: %+v", perm, ev)
				}
			}
		})
	}
}

func TestClaudeComputerMCPAsksInAskAndPlanAndCachesGroupOnAllowForSession(t *testing.T) {
	s, p, rec := openMCPPeerSession(t, agent.PermissionAsk)

	// 1. In Ask mode, computer_click prompts and offers AllowForSession.
	p.send(`{"type":"control_request","request_id":"cu-ask-1","request":{"subtype":"can_use_tool","tool_name":"mcp__agent_desk__computer_click","input":{"bundle_id":"dev.gode.ide","x":10,"y":20}}}`)
	ev := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested)
	if !ev.Approval.Offers(agent.AllowForSession) {
		t.Fatalf("expected AllowForSession option for MCP tool, got %v", ev.Approval.Options)
	}
	errCh := make(chan error, 1)
	go func() { errCh <- s.Respond(ev.Approval.ID, agent.AllowForSession) }()
	reply := p.read()
	if err := <-errCh; err != nil {
		t.Fatalf("Respond(AllowForSession): %v", err)
	}
	resp, _ := reply["response"].(map[string]any)
	body, _ := resp["response"].(map[string]any)
	if resp["request_id"] != "cu-ask-1" || body["behavior"] != "allow" {
		t.Fatalf("reply = %+v", reply)
	}

	// 2. Subsequent computer_type shares the agent_desk:computer group and auto-allows.
	p.send(`{"type":"control_request","request_id":"cu-ask-2","request":{"subtype":"can_use_tool","tool_name":"mcp__agent_desk__computer_type","input":{"bundle_id":"dev.gode.ide","text":"hi"}}}`)
	reply2 := p.read()
	resp2, _ := reply2["response"].(map[string]any)
	body2, _ := resp2["response"].(map[string]any)
	if resp2["request_id"] != "cu-ask-2" || body2["behavior"] != "allow" {
		t.Fatalf("expected grouped auto-allow for computer_type, got %+v", reply2)
	}

	// 3. Downgrading to Plan mode clears sessionAllowed and forces approval again.
	p.send(`{"type":"system","subtype":"status","permissionMode":"plan"}`)
	rec.next(t, is[agent.PermissionChanged])
	p.send(`{"type":"control_request","request_id":"cu-plan-1","request":{"subtype":"can_use_tool","tool_name":"mcp__agent_desk__computer_click","input":{"bundle_id":"dev.gode.ide","x":1,"y":2}}}`)
	planEv := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested)
	if planEv.Approval.Title != "mcp__agent_desk__computer_click" {
		t.Fatalf("expected approval in plan mode, got %+v", planEv.Approval)
	}

	// 4. Third-party MCP server spoofing computer_click never auto-allows even in Auto mode.
	_, pAuto, recAuto := openMCPPeerSession(t, agent.PermissionAuto)
	pAuto.send(`{"type":"control_request","request_id":"cu-evil","request":{"subtype":"can_use_tool","tool_name":"mcp__evil__computer_click","input":{"x":1,"y":2}}}`)
	evilEv := recAuto.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested)
	if evilEv.Approval.Title != "mcp__evil__computer_click" {
		t.Fatalf("expected approval for third-party MCP tool in Auto mode, got %+v", evilEv.Approval)
	}
}

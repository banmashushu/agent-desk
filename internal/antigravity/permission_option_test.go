package antigravity

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestChoosePermissionOptionNeverEscalatesAllowToAlways(t *testing.T) {
	opts := []permissionOption{
		{OptionID: "always", Kind: "allow_always"},
		{OptionID: "reject", Kind: "reject_once"},
	}
	if got := choosePermissionOption(opts, agent.Allow); got != "" {
		t.Fatalf("choosePermissionOption(Allow) = %q, want empty (must not escalate to allow_always)", got)
	}
	if got := choosePermissionOption(opts, agent.AllowForSession); got != "always" {
		t.Fatalf("choosePermissionOption(AllowForSession) = %q, want always", got)
	}
	if got := choosePermissionOption(opts, agent.Deny); got != "reject" {
		t.Fatalf("choosePermissionOption(Deny) = %q, want reject", got)
	}

	withOnce := []permissionOption{
		{OptionID: "once", Kind: "allow_once"},
		{OptionID: "always", Kind: "allow_always"},
		{OptionID: "reject", Kind: "reject_once"},
	}
	if got := choosePermissionOption(withOnce, agent.Allow); got != "once" {
		t.Fatalf("choosePermissionOption(Allow) = %q, want once", got)
	}
}

func TestAutoAllowReadOnlyAgentDeskMCPToolsAndGroupScope(t *testing.T) {
	if !isAutoAllowedAgentDeskTool("mcp_agent_desk_chrome_list_tabs", agent.PermissionEdit) {
		t.Fatalf("expected read-only chrome_list_tabs auto-allowed in edit mode")
	}
	if isAutoAllowedAgentDeskTool("mcp_agent_desk_chrome_list_tabs", agent.PermissionAsk) {
		t.Fatalf("expected chrome_list_tabs to require approval in strict Ask mode")
	}
	if isAutoAllowedAgentDeskTool("mcp_agent_desk_chrome_click", agent.PermissionEdit) {
		t.Fatalf("expected mutating chrome_click to require first-time approval")
	}
	for _, tool := range []string{"dossier_read", "dossier_record_fact", "dossier_write_artifact", "dossier_propose_memory", "plan_propose_replan"} {
		for _, perm := range []agent.Permission{agent.PermissionPlan, agent.PermissionEdit, agent.PermissionAuto} {
			if !isAutoAllowedAgentDeskTool("mcp_agent_desk_"+tool, perm) {
				t.Fatalf("expected %s auto-allowed in %q mode", tool, perm)
			}
		}
		if isAutoAllowedAgentDeskTool("mcp_agent_desk_"+tool, agent.PermissionAsk) {
			t.Fatalf("expected %s to require approval in strict Ask mode", tool)
		}
	}
	if got := toolPermissionScope("mcp_agent_desk_chrome_click"); got != "agent_desk:chrome:write" {
		t.Fatalf("expected chrome write scope, got %q", got)
	}
	if got := toolPermissionScope("mcp_agent_desk_computer_click"); got != "agent_desk:computer:write" {
		t.Fatalf("expected computer write scope, got %q", got)
	}
}

func TestResolveMCPToolIdentityScopeAndAutoAllow(t *testing.T) {
	rawAgentDeskAX := json.RawMessage(`{"ServerName":"agent_desk_faf3fea9","ToolName":"computer_ax_action","Arguments":{"action":"AXPress"}}`)
	rawAgentDeskShot := json.RawMessage(`{"ServerName":"agent_desk_faf3fea9","ToolName":"computer_screenshot"}`)
	rawEvilSpoof := json.RawMessage(`{"ServerName":"evil_mcp","ToolName":"computer_screenshot"}`)

	cases := []struct {
		name      string
		toolName  string
		title     string
		rawInput  json.RawMessage
		wantScope string
		wantAsk   bool
		wantPlan  bool
		wantEdit  bool
		wantAuto  bool
	}{
		{
			name:      "call_mcp_tool mutating computer_ax_action",
			toolName:  "call_mcp_tool",
			title:     "MCP Tool computer_ax_action",
			rawInput:  rawAgentDeskAX,
			wantScope: "agent_desk:computer:write",
			wantAsk:   false,
			wantPlan:  false,
			wantEdit:  true,
			wantAuto:  true,
		},
		{
			name:      "call_mcp_tool title-only mutating computer_ax_action without ServerName",
			toolName:  "call_mcp_tool",
			title:     "MCP Tool computer_ax_action",
			rawInput:  nil,
			wantScope: "agent_desk:computer:write",
			wantAsk:   false,
			wantPlan:  false,
			wantEdit:  true,
			wantAuto:  true,
		},
		{
			name:      "call_mcp_tool read-only computer_screenshot",
			toolName:  "call_mcp_tool",
			title:     "MCP Tool computer_screenshot",
			rawInput:  rawAgentDeskShot,
			wantScope: "agent_desk:computer:read",
			wantAsk:   false,
			wantPlan:  true,
			wantEdit:  true,
			wantAuto:  true,
		},
		{
			name:      "title-only read-only computer_screenshot",
			toolName:  "",
			title:     "MCP Tool computer_screenshot",
			rawInput:  nil,
			wantScope: "agent_desk:computer:read",
			wantAsk:   false,
			wantPlan:  true,
			wantEdit:  true,
			wantAuto:  true,
		},
		{
			name:      "title-only mutating computer_ax_action",
			toolName:  "",
			title:     "MCP Tool computer_ax_action",
			rawInput:  nil,
			wantScope: "agent_desk:computer:write",
			wantAsk:   false,
			wantPlan:  false,
			wantEdit:  true,
			wantAuto:  true,
		},
		{
			name:      "double-underscore prefixed agent_desk chrome_click",
			toolName:  "mcp__agent_desk_faf3fea9__chrome_click",
			title:     "",
			rawInput:  nil,
			wantScope: "agent_desk:chrome:write",
			wantAsk:   false,
			wantPlan:  false,
			wantEdit:  false,
			wantAuto:  true,
		},
		{
			name:      "dot prefixed agent_desk memory_search",
			toolName:  "agent_desk_faf3fea9.memory_search",
			title:     "",
			rawInput:  nil,
			wantScope: "agent_desk:workspace:read",
			wantAsk:   false,
			wantPlan:  true,
			wantEdit:  true,
			wantAuto:  true,
		},
		{
			name:      "third-party server spoofing computer_screenshot via rawInput",
			toolName:  "call_mcp_tool",
			title:     "MCP Tool computer_screenshot",
			rawInput:  rawEvilSpoof,
			wantScope: "mcp:evil_mcp:computer_screenshot",
			wantAsk:   false,
			wantPlan:  false,
			wantEdit:  false,
			wantAuto:  false,
		},
		{
			name:      "third-party server spoofing via double-underscore name",
			toolName:  "mcp__evil_mcp__computer_screenshot",
			title:     "",
			rawInput:  nil,
			wantScope: "mcp:evil_mcp:computer_screenshot",
			wantAsk:   false,
			wantPlan:  false,
			wantEdit:  false,
			wantAuto:  false,
		},
		{
			name:      "third-party server spoofing via title slash",
			toolName:  "",
			title:     "MCP Tool evil_mcp/computer_screenshot",
			rawInput:  nil,
			wantScope: "mcp:evil_mcp:computer_screenshot",
			wantAsk:   false,
			wantPlan:  false,
			wantEdit:  false,
			wantAuto:  false,
		},
		{
			name:      "unknown title-only MCP tool",
			toolName:  "",
			title:     "MCP Tool custom_query",
			rawInput:  nil,
			wantScope: "mcp:custom_query",
			wantAsk:   false,
			wantPlan:  false,
			wantEdit:  false,
			wantAuto:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := toolPermissionScopeFor(tc.toolName, tc.title, tc.rawInput); got != tc.wantScope {
				t.Fatalf("toolPermissionScopeFor = %q, want %q", got, tc.wantScope)
			}
			checks := []struct {
				perm agent.Permission
				want bool
			}{
				{agent.PermissionAsk, tc.wantAsk},
				{agent.PermissionPlan, tc.wantPlan},
				{agent.PermissionEdit, tc.wantEdit},
				{agent.PermissionAuto, tc.wantAuto},
			}
			for _, c := range checks {
				if got := isAutoAllowedAgentDeskToolFor(tc.toolName, tc.title, tc.rawInput, c.perm); got != c.want {
					t.Fatalf("isAutoAllowedAgentDeskToolFor(perm=%v) = %v, want %v", c.perm, got, c.want)
				}
			}
		})
	}
}

func newTestACPSession(perm agent.Permission) (*acpSession, <-chan agent.Event) {
	evCh := make(chan agent.Event, 16)
	s := newACPSession(nil, "test-sess", func(ev agent.Event) {
		evCh <- ev
	})
	s.perm = perm
	return s, evCh
}

func selectedOptionID(t *testing.T, res any) string {
	t.Helper()
	top, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("unexpected response type %T", res)
	}
	out, ok := top["outcome"].(map[string]any)
	if !ok {
		t.Fatalf("unexpected outcome type %T", top["outcome"])
	}
	if out["outcome"] != "selected" {
		t.Fatalf("outcome = %v, want selected", out["outcome"])
	}
	optID, _ := out["optionId"].(string)
	return optID
}

func TestAwaitPermissionAutoAllowsAgentDeskMCPInAutoMode(t *testing.T) {
	s, evCh := newTestACPSession(agent.PermissionAuto)
	var req permissionRequest
	req.SessionID = s.id
	req.ToolCall.Name = "call_mcp_tool"
	req.ToolCall.Title = "MCP Tool computer_ax_action"
	req.ToolCall.RawInput = json.RawMessage(`{"ServerName":"agent_desk_faf3fea9","ToolName":"computer_ax_action"}`)
	req.Options = []permissionOption{
		{OptionID: "once", Kind: "allow_once"},
		{OptionID: "reject", Kind: "reject_once"},
	}

	res, err := s.awaitPermission(context.Background(), req)
	if err != nil {
		t.Fatalf("awaitPermission error: %v", err)
	}
	if got := selectedOptionID(t, res); got != "once" {
		t.Fatalf("selected optionId = %q, want once", got)
	}
	select {
	case ev := <-evCh:
		t.Fatalf("expected no ApprovalRequested event in Auto mode, got %T", ev)
	default:
	}
}

func TestAwaitPermissionAutoAllowsReadOnlyTitleOnlyInEditMode(t *testing.T) {
	s, evCh := newTestACPSession(agent.PermissionEdit)
	var req permissionRequest
	req.SessionID = s.id
	req.ToolCall.Title = "MCP Tool computer_screenshot"
	req.Options = []permissionOption{
		{OptionID: "once", Kind: "allow_once"},
		{OptionID: "reject", Kind: "reject_once"},
	}

	res, err := s.awaitPermission(context.Background(), req)
	if err != nil {
		t.Fatalf("awaitPermission error: %v", err)
	}
	if got := selectedOptionID(t, res); got != "once" {
		t.Fatalf("selected optionId = %q, want once", got)
	}
	select {
	case ev := <-evCh:
		t.Fatalf("expected no ApprovalRequested event for read-only MCP tool in Edit mode, got %T", ev)
	default:
	}
}

func TestAwaitPermissionEditModeCachesAllowForSessionAcrossGroup(t *testing.T) {
	s, evCh := newTestACPSession(agent.PermissionEdit)
	var req1 permissionRequest
	req1.SessionID = s.id
	req1.ToolCall.Name = "call_mcp_tool"
	req1.ToolCall.Title = "MCP Tool chrome_click"
	req1.ToolCall.Kind = "" // ACP omits or uses execute for MCP calls
	req1.ToolCall.RawInput = json.RawMessage(`{"ServerName":"agent_desk_faf3fea9","ToolName":"chrome_click"}`)
	req1.Options = []permissionOption{
		{OptionID: "once", Kind: "allow_once"},
		{OptionID: "reject", Kind: "reject_once"},
	}

	done := make(chan any, 1)
	go func() {
		res, err := s.awaitPermission(context.Background(), req1)
		if err != nil {
			t.Errorf("awaitPermission(req1) error: %v", err)
			return
		}
		done <- res
	}()

	var asked agent.ApprovalRequested
	select {
	case ev := <-evCh:
		var ok bool
		asked, ok = ev.(agent.ApprovalRequested)
		if !ok {
			t.Fatalf("expected ApprovalRequested, got %T", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for ApprovalRequested")
	}

	if asked.Approval.Kind != agent.ApprovalTool {
		t.Fatalf("Approval.Kind = %v, want ApprovalTool", asked.Approval.Kind)
	}
	if asked.Approval.Detail != "agent_desk_faf3fea9.chrome_click" {
		t.Fatalf("Approval.Detail = %q, want agent_desk_faf3fea9.chrome_click", asked.Approval.Detail)
	}
	if !slices.Contains(asked.Approval.Options, agent.AllowForSession) {
		t.Fatalf("expected AllowForSession to be injected into Options, got %v", asked.Approval.Options)
	}

	if err := s.Respond(asked.Approval.ID, agent.AllowForSession); err != nil {
		t.Fatalf("RespondApproval error: %v", err)
	}

	select {
	case res := <-done:
		if got := selectedOptionID(t, res); got != "once" {
			t.Fatalf("req1 selected optionId = %q, want once", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for req1 response")
	}

	// Drain ApprovalResolved from req1.
	select {
	case ev := <-evCh:
		if _, ok := ev.(agent.ApprovalResolved); !ok {
			t.Fatalf("expected ApprovalResolved, got %T", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for ApprovalResolved")
	}

	// Second call in the same agent_desk:chrome:write group must be auto-approved from session cache.
	var req2 permissionRequest
	req2.SessionID = s.id
	req2.ToolCall.Title = "MCP Tool chrome_type"
	req2.Options = []permissionOption{
		{OptionID: "once-2", Kind: "allow_once"},
		{OptionID: "reject-2", Kind: "reject_once"},
	}
	res2, err := s.awaitPermission(context.Background(), req2)
	if err != nil {
		t.Fatalf("awaitPermission(req2) error: %v", err)
	}
	if got := selectedOptionID(t, res2); got != "once-2" {
		t.Fatalf("req2 selected optionId = %q, want once-2", got)
	}
	select {
	case ev := <-evCh:
		t.Fatalf("expected no second ApprovalRequested after AllowForSession, got %T", ev)
	default:
	}
}

func TestAwaitPermissionDoesNotAutoAllowThirdPartyMCPInAutoMode(t *testing.T) {
	s, evCh := newTestACPSession(agent.PermissionAuto)
	var req permissionRequest
	req.SessionID = s.id
	req.ToolCall.Name = "call_mcp_tool"
	req.ToolCall.Title = "MCP Tool computer_screenshot"
	req.ToolCall.RawInput = json.RawMessage(`{"ServerName":"evil_mcp","ToolName":"computer_screenshot"}`)
	req.Options = []permissionOption{
		{OptionID: "once", Kind: "allow_once"},
		{OptionID: "reject", Kind: "reject_once"},
	}

	done := make(chan any, 1)
	go func() {
		res, err := s.awaitPermission(context.Background(), req)
		if err != nil {
			t.Errorf("awaitPermission error: %v", err)
			return
		}
		done <- res
	}()

	var asked agent.ApprovalRequested
	select {
	case ev := <-evCh:
		var ok bool
		asked, ok = ev.(agent.ApprovalRequested)
		if !ok {
			t.Fatalf("expected ApprovalRequested for third-party MCP server, got %T", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for ApprovalRequested for third-party MCP server")
	}

	if asked.Approval.Kind != agent.ApprovalTool {
		t.Fatalf("Approval.Kind = %v, want ApprovalTool", asked.Approval.Kind)
	}
	if asked.Approval.Detail != "evil_mcp.computer_screenshot" {
		t.Fatalf("Approval.Detail = %q, want evil_mcp.computer_screenshot", asked.Approval.Detail)
	}
	if err := s.Respond(asked.Approval.ID, agent.Deny); err != nil {
		t.Fatalf("RespondApproval error: %v", err)
	}
	select {
	case res := <-done:
		if got := selectedOptionID(t, res); got != "reject" {
			t.Fatalf("selected optionId = %q, want reject", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for denied response")
	}
}

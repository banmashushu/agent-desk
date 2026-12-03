package antigravity

import (
	"testing"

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
	if got := toolPermissionScope("mcp_agent_desk_chrome_click"); got != "agent_desk:chrome" {
		t.Fatalf("expected chrome group scope, got %q", got)
	}
	if got := toolPermissionScope("mcp_agent_desk_computer_click"); got != "agent_desk:computer" {
		t.Fatalf("expected computer group scope, got %q", got)
	}
}

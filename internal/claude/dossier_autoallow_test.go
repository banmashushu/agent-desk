package claude

import (
	"testing"

	"agent-desk/internal/agent"
)

func TestAutoAllowDossierAndReplanTools(t *testing.T) {
	tools := []string{
		"dossier_read",
		"dossier_record_fact",
		"dossier_write_artifact",
		"dossier_propose_memory",
		"plan_propose_replan",
	}
	for _, tool := range tools {
		full := "mcp__agent_desk__" + tool
		for _, perm := range []agent.Permission{agent.PermissionPlan, agent.PermissionEdit, agent.PermissionAuto} {
			if !isAutoAllowedClaudeAgentDeskTool("agent_desk", full, perm) {
				t.Errorf("tool %s should be auto-allowed in %q mode", tool, perm)
			}
		}
		if isAutoAllowedClaudeAgentDeskTool("agent_desk", full, agent.PermissionAsk) {
			t.Errorf("tool %s should require approval in strict ask mode", tool)
		}
	}
}

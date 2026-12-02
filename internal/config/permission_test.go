package config

import (
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
)

func TestNewSessionPermission(t *testing.T) {
	envs, err := OpenEnvironments(filepath.Join(t.TempDir(), "environments.json"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	planDir := filepath.Join(root, "proj", "plan")
	plainDir := filepath.Join(root, "proj", "plain")
	elsewhereDir := filepath.Join(root, "elsewhere")
	if _, err := envs.Save(Environment{Path: planDir, Permission: agent.PermissionPlan}); err != nil {
		t.Fatal(err)
	}
	if _, err := envs.Save(Environment{Path: plainDir}); err != nil {
		t.Fatal(err)
	}
	s := Defaults()
	s.CodexPermission = agent.PermissionAsk
	s.ClaudePermission = agent.PermissionEdit

	cases := []struct {
		name string
		envs *Environments
		p    agent.Provider
		cwd  string
		want agent.Permission
	}{
		{"settings for codex", envs, agent.Codex, elsewhereDir, agent.PermissionAsk},
		{"settings for claude", envs, agent.Claude, elsewhereDir, agent.PermissionEdit},
		{"project without permission", envs, agent.Claude, plainDir, agent.PermissionEdit},
		{"project plan", envs, agent.Claude, planDir, agent.PermissionPlan},
		{"project plan, unclean path", envs, agent.Claude, planDir + string(filepath.Separator), agent.PermissionPlan},
		{"project plan for codex", envs, agent.Codex, planDir, agent.PermissionPlan},
		{"no environments", nil, agent.Codex, planDir, agent.PermissionAsk},
	}
	for _, tc := range cases {
		if got := NewSessionPermission(s, tc.envs, tc.p, tc.cwd); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

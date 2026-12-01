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
	if _, err := envs.Save(Environment{Path: "/proj/plan", Permission: agent.PermissionPlan}); err != nil {
		t.Fatal(err)
	}
	if _, err := envs.Save(Environment{Path: "/proj/plain"}); err != nil {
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
		{"settings for codex", envs, agent.Codex, "/elsewhere", agent.PermissionAsk},
		{"settings for claude", envs, agent.Claude, "/elsewhere", agent.PermissionEdit},
		{"project without permission", envs, agent.Claude, "/proj/plain", agent.PermissionEdit},
		{"project plan", envs, agent.Claude, "/proj/plan", agent.PermissionPlan},
		{"project plan, unclean path", envs, agent.Claude, "/proj/plan/", agent.PermissionPlan},
		{"project plan fitted to codex", envs, agent.Codex, "/proj/plan", agent.PermissionAsk},
		{"no environments", nil, agent.Codex, "/proj/plan", agent.PermissionAsk},
	}
	for _, tc := range cases {
		if got := NewSessionPermission(s, tc.envs, tc.p, tc.cwd); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

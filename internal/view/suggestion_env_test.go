package view

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

// TestGhostTextPredictionUsesTheProjectEnvironment hands the predictor the
// environment the session's agent runs with, so a project that points its
// agent at another account sends its predictions there too.
func TestGhostTextPredictionUsesTheProjectEnvironment(t *testing.T) {
	dir := t.TempDir()
	envs, err := config.OpenEnvironments(filepath.Join(dir, "environments.json"))
	if err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	sessions := core.Sessions()
	i := slices.IndexFunc(sessions, func(s agent.Snapshot) bool { return s.ID == "s-claude" })
	sessions[i].Cwd = dir
	core.replace(sessions)
	if _, err := envs.Save(config.Environment{Name: "Billing", Path: dir, Env: map[string]string{"PROJECT_MARK": "billing"}}); err != nil {
		t.Fatal(err)
	}

	settingsStore, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := syncModel(core)
	m.UseSettings(Settings{Store: settingsStore, Environments: envs, Locale: func() string { return "en" }})
	var got []string
	calls := 0
	m.SetPredictors(map[agent.Provider]Predictor{
		agent.Claude: func(_ context.Context, _ string, env []string) (string, error) {
			calls++
			got = env
			return "Run the tests again", nil
		},
	})
	m.Select("s-claude")
	newTester(t, m).Frame()
	if calls != 1 || !slices.Contains(got, "PROJECT_MARK=billing") {
		t.Fatalf("predictor ran %d times with env %v, want the project's", calls, got)
	}
}

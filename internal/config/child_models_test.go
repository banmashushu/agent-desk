package config

import (
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
)

// TestChildModelsAreKeptByAgent keeps the model chosen for each agent's
// children, and none for an agent the user chose none for.
func TestChildModelsAreKeptByAgent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	next := s.Get()
	next.ChildModels = ChildModels{Claude: " claude-sonnet-5-5 ", Codex: "gpt-5.5"}
	if err := s.Save(next); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := again.Get()
	if got.ChildModel(agent.Claude) != "claude-sonnet-5-5" || got.ChildModel(agent.Codex) != "gpt-5.5" || got.ChildModel(agent.Antigravity) != "" {
		t.Fatalf("child models = %+v", got.ChildModels)
	}
}

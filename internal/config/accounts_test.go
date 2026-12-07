package config

import (
	"path/filepath"
	"slices"
	"testing"

	"agent-desk/internal/agent"
)

func TestAccountsStoreSwitchAndEnvOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.json")
	st, err := OpenAccounts(path)
	if err != nil {
		t.Fatalf("OpenAccounts: %v", err)
	}
	a1, err := st.Save(Account{Name: "Company", Provider: agent.Claude, ConfigDir: "/tmp/claude-corp"})
	if err != nil {
		t.Fatalf("Save a1: %v", err)
	}
	a2, err := st.Save(Account{Name: "Personal", Provider: agent.Claude, ConfigDir: "/tmp/claude-home"})
	if err != nil {
		t.Fatalf("Save a2: %v", err)
	}
	if active, ok := st.ActiveFor(agent.Claude); !ok || active.ID != a1.ID {
		t.Fatalf("ActiveFor = %+v, want %s", active, a1.ID)
	}
	if alt, ok := st.NextAlternative(agent.Claude); !ok || alt.ID != a2.ID {
		t.Fatalf("NextAlternative = %+v, want %s", alt, a2.ID)
	}
	if _, err := st.SetActive(agent.Claude, a2.ID); err != nil {
		t.Fatalf("SetActive: %v", err)
	}
	env := st.EnvFor(agent.Claude)
	if !slices.Contains(env, "CLAUDE_CONFIG_DIR=/tmp/claude-home") {
		t.Fatalf("EnvFor = %v, want CLAUDE_CONFIG_DIR=/tmp/claude-home", env)
	}
	// Deleting the active account must promote the remaining account to active.
	if err := st.Delete(a2.ID); err != nil {
		t.Fatalf("Delete a2: %v", err)
	}
	remaining := st.ForProvider(agent.Claude)
	if len(remaining) != 1 || remaining[0].ID != a1.ID || !remaining[0].Active {
		t.Fatalf("after deleting active account, remaining = %+v, want a1 active", remaining)
	}
}

func TestCodingPlanPresetsAndCCSwitchPaths(t *testing.T) {
	presets := CodingPlanPresets()
	if len(presets) < 6 {
		t.Fatalf("expected at least 6 presets, got %d", len(presets))
	}
	wantIDs := []string{"volcengine-ark", "zhipu-glm", "minimax", "kimi-moonshot", "openrouter", "custom"}
	gotIDs := make([]string, 0, len(presets))
	for _, p := range presets {
		if p.ID == "" || p.Name == "" || p.Provider == "" || p.BaseURL == "" || len(p.EnvTemplate) == 0 {
			t.Fatalf("incomplete preset: %+v", p)
		}
		gotIDs = append(gotIDs, p.ID)
	}
	for _, id := range wantIDs {
		if !slices.Contains(gotIDs, id) {
			t.Fatalf("missing preset %q in %v", id, gotIDs)
		}
	}

	paths := DefaultCCSwitchPaths("/Users/tester")
	if len(paths) != 3 {
		t.Fatalf("DefaultCCSwitchPaths = %v, want 3 paths", paths)
	}
	wantFirst := filepath.Join("/Users/tester", ".cc-switch", "config.json")
	if paths[0] != wantFirst {
		t.Fatalf("paths[0] = %q, want %q", paths[0], wantFirst)
	}
}

func TestParseCCSwitchJSONAllFormats(t *testing.T) {
	// Format A1: {"providers": [...]}
	formatAArray := `{
		"providers": [
			{
				"name": "Volcengine Ark",
				"provider": "claude",
				"settingsConfig": {
					"env": {
						"ANTHROPIC_BASE_URL": "https://ark.cn-beijing.volces.com/api/coding",
						"ANTHROPIC_AUTH_TOKEN": "sk-ark-123",
						"ANTHROPIC_MODEL": "doubao-seed-code-preview-latest"
					}
				}
			},
			{
				"name": "Codex Proxy",
				"app": "codex",
				"settingsConfig": {
					"env": {
						"OPENAI_BASE_URL": "https://codex.relay.test/v1",
						"OPENAI_API_KEY": "sk-codex-456"
					}
				}
			},
			{
				"name": "Empty Skipped",
				"settingsConfig": {}
			}
		]
	}`
	accts, err := ParseCCSwitchJSON([]byte(formatAArray))
	if err != nil {
		t.Fatalf("Format A array error: %v", err)
	}
	if len(accts) != 2 {
		t.Fatalf("Format A array len = %d, want 2: %+v", len(accts), accts)
	}
	if accts[0].Name != "Volcengine Ark" || accts[0].Provider != agent.Claude || !slices.Contains(accts[0].ExtraEnv, "ANTHROPIC_AUTH_TOKEN=sk-ark-123") {
		t.Fatalf("Format A[0] = %+v", accts[0])
	}
	if accts[1].Name != "Codex Proxy" || accts[1].Provider != agent.Codex || !slices.Contains(accts[1].ExtraEnv, "OPENAI_API_KEY=sk-codex-456") {
		t.Fatalf("Format A[1] = %+v", accts[1])
	}

	// Format A2: {"providers": {"id": {...}}} with duplicate and empty entry
	formatAMap := `{
		"providers": {
			"p1": {
				"name": "Zhipu GLM",
				"settingsConfig": {
					"env": {
						"ANTHROPIC_BASE_URL": "https://open.bigmodel.cn/api/anthropic",
						"ANTHROPIC_AUTH_TOKEN": "sk-glm-1"
					}
				}
			},
			"p2": {
				"name": "zhipu glm",
				"settingsConfig": {
					"env": {
						"ANTHROPIC_BASE_URL": "https://open.bigmodel.cn/api/anthropic",
						"ANTHROPIC_AUTH_TOKEN": "sk-glm-dup"
					}
				}
			},
			"p3": {
				"name": "NoEnvNoDir"
			}
		}
	}`
	accts, err = ParseCCSwitchJSON([]byte(formatAMap))
	if err != nil {
		t.Fatalf("Format A map error: %v", err)
	}
	if len(accts) != 1 || accts[0].Name != "Zhipu GLM" || accts[0].Provider != agent.Claude {
		t.Fatalf("Format A map = %+v", accts)
	}

	// Format B: flat array with baseUrl/apiKey and env-based provider detection
	formatB := `[
		{
			"name": "MiniMax",
			"baseUrl": "https://api.minimax.chat/anthropic",
			"apiKey": "sk-mm-1",
			"model": "MiniMax-M2.5"
		},
		{
			"name": "OpenAI Direct",
			"env": {
				"OPENAI_BASE_URL": "https://api.openai.com/v1",
				"OPENAI_API_KEY": "sk-oai-9"
			}
		}
	]`
	accts, err = ParseCCSwitchJSON([]byte(formatB))
	if err != nil {
		t.Fatalf("Format B error: %v", err)
	}
	if len(accts) != 2 {
		t.Fatalf("Format B len = %d, want 2: %+v", len(accts), accts)
	}
	if accts[0].Provider != agent.Claude || !slices.Contains(accts[0].ExtraEnv, "ANTHROPIC_BASE_URL=https://api.minimax.chat/anthropic") || !slices.Contains(accts[0].ExtraEnv, "ANTHROPIC_AUTH_TOKEN=sk-mm-1") {
		t.Fatalf("Format B[0] = %+v", accts[0])
	}
	if accts[1].Provider != agent.Codex || !slices.Contains(accts[1].ExtraEnv, "OPENAI_API_KEY=sk-oai-9") {
		t.Fatalf("Format B[1] = %+v", accts[1])
	}

	// Format C: single Claude settings.json
	formatC := `{
		"env": {
			"ANTHROPIC_BASE_URL": "https://api.moonshot.cn/anthropic",
			"ANTHROPIC_AUTH_TOKEN": "sk-kimi-777",
			"ANTHROPIC_MODEL": "kimi-k2-thinking"
		}
	}`
	accts, err = ParseCCSwitchJSON([]byte(formatC))
	if err != nil {
		t.Fatalf("Format C error: %v", err)
	}
	if len(accts) != 1 || accts[0].Provider != agent.Claude || accts[0].Name != "api.moonshot.cn" {
		t.Fatalf("Format C = %+v", accts)
	}

	// Invalid JSON and empty input must return errors.
	if _, err := ParseCCSwitchJSON([]byte("{bad json")); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
	if _, err := ParseCCSwitchJSON([]byte("   ")); err == nil {
		t.Fatal("expected error for empty input")
	}
}

func TestAccountsStoreImportDeduplication(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.json")
	st, err := OpenAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	existing, err := st.Save(Account{
		Name:     "Primary Claude",
		Provider: agent.Claude,
		ExtraEnv: []string{"ANTHROPIC_AUTH_TOKEN=sk-primary"},
	})
	if err != nil {
		t.Fatal(err)
	}

	added, skipped, err := st.ImportAccounts([]Account{
		{Name: "primary claude", Provider: agent.Claude, ExtraEnv: []string{"ANTHROPIC_AUTH_TOKEN=sk-dup"}},
		{Name: "Backup Ark", Provider: agent.Claude, ExtraEnv: []string{"ANTHROPIC_BASE_URL=https://ark.cn-beijing.volces.com/api/coding", "ANTHROPIC_AUTH_TOKEN=sk-ark"}},
		{Name: "Backup Ark", Provider: agent.Claude, ExtraEnv: []string{"ANTHROPIC_AUTH_TOKEN=sk-ark-2"}},
		{Name: "Codex Relay", Provider: agent.Codex, ExtraEnv: []string{"OPENAI_API_KEY=sk-codex"}},
		{Name: "Empty", Provider: agent.Claude},
	})
	if err != nil {
		t.Fatalf("ImportAccounts: %v", err)
	}
	if added != 2 || skipped != 3 {
		t.Fatalf("ImportAccounts = (added=%d, skipped=%d), want (2, 3)", added, skipped)
	}
	// Primary Claude must remain active; Codex Relay should become active for Codex.
	if act, ok := st.ActiveFor(agent.Claude); !ok || act.ID != existing.ID {
		t.Fatalf("active Claude = %+v, want %s", act, existing.ID)
	}
	if act, ok := st.ActiveFor(agent.Codex); !ok || act.Name != "Codex Relay" || !act.Active {
		t.Fatalf("active Codex = %+v, want Codex Relay active", act)
	}
	// Verify persistence across reopen.
	reopened, err := OpenAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened.List()) != 3 {
		t.Fatalf("reopened accounts len = %d, want 3", len(reopened.List()))
	}
}

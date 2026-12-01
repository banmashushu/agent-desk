package config

import (
	"path/filepath"
	"testing"
)

func TestSetCodexAppEnabledChangesOnlyEnabled(t *testing.T) {
	src := `model = "o3"

[apps.linear]
enabled = true # set by the hub
default_tools_enabled = false

[apps.linear.tools.create_issue]
enabled = false
`
	st := codexOnlyStore(t, src)
	if err := st.SetCodexAppEnabled("linear", false); err != nil {
		t.Fatalf("toggle: %v", err)
	}
	want := `model = "o3"

[apps.linear]
enabled = false # set by the hub
default_tools_enabled = false

[apps.linear.tools.create_issue]
enabled = false
`
	if got := readFile(t, st.CodexPath); got != want {
		t.Fatalf("after toggle:\n%s\nwant:\n%s", got, want)
	}
}

func TestSetCodexAppEnabledInsertsKeyIntoExistingTable(t *testing.T) {
	st := codexOnlyStore(t, `[apps.github]
default_tools_enabled = false

[profiles.fast]
model = "o4-mini"
`)
	if err := st.SetCodexAppEnabled("github", true); err != nil {
		t.Fatalf("toggle: %v", err)
	}
	want := `[apps.github]
default_tools_enabled = false
enabled = true

[profiles.fast]
model = "o4-mini"
`
	if got := readFile(t, st.CodexPath); got != want {
		t.Fatalf("after toggle:\n%s\nwant:\n%s", got, want)
	}
}

func TestSetCodexAppEnabledEditsInlineAndNewTables(t *testing.T) {
	st := codexOnlyStore(t, `[apps]
notion = { enabled = true, default_tools_enabled = false }
`)
	if err := st.SetCodexAppEnabled("notion", false); err != nil {
		t.Fatalf("toggle inline: %v", err)
	}
	if err := st.SetCodexAppEnabled("figma", false); err != nil {
		t.Fatalf("toggle new: %v", err)
	}
	want := `[apps]
notion = { enabled = false, default_tools_enabled = false }

[apps.figma]
enabled = false
`
	if got := readFile(t, st.CodexPath); got != want {
		t.Fatalf("after toggle:\n%s\nwant:\n%s", got, want)
	}
}

func TestSetCodexAppEnabledCreatesMissingFile(t *testing.T) {
	st := MCPStore{CodexPath: filepath.Join(t.TempDir(), "codex", "config.toml")}
	if err := st.SetCodexAppEnabled("linear", false); err != nil {
		t.Fatalf("toggle: %v", err)
	}
	if got := readFile(t, st.CodexPath); got != "[apps.linear]\nenabled = false\n" {
		t.Fatalf("new file = %q", got)
	}
}

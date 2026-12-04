package agent

import (
	"slices"
	"testing"
)

func TestSupportedPermissionsFollowWhatAnAgentCanHold(t *testing.T) {
	for _, p := range []Provider{Claude, Codex, Antigravity} {
		if got := SupportedPermissions(p); !slices.Equal(got, Permissions(p)) {
			t.Fatalf("%s supports %v", p, got)
		}
	}
	const cli, acp Provider = "test-cli", "test-acp"
	RegisterProviderInfo(ProviderInfo{ID: cli, Protocol: ProtocolCLI})
	RegisterProviderInfo(ProviderInfo{ID: acp, Protocol: ProtocolACP})
	t.Cleanup(func() { UnregisterProviderInfo(cli); UnregisterProviderInfo(acp) })

	if got := SupportedPermissions(cli); !slices.Equal(got, []Permission{PermissionAuto}) {
		t.Fatalf("plain CLI supports %v", got)
	}
	if Supports(cli, PermissionAsk) || Supports(cli, PermissionPlan) || !Supports(cli, PermissionAuto) {
		t.Fatal("plain CLI Supports is wrong")
	}
	if got := SupportedPermissions(acp); !slices.Equal(got, Permissions(acp)) {
		t.Fatalf("ACP agent supports %v", got)
	}
	RegisterProviderInfo(ProviderInfo{ID: cli, Protocol: ProtocolCLI, PermissionArgs: map[Permission][]string{
		PermissionAuto: {"--yes"}, PermissionPlan: {"--read-only"},
	}})
	if got := SupportedPermissions(cli); !slices.Equal(got, []Permission{PermissionPlan, PermissionAuto}) {
		t.Fatalf("CLI with plan args supports %v", got)
	}
}

func TestCapabilitiesAndACPPermissionFreedom(t *testing.T) {
	// Built-in engines retain their exact canonical capabilities.
	codexCaps := CapabilitiesFor(Codex)
	if codexCaps.QueuesWhileBusy || !codexCaps.OrthogonalPlanMode || codexCaps.EditFreedomLevel != 3 || !codexCaps.SupportsServiceTier || codexCaps.SkillPrefix != "$" {
		t.Fatalf("unexpected Codex caps: %+v", codexCaps)
	}
	if got := Freedom(Codex, PermissionEdit); got != 3 {
		t.Fatalf("Freedom(Codex, edit) = %d, want 3", got)
	}

	claudeCaps := CapabilitiesFor(Claude)
	if !claudeCaps.QueuesWhileBusy || !claudeCaps.PerSessionProcess || !claudeCaps.SupportsResume || claudeCaps.EditFreedomLevel != 2 || claudeCaps.SkillPrefix != "/" {
		t.Fatalf("unexpected Claude caps: %+v", claudeCaps)
	}

	// Discovered ACP agent gets ACP capabilities: queues while busy, edit freedom 2 (NOT Codex 3), "/" skill prefix.
	opencode := Provider("opencode")
	RegisterProviderInfo(ProviderInfo{
		ID:       opencode,
		Name:     "OpenCode",
		Protocol: ProtocolACP,
		Enabled:  true,
	})
	defer UnregisterProviderInfo(opencode)

	ocCaps := CapabilitiesFor(opencode)
	if !ocCaps.QueuesWhileBusy {
		t.Fatalf("expected discovered ACP agent to queue while busy: %+v", ocCaps)
	}
	if got := Freedom(opencode, PermissionEdit); got != 2 {
		t.Fatalf("Freedom(opencode, edit) = %d, want 2 (not Codex sandbox 3)", got)
	}
	if got := DefaultPermission(opencode); got != PermissionAsk {
		t.Fatalf("DefaultPermission(opencode) = %q, want ask", got)
	}
	if ocCaps.SkillPrefix != "/" || ocCaps.RulesFile != "AGENTS.md" {
		t.Fatalf("unexpected OpenCode caps: %+v", ocCaps)
	}

	// Gemini ACP agent defaults to .gemini/GEMINI.md rules file.
	gemini := Provider("gemini-cli")
	RegisterProviderInfo(ProviderInfo{
		ID:       gemini,
		Name:     "Gemini CLI",
		Protocol: ProtocolACP,
		Enabled:  true,
	})
	defer UnregisterProviderInfo(gemini)
	if got := CapabilitiesFor(gemini).RulesFile; got != ".gemini/GEMINI.md" {
		t.Fatalf("Gemini CLI rulesFile = %q, want .gemini/GEMINI.md", got)
	}
}

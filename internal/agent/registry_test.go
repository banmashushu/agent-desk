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

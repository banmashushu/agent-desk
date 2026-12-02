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

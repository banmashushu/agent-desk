package codex

import (
	"encoding/json"
	"reflect"
	"testing"

	"agent-desk/internal/agent"
)

func TestAccessListsEverythingGranted(t *testing.T) {
	raw := `{"network":{"enabled":true},"fileSystem":{"globScanMaxDepth":3,"entries":[
		{"access":"write","path":{"type":"special","value":{"kind":"root"}}},
		{"access":"read","path":{"type":"glob_pattern","pattern":"~/src/**"}},
		{"access":"write","path":{"type":"special","value":{"kind":"tmpdir"}}},
		{"access":"write","path":{"type":"special","value":{"kind":"slash_tmp"}}},
		{"access":"read","path":{"type":"special","value":{"kind":"project_roots","subpath":"docs"}}},
		{"access":"read","path":{"type":"special","value":{"kind":"minimal"}}},
		{"access":"deny","path":{"type":"special","value":{"kind":"unknown","path":"/secret","subpath":"keys"}}},
		{"access":"read","path":{"type":"path","path":"/opt/a"}}],
		"write":["/w"],"read":["/r"]}}`
	got, ok := parseAccess(json.RawMessage(raw))
	want := []agent.Access{
		{Kind: agent.AccessNetwork},
		{Kind: agent.AccessWrite, Path: "/"},
		{Kind: agent.AccessRead, Path: "~/src/**"},
		{Kind: agent.AccessWrite, Path: "$TMPDIR"},
		{Kind: agent.AccessWrite, Path: "/tmp"},
		{Kind: agent.AccessRead, Path: "<project>/docs"},
		{Kind: agent.AccessRead, Path: "<system>"},
		{Kind: agent.AccessDeny, Path: "/secret/keys"},
		{Kind: agent.AccessRead, Path: "/opt/a"},
		{Kind: agent.AccessWrite, Path: "/w"},
		{Kind: agent.AccessRead, Path: "/r"},
	}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("access = %+v (ok %v)", got, ok)
	}
}

func TestAccessThatCannotBeShownIsUnreadable(t *testing.T) {
	for _, raw := range []string{
		`{"network":{"enabled":true},"magic":{}}`,
		`{"fileSystem":{"entries":[{"access":"write","path":{"type":"wormhole"}}]}}`,
		`{"fileSystem":{"entries":[{"access":"own","path":{"type":"path","path":"/x"}}]}}`,
		`{"fileSystem":{"entries":[{"access":"write","path":{"type":"special","value":{"kind":"cloud"}}}]}}`,
		`[`,
	} {
		if _, ok := parseAccess(json.RawMessage(raw)); ok {
			t.Errorf("%s should be unreadable", raw)
		}
	}
	for _, raw := range []string{``, `null`, `{}`, `{"network":{"enabled":false}}`} {
		if got, ok := parseAccess(json.RawMessage(raw)); !ok || len(got) != 0 {
			t.Errorf("%q -> %+v, %v", raw, got, ok)
		}
	}
}

func TestCommandApprovalShowsTheExactCommandAndItsExtraAccess(t *testing.T) {
	var p approvalParams
	js := `{"command":"/bin/zsh -lc 'curl x'","commandActions":[{"command":"curl x"}],
		"additionalPermissions":{"network":{"enabled":true}},"availableDecisions":["accept","decline","cancel"]}`
	if err := json.Unmarshal([]byte(js), &p); err != nil {
		t.Fatal(err)
	}
	a := newApproval(agent.ApprovalCommand, p, "a1", nil)
	if a.Title != "/bin/zsh -lc 'curl x'" || len(a.Access) != 1 || a.Access[0].Kind != agent.AccessNetwork || !a.Offers(agent.Allow) {
		t.Fatalf("approval = %+v", a)
	}

	p.Kind = "writeStdin"
	if a := newApproval(agent.ApprovalCommand, p, "a2", nil); a.Kind != agent.ApprovalTerminalInput {
		t.Fatalf("stdin approval kind = %s", a.Kind)
	}
}

func TestRequestsThatCannotBeShownOfferOnlyRefusals(t *testing.T) {
	var p approvalParams
	js := `{"command":"ls","additionalPermissions":{"teleport":true},"availableDecisions":["accept","acceptForSession","decline","cancel"]}`
	if err := json.Unmarshal([]byte(js), &p); err != nil {
		t.Fatal(err)
	}
	a := newApproval(agent.ApprovalCommand, p, "a1", nil)
	if !a.Partial || a.Offers(agent.Allow) || a.Offers(agent.AllowForSession) || !a.Offers(agent.Deny) || !a.Offers(agent.DenyAndStop) {
		t.Fatalf("options = %v", a.Options)
	}
	perm := approvalParams{Permissions: json.RawMessage(`{"teleport":true}`)}
	if a := newApproval(agent.ApprovalPermissions, perm, "a2", nil); len(a.Options) != 1 || a.Options[0] != agent.Deny {
		t.Fatalf("permission options = %v", a.Options)
	}
}

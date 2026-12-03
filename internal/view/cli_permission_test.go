package view

import (
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// A prompt-per-turn CLI agent shows the modes it cannot be held to greyed,
// a draft for it keeps the default it was given (never moved to Auto), and
// the session is not made until the user picks a mode it supports.
func TestADraftForACLIAgentOffersOnlyWhatItCanHold(t *testing.T) {
	const cli agent.Provider = "mycli"
	agent.RegisterProviderInfo(agent.ProviderInfo{ID: cli, Name: "My CLI", Protocol: agent.ProtocolCLI, Enabled: true})
	t.Cleanup(func() { agent.UnregisterProviderInfo(cli) })

	for _, o := range permissionOptions(cli) {
		want := o.Value != string(agent.PermissionAuto)
		if o.Disabled != want || (want && o.Detail != locales.PermissionUnsupported()) {
			t.Fatalf("option %+v", o)
		}
	}
	for _, o := range permissionOptions(agent.Claude) {
		if o.Disabled {
			t.Fatalf("a native agent's %q is greyed", o.Value)
		}
	}

	core := newFakeCore()
	core.providers = []agent.Provider{cli}
	m := NewModel(core)
	dir := t.TempDir()
	m.home = dir
	m.openNewSessionAt(dir)
	if s := m.draftSnapshot(); s.Permission == agent.PermissionAuto {
		t.Fatal("the draft was moved to Auto on its own")
	}
	if _, ok := m.sessionRequest(); ok || !strings.Contains(m.newSession.problem, "My CLI") {
		t.Fatalf("an unsupported mode was let through: %q", m.newSession.problem)
	}

	// Picking an unsupported mode is refused; picking Auto is the user's.
	m.newSession.problem = ""
	if !m.refuseUnsupported(cli, agent.PermissionAsk) || m.refuseUnsupported(cli, agent.PermissionAuto) {
		t.Fatal("refuseUnsupported is wrong")
	}
	m.newSession.permission, m.newSession.permissionOf = string(agent.PermissionAuto), cli
	req, ok := m.sessionRequest()
	if !ok || req.Permission != agent.PermissionAuto {
		t.Fatalf("request = %+v %v (%q)", req, ok, m.newSession.problem)
	}
	// Plan mode it cannot hold either.
	m.newSession.planMode = true
	if _, ok := m.sessionRequest(); ok {
		t.Fatal("plan mode was let through")
	}
}

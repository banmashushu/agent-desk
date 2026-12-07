package view

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestHandoffCrossFolderSameEngineAndTargetEnv(t *testing.T) {
	dirA := t.TempDir()
	dirB := filepath.Join(t.TempDir(), "other-repo")
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatalf("mkdir dirB: %v", err)
	}

	envs, err := config.OpenEnvironments(filepath.Join(t.TempDir(), "environments.json"))
	if err != nil {
		t.Fatalf("OpenEnvironments: %v", err)
	}
	if _, err := envs.Save(config.Environment{
		Path:        dirB,
		Name:        "OtherRepo",
		SetupScript: "go mod download",
		Env:         map[string]string{"TARGET_ONLY": "yes"},
	}); err != nil {
		t.Fatalf("add target env: %v", err)
	}

	src := agent.Snapshot{
		ID:         "sess-src",
		Title:      "API Refactor",
		Provider:   agent.Claude,
		Cwd:        dirA,
		Permission: agent.PermissionAsk,
		Items: []agent.Item{
			{ID: "u1", Kind: agent.ItemUser, Text: "Design the new RPC schema"},
			{ID: "a1", Kind: agent.ItemAgent, Text: "Schema draft is ready; next update client repo."},
		},
	}
	core := &fakeCore{
		sessions:  []agent.Snapshot{src},
		providers: []agent.Provider{agent.Claude, agent.Codex},
	}
	m := NewModel(core)
	m.settings.hooks = &Settings{Environments: envs}
	m.Select(src.ID)
	tt := newTester(t, m)

	// Open handoff modal and switch to the SAME engine (Claude) + target folder dirB via quick project chip.
	m.openHandoffDialog(src)
	tt.Frame()

	// Pick Claude (same engine) and click quick project chip "OtherRepo".
	if err := tt.Click(providerName(agent.Claude)); err != nil {
		t.Fatalf("pick same engine Claude: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.HandoffTargetFolder() + " OtherRepo"); err != nil {
		t.Fatalf("pick target project chip: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.HandoffCrossFolderBadge()) {
		t.Fatalf("expected cross-folder badge when target folder differs")
	}

	if err := tt.Click(locales.HandoffConfirm()); err != nil {
		t.Fatalf("click HandoffConfirm: %v", err)
	}
	tt.Frame()

	if len(core.requests) != 1 {
		t.Fatalf("requests = %+v, want 1", core.requests)
	}
	req := core.requests[0]
	if req.Provider != agent.Claude {
		t.Fatalf("provider = %q, want claude", req.Provider)
	}
	if filepath.Clean(req.Cwd) != filepath.Clean(dirB) {
		t.Fatalf("cwd = %q, want %q", req.Cwd, dirB)
	}
	if !slices.Contains(req.Env, "TARGET_ONLY=yes") || req.SetupScript != "go mod download" {
		t.Fatalf("target env not applied: env=%v setup=%q", req.Env, req.SetupScript)
	}
	sent := core.sentMessages()
	if len(sent) != 1 || !strings.Contains(sent[0].text, dirA) || !strings.Contains(sent[0].text, dirB) {
		t.Fatalf("handoff prompt should mention source and target folders, got %+v", sent)
	}
}

func TestHandoffRejectsNonExistentTargetFolderAndAllowsSingleProvider(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	src := agent.Snapshot{
		ID:         "sess-only",
		Title:      "Single Engine Task",
		Provider:   agent.Claude,
		Cwd:        dirA,
		Permission: agent.PermissionAsk,
		Items:      []agent.Item{{ID: "u1", Kind: agent.ItemUser, Text: "hi"}},
	}
	core := &fakeCore{
		sessions:  []agent.Snapshot{src},
		providers: []agent.Provider{agent.Claude}, // only one engine configured
	}
	m := NewModel(core)
	m.Select(src.ID)
	m.openHandoffDialog(src)
	if m.handoff.target != agent.Claude {
		t.Fatalf("single-provider handoff target = %q, want claude", m.handoff.target)
	}

	// Non-existent target directory must fail validation without creating a session.
	m.handoff.targetCwd = filepath.Join(dirB, "does-not-exist-xyz")
	m.executeHandoff(src)
	if len(core.requests) != 0 || !m.handoff.open || m.handoff.problem == "" {
		t.Fatalf("expected invalid folder rejection, requests=%v dialog=%+v", core.requests, m.handoff)
	}

	// Valid target directory succeeds even with a single provider.
	m.handoff.targetCwd = dirB
	m.executeHandoff(src)
	if len(core.requests) != 1 || filepath.Clean(core.requests[0].Cwd) != filepath.Clean(dirB) {
		t.Fatalf("expected cross-folder handoff to %q, got requests=%+v", dirB, core.requests)
	}
}

func TestSessionMenuCopyMarkdownSessionIDProviderIDAndFolder(t *testing.T) {
	cwd := t.TempDir()
	snap := agent.Snapshot{
		ID:         "desk-sess-123",
		ProviderID: "claude-thread-xyz",
		Title:      "Debug Export",
		Provider:   agent.Claude,
		Model:      "claude-sonnet",
		Cwd:        cwd,
		Items: []agent.Item{
			{ID: "u1", Kind: agent.ItemUser, Text: "Explain the bug"},
			{ID: "a1", Kind: agent.ItemAgent, Text: "It missed the mutex unlock."},
		},
	}

	// Verify Markdown formatter includes both Session ID and Provider Session ID.
	md := formatTranscriptMarkdown(snap, time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC))
	for _, want := range []string{"# Debug Export", "`desk-sess-123`", "`claude-thread-xyz`", "Explain the bug", "It missed the mutex unlock."} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown missing %q:\n%s", want, md)
		}
	}

	core := &fakeCore{
		sessions:  []agent.Snapshot{snap},
		providers: []agent.Provider{agent.Claude},
	}
	m := NewModel(core)
	m.Select(snap.ID)
	tt := newTester(t, m)

	clickMoreAction := func(label string) {
		t.Helper()
		if err := tt.Click(locales.SessionMoreActions()); err != nil {
			t.Fatalf("open session more menu: %v", err)
		}
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tt.Frame()
	}

	// 1. Copy as Markdown
	clickMoreAction(locales.CopyMarkdown())
	if got := tt.Clipboard(); !strings.Contains(got, "# Debug Export") || !strings.Contains(got, "It missed the mutex unlock.") {
		t.Fatalf("clipboard markdown = %q", got)
	}

	// 2. Copy Session ID
	clickMoreAction(locales.CopySessionID())
	if got := tt.Clipboard(); got != "desk-sess-123" {
		t.Fatalf("clipboard session id = %q, want desk-sess-123", got)
	}

	// 3. Copy Provider Thread ID
	clickMoreAction(locales.CopyProviderSessionID())
	if got := tt.Clipboard(); got != "claude-thread-xyz" {
		t.Fatalf("clipboard provider id = %q, want claude-thread-xyz", got)
	}

	// 4. Copy Folder Path
	clickMoreAction(locales.CopyFolderPath())
	if got := tt.Clipboard(); got != cwd {
		t.Fatalf("clipboard cwd = %q, want %q", got, cwd)
	}
}

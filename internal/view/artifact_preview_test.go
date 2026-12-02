package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestArtifactPreviewLinkAndInlinePlanCard(t *testing.T) {
	root := t.TempDir()
	prev := artifactExtraRoots
	artifactExtraRoots = []string{root}
	defer func() { artifactExtraRoots = prev }()

	planPath := filepath.Join(root, "implementation_plan.md")
	if err := os.WriteFile(planPath, []byte("# Implementation Plan\n\n- Step 1\n- Step 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Non-allowlisted file must be rejected.
	outside := filepath.Join(t.TempDir(), "secret.md")
	_ = os.WriteFile(outside, []byte("secret"), 0o600)
	if _, ok := resolveAllowlistedArtifactPath(outside); ok {
		t.Fatal("expected outside path to be rejected")
	}

	core := newFakeCore()
	core.sessions[0].Items = append(core.sessions[0].Items, agent.Item{
		ID:    "tool-plan-1",
		Kind:  agent.ItemTool,
		Title: "File " + planPath,
	})
	m := NewModel(core)
	tt := newTester(t, m)
	tt.Frame()

	// Inline plan card renders standalone with View + Approve buttons.
	if !tt.HasText("implementation_plan.md") || !tt.HasText(locales.ArtifactOpen()) || !tt.HasText(locales.ArtifactApprovePlan()) {
		t.Fatalf("missing inline plan card elements, texts=%q", tt.Texts())
	}

	// Clicking file:// link opens the Markdown artifact preview modal.
	slashed := filepath.ToSlash(planPath)
	fileURL := "file://" + slashed
	if !strings.HasPrefix(slashed, "/") {
		fileURL = "file:///" + slashed
	}
	m.HandleMarkdownLink(core.sessions[0], fileURL, false)
	tt.Advance(time.Second)
	if !m.artifactPreview.open || !m.artifactPreview.isPlan || m.artifactPreview.problem != "" {
		t.Fatalf("artifactPreview = %+v", m.artifactPreview)
	}

	// Clicking Approve & proceed sends confirmation and closes modal.
	m.approvePlanArtifact(core.sessions[0].ID)
	if m.artifactPreview.open {
		t.Fatal("expected artifact preview modal closed after approving plan")
	}
	if len(core.sent) != 1 || core.sent[0].text != locales.ArtifactPlanApprovedPrompt() {
		t.Fatalf("sent = %+v", core.sent)
	}
}

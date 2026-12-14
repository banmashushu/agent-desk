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

func TestAllowlistedBrainImageLinkOpensLightboxAndBlocksEscapes(t *testing.T) {
	brainRoot := t.TempDir()
	outsideDir := t.TempDir()
	workspaceDir := t.TempDir()

	prev := artifactExtraRoots
	artifactExtraRoots = []string{brainRoot}
	defer func() {
		artifactExtraRoots = prev
		invalidateArtifactPathCache()
	}()
	invalidateArtifactPathCache()

	pngBytes := makeTestPNG(t, 16, 12)
	convDir := filepath.Join(brainRoot, "conv-123")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatal(err)
	}

	exts := []string{".png", ".jpg", ".jpeg", ".gif", ".webp"}
	fileURLFor := func(p string) string {
		slashed := filepath.ToSlash(p)
		if !strings.HasPrefix(slashed, "/") {
			return "file:///" + slashed
		}
		return "file://" + slashed
	}

	core := &fakeCore{
		sessions: []agent.Snapshot{{
			ID:       "s1",
			Provider: agent.Antigravity,
			Cwd:      workspaceDir,
		}},
	}
	m := NewModel(core)
	fake := &fakeWebPreviewBrowser{}
	m.SetWebPreviewFactory(func() (WebPreviewBrowser, error) { return fake, nil })
	var externalURLs []string
	m.openExternal = func(u string) error {
		externalURLs = append(externalURLs, u)
		return nil
	}

	for _, ext := range exts {
		imgPath := filepath.Join(convDir, "shot"+ext)
		if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		m.imagePreview = imagePreviewState{}
		m.HandleMarkdownLink(core.sessions[0], fileURLFor(imgPath), false)
		realPath, _ := filepath.EvalSymlinks(imgPath)
		if !m.imagePreview.open || m.imagePreview.path != realPath {
			t.Fatalf("ext %s: expected native image lightbox open for %q, got %+v", ext, realPath, m.imagePreview)
		}
		if m.webPreview.active || len(fake.navigated) != 0 || len(externalURLs) != 0 {
			t.Fatalf("ext %s: brain image must not fall through to web preview or external opener", ext)
		}
	}

	// Cmd+Click on an allowlisted brain image opens via external opener.
	pngPath := filepath.Join(convDir, "shot.png")
	m.imagePreview = imagePreviewState{}
	m.HandleMarkdownLink(core.sessions[0], fileURLFor(pngPath), true)
	if m.imagePreview.open {
		t.Fatal("Cmd+Click should not open in-app lightbox")
	}
	if len(externalURLs) != 1 || !strings.HasPrefix(externalURLs[0], "file://") || !strings.HasSuffix(externalURLs[0], "/shot.png") {
		t.Fatalf("Cmd+Click externalURLs = %v", externalURLs)
	}

	// Symlink inside brain pointing outside must be rejected.
	outsidePNG := filepath.Join(outsideDir, "secret.png")
	if err := os.WriteFile(outsidePNG, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	escapedLink := filepath.Join(convDir, "escape.png")
	if err := os.Symlink(outsidePNG, escapedLink); err != nil {
		t.Fatal(err)
	}
	m.imagePreview = imagePreviewState{}
	externalURLs = nil
	m.HandleMarkdownLink(core.sessions[0], fileURLFor(escapedLink), false)
	if m.imagePreview.open || m.webPreview.active || len(externalURLs) != 0 {
		t.Fatalf("symlink escape must be ignored; img=%+v web=%v ext=%v", m.imagePreview, m.webPreview.active, externalURLs)
	}

	// Outside image file:// link must be rejected completely.
	m.HandleMarkdownLink(core.sessions[0], fileURLFor(outsidePNG), false)
	if m.imagePreview.open || m.webPreview.active || len(externalURLs) != 0 {
		t.Fatalf("outside image must be ignored; img=%+v web=%v ext=%v", m.imagePreview, m.webPreview.active, externalURLs)
	}
}

func TestHandleMarkdownLinkSecurityBoundary(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()

	wsFile := filepath.Join(workspace, "main.go")
	if err := os.WriteFile(wsFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	localHTML := filepath.Join(outside, "prototype.html")
	if err := os.WriteFile(localHTML, []byte("<h1>Prototype</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideSecret := filepath.Join(outside, "passwd")
	if err := os.WriteFile(outsideSecret, []byte("root:x:0:0"), 0o600); err != nil {
		t.Fatal(err)
	}

	core := &fakeCore{
		sessions: []agent.Snapshot{{
			ID:       "s1",
			Provider: agent.Claude,
			Cwd:      workspace,
		}},
	}
	m := NewModel(core)
	fake := &fakeWebPreviewBrowser{}
	m.SetWebPreviewFactory(func() (WebPreviewBrowser, error) { return fake, nil })
	var externalURLs []string
	m.openExternal = func(u string) error {
		externalURLs = append(externalURLs, u)
		return nil
	}

	fileURL := func(p string) string {
		slashed := filepath.ToSlash(p)
		if !strings.HasPrefix(slashed, "/") {
			return "file:///" + slashed
		}
		return "file://" + slashed
	}

	// Blocked links must never open Web Preview, external opener, code preview, artifact preview, or image preview.
	blocked := []string{
		"file:///etc/passwd",
		fileURL(outsideSecret),
		"missing.go",
		"does/not/exist.md",
		"../passwd",
		"javascript:alert(1)",
		fileURL(filepath.Join(outside, "nonexistent.html")),
	}
	for _, link := range blocked {
		for _, ext := range []bool{false, true} {
			m.HandleMarkdownLink(core.sessions[0], link, ext)
			if m.webPreview.active || len(fake.navigated) != 0 || len(externalURLs) != 0 || m.codePreview.open || m.artifactPreview.open || m.imagePreview.open {
				t.Fatalf("blocked link %q (external=%v) must be ignored; web=%v nav=%v ext=%v code=%v art=%v img=%v",
					link, ext, m.webPreview.active, fake.navigated, externalURLs, m.codePreview.open, m.artifactPreview.open, m.imagePreview.open)
			}
		}
	}

	// Allowed: http/https/mailto/tel
	m.HandleMarkdownLink(core.sessions[0], "https://example.com/docs", false)
	if !m.webPreview.active || len(fake.navigated) != 1 || fake.navigated[0] != "https://example.com/docs" {
		t.Fatalf("expected https link to open embedded preview; active=%v nav=%v", m.webPreview.active, fake.navigated)
	}
	m.HandleMarkdownLink(core.sessions[0], "mailto:dev@example.com", false)
	m.HandleMarkdownLink(core.sessions[0], "tel:+15551234", false)
	if len(externalURLs) != 2 || externalURLs[0] != "mailto:dev@example.com" || externalURLs[1] != "tel:+15551234" {
		t.Fatalf("expected mailto/tel external open, got %v", externalURLs)
	}

	// Allowed: verified existing local HTML file
	m.HandleMarkdownLink(core.sessions[0], fileURL(localHTML), false)
	if len(fake.navigated) != 2 || !strings.HasPrefix(fake.navigated[1], "file://") || !strings.HasSuffix(fake.navigated[1], "/prototype.html") {
		t.Fatalf("expected verified local HTML to open in web preview, nav=%v", fake.navigated)
	}

	// Allowed: valid workspace file
	m.HandleMarkdownLink(core.sessions[0], "main.go", false)
	if !m.codePreview.open || m.codePreview.relPath != "main.go" {
		t.Fatalf("expected workspace file main.go to open in code preview, got open=%v rel=%q", m.codePreview.open, m.codePreview.relPath)
	}
}

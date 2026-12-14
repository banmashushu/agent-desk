package view

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lobehub/lobe-mygo/pkg/display"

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

func testValidPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 30, G: 120, B: 220, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestChatMarkdownLocalImageLoaderAndCrossProjectLinks(t *testing.T) {
	cwd := t.TempDir()
	siblingProject := t.TempDir()
	outside := t.TempDir()
	pngData := testValidPNGBytes(t)

	localImg := filepath.Join(cwd, "shot.png")
	siblingDir := filepath.Join(siblingProject, "dist", "activity-rail")
	if err := os.MkdirAll(siblingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	siblingImg := filepath.Join(siblingDir, "native-hub.png")
	siblingLinkImg := filepath.Join(siblingDir, "native-narrow.png")
	outsideImg := filepath.Join(outside, "secret.png")
	for _, p := range []string{localImg, siblingImg, siblingLinkImg, outsideImg} {
		if err := os.WriteFile(p, pngData, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	escapedLink := filepath.Join(cwd, "escape.png")
	if err := os.Symlink(outsideImg, escapedLink); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	core := newFakeCore()
	core.sessions = []agent.Snapshot{
		{ID: "s-plugins", Title: "Plugins", Cwd: cwd, Status: agent.StatusDone, UpdatedAt: time.Now()},
		{ID: "s-gode", Title: "Gode", Cwd: siblingProject, Status: agent.StatusDone, UpdatedAt: time.Now()},
	}
	m := syncModel(core)
	var externalURLs []string
	m.openExternal = func(raw string) error {
		externalURLs = append(externalURLs, raw)
		return nil
	}

	roots := m.chatWorkspaceRoots(cwd)
	loader := chatMarkdownImageLoader(roots)

	// 1. Relative and absolute PNG inside active session cwd load cleanly.
	if src, err := loader("shot.png"); err != nil || src == nil {
		t.Fatalf("expected relative cwd image to load, got src=%v err=%v", src, err)
	}
	if src, err := loader(localImg); err != nil || src == nil {
		t.Fatalf("expected absolute cwd image to load, got src=%v err=%v", src, err)
	}

	// 2. Absolute PNG inside another registered Agent Desk project loads cleanly
	//    (including angle-bracketed Markdown paths).
	if src, err := loader("<" + siblingImg + ">"); err != nil || src == nil {
		t.Fatalf("expected sibling registered project image to load, got src=%v err=%v", src, err)
	}

	// 3. Relative path must NOT resolve against secondary projects; outside files,
	//    symlink escapes, and remote URLs must be rejected.
	for _, denied := range []string{
		"dist/activity-rail/native-hub.png",
		outsideImg,
		escapedLink,
		"https://example.com/pixel.png",
	} {
		if src, err := loader(denied); err == nil || src != nil {
			t.Fatalf("expected %q to be rejected by chatMarkdownImageLoader, got src=%v err=%v", denied, src, err)
		}
	}

	// 4. Clicking a cross-project image link opens the native lightbox; Cmd+Click opens externally.
	wantSiblingLinkImg := siblingLinkImg
	if resolved, err := filepath.EvalSymlinks(siblingLinkImg); err == nil {
		wantSiblingLinkImg = resolved
	}
	m.HandleMarkdownLink(core.sessions[0], "<"+siblingLinkImg+">", false)
	if !m.imagePreview.open || m.imagePreview.path != wantSiblingLinkImg {
		t.Fatalf("expected sibling image link to open lightbox at %q, got open=%v path=%q", wantSiblingLinkImg, m.imagePreview.open, m.imagePreview.path)
	}
	m.imagePreview = imagePreviewState{}
	m.HandleMarkdownLink(core.sessions[0], siblingLinkImg, true)
	if len(externalURLs) != 1 || !strings.HasPrefix(externalURLs[0], "file://") || !strings.HasSuffix(externalURLs[0], "/native-narrow.png") {
		t.Fatalf("expected Cmd+Click on sibling image to open external file URL, got %v", externalURLs)
	}

	// 5. Clicking an unregistered outside image or symlink escape remains blocked.
	m.imagePreview = imagePreviewState{}
	m.HandleMarkdownLink(core.sessions[0], outsideImg, false)
	m.HandleMarkdownLink(core.sessions[0], escapedLink, false)
	if m.imagePreview.open {
		t.Fatalf("expected outside/escaped image link to stay blocked, got %q", m.imagePreview.path)
	}
}

func TestRoutineGuardianApprovalNoteSuppressedAndWarningStyled(t *testing.T) {
	label, text, color := noteWords(agent.Item{
		ID:   "w1",
		Kind: agent.ItemNote,
		Code: agent.NoteWarning,
		Text: "Approaching context limit",
	})
	if label != locales.NoteLabel() || text != "Approaching context limit" || color != display.TagWarning {
		t.Fatalf("noteWords(NoteWarning) = (%q, %q, %v)", label, text, color)
	}

	core := newFakeCore()
	core.sessions = []agent.Snapshot{{
		ID:        "s1",
		Title:     "Codex",
		Provider:  agent.Codex,
		Cwd:       t.TempDir(),
		Status:    agent.StatusDone,
		UpdatedAt: time.Now(),
		Items: []agent.Item{
			{ID: "u1", Kind: agent.ItemUser, Text: "Verify page"},
			{ID: "n1", Kind: agent.ItemNote, Code: agent.NoteAgentError, Text: "Automatic approval review approved (risk: low, authorization: high): 仅读取本地 HTML"},
			{ID: "n2", Kind: agent.ItemNote, Code: agent.NoteWarning, Text: "Guardian flagged command"},
			{ID: "a1", Kind: agent.ItemAgent, Text: "Done."},
		},
	}}
	m := syncModel(core)
	tt := newTester(t, m)
	if tt.HasText("Automatic approval review approved") {
		t.Fatalf("routine guardian auto-approval note should be hidden from transcript")
	}
	if !tt.HasText("Guardian flagged command") {
		t.Fatalf("real NoteWarning should still render in transcript")
	}
}

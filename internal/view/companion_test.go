package view

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/buildinfo"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestCompanionOpensCreatesSessionAndAppliesInstructions(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.companionFallback = config.Companion{
		Name:               "kun",
		Provider:           agent.Codex,
		DeliverAutomations: true,
		Instructions:       "Track releases and coordinate agents.",
	}
	tt := newTester(t, m)
	if !tt.HasText("kun") {
		t.Fatalf("companion row missing from sidebar: %q", tt.Texts())
	}
	if err := tt.Click("kun"); err != nil {
		t.Fatalf("click companion: %v", err)
	}
	tt.Frame()
	compID := m.companionSessionID()
	if compID == "" || m.selected != compID {
		t.Fatalf("companion session not created/selected: compID=%q selected=%q", compID, m.selected)
	}
	// Companion session should not duplicate under project groups in sidebarItems.
	for _, it := range m.sidebarItems() {
		if it.row.ID == compID {
			t.Fatalf("companion session %q should not duplicate inside project groups", compID)
		}
	}
	// First turn prepends configured instructions.
	*m.draft(compID) = "Check Harbor release"
	if err := m.SendDraft(); err != nil {
		t.Fatal(err)
	}
	sent := core.sentMessages()
	if len(sent) != 1 || sent[0].sessionID != compID {
		t.Fatalf("sent = %+v", sent)
	}
	if sent[0].text == "Check Harbor release" {
		t.Fatalf("expected companion instructions to be applied on first turn: %q", sent[0].text)
	}
	// Settings modal opens and saves name changes.
	m.openCompanionSettings()
	tt.Frame()
	if !tt.HasText(locales.CompanionSettings()) {
		t.Fatalf("companion settings modal did not open: %q", tt.Texts())
	}
	m.companionDlg.name = "DotBoss"
	m.saveCompanionFromModal(true)
	if got := m.companionConfig().EffectiveName(); got != "DotBoss" {
		t.Fatalf("saved companion name = %q, want DotBoss", got)
	}
}

func TestCodexPetDetectionAndSpriteCrop(t *testing.T) {
	home := t.TempDir()
	petDir := filepath.Join(home, ".codex", "pets", "ikun")
	if err := os.MkdirAll(petDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Create a synthetic 2x2 spritesheet PNG with 24x24 sprites separated by transparent gaps.
	sheet := image.NewRGBA(image.Rect(0, 0, 80, 80))
	fill := func(x0, y0, x1, y1 int, c color.RGBA) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				sheet.SetRGBA(x, y, c)
			}
		}
	}
	fill(4, 6, 28, 30, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	fill(44, 6, 68, 30, color.RGBA{R: 50, G: 200, B: 50, A: 255})
	fill(4, 46, 28, 70, color.RGBA{R: 50, G: 50, B: 200, A: 255})
	sheetPath := filepath.Join(petDir, "spritesheet.png")
	f, err := os.Create(sheetPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, sheet); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	petJSON := `{"displayName":"鸡哥ikun","spritesheetPath":"spritesheet.png"}`
	if err := os.WriteFile(filepath.Join(petDir, "pet.json"), []byte(petJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	name, gotSheet, ok := detectCodexPet(home)
	if !ok || name != "鸡哥ikun" || gotSheet != sheetPath {
		t.Fatalf("detectCodexPet = (%q, %q, %v)", name, gotSheet, ok)
	}
	outPath, err := importCodexPetAvatar(home, gotSheet)
	if err != nil {
		t.Fatalf("importCodexPetAvatar: %v", err)
	}
	outF, err := os.Open(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer outF.Close()
	img, err := png.Decode(outF)
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	if b.Dx() != b.Dy() || b.Dx() < 24 || b.Dx() > 40 {
		t.Fatalf("cropped sprite bounds = %v, want centered square around first 24x24 frame", b)
	}
}

func TestGlobalApprovalShortcutsAndAboutVersion(t *testing.T) {
	r := newSettingsRig(t)
	r.core.replace([]agent.Snapshot{
		{
			ID: "s1", Title: "One", Provider: agent.Codex, Cwd: "/repo", Status: agent.StatusDone,
		},
		{
			ID: "s2", Title: "Two", Provider: agent.Claude, Cwd: "/repo", Status: agent.StatusWaiting,
			Approvals: []agent.Approval{{
				ID:      "ap-1",
				Kind:    agent.ApprovalCommand,
				Title:   "go test ./...",
				Options: []agent.Decision{agent.Allow, agent.Deny},
			}},
		},
	})

	r.m.Refresh()
	r.m.selected = "s1"
	tt := ui.NewTester(r.m.Root, 1280, 2600)

	// Sidebar footer shows build version badge.
	wantVer := buildinfo.Current().Label()
	if !tt.HasText(wantVer) {
		t.Fatalf("sidebar missing version badge %q: %q", wantVer, tt.Texts())
	}

	// ApproveNext resolves s2's pending approval even while s1 is selected.
	r.m.ApproveNext()
	if len(r.core.ctl.responses) != 1 || r.core.ctl.responses[0].sessionID != "s2" || r.core.ctl.responses[0].approvalID != "ap-1" || r.core.ctl.responses[0].decision != agent.Allow {
		t.Fatalf("responses after ApproveNext = %+v", r.core.ctl.responses)
	}

	// DenyNext picks Deny for pending approval.
	r.m.DenyNext()
	if len(r.core.ctl.responses) != 2 || r.core.ctl.responses[1].decision != agent.Deny {
		t.Fatalf("responses after DenyNext = %+v", r.core.ctl.responses)
	}

	// Open settings and confirm About section is rendered.
	r.m.OpenSettings()
	tt.Frame()
	if !tt.HasText(locales.SettingsAbout()) {
		t.Fatalf("settings page missing About section %q", locales.SettingsAbout())
	}
}

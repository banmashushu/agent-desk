package view

import (
	"os"
	"path/filepath"
	"testing"

	"agent-desk/locales"
)

func TestSkillsHubDiscoversCreatesAndSyncsToClaude(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	userSkillDir := filepath.Join(home, ".agents", "skills", "user-debug")
	if err := os.MkdirAll(userSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userSkillDir, "SKILL.md"), []byte("---\nname: user-debug\ndescription: Debug prod issues\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	core := newFakeCore()
	ss := core.Sessions()
	ss[0].Cwd = proj
	core.replace(ss)

	m := NewModel(core)
	m.home = home
	tt := newTester(t, m)

	if err := tt.Click(locales.SkillsNavTitle()); err != nil {
		t.Fatalf("click Skills nav: %v", err)
	}
	tt.Frame()
	if !m.skillsDlg.open || !tt.HasText("user-debug") {
		t.Fatalf("skills hub did not open or list user-debug: open=%v texts=%q", m.skillsDlg.open, tt.Texts())
	}

	// Create a new project skill.
	m.createSkillFile("release-check", "Verify releases", false)
	if _, err := os.Stat(filepath.Join(proj, ".agents", "skills", "release-check", "SKILL.md")); err != nil {
		t.Fatalf("created skill missing on disk: %v", err)
	}

	// Sync ~/.agents/skills -> ~/.claude/skills creates symlink.
	n, err := syncUserAgentSkillsToClaude(home)
	if err != nil || n != 1 {
		t.Fatalf("sync = %d, %v; want 1, nil", n, err)
	}
	dst := filepath.Join(home, ".claude", "skills", "user-debug")
	if info, err := os.Lstat(dst); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink at %s: info=%v err=%v", dst, info, err)
	}
	// Second sync is idempotent.
	if n2, err := syncUserAgentSkillsToClaude(home); err != nil || n2 != 0 {
		t.Fatalf("second sync = %d, %v; want 0, nil", n2, err)
	}
}

package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanAndMergeSkills(t *testing.T) {
	root := t.TempDir()
	projSkills := filepath.Join(root, ".agents", "skills")
	mygoDir := filepath.Join(projSkills, "mygo-maintenance")
	if err := os.MkdirAll(mygoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillMD := filepath.Join(mygoDir, "SKILL.md")
	if err := os.WriteFile(skillMD, []byte("---\nname: mygo-maintenance\ndescription: Maintain MyGo apps cleanly\n---\n# Body\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmdsDir := filepath.Join(root, ".claude", "commands")
	if err := os.MkdirAll(cmdsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdsDir, "deploy.md"), []byte("# Deploy\nShip the release to staging.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	disk := ScanSkillDirs(
		SkillDir{Path: projSkills, Source: "project"},
		SkillDir{Path: cmdsDir, Source: "project", Flat: true},
	)
	if len(disk) != 2 {
		t.Fatalf("disk skills = %+v", disk)
	}
	if disk[0].Name != "mygo-maintenance" || disk[0].Description != "Maintain MyGo apps cleanly" || disk[0].Path != skillMD {
		t.Fatalf("skill 0 = %+v", disk[0])
	}
	if disk[1].Name != "deploy" || disk[1].Description != "Ship the release to staging." {
		t.Fatalf("skill 1 = %+v", disk[1])
	}

	live := []Skill{
		{Name: "mygo-maintenance", Hint: "<pkg>", Source: "claude"},
		{Name: "compact", Description: "Compact history", Source: "builtin"},
	}
	merged := MergeSkills(disk, live)
	if len(merged) != 3 {
		t.Fatalf("merged = %+v", merged)
	}
	// Sorted alphabetically: compact, deploy, mygo-maintenance
	if merged[2].Name != "mygo-maintenance" || merged[2].Path != skillMD || merged[2].Hint != "<pkg>" {
		t.Fatalf("merged mygo-maintenance = %+v", merged[2])
	}
}

func TestUsageContextPercent(t *testing.T) {
	if _, ok := (Usage{}).ContextPercent(); ok {
		t.Fatal("zero window should report ok=false")
	}
	if pct, ok := (Usage{ContextUsed: 50_000, ContextWindow: 200_000}).ContextPercent(); !ok || pct != 25 {
		t.Fatalf("pct = %d, %v", pct, ok)
	}
	if pct, ok := (Usage{ContextUsed: 250_000, ContextWindow: 200_000}).ContextPercent(); !ok || pct != 100 {
		t.Fatalf("clamped pct = %d, %v", pct, ok)
	}
}

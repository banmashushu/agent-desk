package claude

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"agent-desk/internal/agent"
)

func TestInitializeCapturesSkillsAndMergesWithDisk(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, ".claude", "skills", "custom-audit")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: custom-audit\ndescription: Audit repo\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	d := &Driver{}
	d.rememberSkills(listSkills([]wireCommand{
		{Name: "compact", Description: "Compact history", Builtin: true},
		{Name: "bba:clarify", Description: "Draft questions", ArgumentHint: "<topic>"},
	}))
	skills, err := d.Skills(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(skills))
	for i, s := range skills {
		names[i] = s.Name
	}
	for _, want := range []string{"custom-audit", "compact", "bba:clarify"} {
		if !slices.Contains(names, want) {
			t.Errorf("missing skill %q in %v", want, names)
		}
	}
}

func TestResultReportsContextWindow(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	go func() { _ = s.Send(ctxT(t), "hi") }()
	p.read()
	rec.next(t, is[agent.TurnStarted])
	p.send(`{"type":"result","subtype":"success","is_error":false,"result":"ok","usage":{"input_tokens":100,"cache_creation_input_tokens":200,"cache_read_input_tokens":7700,"output_tokens":50},"modelUsage":{"claude-opus":{"contextWindow":200000}}}`)
	got := rec.next(t, is[agent.UsageReported]).(agent.UsageReported)
	if got.Usage.ContextUsed != 8000 || got.Usage.ContextWindow != 200000 {
		t.Fatalf("usage = %+v", got.Usage)
	}
	rec.next(t, is[agent.TurnEnded])
}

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

func TestExtraAgentSkillsInjectedIntoClaudeAndRewrittenOnInvoke(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := t.TempDir()

	// Project .agents/skills and .agent/skills + user ~/.agents/skills + a shadowed .claude/skills entry.
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(filepath.Join(cwd, ".claude", "skills", "shadowed", "SKILL.md"), "---\nname: shadowed\ndescription: Native claude skill\n---\n")
	mustWrite(filepath.Join(cwd, ".agents", "skills", "shadowed", "SKILL.md"), "---\nname: shadowed\ndescription: Duplicate in .agents\n---\n")
	mustWrite(filepath.Join(cwd, ".agents", "skills", "proj-agents", "SKILL.md"), "---\nname: proj-agents\ndescription: Project agents skill\n---\n")
	mustWrite(filepath.Join(cwd, ".agent", "skills", "proj-single", "SKILL.md"), "---\nname: proj-single\ndescription: Project singular agent skill\n---\n")
	mustWrite(filepath.Join(home, ".agents", "skills", "user-agents", "SKILL.md"), "---\nname: user-agents\ndescription: User agents skill\n---\n")

	d, f := testDriver(t, "initialize.jsonl")
	sess, err := d.Start(ctxT(t), agent.StartOptions{Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	args := f.specs[0].Args
	pi := slices.Index(args, "--append-system-prompt")
	if pi < 0 || pi+1 >= len(args) {
		t.Fatalf("expected --append-system-prompt in args: %v", args)
	}
	prompt := args[pi+1]
	for _, want := range []string{"proj-agents", "proj-single", "user-agents", "SKILL.md"} {
		if !containsString(prompt, want) {
			t.Errorf("appended prompt missing %q:\n%s", want, prompt)
		}
	}
	if containsString(prompt, "shadowed") {
		t.Errorf("native .claude skill should not be duplicated in appended prompt:\n%s", prompt)
	}
	userSkillsDir := filepath.Join(home, ".agents", "skills")
	di := slices.Index(args, "--add-dir")
	if di < 0 || di+1 >= len(args) || args[di+1] != userSkillsDir {
		t.Fatalf("expected --add-dir %q in args: %v", userSkillsDir, args)
	}

	// Non-native /skill and $skill rewrite cleanly; native commands stay untouched.
	extra, _ := extraAgentSkills(cwd)
	native := []agent.Skill{{Name: "compact"}}
	got := rewriteExtraSkillInvocation("/proj-agents check tests", extra, native)
	if !containsString(got, "proj-agents") || !containsString(got, "SKILL.md") || !containsString(got, "check tests") {
		t.Fatalf("rewritten /proj-agents = %q", got)
	}
	gotDollar := rewriteExtraSkillInvocation("$proj-single", extra, native)
	if !containsString(gotDollar, "proj-single") || !containsString(gotDollar, "SKILL.md") {
		t.Fatalf("rewritten $proj-single = %q", gotDollar)
	}
	if unchanged := rewriteExtraSkillInvocation("/compact", extra, native); unchanged != "/compact" {
		t.Fatalf("native /compact was rewritten: %q", unchanged)
	}
}

func containsString(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexString(s, sub) >= 0)
}

func indexString(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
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

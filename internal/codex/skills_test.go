package codex

import (
	"os"
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
)

func TestUserInputResolvesMentionsAndSkills(t *testing.T) {
	dir := t.TempDir()
	mainFile := filepath.Join(dir, "cmd", "main.go")
	if err := os.MkdirAll(filepath.Dir(mainFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skillPath := filepath.Join(dir, ".agents", "skills", "review", "SKILL.md")
	skills := []agent.Skill{{Name: "review", Path: skillPath}}

	items := userInputFor(dir, "Please run $review on @cmd/main.go and @missing.go and @../escape.go", nil, skills)
	var mentions, skillItems int
	for _, it := range items {
		switch it["type"] {
		case "mention":
			mentions++
			if it["path"] != mainFile || it["name"] != "main.go" {
				t.Errorf("mention = %v", it)
			}
		case "skill":
			skillItems++
			if it["name"] != "review" || it["path"] != skillPath {
				t.Errorf("skill = %v", it)
			}
		}
	}
	if mentions != 1 || skillItems != 1 {
		t.Fatalf("mentions=%d skills=%d in %v", mentions, skillItems, items)
	}
}

func TestSkillsListRPCAndCompact(t *testing.T) {
	th, s, rec := openThread(t)
	defer th.Close()

	// Context window tracking in thread/tokenUsage/updated.
	s.notify("thread/tokenUsage/updated", `{"threadId":"th-1","turnId":"t1","tokenUsage":{"total":{"inputTokens":5000,"cachedInputTokens":1000,"outputTokens":200},"last":{"totalTokens":40000},"modelContextWindow":200000}}`)
	u := rec.next(t, is[agent.UsageReported]).(agent.UsageReported).Usage
	if u.ContextUsed != 40000 || u.ContextWindow != 200000 {
		t.Fatalf("usage = %+v", u)
	}

	// Compact RPC.
	errs := make(chan error, 1)
	go func() { errs <- th.Compact(testCtx(t)) }()
	req := s.expect("thread/compact/start")
	if req["params"].(map[string]any)["threadId"] != "th-1" {
		t.Fatalf("compact params = %v", req)
	}
	s.reply(req, `{}`)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}

	// Skills RPC.
	d := driverFor(th.client)
	gotCh := make(chan []agent.Skill, 1)
	go func() {
		list, _ := d.Skills(testCtx(t), "/tmp/nonexistent-dir-codex-skills")
		gotCh <- list
	}()
	sReq := s.expect("skills/list")
	s.reply(sReq, `{"data":[{"cwd":"/tmp/nonexistent-dir-codex-skills","errors":[],"skills":[{"name":"audit","description":"Audit code","path":"/p/audit/SKILL.md","scope":"repo","enabled":true},{"name":"disabled-one","description":"Off","path":"/p/off/SKILL.md","scope":"repo","enabled":false}]}]}`)
	got := <-gotCh
	foundAudit, foundDisabled := false, false
	for _, sk := range got {
		if sk.Name == "audit" && sk.Path == "/p/audit/SKILL.md" {
			foundAudit = true
		}
		if sk.Name == "disabled-one" {
			foundDisabled = true
		}
	}
	if !foundAudit || foundDisabled {
		t.Fatalf("skills = %+v", got)
	}
}

func TestDriverSkillsCacheBoundedAndEvictsOldest(t *testing.T) {
	d := NewDriver(nil)
	total := maxCachedSkillCwds + 10
	for i := 0; i < total; i++ {
		cwd := filepath.Join("/tmp/worktree", string(rune('a'+(i/26))), string(rune('a'+(i%26))))
		d.rememberSkills(cwd, []agent.Skill{{Name: "sk"}})
	}
	d.mu.Lock()
	mapLen := len(d.skillsByCwd)
	orderLen := len(d.skillsCwdOrder)
	oldestKey := filepath.Join("/tmp/worktree", "a", "a")
	_, hasOldest := d.skillsByCwd[oldestKey]
	newestKey := filepath.Join("/tmp/worktree", string(rune('a'+((total-1)/26))), string(rune('a'+((total-1)%26))))
	_, hasNewest := d.skillsByCwd[newestKey]
	d.mu.Unlock()

	if mapLen != maxCachedSkillCwds || orderLen != maxCachedSkillCwds {
		t.Fatalf("cache size = (%d, %d), want (%d, %d)", mapLen, orderLen, maxCachedSkillCwds, maxCachedSkillCwds)
	}
	if hasOldest {
		t.Fatalf("expected oldest entry %q to be evicted", oldestKey)
	}
	if !hasNewest {
		t.Fatalf("expected newest entry %q to remain", newestKey)
	}

	// Refreshing an existing entry updates its recency without growing the map.
	firstKept := d.skillsCwdOrder[0]
	d.rememberSkills(firstKept, []agent.Skill{{Name: "sk-updated"}})
	d.rememberSkills("/tmp/worktree/brand-new", []agent.Skill{{Name: "sk-new"}})

	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.skillsByCwd) != maxCachedSkillCwds {
		t.Fatalf("cache size after refresh = %d, want %d", len(d.skillsByCwd), maxCachedSkillCwds)
	}
	if _, ok := d.skillsByCwd[firstKept]; !ok {
		t.Fatalf("refreshed key %q should not have been evicted", firstKept)
	}
}

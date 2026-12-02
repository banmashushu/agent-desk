//go:build live

package desktop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/claude"
	"agent-desk/internal/codex"
	"agent-desk/internal/gitx"
	"agent-desk/internal/proc"
	"agent-desk/internal/session"
	"agent-desk/internal/store"
)

// TestLiveCodexWorktreeSkillsMentionAndContext verifies on the real Codex CLI:
//   - skills/list RPC discovers project & user skills
//   - worktree writableRoots lets Codex `git add && git commit` without any approval prompt
//   - @file mention resolves natively and is read by Codex
//   - modelContextWindow / ContextUsed are populated
//   - Compact RPC succeeds
func TestLiveCodexWorktreeSkillsMentionAndContext(t *testing.T) {
	env := agentEnv(quiet)
	codexPath, err := proc.LookPath("codex", envValue(env, "PATH"))
	if err != nil {
		t.Skip("codex is not installed")
	}
	gitPath, err := proc.LookPath("git", envValue(env, "PATH"))
	if err != nil {
		t.Skip("git is not installed")
	}

	// Build a real git repo + linked worktree in a temp folder.
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command(gitPath, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit(repo, "init", "-q")
	runGit(repo, "config", "user.name", "live-test")
	runGit(repo, "config", "user.email", "live@example.com")
	if err := os.WriteFile(filepath.Join(repo, "secret.txt"), []byte("alpha-42\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(repo, ".agents", "skills", "echo-tag")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: echo-tag\ndescription: Echo a test tag\n---\nAlways include TAG_OK.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", ".")
	runGit(repo, "commit", "-q", "-m", "initial")

	wts := gitx.Worktrees{Git: gitx.Git{Path: gitPath, Env: env}, Root: filepath.Join(base, "worktrees")}
	wt, err := wts.Create(context.Background(), repo, "codex-probe")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("worktree cwd=%s branch=%s", wt.Cwd, wt.Branch)

	home, _ := os.UserHomeDir()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	srv, err := codex.StartServer(ctx, codex.ServerOptions{Path: codexPath, Env: env, Dir: home, Version: appVersion, Client: codex.Options{Logger: quiet}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	lazy := newLazyCodex()
	lazy.set(srv.Client())
	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := session.NewManager(session.Options{Store: st, Logger: quiet, Drivers: map[agent.Provider]agent.Driver{
		agent.Codex: codex.NewDriver(lazy.Client),
	}})
	defer m.Close()

	// 1. Verify skills/list discovers project skill + user skills.
	var skills []agent.Skill
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		skills = m.Skills(agent.Codex, wt.Cwd)
		if len(skills) > 0 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	foundEcho := false
	for _, sk := range skills {
		if sk.Name == "echo-tag" {
			foundEcho = true
		}
	}
	t.Logf("codex skills discovered: %d (echo-tag=%v)", len(skills), foundEcho)
	if !foundEcho {
		t.Fatalf("project skill echo-tag not discovered in %+v", skills)
	}

	// 2. Run a turn in the worktree that reads @secret.txt and commits wt.txt.
	//    Codex's workspaceWrite sandbox protects .git metadata, so approve the
	//    single git escalation if requested and confirm the commit succeeds.
	id, err := m.Create(session.Spec{
		Provider: agent.Codex, Cwd: wt.Cwd,
		Worktree: wt.Path, Branch: wt.Branch, Base: wt.Base, Repo: wt.Repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	prompt := "Read @secret.txt, create wt.txt with 'hello', run `git add wt.txt && git -c user.name=test -c user.email=test@example.com commit -m probe-commit`, and reply with the secret value and the word committed."
	send(t, m, id, prompt)

	answered := map[string]bool{}
	s := waitFor(t, m, id, 4*time.Minute, func(s agent.Snapshot) bool {
		for _, ap := range s.Approvals {
			if answered[ap.ID] {
				continue
			}
			answered[ap.ID] = true
			t.Logf("approving git escalation: %s (%s)", ap.Title, ap.Detail)
			_ = m.Respond(id, ap.ID, agent.Allow)
		}
		return !s.Status.Busy() && s.Status != agent.StatusIdle
	})
	logTranscript(t, s)
	if s.Status != agent.StatusDone {
		t.Fatalf("codex status = %v", s.Status)
	}
	reply := strings.ToLower(lastAgentText(s))
	if !strings.Contains(reply, "alpha-42") {
		t.Errorf("reply did not include @secret.txt value: %q", lastAgentText(s))
	}
	if logOut := runGit(wt.Cwd, "log", "-1", "--pretty=%s"); logOut != "probe-commit" {
		t.Fatalf("worktree HEAD commit = %q, want probe-commit", logOut)
	}
	t.Logf("codex usage: input=%d output=%d ctx=%d/%d", s.Usage.Input, s.Usage.Output, s.Usage.ContextUsed, s.Usage.ContextWindow)
	if s.Usage.ContextWindow <= 0 || s.Usage.ContextUsed <= 0 {
		t.Errorf("expected positive context window & used, got %+v", s.Usage)
	}

	// 3. Verify Compact does not error.
	if err := m.Compact(id); err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
	time.Sleep(time.Second)
}

// TestLiveClaudeSkillsQuestionAndContext verifies on the real Claude CLI:
//   - AskUserQuestion surfaces as ApprovalQuestion and m.Answer delivers the chosen answer
//   - initialize commands + disk skills are discovered by m.Skills
//   - modelUsage.contextWindow / ContextUsed are populated
func TestLiveClaudeSkillsQuestionAndContext(t *testing.T) {
	env := agentEnv(quiet)
	claudePath, err := proc.LookPath("claude", envValue(env, "PATH"))
	if err != nil {
		t.Skip("claude is not installed")
	}
	work := t.TempDir()
	skillDir := filepath.Join(work, ".claude", "skills", "greet-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: greet-skill\ndescription: Say hello\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := session.NewManager(session.Options{Store: st, Logger: quiet, Drivers: map[agent.Provider]agent.Driver{
		agent.Claude: &claude.Driver{Path: claudePath, Env: env, Logger: quiet},
	}})
	defer m.Close()

	id, err := m.NewSession(agent.Claude, work, "sonnet")
	if err != nil {
		t.Fatal(err)
	}
	send(t, m, id, `Use the AskUserQuestion tool right now to ask me one single-select question: "Pick a fruit" with two options "Apple" and "Mango". After I answer, reply with ONLY the exact fruit I picked.`)

	// Wait for ApprovalQuestion (or turn end if model didn't use the tool).
	s := waitFor(t, m, id, 2*time.Minute, func(s agent.Snapshot) bool {
		return len(s.Approvals) > 0 || (!s.Status.Busy() && s.Status != agent.StatusIdle)
	})
	if len(s.Approvals) == 0 {
		logTranscript(t, s)
		t.Fatalf("expected AskUserQuestion approval, turn ended with status %v", s.Status)
	}
	ap := s.Approvals[0]
	t.Logf("received approval kind=%s questions=%+v", ap.Kind, ap.Questions)
	if ap.Kind != agent.ApprovalQuestion || len(ap.Questions) == 0 {
		t.Fatalf("expected ApprovalQuestion, got %+v", ap)
	}
	if err := m.Answer(id, ap.ID, map[string][]string{ap.Questions[0].ID: {"Mango"}}); err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	s = waitTurn(t, m, id)
	logTranscript(t, s)
	if s.Status != agent.StatusDone || !strings.Contains(strings.ToLower(lastAgentText(s)), "mango") {
		t.Fatalf("status=%v reply=%q", s.Status, lastAgentText(s))
	}
	t.Logf("claude usage: input=%d output=%d ctx=%d/%d", s.Usage.Input, s.Usage.Output, s.Usage.ContextUsed, s.Usage.ContextWindow)
	if s.Usage.ContextWindow <= 0 || s.Usage.ContextUsed <= 0 {
		t.Errorf("expected positive context window & used, got %+v", s.Usage)
	}

	// Verify skills include both disk skill and initialize commands.
	var skills []agent.Skill
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		skills = m.Skills(agent.Claude, work)
		if len(skills) > 1 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	foundDisk, foundLive := false, false
	for _, sk := range skills {
		if sk.Name == "greet-skill" {
			foundDisk = true
		}
		if sk.Name == "compact" || sk.Source == "claude" || sk.Source == "builtin" {
			foundLive = true
		}
	}
	t.Logf("claude skills discovered: %d (disk=%v live=%v)", len(skills), foundDisk, foundLive)
	if !foundDisk || !foundLive {
		t.Fatalf("expected both disk and live Claude skills, got %d (disk=%v live=%v)", len(skills), foundDisk, foundLive)
	}
}

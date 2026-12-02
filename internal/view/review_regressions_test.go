package view

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestPredictorReusesSessionEnvironmentAfterProjectEdit(t *testing.T) {
	dir := t.TempDir()
	st, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := config.OpenEnvironments(filepath.Join(dir, "environments.json"))
	if err != nil {
		t.Fatal(err)
	}
	saved, err := profiles.Save(config.Environment{
		Path: dir, Name: "EnvA", Env: map[string]string{"ANTHROPIC_BASE_URL": "https://a.invalid"},
	})
	if err != nil {
		t.Fatal(err)
	}

	core := newFakeCore()
	s := core.Sessions()[0]
	s.Status = agent.StatusDone
	s.Provider = agent.Claude
	s.Cwd = dir
	s.Env = []string{"ANTHROPIC_BASE_URL=https://a.invalid"}
	s.Items = []agent.Item{
		{Kind: agent.ItemUser, ID: "u", Text: "Private transcript from A"},
		{Kind: agent.ItemAgent, ID: "a", Text: "Finished."},
	}
	core.replace([]agent.Snapshot{s})

	m := syncModel(core)
	m.UseSettings(Settings{Store: st, Environments: profiles, Locale: func() string { return "en" }})

	// Mutate project environment to B after session was created with A.
	saved.Env = map[string]string{"ANTHROPIC_BASE_URL": "https://b.invalid"}
	if _, err := profiles.Save(saved); err != nil {
		t.Fatal(err)
	}

	var gotEnv []string
	m.SetPredictors(map[agent.Provider]Predictor{
		agent.Claude: func(_ context.Context, _ string, env []string) (string, error) {
			gotEnv = slices.Clone(env)
			return "Continue", nil
		},
	})
	newTester(t, m).Frame()
	if !slices.Equal(gotEnv, []string{"ANTHROPIC_BASE_URL=https://a.invalid"}) {
		t.Fatalf("predictor env = %v, want session's original A env", gotEnv)
	}
}

func TestApproveNextRefusesSessionLevelOnlyApproval(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Provider = agent.Antigravity
	sessions[0].Approvals = []agent.Approval{{
		ID:      "read",
		Kind:    agent.ApprovalTool,
		Title:   "Read fixture",
		Options: []agent.Decision{agent.AllowForSession, agent.Deny},
	}}
	core.replace(sessions)
	m := NewModel(core)
	m.ApproveNext()
	if len(core.control().responses) != 0 {
		t.Fatalf("ApproveNext should not answer an approval without single-use Allow; got %+v", core.control().responses)
	}
}

func TestSkillsHubCreateAndSaveProtectExistingAndExternalEdits(t *testing.T) {
	cwd := t.TempDir()
	dir := filepath.Join(cwd, ".agents", "skills", "release-check")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "SKILL.md")
	orig := "---\nname: release-check\ndescription: existing\n---\n\nCarefully maintained instructions.\n"
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = cwd
	core.replace(sessions)
	m := NewModel(core)
	m.home = t.TempDir()
	m.OpenSkillsHub()

	// Creating another skill that maps to the same slug must not overwrite SKILL.md.
	m.createSkillFile(sanitizeSkillSlug("Release Check"), "duplicate", false)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != orig {
		t.Fatalf("createSkillFile overwrote existing skill:\n%s", got)
	}

	// External disk modification after opening must prevent Hub Save from clobbering it.
	tt := newTester(t, m)
	m.skillsDlg.content = orig + "hub draft\n"
	tt.Frame()
	external := orig + "external edit\n"
	if err := os.WriteFile(path, []byte(external), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(locales.EnvSave()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != external {
		t.Fatalf("Save overwrote external change:\n%s", got)
	}
}

func TestCrossEngineReviewEmbedsUncommittedAndUntrackedDiffSnapshot(t *testing.T) {
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not found")
	}
	dir := t.TempDir()
	g := gitx.Git{Path: bin, Env: []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}}
	runGit := func(args ...string) {
		cmd := exec.Command(bin, append([]string{"-c", "user.name=Test", "-c", "user.email=t@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Dir, cmd.Env = dir, g.Env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	runGit("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "anchor.txt"), []byte("anchor\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "anchor.txt")
	runGit("commit", "-qm", "base")
	if err := os.WriteFile(filepath.Join(dir, "anchor.txt"), []byte("UNCOMMITTED PARENT BODY\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("UNTRACKED PARENT BODY\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ch, err := g.Changes(context.Background(), dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	s := core.Sessions()[0]
	core.changes = map[string]changes.Result{s.ID: {State: changes.Ready, Changes: ch}}
	m := NewModel(core)
	m.launchCrossEngineReview(s, agent.Codex, ch.Files)
	if len(core.handed) != 1 {
		t.Fatalf("handed = %d, want 1", len(core.handed))
	}
	prompt := core.handed[0].task
	if !strings.Contains(prompt, "UNCOMMITTED PARENT BODY") || !strings.Contains(prompt, "UNTRACKED PARENT BODY") {
		t.Fatalf("cross-engine review prompt missing embedded diff snapshot:\n%s", prompt)
	}
}

func TestMergeDialogRejectsFailedPreviewAndShowsTruncation(t *testing.T) {
	core := mergeCore()
	core.changes = map[string]changes.Result{"kid": {State: changes.Failed}}
	m := NewModel(core)
	tt := newTester(t, m)
	if err := tt.Click(locales.MergeChild() + " Parser"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if tt.HasText(locales.MergePreviewEmpty()) {
		t.Fatal("failed preview must not be labelled empty")
	}
	if !tt.HasText(locales.ChangesFailed()) {
		t.Fatalf("expected failure message in merge preview; texts=%v", tt.Texts())
	}
	_ = tt.Click(locales.MergeConfirm())
	if len(core.mergedIDs) != 0 {
		t.Fatalf("failed preview must not be confirmable; merged=%v", core.mergedIDs)
	}
}

func TestComposerSuggestionRegressions(t *testing.T) {
	tabAccept := func(t *testing.T, tt *ui.Tester, m *Model, id string) string {
		t.Helper()
		if err := tt.Click(locales.ComposerPlaceholder()); err != nil {
			t.Fatal(err)
		}
		tt.Key(0, ui.KeyTab)
		tt.Frame()
		return *m.draft(id)
	}

	t.Run("failed turn independent passing tool does not mask earlier failure", func(t *testing.T) {
		core := newFakeCore()
		s := core.Sessions()[0]
		s.Provider = agent.Codex
		s.Status = agent.StatusFailed
		s.Items = []agent.Item{
			{Kind: agent.ItemUser, ID: "u", Text: "Run tests"},
			{Kind: agent.ItemAgent, ID: "a", Text: "Running both suites."},
			{Kind: agent.ItemTool, ID: "t1", Title: "go test ./unit", Failed: true},
			{Kind: agent.ItemTool, ID: "t2", Title: "go test ./integration"},
			{Kind: agent.ItemNote, ID: "n", Code: agent.NoteAgentError, Text: "turn limit"},
		}
		core.replace([]agent.Snapshot{s})
		m := syncModel(core)
		if got := tabAccept(t, newTester(t, m), m, s.ID); !strings.Contains(got, "./unit") {
			t.Fatalf("accepted = %q, want reference to ./unit", got)
		}
	})

	t.Run("tool-only failed turn and completed tool-only retry", func(t *testing.T) {
		core := newFakeCore()
		s := core.Sessions()[0]
		s.Provider = agent.Codex
		s.Status = agent.StatusFailed
		s.Items = []agent.Item{
			{Kind: agent.ItemUser, ID: "u1", Text: "Build"},
			{Kind: agent.ItemTool, ID: "t1", Title: "go build ./...", Failed: true},
			{Kind: agent.ItemNote, ID: "n1", Code: agent.NoteAgentError, Text: "turn limit"},
		}
		core.replace([]agent.Snapshot{s})
		m := syncModel(core)
		tt := newTester(t, m)
		if got := tabAccept(t, tt, m, s.ID); !strings.Contains(got, "go build") {
			t.Fatalf("tool-only failed turn accepted = %q", got)
		}
		*m.draft(s.ID) = ""
		s = s.WithItem(agent.Item{Kind: agent.ItemUser, ID: "u2", Text: "Retry"})
		s = s.WithItem(agent.Item{Kind: agent.ItemTool, ID: "t2", Title: "go build ./...", Text: "ok"})
		s.Status = agent.StatusDone
		core.replace([]agent.Snapshot{s})
		m.Refresh()
		tt.Frame()
		if got := tabAccept(t, tt, m, s.ID); got != "" {
			t.Fatalf("completed tool-only retry carried stale failure suggestion: %q", got)
		}
	})

	t.Run("waits for background work and omits recovered failures on completed turn", func(t *testing.T) {
		core := newFakeCore()
		s := core.Sessions()[0]
		s.Provider = agent.Claude
		s.Status = agent.StatusDone
		s.ReportDue = true
		s.Items = []agent.Item{
			{Kind: agent.ItemUser, ID: "u", Text: "Fix file"},
			{Kind: agent.ItemTool, ID: "t1", Title: "read src/archived.go", Failed: true},
			{Kind: agent.ItemTool, ID: "t2", Title: "go test ./...", Text: "passed"},
			{Kind: agent.ItemAgent, ID: "a", Text: "Fixed and tested."},
		}
		core.replace([]agent.Snapshot{s})
		m := syncModel(core)
		calls := 0
		var seenPrompt string
		m.SetPredictors(map[agent.Provider]Predictor{
			agent.Claude: func(_ context.Context, prompt string, _ []string) (string, error) {
				calls++
				seenPrompt = prompt
				return "Review the patch.", nil
			},
		})
		tt := newTester(t, m)
		if calls != 0 {
			t.Fatalf("predictor ran %d times while ReportDue=true", calls)
		}
		s.ReportDue = false
		core.replace([]agent.Snapshot{s})
		m.Refresh()
		tt.Frame()
		if calls != 1 {
			t.Fatalf("predictor ran %d times once idle, want 1", calls)
		}
		if strings.Contains(seenPrompt, "Failed tool:") {
			t.Fatalf("completed-turn predictor prompt included recovered failure:\n%s", seenPrompt)
		}
	})

	t.Run("recomputes local fallback when changes arrive after predictor error", func(t *testing.T) {
		core := newFakeCore()
		s := core.Sessions()[0]
		s.Provider = agent.Claude
		s.Status = agent.StatusDone
		s.Items = []agent.Item{
			{Kind: agent.ItemUser, ID: "u", Text: "Fix bug"},
			{Kind: agent.ItemAgent, ID: "a", Text: "Fixed."},
		}
		core.replace([]agent.Snapshot{s})
		core.changes = map[string]changes.Result{s.ID: {State: changes.Loading}}
		m := syncModel(core)
		calls := 0
		m.SetPredictors(map[agent.Provider]Predictor{
			agent.Claude: func(context.Context, string, []string) (string, error) {
				calls++
				return "", errors.New("offline")
			},
		})
		tt := newTester(t, m)
		core.changes[s.ID] = changes.Result{State: changes.Ready, Changes: gitx.Changes{Files: []gitx.FileChange{{Path: "app.go"}}}}
		tt.Frame()
		got := tabAccept(t, tt, m, s.ID)
		if calls != 1 || !strings.Contains(got, "app.go") {
			t.Fatalf("calls=%d accepted=%q, want calls=1 and fallback mentioning app.go", calls, got)
		}
	})
}

func TestDiffModalHunkRevertPreservesTrailingSpacesLargeHunksAndNewFiles(t *testing.T) {
	// 1. Trailing spaces preserved verbatim.
	trailingRaw := "diff --git a/note.md b/note.md\nindex 111..222 100644\n--- a/note.md\n+++ b/note.md\n@@ -1,2 +1,2 @@\n-line with two spaces  \n+replacement\n next\n"
	hunks := extractRawHunkPatches(trailingRaw, "note.md", false)
	if len(hunks) != 1 || !strings.Contains(hunks[0], "-line with two spaces  \n") {
		t.Fatalf("trailing spaces lost in raw hunk patch: %q", hunks)
	}

	// 2. Large hunk (>2000 lines) stays complete, never truncated by modal display cap.
	var large strings.Builder
	large.WriteString("diff --git a/big.txt b/big.txt\n--- a/big.txt\n+++ b/big.txt\n@@ -1 +1,2101 @@\n-anchor\n+prefix\n")
	for range 2100 {
		large.WriteString("+line\n")
	}
	bigHunks := extractRawHunkPatches(large.String(), "big.txt", false)
	if len(bigHunks) != 1 || strings.Count(bigHunks[0], "\n") < 2105 {
		t.Fatalf("large hunk truncated: len=%d lines=%d", len(bigHunks), strings.Count(bigHunks[0], "\n"))
	}

	// 3. Added file preserves new file mode and --- /dev/null header.
	addedRaw := "diff --git a/added.txt b/added.txt\nnew file mode 100644\n--- /dev/null\n+++ b/added.txt\n@@ -0,0 +1,1 @@\n+one\n"
	addedHunks := extractRawHunkPatches(addedRaw, "added.txt", false)
	if len(addedHunks) != 1 || !strings.Contains(addedHunks[0], "--- /dev/null\n+++ b/added.txt\n") {
		t.Fatalf("added file header lost: %q", addedHunks)
	}

	// 4. Truncated final hunk at EOF is withheld rather than yielding a corrupt patch.
	cutRaw := "diff --git a/cut.txt b/cut.txt\n--- a/cut.txt\n+++ b/cut.txt\n@@ -1 +1 @@\n-anchor\n+" + strings.Repeat("x", 100)
	cutHunks := extractRawHunkPatches(cutRaw, "cut.txt", true)
	if len(cutHunks) != 1 || cutHunks[0] != "" {
		t.Fatalf("expected truncated final hunk to be withheld, got %q", cutHunks)
	}
}

func TestSkillsHubConcurrentSavesNeverBothSucceed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "SKILL.md")
	orig := "---\nname: test\n---\norig\n"
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	res := make(chan error, 2)
	for _, s := range []string{"one\n", "two\n"} {
		go func(suffix string) {
			<-start
			res <- saveSkillFile(path, orig, orig+suffix)
		}(s)
	}
	close(start)
	a, b := <-res, <-res
	if a == nil && b == nil {
		t.Fatal("two overlapping saves from the same baseline both reported success")
	}
	if a != nil && b != nil {
		t.Fatalf("both saves failed: a=%v b=%v", a, b)
	}
}

func TestCrossEngineReviewFitsWithinOrchestratorPromptLimit(t *testing.T) {
	core := newFakeCore()
	s := core.Sessions()[0]
	huge := "diff --git a/big.txt b/big.txt\n--- a/big.txt\n+++ b/big.txt\n@@ -1 +1 @@\n-old\n+UNCOMMITTED_BODY " + strings.Repeat("x", 45000) + "\n" +
		"diff --git a/new.txt b/new.txt\nnew file mode 100644\n--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1,1 @@\n+UNTRACKED_BODY\n"
	core.changes = map[string]changes.Result{
		s.ID: {State: changes.Ready, Changes: gitx.Changes{
			Files: []gitx.FileChange{{Path: "big.txt", Status: "modified", Added: 1, Deleted: 1}, {Path: "new.txt", Status: "added", Added: 1, Untracked: true}},
			Patch: huge,
		}},
	}
	m := NewModel(core)
	m.launchCrossEngineReview(s, agent.Codex, core.changes[s.ID].Changes.Files)
	if len(core.handed) != 1 {
		t.Fatalf("handed = %d, want 1", len(core.handed))
	}
	p := core.handed[0].task
	if len(p) > 32<<10 {
		t.Fatalf("cross-review prompt %d bytes exceeds 32 KiB orchestrator limit", len(p))
	}
	if !strings.Contains(p, "UNCOMMITTED_BODY") || !strings.Contains(p, "UNTRACKED_BODY") {
		t.Fatalf("fair-share cross-review prompt omitted one of the changed files")
	}
}

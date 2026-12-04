package desktop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
)

// diffRepo is a temporary repository with one commit, and the git that
// AgentDiff runs, with no user or system configuration.
type diffRepo struct {
	dir  string
	base string
	git  gitx.Git
}

func newDiffRepo(t *testing.T) *diffRepo {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	r := &diffRepo{dir: t.TempDir(), git: gitx.Git{Path: path, Env: []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "LC_ALL=C",
	}}}
	r.run(t, "init", "-q", "-b", "main")
	r.write(t, "tracked.txt", "one\ntwo\n")
	r.write(t, "staged.txt", "staged before\n")
	r.write(t, ".gitignore", "*.log\n")
	r.run(t, "add", ".")
	r.run(t, "commit", "-qm", "base")
	r.base = r.run(t, "rev-parse", "HEAD")
	return r
}

func (r *diffRepo) run(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command(r.git.Path, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
	cmd.Dir, cmd.Env = r.dir, r.git.Env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *diffRepo) write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (r *diffRepo) diff(t *testing.T) string {
	t.Helper()
	out, err := renderAgentDiff(context.Background(), r.git, r.dir, r.base)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAgentDiffShowsAWorktreeWithOnlyANewFile(t *testing.T) {
	r := newDiffRepo(t)
	if got := r.diff(t); got != "" {
		t.Fatalf("clean worktree diff = %q", got)
	}
	r.write(t, "new-note.txt", "hello note\n")
	got := r.diff(t)
	for _, want := range []string{"1 files changed", "A new-note.txt (+1 -0, untracked)", "+++ b/new-note.txt", "+hello note"} {
		if !strings.Contains(got, want) {
			t.Fatalf("diff lacks %q:\n%s", want, got)
		}
	}
}

func TestAgentDiffShowsCommittedStagedUnstagedAndNewButNotIgnored(t *testing.T) {
	r := newDiffRepo(t)
	r.write(t, "committed.txt", "committed after base\n")
	r.run(t, "add", "committed.txt")
	r.run(t, "commit", "-qm", "child commit")
	r.write(t, "staged.txt", "staged after\n")
	r.run(t, "add", "staged.txt")
	r.write(t, "tracked.txt", "one\nTWO\n")
	r.write(t, "new-note.txt", "new\n")
	r.write(t, "debug.log", "ignored noise\n")
	got := r.diff(t)
	for _, want := range []string{"4 files changed", "A committed.txt", "M staged.txt", "M tracked.txt", "A new-note.txt (+1 -0, untracked)",
		"+committed after base", "+staged after", "+TWO", "+new"} {
		if !strings.Contains(got, want) {
			t.Fatalf("diff lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "debug.log") || strings.Contains(got, "ignored noise") {
		t.Fatalf("an ignored file is in the diff:\n%s", got)
	}
}

func TestAgentDiffCutsALargePatchButListsEveryFile(t *testing.T) {
	r := newDiffRepo(t)
	r.write(t, "a-big.txt", strings.Repeat("generated line of a large change\n", 5000))
	r.write(t, "z-small.txt", "small\n")
	got := r.diff(t)
	if !strings.Contains(got, "A a-big.txt (+5000 -0, untracked)") || !strings.Contains(got, "A z-small.txt (+1 -0, untracked)") {
		t.Fatalf("not every file is listed:\n%.600s", got)
	}
	if !strings.Contains(got, "patch truncated; all 2 changed files are listed above") {
		t.Fatalf("the cut is not said:\n%.600s", got[len(got)-200:])
	}
	if len(got) > maxAgentDiffChars+200 {
		t.Fatalf("diff is %d bytes, over the limit", len(got))
	}
}

func TestAgentDiffSaysWhenGitxCutANewFile(t *testing.T) {
	r := newDiffRepo(t)
	// Longer than gitx reads of one new file, in few lines.
	r.write(t, "huge.txt", strings.Repeat(strings.Repeat("x", 1023)+"\n", 300))
	got := r.diff(t)
	if !strings.Contains(got, "A huge.txt") || !strings.Contains(got, "patch incomplete") || !strings.Contains(got, "patch truncated") {
		t.Fatalf("diff does not say the new file was cut:\n%.400s", got)
	}
}

func TestAgentDiffKeepsToTheCallersTreeAndTheChildsBase(t *testing.T) {
	r := newDiffRepo(t)
	r.write(t, "child-commit.txt", "child\n")
	r.run(t, "add", "child-commit.txt")
	r.run(t, "commit", "-qm", "child")
	r.write(t, "new-note.txt", "new\n")
	cp := newWorkspaceControlPlane(nil)
	cp.sessions = func() []agent.Snapshot {
		return []agent.Snapshot{
			{ID: "parent", Cwd: t.TempDir()},
			{ID: "child", ParentID: "parent", Cwd: r.dir, Base: r.base},
			{ID: "stranger", Cwd: t.TempDir()},
		}
	}
	cp.gitOverride = &r.git
	got, err := cp.AgentDiff("parent", "child")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "A child-commit.txt") || !strings.Contains(got, "A new-note.txt") {
		t.Fatalf("child diff from its base:\n%s", got)
	}
	if _, err := cp.AgentDiff("stranger", "child"); err == nil {
		t.Fatal("a session outside the tree read the child's diff")
	}
}

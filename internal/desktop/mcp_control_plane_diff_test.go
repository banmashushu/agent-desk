package desktop

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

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
	r.write(t, "tracked.txt", strings.Repeat("generated line of a large tracked change\n", 3000))
	r.write(t, "a-big.txt", strings.Repeat("generated line of a large change\n", 5000))
	r.write(t, "z-small.txt", "small\n")
	got := r.diff(t)
	if len(got) > maxAgentDiffChars {
		t.Fatalf("diff is %d bytes, over %d", len(got), maxAgentDiffChars)
	}
	// The new files' 5001 lines were not read: the total is a lower bound,
	// and says so.
	header, _, _ := strings.Cut(got, "\n")
	if header != "3 files changed, at least +3000 -2 (2 new files not fully read)" {
		t.Fatalf("header = %q", header)
	}
	for _, want := range []string{"M tracked.txt (+3000 -2)", "A a-big.txt (not all read, untracked, patch incomplete)", "A z-small.txt (not all read, untracked, patch incomplete)",
		"patch truncated; all 3 changed files are listed above"} {
		if !strings.Contains(got, want) {
			t.Fatalf("diff lacks %q:\n%.800s", want, got)
		}
	}
	if !utf8.ValidString(got) {
		t.Fatal("diff is not valid UTF-8")
	}
}

func TestAgentDiffOfHundredsOfLongNamesStaysWithinItsBudget(t *testing.T) {
	r := newDiffRepo(t)
	// 400 new files, each name 96 bytes with multibyte letters: the names
	// alone are over the budget.
	for i := 0; i < 400; i++ {
		name := fmt.Sprintf("%03d-%s", i, strings.Repeat("文档", 15)) // 4 + 90 bytes
		name += strings.Repeat("x", 96-len(name)-len(".t")) + ".t"
		r.write(t, name, "")
	}
	got := r.diff(t)
	if len(got) > maxAgentDiffChars {
		t.Fatalf("diff is %d bytes, over %d", len(got), maxAgentDiffChars)
	}
	if !utf8.ValidString(got) {
		t.Fatal("diff is not valid UTF-8")
	}
	if !strings.HasPrefix(got, "400 files changed") {
		t.Fatalf("diff does not count every file: %.80q", got)
	}
	listed := strings.Count(got, "\n A ")
	if listed == 0 || listed >= 400 {
		t.Fatalf("%d files listed", listed)
	}
	if want := fmt.Sprintf("%d more files not listed (%d listed)", 400-listed, listed); !strings.Contains(got, want) {
		t.Fatalf("diff lacks %q", want)
	}
	if strings.Contains(got, "all 400 changed files are listed") {
		t.Fatal("diff claims a full list it does not give")
	}
}

func TestFormatAgentDiffFitsItsBudget(t *testing.T) {
	small := gitx.ChangeSummary{Files: []gitx.FileChange{{Path: "a.txt", Status: "modified", Added: 1, Deleted: 1}}, Patch: "+x\n-y\n"}
	if got := formatAgentDiff(small, maxAgentDiffChars); strings.Contains(got, "not listed") || strings.Contains(got, "truncated") || !strings.Contains(got, " M a.txt (+1 -1)") {
		t.Fatalf("a small diff = %q", got)
	}
	// A patch of multibyte text far over the budget.
	long := gitx.ChangeSummary{Files: small.Files, Patch: strings.Repeat("+界面文字é\n", 20000)}
	for _, budget := range []int{maxAgentDiffChars, 1001, 1002, 1003} {
		got := formatAgentDiff(long, budget)
		if len(got) > budget || !utf8.ValidString(got) || !strings.Contains(got, "all 1 changed files are listed above") {
			t.Fatalf("budget %d: %d bytes, valid %v, tail %q", budget, len(got), utf8.ValidString(got), got[max(0, len(got)-80):])
		}
	}
	// A list alone over the budget, no patch.
	var many gitx.ChangeSummary
	for i := 0; i < 2000; i++ {
		many.Files = append(many.Files, gitx.FileChange{Path: fmt.Sprintf("目录/%04d-long-file-name.txt", i), Status: "added", Untracked: true})
	}
	many.ListTruncated = true
	got := formatAgentDiff(many, maxAgentDiffChars)
	if len(got) > maxAgentDiffChars || !utf8.ValidString(got) || !strings.HasPrefix(got, "at least 2000 files changed") ||
		!strings.Contains(got, "more files not listed") || strings.Contains(got, "listed above") {
		t.Fatalf("list-only diff: %d bytes, head %.80q tail %q", len(got), got, got[max(0, len(got)-120):])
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

func TestAgentDiffHeaderIsExactWhenEverythingWasRead(t *testing.T) {
	r := newDiffRepo(t)
	r.write(t, "tracked.txt", "one\nTWO\nthree\n") // replaces "two" (-1, +1) and adds "three" (+1)
	r.write(t, "new.txt", "a\nb\n")                // +2
	header, _, _ := strings.Cut(r.diff(t), "\n")
	if header != "2 files changed, +4 -1" {
		t.Fatalf("header = %q", header)
	}
}

func TestAgentDiffOfANewFileCutInsideACharacterIsValidUTF8(t *testing.T) {
	const char = "界" // three bytes
	for _, tc := range []struct {
		name, body string
		cut        bool
	}{
		// 6000 characters: the read limit falls inside one.
		{"cut-inside", strings.Repeat(char, 6000), true},
		// Exactly at the limit, and one byte over it.
		{"exact", strings.Repeat("a", agentDiffLimits.NewFileBytes-3) + char, false},
		{"one-over", strings.Repeat("a", agentDiffLimits.NewFileBytes-2) + char, true},
		// A whole small file with no final newline, in both scripts.
		{"whole", "中文 and English", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newDiffRepo(t)
			r.write(t, "note.txt", tc.body)
			got := r.diff(t)
			if !utf8.ValidString(got) {
				t.Fatalf("diff is not valid UTF-8: %q", got[max(0, len(got)-80):])
			}
			if len(got) > maxAgentDiffChars {
				t.Fatalf("diff is %d bytes", len(got))
			}
			saysNoNewline := strings.Contains(got, "No newline at end of file")
			if tc.cut {
				if saysNoNewline || !strings.Contains(got, "patch incomplete") {
					t.Fatalf("a cut file is shown as whole or said to end without a newline:\n%s", got[max(0, len(got)-200):])
				}
			} else if !saysNoNewline || strings.Contains(got, "patch incomplete") || !strings.Contains(got, "+"+tc.body) {
				t.Fatalf("a whole file is not shown whole:\n%s", got[max(0, len(got)-200):])
			}
		})
	}
}

package orchestrator

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/internal/session"
)

// These tests run real git on temporary repositories, with a local bare
// repository as the remote and a stub gh: a child started on the parent's
// uncommitted changes must publish, merge and report only its own.

type carrySessions struct {
	*fakeSessions
	specs []session.Spec
}

func (s *carrySessions) Create(req session.Spec) (string, error) {
	id, err := s.fakeSessions.Create(req)
	if err == nil {
		s.specs = append(s.specs, req)
	}
	return id, err
}

type carryHarness struct {
	repo string
	env  []string
	wt   gitx.Worktrees
	s    *carrySessions
	o    *Orchestrator
	log  bytes.Buffer
}

func carryEnv() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.TempDir(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "LC_ALL=C"}
}

func carryWrite(t *testing.T, dir, name, data string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func carryRead(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (h *carryHarness) git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := h.try(dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v (%s)", args, err, out)
	}
	return out
}

func (h *carryHarness) try(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "user.name=tester", "-c", "user.email=tester@example.invalid"}, args...)...)
	cmd.Dir, cmd.Env = dir, h.env
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func newCarryHarness(t *testing.T) *carryHarness {
	t.Helper()
	h := &carryHarness{repo: t.TempDir(), env: carryEnv()}
	h.git(t, h.repo, "init", "-q", "-b", "main")
	carryWrite(t, h.repo, "a.txt", "base a\n")
	carryWrite(t, h.repo, ".gitignore", "*.log\n")
	carryWrite(t, h.repo, "services/billing/b.txt", "base b\n")
	h.git(t, h.repo, "add", ".")
	h.git(t, h.repo, "commit", "-qm", "init")
	p, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	h.wt = gitx.Worktrees{Git: gitx.Git{Path: p, Env: h.env}, Root: filepath.Join(t.TempDir(), "worktrees")}
	h.s = &carrySessions{fakeSessions: newFake()}
	root := h.s.snaps["root"]
	root.Cwd = h.repo
	h.s.snaps["root"] = root
	h.o = New(Options{Sessions: h.s, Worktrees: h.wt, Logger: slog.New(slog.NewTextHandler(&h.log, nil)), After: (&timers{}).after})
	return h
}

func (h *carryHarness) delegate(t *testing.T, parentID string) (CreateResult, gitx.Worktree) {
	t.Helper()
	res, err := h.o.Delegate(parentID, CreateRequest{Agent: "codex", Prompt: "work on the draft", CarryDirty: true})
	if err != nil {
		t.Fatal(err)
	}
	req := h.s.specs[len(h.s.specs)-1]
	return res, gitx.Worktree{Repo: req.Repo, Path: req.Worktree, Cwd: req.Cwd, Branch: req.Branch, Base: req.Base}
}

// withRemote gives the repository a bare origin holding main, and a gh on
// PATH that only says it made a pull request.
func (h *carryHarness) withRemote(t *testing.T) string {
	t.Helper()
	remote := t.TempDir()
	h.git(t, remote, "init", "--bare", "-q", "-b", "main")
	h.git(t, h.repo, "remote", "add", "origin", remote)
	h.git(t, h.repo, "push", "-q", "-u", "origin", "main")
	stub := t.TempDir()
	if err := os.WriteFile(filepath.Join(stub, "gh"), []byte("#!/bin/sh\necho https://example.invalid/pr/1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := slices.Clone(h.env)
	for i, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			env[i] = "PATH=" + stub + ":" + strings.TrimPrefix(kv, "PATH=")
		}
	}
	h.wt.Git.Env = env
	return remote
}

// remoteHasBlob reports whether any object the remote holds is data's blob.
func (h *carryHarness) remoteHasBlob(t *testing.T, remote, data string) bool {
	t.Helper()
	cmd := exec.Command("git", "hash-object", "--stdin")
	cmd.Stdin, cmd.Env = strings.NewReader(data), h.env
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.try(remote, "cat-file", "-e", strings.TrimSpace(string(out)))
	return err == nil
}

func TestCreatePRFromCarriedChildPublishesOnlyItsChanges(t *testing.T) {
	h := newCarryHarness(t)
	remote := h.withRemote(t)
	const draft = "untracked local draft\n"
	carryWrite(t, h.repo, "personal-draft.txt", draft)
	_, w := h.delegate(t, "root")
	if got := carryRead(t, w.Path, "personal-draft.txt"); got != draft {
		t.Fatalf("child does not start on the parent's draft: %q", got)
	}
	carryWrite(t, w.Path, "task.txt", "child's deliverable\n")
	h.git(t, w.Path, "add", "task.txt")
	h.git(t, w.Path, "commit", "-qm", "fix task")
	ch, err := h.wt.Git.Changes(context.Background(), w.Cwd, w.Base)
	if err != nil || len(ch.Files) != 1 || ch.Files[0].Path != "task.txt" {
		t.Fatalf("child's changes = %+v, %v", ch.Files, err)
	}
	url, err := h.wt.CreatePR(context.Background(), w.Cwd, gitx.CreatePRRequest{Title: "Fix task", Base: "main"})
	if err != nil || url == "" {
		t.Fatalf("CreatePR = %q, %v", url, err)
	}
	if got := h.git(t, remote, "diff", "--name-only", "main..."+w.Branch); got != "task.txt" {
		t.Fatalf("published PR changes = %q, want only task.txt", got)
	}
	if h.remoteHasBlob(t, remote, draft) {
		t.Fatal("the parent's private draft reached the remote")
	}
	if got := h.git(t, remote, "log", "--format=%s", "main.."+w.Branch); got != "fix task" {
		t.Fatalf("published history = %q, want the child's commit alone", got)
	}
	if got := h.git(t, remote, "log", "-1", "--format=%an <%ae>", w.Branch); got != "tester <tester@example.invalid>" {
		t.Fatalf("published author = %q", got)
	}
	// The branch tracks what went out: a plain push of the local history,
	// which still holds the snapshot, is refused rather than sent.
	if _, err := h.try(w.Path, "push"); err == nil {
		t.Fatal("a plain git push sent the local history with the snapshot")
	}
	if h.remoteHasBlob(t, remote, draft) {
		t.Fatal("the parent's private draft reached the remote")
	}

	// A later commit goes out through Push as a fast-forward of the same
	// published history.
	published := h.git(t, remote, "rev-parse", w.Branch)
	carryWrite(t, w.Path, "task.txt", "child's deliverable, revised\n")
	h.git(t, w.Path, "commit", "-qam", "revise task")
	if err := h.wt.Push(context.Background(), w.Cwd); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if got := h.git(t, remote, "rev-parse", w.Branch+"^"); got != published {
		t.Fatalf("second push did not fast-forward: parent %s, want %s", got, published)
	}
	if got := h.git(t, remote, "show", w.Branch+":task.txt"); got != "child's deliverable, revised" {
		t.Fatalf("remote task.txt = %q", got)
	}
	if h.remoteHasBlob(t, remote, draft) || h.git(t, remote, "ls-tree", "-r", "--name-only", w.Branch) != ".gitignore\na.txt\nservices/billing/b.txt\ntask.txt" {
		t.Fatal("the parent's private draft reached the remote")
	}
}

func TestCreatePRFromParentRepositoryPushesItsHistoryAsIs(t *testing.T) {
	h := newCarryHarness(t)
	remote := h.withRemote(t)
	h.git(t, h.repo, "checkout", "-q", "-b", "feature")
	carryWrite(t, h.repo, "feature.txt", "feature\n")
	h.git(t, h.repo, "add", "feature.txt")
	h.git(t, h.repo, "commit", "-qm", "feature")
	head := h.git(t, h.repo, "rev-parse", "HEAD")
	if _, err := h.wt.CreatePR(context.Background(), h.repo, gitx.CreatePRRequest{Title: "Feature"}); err != nil {
		t.Fatal(err)
	}
	if got := h.git(t, remote, "rev-parse", "feature"); got != head {
		t.Fatalf("remote feature = %s, want the local commit %s", got, head)
	}
	if got := h.git(t, h.repo, "rev-parse", "--abbrev-ref", "feature@{u}"); got != "origin/feature" {
		t.Fatalf("upstream = %q", got)
	}
}

func TestPublishingRefusesChildCommitsThatNeedTheParentsDraft(t *testing.T) {
	h := newCarryHarness(t)
	remote := h.withRemote(t)
	const draft = "private notes\n"
	carryWrite(t, h.repo, "notes.txt", draft)
	_, w := h.delegate(t, "root")
	carryWrite(t, w.Path, "notes.txt", "private notes\nchild's addition\n")
	h.git(t, w.Path, "commit", "-qam", "extend notes")
	_, err := h.wt.CreatePR(context.Background(), w.Cwd, gitx.CreatePRRequest{Title: "Notes"})
	if !errors.Is(err, gitx.ErrSnapshotDependency) {
		t.Fatalf("CreatePR = %v, want ErrSnapshotDependency", err)
	}
	if _, err := h.try(remote, "rev-parse", "--verify", "-q", w.Branch); err == nil || h.remoteHasBlob(t, remote, draft) {
		t.Fatal("something of the parent's draft was pushed")
	}
}

func TestNestedDelegationPublishesWithoutEitherSnapshot(t *testing.T) {
	h := newCarryHarness(t)
	remote := h.withRemote(t)
	carryWrite(t, h.repo, "services/billing/local.txt", "root draft\n")
	first, mid := h.delegate(t, "root")
	carryWrite(t, mid.Cwd, "mid.txt", "child's own commit\n")
	h.git(t, mid.Path, "add", "mid.txt")
	h.git(t, mid.Path, "commit", "-qm", "child commit")
	carryWrite(t, mid.Path, "services/billing/b.txt", "child's uncommitted change\n")
	_, nested := h.delegate(t, first.ID)
	if carryRead(t, nested.Path, "services/billing/local.txt") != "root draft\n" || carryRead(t, nested.Path, "services/billing/b.txt") != "child's uncommitted change\n" {
		t.Fatal("nested child is missing inherited working state")
	}
	carryWrite(t, nested.Path, "grand.txt", "grandchild\n")
	h.git(t, nested.Path, "add", "grand.txt")
	h.git(t, nested.Path, "commit", "-qm", "grandchild commit")
	if _, err := h.wt.CreatePR(context.Background(), nested.Cwd, gitx.CreatePRRequest{Title: "Nested"}); err != nil {
		t.Fatal(err)
	}
	if got := h.git(t, remote, "diff", "--name-only", "main..."+nested.Branch); got != "grand.txt\nmid.txt" {
		t.Fatalf("published = %q, want the two agents' committed files", got)
	}
	if h.remoteHasBlob(t, remote, "root draft\n") || h.remoteHasBlob(t, remote, "child's uncommitted change\n") {
		t.Fatal("a snapshot of uncommitted changes reached the remote")
	}

	// Merging back stays incremental at every level.
	if n, err := h.wt.Merge(context.Background(), nested, mid.Cwd); err != nil || n != 1 {
		t.Fatalf("grandchild -> child = %d, %v", n, err)
	}
	if carryRead(t, mid.Path, "grand.txt") != "grandchild\n" {
		t.Fatal("grandchild's file did not merge into the child")
	}
}

func TestCarryFailureDoesNotStartTheChild(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads unreadable files")
	}
	h := newCarryHarness(t)
	carryWrite(t, h.repo, "a.txt", "parent draft\n")
	carryWrite(t, h.repo, "locked.txt", "unreadable\n")
	if err := os.Chmod(filepath.Join(h.repo, "locked.txt"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(h.repo, "locked.txt"), 0o644) })
	_, err := h.o.Delegate("root", CreateRequest{Agent: "codex", Prompt: "work on the draft", CarryDirty: true})
	if err == nil {
		t.Fatal("the child started without the parent's working state")
	}
	if len(h.s.specs) != 0 || len(h.s.deliveries()) != 0 {
		t.Fatalf("a child was created: %+v", h.s.specs)
	}
	left, lerr := h.wt.List(context.Background())
	if lerr != nil || len(left) != 0 {
		t.Fatalf("worktrees left = %+v, %v", left, lerr)
	}
	if got := h.git(t, h.repo, "branch", "--list", "agent-desk/*"); got != "" {
		t.Fatalf("branches left = %q", got)
	}
	if got := h.git(t, h.repo, "status", "--short"); !strings.Contains(got, "M a.txt") || !strings.Contains(got, "?? locked.txt") {
		t.Fatalf("parent status changed: %q", got)
	}
}

func TestCarryIgnoresSigningAndSizeAndKeepsForceAddedFiles(t *testing.T) {
	h := newCarryHarness(t)
	h.git(t, h.repo, "config", "commit.gpgsign", "true")
	h.git(t, h.repo, "config", "gpg.format", "ssh")
	large := strings.Repeat("generated working input\n", 750000) // over 16 MiB
	carryWrite(t, h.repo, "large.txt", large)
	carryWrite(t, h.repo, "a.txt", "parent's smaller draft\n")
	carryWrite(t, h.repo, "fixtures/golden.log", "test fixture draft\n")
	h.git(t, h.repo, "add", "-f", "fixtures/golden.log")
	parentIndex := h.git(t, h.repo, "status", "--short")
	head := h.git(t, h.repo, "rev-parse", "HEAD")

	res, w := h.delegate(t, "root")
	if res.SourceDirty || w.Base == head {
		t.Fatalf("child did not start on the parent's working state: %+v", res)
	}
	if carryRead(t, w.Path, "a.txt") != "parent's smaller draft\n" || carryRead(t, w.Path, "large.txt") != large {
		t.Fatal("child is missing some of the parent's changes")
	}
	if got := h.git(t, w.Path, "status", "--short"); got != "" {
		t.Fatalf("child starts with changes of its own: %q", got)
	}
	if got := h.git(t, w.Path, "ls-tree", "-r", "--name-only", w.Base, "--", "fixtures/golden.log"); got != "fixtures/golden.log" {
		t.Fatalf("force-added file not in the child's base: %q", got)
	}
	if got := h.git(t, h.repo, "status", "--short"); got != parentIndex {
		t.Fatalf("parent's index changed: %q, was %q", got, parentIndex)
	}
	if strings.Contains(h.s.deliveries()[0].text, "not in this worktree") {
		t.Fatal("the task says the parent's edits were left behind")
	}

	carryWrite(t, w.Path, "fixtures/golden.log", "child's fixture correction\n")
	ch, err := h.wt.Git.Changes(context.Background(), w.Cwd, w.Base)
	if err != nil || len(ch.Files) != 1 || ch.Files[0].Path != "fixtures/golden.log" {
		t.Fatalf("child's changes = %+v, %v", ch.Files, err)
	}
	if n, err := h.wt.Merge(context.Background(), w, h.repo); err != nil || n != 1 {
		t.Fatalf("Merge = %d, %v", n, err)
	}
	if carryRead(t, h.repo, "fixtures/golden.log") != "child's fixture correction\n" {
		t.Fatal("the child's fixture edit did not merge")
	}
}

func TestDelegationCarriesDeletionsAndSubfolderWork(t *testing.T) {
	h := newCarryHarness(t)
	root := h.s.snaps["root"]
	root.Cwd = filepath.Join(h.repo, "services/billing")
	h.s.snaps["root"] = root
	if err := os.Remove(filepath.Join(h.repo, "a.txt")); err != nil {
		t.Fatal(err)
	}
	carryWrite(t, h.repo, "services/billing/new.txt", "new file\n")
	_, w := h.delegate(t, "root")
	if w.Cwd != filepath.Join(w.Path, "services/billing") || carryRead(t, w.Cwd, "new.txt") != "new file\n" {
		t.Fatalf("child = %+v", w)
	}
	if _, err := os.Stat(filepath.Join(w.Path, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the parent's deletion was not carried")
	}
	carryWrite(t, w.Cwd, "new.txt", "child builds here\n")
	if n, err := h.wt.Merge(context.Background(), w, root.Cwd); err != nil || n != 1 {
		t.Fatalf("Merge = %d, %v", n, err)
	}
	if carryRead(t, h.repo, "services/billing/new.txt") != "child builds here\n" {
		t.Fatal("merge did not bring the child's edit")
	}
}

func TestSameEngineChildKeepsTheParentsProjectEnvironment(t *testing.T) {
	s := newFake()
	root := s.snaps["root"]
	root.Env = []string{"ANTHROPIC_BASE_URL=https://fixture.invalid/project-a", "OPENAI_BASE_URL=https://fixture.invalid/openai", "HTTPS_PROXY=http://proxy.invalid"}
	s.snaps["root"] = root
	cs := &carrySessions{fakeSessions: s}
	o := New(Options{Sessions: cs, After: (&timers{}).after})
	if _, err := o.Delegate("root", CreateRequest{Agent: "claude", Prompt: "same engine"}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Delegate("root", CreateRequest{Agent: "codex", Prompt: "other engine"}); err != nil {
		t.Fatal(err)
	}
	if got := cs.specs[0].Env; !slices.Equal(got, root.Env) {
		t.Fatalf("same-engine child env = %v, want %v", got, root.Env)
	}
	if got, want := cs.specs[1].Env, []string{"OPENAI_BASE_URL=https://fixture.invalid/openai", "HTTPS_PROXY=http://proxy.invalid"}; !slices.Equal(got, want) {
		t.Fatalf("cross-engine child env = %v, want %v", got, want)
	}
}

func TestUserHandOffIncludesTheStreamingReplyAndReviewsLeaveContextOut(t *testing.T) {
	s := newFake()
	root := s.snaps["root"]
	root.Items = []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "find problems in the parser C-8821"},
		{ID: "a1", Kind: agent.ItemAgent, Text: "Earlier finished reply."},
	}
	root.Live = &agent.Item{ID: "a2", Kind: agent.ItemAgent, Text: "visible review findings LIVE-2846"}
	s.snaps["root"] = root
	o := New(Options{Sessions: s, After: (&timers{}).after})
	if _, err := o.Delegate("root", CreateRequest{Agent: "codex", Prompt: "handle the findings just shown"}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Delegate("root", CreateRequest{Agent: "codex", Prompt: "review this fixed patch", NoContext: true}); err != nil {
		t.Fatal(err)
	}
	d := s.deliveries()
	for _, want := range []string{"C-8821", "Earlier finished reply.", "LIVE-2846"} {
		if !strings.Contains(d[0].text, want) {
			t.Fatalf("hand-off is missing %q:\n%s", want, d[0].text)
		}
	}
	if strings.Index(d[0].text, "Earlier finished reply.") > strings.Index(d[0].text, "LIVE-2846") {
		t.Fatal("the streaming reply is not the latest entry")
	}
	if strings.Contains(d[1].text, "C-8821") || strings.Contains(d[1].text, "LIVE-2846") {
		t.Fatalf("review task carries the parent's conversation:\n%s", d[1].text)
	}
}

// publishedChild is a child started on a parent's draft, with one commit
// of its own published through CreatePR.
func publishedChild(t *testing.T) (*carryHarness, string, gitx.Worktree) {
	t.Helper()
	h := newCarryHarness(t)
	origin := h.withRemote(t)
	carryWrite(t, h.repo, "local-note.txt", "parent's private note\n")
	_, w := h.delegate(t, "root")
	carryWrite(t, w.Path, "task.txt", "revision one\n")
	h.git(t, w.Path, "add", "task.txt")
	h.git(t, w.Path, "commit", "-qm", "task revision one")
	if _, err := h.wt.CreatePR(context.Background(), w.Path, gitx.CreatePRRequest{Title: "Task"}); err != nil {
		t.Fatal(err)
	}
	return h, origin, w
}

func TestPushGoesWhereGitWouldPush(t *testing.T) {
	h, origin, w := publishedChild(t)
	fork := t.TempDir()
	h.git(t, fork, "init", "--bare", "-q", "-b", "main")
	h.git(t, w.Path, "remote", "add", "fork", fork)
	h.git(t, w.Path, "config", "branch."+w.Branch+".pushRemote", "fork")
	h.git(t, w.Path, "config", "push.default", "current")
	before := h.git(t, origin, "rev-parse", w.Branch)
	carryWrite(t, w.Path, "task.txt", "revision two\n")
	h.git(t, w.Path, "commit", "-qam", "task revision two")
	if err := h.wt.Push(context.Background(), w.Path); err != nil {
		t.Fatal(err)
	}
	if got := h.git(t, origin, "rev-parse", w.Branch); got != before {
		t.Fatal("Push moved the upstream instead of the configured push remote")
	}
	if got := h.git(t, fork, "show", w.Branch+":task.txt"); got != "revision two" {
		t.Fatalf("fork task.txt = %q", got)
	}
	if h.remoteHasBlob(t, fork, "parent's private note\n") {
		t.Fatal("the parent's note reached the fork")
	}
}

func TestPublishingLooksOnlyAtTheDestinationsRefs(t *testing.T) {
	h := newCarryHarness(t)
	origin := h.withRemote(t)
	carryWrite(t, h.repo, "local-note.txt", "parent's private note\n")
	_, w := h.delegate(t, "root")
	carryWrite(t, w.Path, "task.txt", "work\n")
	h.git(t, w.Path, "add", "task.txt")
	h.git(t, w.Path, "commit", "-qm", "work")
	// Another remote's tracking refs happen to hold the snapshot: that says
	// nothing about what origin lacks.
	h.git(t, w.Path, "update-ref", "refs/remotes/mirror/held", w.Base)
	if _, err := h.wt.CreatePR(context.Background(), w.Path, gitx.CreatePRRequest{Title: "Work"}); err != nil {
		t.Fatal(err)
	}
	if h.remoteHasBlob(t, origin, "parent's private note\n") {
		t.Fatal("the snapshot went to origin because another remote had it")
	}
}

func TestPullRightAfterPublishingIsLevelAndBringsRealUpdates(t *testing.T) {
	h, origin, w := publishedChild(t)
	head := h.git(t, w.Path, "rev-parse", "HEAD")
	if _, ahead, behind, err := h.wt.Git.CurrentBranch(context.Background(), w.Path); err != nil || ahead != 0 || behind != 0 {
		t.Fatalf("right after publishing: ahead %d behind %d %v", ahead, behind, err)
	}
	if err := h.wt.Pull(context.Background(), w.Path); err != nil {
		t.Fatalf("no-op Pull: %v", err)
	}
	if h.git(t, w.Path, "rev-parse", "HEAD") != head {
		t.Fatal("no-op Pull moved the branch")
	}

	// Someone else pushes to the branch; the user has an edit in progress.
	other := t.TempDir()
	h.git(t, other, "clone", "-q", "-b", w.Branch, origin, ".")
	carryWrite(t, other, "review.txt", "reviewer's fix\n")
	h.git(t, other, "add", "review.txt")
	h.git(t, other, "commit", "-qm", "reviewer fix")
	h.git(t, other, "push", "-q")
	carryWrite(t, w.Path, "task.txt", "revision one\nunsaved work\n")
	if err := h.wt.Pull(context.Background(), w.Path); err != nil {
		t.Fatalf("Pull of a real update: %v", err)
	}
	if carryRead(t, w.Path, "review.txt") != "reviewer's fix\n" || carryRead(t, w.Path, "local-note.txt") != "parent's private note\n" ||
		carryRead(t, w.Path, "task.txt") != "revision one\nunsaved work\n" {
		t.Fatal("Pull lost the update, the carried note or the edit in progress")
	}
	if _, ahead, behind, _ := h.wt.Git.CurrentBranch(context.Background(), w.Path); ahead != 0 || behind != 0 {
		t.Fatalf("after pulling: ahead %d behind %d", ahead, behind)
	}
	// Changes stay the child's own: its commit, the pulled one, the edit.
	ch, err := h.wt.Git.Changes(context.Background(), w.Path, w.Base)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range ch.Files {
		names = append(names, f.Path)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"review.txt", "task.txt"}) {
		t.Fatalf("child's changes = %v", names)
	}
	h.git(t, w.Path, "commit", "-qam", "revision two")
	if err := h.wt.Push(context.Background(), w.Path); err != nil {
		t.Fatalf("Push after Pull: %v", err)
	}
	if got := h.git(t, origin, "log", "--format=%s", "main.."+w.Branch); got != "revision two\nreviewer fix\ntask revision one" {
		t.Fatalf("remote history = %q", got)
	}
}

func TestPublishingAChildWithNoCommitsOfItsOwnSendsNothing(t *testing.T) {
	h := newCarryHarness(t)
	origin := h.withRemote(t)
	carryWrite(t, h.repo, "local-note.txt", "parent's private note\n")
	_, w := h.delegate(t, "root")
	if err := h.wt.Push(context.Background(), w.Path); !errors.Is(err, gitx.ErrNothingToPublish) {
		t.Fatalf("Push = %v, want ErrNothingToPublish", err)
	}
	if _, err := h.wt.CreatePR(context.Background(), w.Path, gitx.CreatePRRequest{Title: "Empty"}); !errors.Is(err, gitx.ErrNothingToPublish) {
		t.Fatalf("CreatePR = %v, want ErrNothingToPublish", err)
	}
	if _, err := h.try(origin, "rev-parse", "--verify", "-q", "refs/heads/"+w.Branch); err == nil {
		t.Fatal("a branch was made on the remote")
	}
	if _, err := h.try(w.Path, "rev-parse", "--verify", "-q", "@{u}"); err == nil {
		t.Fatal("the branch tracks a ref a plain push would fast-forward with the snapshot")
	}
}

type lockingCarrier struct {
	gitx.Worktrees
	h *carryHarness
	t *testing.T
}

// CarryDirty holds the new worktree's index lock, as another git client
// would, so the final checkout fails.
func (l lockingCarrier) CarryDirty(ctx context.Context, wt gitx.Worktree, from string) (gitx.Worktree, error) {
	lock := l.h.git(l.t, wt.Path, "rev-parse", "--path-format=absolute", "--git-path", "index") + ".lock"
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		l.t.Fatal(err)
	}
	defer os.Remove(lock)
	return l.Worktrees.CarryDirty(ctx, wt, from)
}

func TestFailedCarryCheckoutDoesNotStartTheChild(t *testing.T) {
	h := newCarryHarness(t)
	carryWrite(t, h.repo, "a.txt", "parent draft\n")
	before := h.git(t, h.repo, "status", "--short")
	h.o = New(Options{Sessions: h.s, Worktrees: lockingCarrier{h.wt, h, t}, After: (&timers{}).after})
	if _, err := h.o.Delegate("root", CreateRequest{Agent: "codex", Prompt: "go", CarryDirty: true}); err == nil {
		t.Fatal("the child started")
	}
	left, err := h.wt.List(context.Background())
	if err != nil || len(left) != 0 || len(h.s.specs) != 0 || h.git(t, h.repo, "branch", "--list", "agent-desk/*") != "" {
		t.Fatalf("left behind: worktrees %v %v, specs %d", left, err, len(h.s.specs))
	}
	if h.git(t, h.repo, "status", "--short") != before {
		t.Fatal("the parent's changes moved")
	}
}

func TestFirstPushOfAnOrdinaryBranchPublishesAndTracks(t *testing.T) {
	h := newCarryHarness(t)
	origin := h.withRemote(t)
	h.git(t, h.repo, "switch", "-q", "-c", "feature")
	h.git(t, h.repo, "config", "push.default", "simple")
	carryWrite(t, h.repo, "task.txt", "public\n")
	h.git(t, h.repo, "add", "task.txt")
	h.git(t, h.repo, "commit", "-qm", "task")
	if err := h.wt.Push(context.Background(), h.repo); err != nil {
		t.Fatal(err)
	}
	if up := h.git(t, h.repo, "rev-parse", "--abbrev-ref", "@{u}"); up != "origin/feature" {
		t.Fatalf("upstream = %q", up)
	}
	if got := h.git(t, origin, "show", "feature:task.txt"); got != "public" {
		t.Fatalf("remote task.txt = %q", got)
	}
}

func TestFirstPushOfACarriedChildTracksAndPulls(t *testing.T) {
	h := newCarryHarness(t)
	origin := h.withRemote(t)
	carryWrite(t, h.repo, "local-note.txt", "parent's private note\n")
	_, w := h.delegate(t, "root")
	carryWrite(t, w.Path, "task.txt", "own work\n")
	h.git(t, w.Path, "add", "task.txt")
	h.git(t, w.Path, "commit", "-qm", "own work")
	if err := h.wt.Push(context.Background(), w.Path); err != nil {
		t.Fatal(err)
	}
	if up := h.git(t, w.Path, "rev-parse", "--abbrev-ref", "@{u}"); up != "origin/"+w.Branch {
		t.Fatalf("upstream = %q", up)
	}
	if err := h.wt.Pull(context.Background(), w.Path); err != nil {
		t.Fatalf("Pull after first Push: %v", err)
	}
	if h.remoteHasBlob(t, origin, "parent's private note\n") {
		t.Fatal("the parent's note reached the remote")
	}
	// A plain push of the local history is still refused.
	if _, err := h.try(w.Path, "push"); err == nil {
		t.Fatal("a plain git push could send the snapshot")
	}
}

func TestPushFollowsASingleConfiguredRefspec(t *testing.T) {
	h := newCarryHarness(t)
	origin := h.withRemote(t)
	// An ordinary branch: git's own push does it.
	h.git(t, h.repo, "switch", "-q", "-c", "feature")
	carryWrite(t, h.repo, "task.txt", "first\n")
	h.git(t, h.repo, "add", "task.txt")
	h.git(t, h.repo, "commit", "-qm", "first")
	h.git(t, h.repo, "push", "-q", "-u", "origin", "feature")
	h.git(t, h.repo, "config", "remote.origin.push", "refs/heads/feature:refs/heads/review-feature")
	carryWrite(t, h.repo, "task.txt", "second\n")
	h.git(t, h.repo, "commit", "-qam", "second")
	if err := h.wt.Push(context.Background(), h.repo); err != nil {
		t.Fatal(err)
	}
	if got := h.git(t, origin, "show", "review-feature:task.txt"); got != "second" {
		t.Fatalf("review-feature task.txt = %q", got)
	}

	// A carried child mapped the same way goes to the mapped branch,
	// without the snapshot; a mapping this cannot follow sends nothing.
	h.git(t, h.repo, "config", "--unset", "remote.origin.push")
	h.git(t, h.repo, "switch", "-q", "main")
	carryWrite(t, h.repo, "local-note.txt", "parent's private note\n")
	_, w := h.delegate(t, "root")
	carryWrite(t, w.Path, "child.txt", "child\n")
	h.git(t, w.Path, "add", "child.txt")
	h.git(t, w.Path, "commit", "-qm", "child")
	if err := h.wt.Push(context.Background(), w.Path); err != nil {
		t.Fatal(err)
	}
	h.git(t, w.Path, "config", "remote.origin.push", "refs/heads/"+w.Branch+":refs/heads/review-child")
	carryWrite(t, w.Path, "child.txt", "child two\n")
	h.git(t, w.Path, "commit", "-qam", "child two")
	if err := h.wt.Push(context.Background(), w.Path); err != nil {
		t.Fatal(err)
	}
	if got := h.git(t, origin, "show", "review-child:child.txt"); got != "child two" {
		t.Fatalf("review-child child.txt = %q", got)
	}
	h.git(t, w.Path, "config", "--add", "remote.origin.push", "refs/heads/main:refs/heads/elsewhere")
	carryWrite(t, w.Path, "child.txt", "child three\n")
	h.git(t, w.Path, "commit", "-qam", "child three")
	before := h.git(t, origin, "for-each-ref", "--format=%(refname) %(objectname)")
	if err := h.wt.Push(context.Background(), w.Path); !errors.Is(err, gitx.ErrUnsupportedPush) {
		t.Fatalf("Push = %v, want ErrUnsupportedPush", err)
	}
	if h.git(t, origin, "for-each-ref", "--format=%(refname) %(objectname)") != before || h.remoteHasBlob(t, origin, "parent's private note\n") {
		t.Fatal("an unsupported push sent something")
	}
}

// remoteRefs lists every ref the remote holds, with its object.
func (h *carryHarness) remoteRefs(t *testing.T, remote string) string {
	t.Helper()
	return h.git(t, remote, "for-each-ref", "--format=%(refname) %(objectname)")
}

func TestPushOfSeveralRefsSendsOnlyCheckedOnes(t *testing.T) {
	setups := map[string]func(h *carryHarness, dir, branch string){
		"matching": func(h *carryHarness, dir, _ string) {
			h.git(t, dir, "config", "push.default", "matching")
		},
		"two mappings": func(h *carryHarness, dir, branch string) {
			h.git(t, dir, "config", "remote.origin.push", "refs/heads/main:refs/heads/main")
			h.git(t, dir, "config", "--add", "remote.origin.push", "refs/heads/"+branch+":refs/heads/"+branch)
		},
	}
	for name, setup := range setups {
		t.Run(name, func(t *testing.T) {
			// Ordinary branches only: git's selection goes, ref for ref.
			h := newCarryHarness(t)
			origin := h.withRemote(t)
			h.git(t, h.repo, "branch", "handbook")
			h.git(t, h.repo, "push", "-q", "-u", "origin", "handbook")
			h.git(t, h.repo, "switch", "-q", "handbook")
			carryWrite(t, h.repo, "doc.txt", "handbook\n")
			h.git(t, h.repo, "add", "doc.txt")
			h.git(t, h.repo, "commit", "-qm", "doc")
			h.git(t, h.repo, "switch", "-q", "main")
			carryWrite(t, h.repo, "main.txt", "main\n")
			h.git(t, h.repo, "add", "main.txt")
			h.git(t, h.repo, "commit", "-qm", "main")
			setup(h, h.repo, "handbook")
			if err := h.wt.Push(context.Background(), h.repo); err != nil {
				t.Fatal(err)
			}
			for _, ref := range []string{"main", "handbook"} {
				if h.git(t, origin, "rev-parse", ref) != h.git(t, h.repo, "rev-parse", ref) {
					t.Fatalf("%s was not pushed as git selects it", ref)
				}
			}

			// A carried child's branch among the selected refs: refused
			// before anything is sent.
			carryWrite(t, h.repo, "local-note.txt", "parent's private note\n")
			_, w := h.delegate(t, "root")
			carryWrite(t, w.Path, "child.txt", "child\n")
			h.git(t, w.Path, "add", "child.txt")
			h.git(t, w.Path, "commit", "-qm", "child")
			h.git(t, w.Path, "push", "-q", "origin", "main:refs/heads/"+w.Branch) // an upstream to match
			h.git(t, w.Path, "branch", "-q", "--set-upstream-to=origin/"+w.Branch)
			carryWrite(t, h.repo, "main.txt", "main two\n")
			h.git(t, h.repo, "commit", "-qam", "main two")
			_, _ = h.try(w.Path, "config", "--unset-all", "remote.origin.push")
			_, _ = h.try(w.Path, "config", "--unset-all", "push.default")
			setup(h, w.Path, w.Branch)
			before := h.remoteRefs(t, origin)
			if err := h.wt.Push(context.Background(), w.Path); !errors.Is(err, gitx.ErrUnsupportedPush) {
				t.Fatalf("Push = %v, want ErrUnsupportedPush", err)
			}
			if h.remoteRefs(t, origin) != before || h.remoteHasBlob(t, origin, "parent's private note\n") {
				t.Fatal("something was sent")
			}
		})
	}
}

func TestPushRefusesADeletingRefspecBeforeSending(t *testing.T) {
	h := newCarryHarness(t)
	origin := h.withRemote(t)
	h.git(t, h.repo, "push", "-q", "origin", "main:refs/heads/keep")
	h.git(t, h.repo, "config", "remote.origin.push", ":refs/heads/keep")
	h.git(t, h.repo, "config", "--add", "remote.origin.push", "refs/heads/main:refs/heads/main")
	carryWrite(t, h.repo, "main.txt", "main\n")
	h.git(t, h.repo, "add", "main.txt")
	h.git(t, h.repo, "commit", "-qm", "main")
	before := h.remoteRefs(t, origin)
	if err := h.wt.Push(context.Background(), h.repo); !errors.Is(err, gitx.ErrUnsupportedPush) {
		t.Fatalf("Push = %v, want ErrUnsupportedPush", err)
	}
	if h.remoteRefs(t, origin) != before {
		t.Fatal("something was sent")
	}
}

func TestPushFromAnOrdinaryCheckoutChecksEverySelectedRef(t *testing.T) {
	h := newCarryHarness(t)
	origin := h.withRemote(t)
	carryWrite(t, h.repo, "local-note.txt", "parent's private note\n")
	_, w := h.delegate(t, "root")
	carryWrite(t, w.Path, "child.txt", "child\n")
	h.git(t, w.Path, "add", "child.txt")
	h.git(t, w.Path, "commit", "-qm", "child")
	// The child's branch exists on the remote, so a matching push from the
	// parent's own, ordinary checkout selects it too.
	h.git(t, h.repo, "push", "-q", "origin", "main:refs/heads/"+w.Branch)
	h.git(t, h.repo, "config", "push.default", "matching")
	if err := os.Remove(filepath.Join(h.repo, "local-note.txt")); err != nil {
		t.Fatal(err)
	}
	carryWrite(t, h.repo, "main.txt", "main\n")
	h.git(t, h.repo, "add", "main.txt")
	h.git(t, h.repo, "commit", "-qm", "main")
	before := h.remoteRefs(t, origin)
	if err := h.wt.Push(context.Background(), h.repo); !errors.Is(err, gitx.ErrUnsupportedPush) {
		t.Fatalf("Push = %v, want ErrUnsupportedPush", err)
	}
	if h.remoteRefs(t, origin) != before || h.remoteHasBlob(t, origin, "parent's private note\n") {
		t.Fatal("something was sent")
	}
}

// pauseGit makes the harness's git, the app's only, stop at the first
// command phase names, "send" (a push that is no dry run), "plan" (a dry
// run) or "replay" (commit-tree), and run between while it waits; then
// it lets it go on and returns what run returned.
func pauseGit(t *testing.T, h *carryHarness, phase string, run func() error, between func()) error {
	t.Helper()
	dir := t.TempDir()
	ready, resume, gate := filepath.Join(dir, "ready"), filepath.Join(dir, "resume"), filepath.Join(dir, "git")
	script := `#!/bin/sh
p=0; d=0; c=0
for a in "$@"; do case "$a" in push) p=1;; --dry-run) d=1;; commit-tree) c=1;; esac; done
if { [ "$PAUSE" = send ] && [ $p = 1 ] && [ $d = 0 ]; } || { [ "$PAUSE" = plan ] && [ $p = 1 ] && [ $d = 1 ]; } || { [ "$PAUSE" = replay ] && [ $c = 1 ]; }; then
  if [ ! -e "$READY" ]; then touch "$READY"; while [ ! -e "$RESUME" ]; do sleep 0.01; done; fi
fi
exec "$REAL_GIT" "$@"
`
	if err := os.WriteFile(gate, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	real := h.wt.Git.Path
	h.wt.Git.Path = gate
	h.wt.Git.Env = append(slices.Clone(h.wt.Git.Env), "PAUSE="+phase, "REAL_GIT="+real, "READY="+ready, "RESUME="+resume)
	defer func() { _ = os.WriteFile(resume, nil, 0o600) }()
	done := make(chan error, 1)
	go func() { done <- run() }()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("finished before %s: %v", phase, err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("never reached %s", phase)
		}
	}
	between()
	if err := os.WriteFile(resume, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return <-done
}

func docCommit(t *testing.T, h *carryHarness, dir, text string) string {
	t.Helper()
	carryWrite(t, dir, "guide.txt", text+"\n")
	h.git(t, dir, "add", "guide.txt")
	h.git(t, dir, "commit", "-qm", text)
	return h.git(t, dir, "rev-parse", "HEAD")
}

func TestPublishingSendsTheCommitItChecked(t *testing.T) {
	for _, mode := range []string{"first push", "create pr", "tracked push"} {
		t.Run(mode, func(t *testing.T) {
			h := newCarryHarness(t)
			origin := h.withRemote(t)
			h.git(t, h.repo, "switch", "-qc", "handbook")
			if mode == "tracked push" {
				h.git(t, h.repo, "push", "-qu", "origin", "handbook")
			}
			checked := docCommit(t, h, h.repo, "checked")
			err := pauseGit(t, h, "send", func() error {
				if mode == "create pr" {
					_, err := h.wt.CreatePR(context.Background(), h.repo, gitx.CreatePRRequest{Title: "Guide"})
					return err
				}
				return h.wt.Push(context.Background(), h.repo)
			}, func() { docCommit(t, h, h.repo, "later") })
			if err != nil {
				t.Fatal(err)
			}
			if got := h.git(t, origin, "rev-parse", "handbook"); got != checked {
				t.Fatalf("remote has %s, want the checked %s", got, checked)
			}
			if mode != "tracked push" && h.git(t, h.repo, "rev-parse", "--abbrev-ref", "handbook@{u}") != "origin/handbook" {
				t.Fatal("first publication does not track")
			}
		})
	}
}

func TestPushSendsNoTagMadeAfterPlanning(t *testing.T) {
	h := newCarryHarness(t)
	origin := h.withRemote(t)
	h.git(t, h.repo, "config", "push.followTags", "true")
	commit := docCommit(t, h, h.repo, "guide")
	err := pauseGit(t, h, "send", func() error { return h.wt.Push(context.Background(), h.repo) }, func() {
		h.git(t, h.repo, "tag", "-a", "later", "-m", "made after planning", commit)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.try(origin, "rev-parse", "--verify", "-q", "refs/tags/later"); err == nil {
		t.Fatal("a tag made after planning was sent")
	}
	if h.git(t, origin, "rev-parse", "main") != commit {
		t.Fatal("the planned branch was not sent")
	}
}

func TestReplayedPushSendsTheSelectedRevision(t *testing.T) {
	h := newCarryHarness(t)
	origin := h.withRemote(t)
	carryWrite(t, h.repo, "local-note.txt", "parent's private note\n")
	_, w := h.delegate(t, "root")
	docCommit(t, h, w.Path, "first")
	if _, err := h.wt.CreatePR(context.Background(), w.Path, gitx.CreatePRRequest{Title: "Guide"}); err != nil {
		t.Fatal(err)
	}
	docCommit(t, h, w.Path, "second")
	err := pauseGit(t, h, "replay", func() error { return h.wt.Push(context.Background(), w.Path) }, func() {
		docCommit(t, h, w.Path, "third")
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := h.git(t, origin, "show", w.Branch+":guide.txt"); got != "second" {
		t.Fatalf("remote guide = %q, want the selected second revision", got)
	}
	if h.remoteHasBlob(t, origin, "parent's private note\n") {
		t.Fatal("the parent's note reached the remote")
	}
}

func TestPushRefusesABranchThatMovesWhilePlanned(t *testing.T) {
	h := newCarryHarness(t)
	origin := h.withRemote(t)
	docCommit(t, h, h.repo, "checked")
	before := h.remoteRefs(t, origin)
	err := pauseGit(t, h, "plan", func() error { return h.wt.Push(context.Background(), h.repo) }, func() {
		docCommit(t, h, h.repo, "later")
	})
	if !errors.Is(err, gitx.ErrSourceMoved) {
		t.Fatalf("Push = %v, want ErrSourceMoved", err)
	}
	if h.remoteRefs(t, origin) != before {
		t.Fatal("something was sent")
	}
}

package view

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

// gitBindingCore runs the Git Tree's git operations on real repositories,
// one per session.
type gitBindingCore struct {
	*fakeCore
	git  gitx.Git
	repo map[string]string
}

func (c *gitBindingCore) LoadGitTree(id string) (gitx.GitTree, error) {
	return c.git.LoadTree(context.Background(), c.repo[id], 50)
}
func (c *gitBindingCore) FetchGit(id string) error {
	return c.git.Fetch(context.Background(), c.repo[id])
}
func (c *gitBindingCore) PushGit(id string, plan gitx.PushPlan) error {
	return c.git.PushConfirmed(context.Background(), c.repo[id], plan)
}
func (c *gitBindingCore) PushPreview(id string) (gitx.PushPreview, error) {
	return c.git.PushPreview(context.Background(), c.repo[id])
}
func (c *gitBindingCore) RemoteTags(id string) (gitx.RemoteTagList, error) {
	return c.git.RemoteTags(context.Background(), c.repo[id])
}
func (c *gitBindingCore) SwitchBranch(id, branch string) error {
	return c.git.SwitchBranch(context.Background(), c.repo[id], branch)
}
func (c *gitBindingCore) DeleteTag(id string, tag gitx.TagRef, remote bool) error {
	return c.git.DeleteTag(context.Background(), c.repo[id], tag, remote)
}
func (c *gitBindingCore) CommitDetail(id, sha string) (gitx.CommitDetail, error) {
	return c.git.CommitDetail(context.Background(), c.repo[id], sha)
}

// gitBindingRepos is a checkout of main with origin and fork remotes that
// both have tag v1, and a branch topic that pushes to fork.
type gitBindingRepos struct {
	t                      *testing.T
	checkout, origin, fork string
	env                    []string
}

func makeGitBindingRepos(t *testing.T) gitBindingRepos {
	t.Helper()
	top := t.TempDir()
	r := gitBindingRepos{
		t: t, checkout: filepath.Join(top, "wc"), origin: filepath.Join(top, "origin.git"), fork: filepath.Join(top, "fork.git"),
		env: append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull),
	}
	r.git(top, "init", "-q", "--bare", "-b", "main", r.origin)
	r.git(top, "init", "-q", "--bare", "-b", "main", r.fork)
	r.git(top, "init", "-q", "-b", "main", r.checkout)
	r.git(r.checkout, "config", "user.email", "fixture@example.invalid")
	r.git(r.checkout, "config", "user.name", "Fixture")
	r.git(r.checkout, "remote", "add", "origin", r.origin)
	r.git(r.checkout, "remote", "add", "fork", r.fork)
	r.git(r.checkout, "commit", "-q", "--allow-empty", "-m", "base")
	r.git(r.checkout, "push", "-q", "-u", "origin", "main")
	r.git(r.checkout, "tag", "v1")
	r.git(r.checkout, "push", "-q", "origin", "refs/tags/v1")
	r.git(r.checkout, "push", "-q", "fork", "refs/tags/v1")
	r.git(r.checkout, "branch", "topic")
	r.git(r.checkout, "config", "branch.topic.pushRemote", "fork")
	return r
}

func (r gitBindingRepos) git(dir string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = r.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestGitTreeRemoteTagDeleteGoesToTheRemoteShown(t *testing.T) {
	r := makeGitBindingRepos(t)
	core := &gitBindingCore{newFakeCore(), gitx.Git{Path: "git", Env: r.env}, map[string]string{"s-claude": r.checkout}}
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)
	m.OpenGitTree()
	m.autoFetchOnce("s-claude")
	tt.Frame()
	if m.gitTree.remoteName != "origin" {
		t.Fatalf("initial tag remote = %q, want origin", m.gitTree.remoteName)
	}
	if err := tt.Click(locales.GitTreeSwitch() + " topic"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.gitTree.tree.Branch != "topic" {
		t.Fatalf("branch = %q, want topic", m.gitTree.tree.Branch)
	}
	if m.gitTree.remoteName != "fork" {
		t.Fatalf("after switching to topic the tag remote shown = %q, want fork (topic's push remote)", m.gitTree.remoteName)
	}
	if err := tt.RightClick("v1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.GitTreeTagDeleteRemote()); err != nil {
		t.Fatalf("tag context menu: %v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	shown := m.gitTree.tagDeleteConfirm.remote.Remote
	if shown == "" || !tt.HasText(shown) {
		t.Fatalf("confirmation should name the remote; shown=%q texts=%q", shown, tt.Texts())
	}
	if err := tt.Click(locales.GitTreeTagDeleteConfirmOk()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	originTag := r.git(r.origin, "tag", "--list", "v1")
	forkTag := r.git(r.fork, "tag", "--list", "v1")
	switch shown {
	case "fork":
		if forkTag != "" || originTag != "v1" {
			t.Fatalf("confirmed deleting from fork: origin=%q fork=%q", originTag, forkTag)
		}
	case "origin":
		if originTag != "" || forkTag != "v1" {
			t.Fatalf("confirmed deleting from origin: origin=%q fork=%q", originTag, forkTag)
		}
	default:
		t.Fatalf("unexpected remote shown %q", shown)
	}
	if r.git(r.checkout, "tag", "--list", "v1") != "v1" {
		t.Fatal("a remote-only deletion removed the local tag")
	}
}

func TestGitTreePushPreviewStaysWithItsSession(t *testing.T) {
	a := makeGitBindingRepos(t)
	b := makeGitBindingRepos(t)
	a.git(a.checkout, "commit", "-q", "--allow-empty", "-m", "reviewed-in-A")
	b.git(b.checkout, "commit", "-q", "--allow-empty", "-m", "unreviewed-in-B")
	core := &gitBindingCore{newFakeCore(), gitx.Git{Path: "git", Env: a.env}, map[string]string{"s-claude": a.checkout, "s-codex": b.checkout}}
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)
	m.OpenGitTree()
	m.openPushPreview("s-claude")
	tt.Frame()
	if !tt.HasText("reviewed-in-A") {
		t.Fatalf("preview of A not displayed; texts=%q", tt.Texts())
	}
	// A notification selects session B while the preview of A is open.
	m.OpenSession("s-codex")
	tt.Frame()
	if m.gitTree.pushPreview.open {
		if err := tt.Click(locales.GitTreePushConfirm()); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	tipA := a.git(a.origin, "log", "-1", "--format=%s", "main")
	tipB := b.git(b.origin, "log", "-1", "--format=%s", "main")
	if tipB == "unreviewed-in-B" {
		t.Fatal("confirming A's preview published B's repository")
	}
	if m.gitTree.pushPreview.open || tipA != "reviewed-in-A" {
		t.Fatalf("A's confirmed preview should have gone to A's origin: A/origin=%q open=%v", tipA, m.gitTree.pushPreview.open)
	}
}

func TestGitTreePushPreviewRefusesCommitMadeAfterIt(t *testing.T) {
	a := makeGitBindingRepos(t)
	a.git(a.checkout, "commit", "-q", "--allow-empty", "-m", "reviewed")
	core := &gitBindingCore{newFakeCore(), gitx.Git{Path: "git", Env: a.env}, map[string]string{"s-claude": a.checkout}}
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)
	m.OpenGitTree()
	m.openPushPreview("s-claude")
	tt.Frame()
	a.git(a.checkout, "commit", "-q", "--allow-empty", "-m", "after-review")
	if err := tt.Click(locales.GitTreePushConfirm()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tip := a.git(a.origin, "log", "-1", "--format=%s", "main"); tip != "base" {
		t.Fatalf("origin main = %q after confirming a stale preview, want base", tip)
	}
	if !strings.Contains(m.gitTree.problem, "review the push again") {
		t.Fatalf("problem = %q, want the stale-preview refusal", m.gitTree.problem)
	}
}

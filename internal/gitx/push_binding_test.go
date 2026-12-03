package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bindingFixture is a checkout of main with one commit, pushed to a bare
// origin, under an isolated git configuration.
type bindingFixture struct {
	t                 *testing.T
	g                 Git
	dir, repo, origin string
}

func newBindingFixture(t *testing.T) bindingFixture {
	t.Helper()
	dir := t.TempDir()
	f := bindingFixture{
		t:      t,
		g:      Git{Path: "git", Env: append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)},
		dir:    dir,
		repo:   filepath.Join(dir, "checkout"),
		origin: filepath.Join(dir, "origin.git"),
	}
	f.run(dir, "init", "-q", "--bare", "-b", "main", f.origin)
	f.run(dir, "init", "-q", "-b", "main", f.repo)
	f.run(f.repo, "config", "user.email", "fixture@example.invalid")
	f.run(f.repo, "config", "user.name", "Fixture")
	f.run(f.repo, "remote", "add", "origin", f.origin)
	f.commit("base")
	f.run(f.repo, "push", "-q", "-u", "origin", "main")
	return f
}

func (f bindingFixture) run(dir string, args ...string) string {
	f.t.Helper()
	out, err := f.g.run(context.Background(), dir, args...)
	if err != nil {
		f.t.Fatal(args, err)
	}
	return strings.TrimSpace(out)
}

func (f bindingFixture) commit(text string) string {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.repo, text+".txt"), []byte(text+"\n"), 0o644); err != nil {
		f.t.Fatal(err)
	}
	f.run(f.repo, "add", text+".txt")
	f.run(f.repo, "commit", "-q", "-m", text)
	return f.run(f.repo, "rev-parse", "HEAD")
}

func (f bindingFixture) bare(name string) string {
	f.t.Helper()
	p := filepath.Join(f.dir, name+".git")
	f.run(f.dir, "init", "-q", "--bare", "-b", "main", p)
	f.run(f.repo, "remote", "add", name, p)
	return p
}

func (f bindingFixture) refAt(dir, ref string) string {
	out, err := f.g.run(context.Background(), dir, "rev-parse", "--verify", "-q", ref)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func TestPushConfirmedRefusesCommitMadeAfterPreview(t *testing.T) {
	f := newBindingFixture(t)
	ctx := context.Background()
	reviewed := f.commit("reviewed")
	p, err := f.g.PushPreview(ctx, f.repo)
	if err != nil {
		t.Fatal(err)
	}
	if p.Plan.Head != reviewed || len(p.Commits) != 1 {
		t.Fatalf("preview = %+v, want the reviewed commit only", p)
	}
	f.commit("after-review")
	if err := f.g.PushConfirmed(ctx, f.repo, p.Plan); !errors.Is(err, ErrPushChanged) {
		t.Fatalf("confirm after a new commit: err = %v, want ErrPushChanged", err)
	}
	if got := f.refAt(f.origin, "refs/heads/main"); got == reviewed || got == f.refAt(f.repo, "HEAD") {
		t.Fatalf("origin moved to %s although the preview was stale", got)
	}
	// A fresh preview of the new state goes.
	p2, err := f.g.PushPreview(ctx, f.repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.g.PushConfirmed(ctx, f.repo, p2.Plan); err != nil {
		t.Fatal(err)
	}
	if got := f.refAt(f.origin, "refs/heads/main"); got != p2.Plan.Head {
		t.Fatalf("origin main = %s, want %s", got, p2.Plan.Head)
	}
}

func TestPushConfirmedRefusesAnotherRepository(t *testing.T) {
	a := newBindingFixture(t)
	b := newBindingFixture(t)
	ctx := context.Background()
	a.commit("reviewed-in-a")
	b.commit("unreviewed-in-b")
	p, err := a.g.PushPreview(ctx, a.repo)
	if err != nil {
		t.Fatal(err)
	}
	before := b.refAt(b.origin, "refs/heads/main")
	if err := b.g.PushConfirmed(ctx, b.repo, p.Plan); !errors.Is(err, ErrPushChanged) {
		t.Fatalf("A's preview confirmed in B: err = %v, want ErrPushChanged", err)
	}
	if got := b.refAt(b.origin, "refs/heads/main"); got != before {
		t.Fatalf("B's origin moved to %s on A's preview", got)
	}
}

func TestPushConfirmedRefusesBranchOrTargetChange(t *testing.T) {
	f := newBindingFixture(t)
	ctx := context.Background()
	f.commit("reviewed")
	p, err := f.g.PushPreview(ctx, f.repo)
	if err != nil {
		t.Fatal(err)
	}
	// The destination changes: the branch now pushes to a fork.
	fork := f.bare("fork")
	f.run(f.repo, "config", "branch.main.pushRemote", "fork")
	if err := f.g.PushConfirmed(ctx, f.repo, p.Plan); !errors.Is(err, ErrPushChanged) {
		t.Fatalf("confirm after the push remote changed: err = %v, want ErrPushChanged", err)
	}
	if f.refAt(fork, "refs/heads/main") != "" {
		t.Fatal("the fork received a push the preview never showed")
	}
	f.run(f.repo, "config", "--unset", "branch.main.pushRemote")
	// The checkout changes branch.
	f.run(f.repo, "switch", "-q", "-c", "other")
	if err := f.g.PushConfirmed(ctx, f.repo, p.Plan); !errors.Is(err, ErrPushChanged) {
		t.Fatalf("confirm after switching branch: err = %v, want ErrPushChanged", err)
	}
	if f.refAt(f.origin, "refs/heads/other") != "" {
		t.Fatal("origin received the other branch")
	}
}

func TestPushPreviewFollowsForkPushRemote(t *testing.T) {
	f := newBindingFixture(t)
	ctx := context.Background()
	fork := f.bare("fork")
	f.run(f.repo, "config", "branch.main.pushRemote", "fork")
	p, err := f.g.PushPreview(ctx, f.repo)
	if err != nil {
		t.Fatal(err)
	}
	if p.Target != "fork/main" || !p.NewBranch || len(p.Commits) == 0 || len(p.Plan.Refs) != 1 || p.Plan.Remote != "fork" {
		t.Fatalf("preview = %+v, want a new fork/main with the branch's commits", p)
	}
	if err := f.g.PushConfirmed(ctx, f.repo, p.Plan); err != nil {
		t.Fatal(err)
	}
	if got := f.refAt(fork, "refs/heads/main"); got != p.Plan.Head {
		t.Fatalf("fork main = %q, want %s", got, p.Plan.Head)
	}
}

func TestPushPreviewFirstPublicationTracksOrigin(t *testing.T) {
	f := newBindingFixture(t)
	ctx := context.Background()
	f.run(f.repo, "switch", "-q", "-c", "topic")
	f.commit("topic work")
	p, err := f.g.PushPreview(ctx, f.repo)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Plan.First || !p.NewBranch || p.Target != "origin/topic" || len(p.Commits) != 1 {
		t.Fatalf("preview = %+v, want a first publication of topic with one commit", p)
	}
	if err := f.g.PushConfirmed(ctx, f.repo, p.Plan); err != nil {
		t.Fatal(err)
	}
	if f.refAt(f.origin, "refs/heads/topic") != p.Plan.Head {
		t.Fatal("topic was not published")
	}
	if up := f.run(f.repo, "rev-parse", "--abbrev-ref", "topic@{upstream}"); up != "origin/topic" {
		t.Fatalf("upstream = %q, want origin/topic", up)
	}
}

func TestPushTagDoesNotFollowOtherTags(t *testing.T) {
	f := newBindingFixture(t)
	ctx := context.Background()
	f.run(f.repo, "config", "push.followTags", "true")
	f.commit("older")
	f.run(f.repo, "tag", "-a", "unselected", "-m", "unselected annotation")
	f.commit("newer")
	f.run(f.repo, "tag", "-a", "selected", "-m", "selected annotation")
	obj := f.refAt(f.repo, "refs/tags/selected")
	if err := f.g.PushTag(ctx, f.repo, TagRef{Remote: "origin", Name: "selected", Object: obj}); err != nil {
		t.Fatal(err)
	}
	if f.refAt(f.origin, "refs/tags/unselected") != "" {
		t.Fatal("pushing one tag also published another annotated tag")
	}
	if f.refAt(f.origin, "refs/tags/selected") != obj {
		t.Fatal("the selected tag was not published as shown")
	}
}

func TestPushTagRefusesMovedTag(t *testing.T) {
	f := newBindingFixture(t)
	ctx := context.Background()
	f.run(f.repo, "tag", "-a", "v1", "-m", "first")
	shown := f.refAt(f.repo, "refs/tags/v1")
	f.commit("later")
	f.run(f.repo, "tag", "-f", "-a", "v1", "-m", "moved")
	if err := f.g.PushTags(ctx, f.repo, []TagRef{{Remote: "origin", Name: "v1", Object: shown}}); !errors.Is(err, ErrTagChanged) {
		t.Fatalf("push of a moved tag: err = %v, want ErrTagChanged", err)
	}
	if f.refAt(f.origin, "refs/tags/v1") != "" {
		t.Fatal("a tag other than the one shown was published")
	}
}

func TestDeleteRemoteTagIgnoresLocalTrackingRemote(t *testing.T) {
	f := newBindingFixture(t)
	ctx := context.Background()
	f.run(f.repo, "tag", "v1")
	f.run(f.repo, "push", "-q", "origin", "refs/tags/v1")
	f.run(f.repo, "switch", "-q", "--track", "-c", "topic", "main") // branch.topic.remote = "."
	list, err := f.g.RemoteTags(ctx, f.repo)
	if err != nil {
		t.Fatal(err)
	}
	if list.Remote != "origin" {
		t.Fatalf("tag remote = %q, want origin (never the local repository)", list.Remote)
	}
	if err := f.g.DeleteTag(ctx, f.repo, TagRef{Remote: ".", Name: "v1", Object: list.Tags["v1"].Object}, true); !errors.Is(err, ErrUnknownRemote) {
		t.Fatalf("delete from \".\": err = %v, want ErrUnknownRemote", err)
	}
	if err := f.g.DeleteTag(ctx, f.repo, TagRef{Remote: list.Remote, Name: "v1", Object: list.Tags["v1"].Object}, true); err != nil {
		t.Fatal(err)
	}
	if f.refAt(f.repo, "refs/tags/v1") == "" || f.refAt(f.origin, "refs/tags/v1") != "" {
		t.Fatal("remote-only deletion must delete origin's tag and keep the local one")
	}
}

func TestDeleteRemoteTagBoundToRemoteAndObject(t *testing.T) {
	f := newBindingFixture(t)
	ctx := context.Background()
	fork := f.bare("fork")
	f.run(f.repo, "tag", "v1")
	f.run(f.repo, "push", "-q", "origin", "refs/tags/v1")
	f.run(f.repo, "push", "-q", "fork", "refs/tags/v1")
	list, err := f.g.RemoteTags(ctx, f.repo)
	if err != nil {
		t.Fatal(err)
	}
	shown := TagRef{Remote: list.Remote, Name: "v1", Object: list.Tags["v1"].Object}
	// The checkout switches to a branch that pushes to the fork: the
	// deletion still goes to the remote shown.
	f.run(f.repo, "switch", "-q", "-c", "topic")
	f.run(f.repo, "config", "branch.topic.pushRemote", "fork")
	if err := f.g.DeleteTag(ctx, f.repo, shown, true); err != nil {
		t.Fatal(err)
	}
	if f.refAt(f.origin, "refs/tags/v1") != "" || f.refAt(fork, "refs/tags/v1") == "" {
		t.Fatal("the deletion must reach the remote shown (origin) and leave the fork alone")
	}
	// The fork's tag is replaced after it was shown: nothing is deleted.
	forkShown := TagRef{Remote: "fork", Name: "v1", Object: f.refAt(fork, "refs/tags/v1")}
	f.commit("retag")
	f.run(f.repo, "tag", "-f", "v1")
	f.run(f.repo, "push", "-q", "-f", "fork", "refs/tags/v1")
	if err := f.g.DeleteTag(ctx, f.repo, forkShown, true); !errors.Is(err, ErrTagChanged) {
		t.Fatalf("delete of a replaced remote tag: err = %v, want ErrTagChanged", err)
	}
	if f.refAt(fork, "refs/tags/v1") == "" {
		t.Fatal("a tag other than the one shown was deleted")
	}
}

func TestFetchKeepsUnpublishedTagUnderPruneTags(t *testing.T) {
	f := newBindingFixture(t)
	ctx := context.Background()
	f.run(f.repo, "config", "fetch.pruneTags", "true")
	f.run(f.repo, "config", "remote.origin.pruneTags", "true")
	f.run(f.repo, "config", "--add", "remote.origin.fetch", "+refs/tags/*:refs/tags/*")
	if err := f.g.CreateTag(ctx, f.repo, "local-candidate", "", "release notes"); err != nil {
		t.Fatal(err)
	}
	f.run(f.origin, "branch", "gone", "main")
	f.run(f.repo, "fetch", "-q", "--no-tags", "origin", "+refs/heads/*:refs/remotes/origin/*")
	f.run(f.origin, "branch", "-D", "gone")
	if err := f.g.Fetch(ctx, f.repo); err != nil {
		t.Fatal(err)
	}
	if f.refAt(f.repo, "refs/tags/local-candidate") == "" {
		t.Fatal("a background fetch erased an unpublished local tag")
	}
	if f.refAt(f.repo, "refs/remotes/origin/gone") != "" {
		t.Fatal("a background fetch must still prune remote-tracking branches")
	}
}

func TestFetchDoesNotRestoreLocallyDeletedTag(t *testing.T) {
	f := newBindingFixture(t)
	ctx := context.Background()
	f.run(f.repo, "config", "remote.origin.tagOpt", "--tags")
	f.run(f.repo, "tag", "v1")
	f.run(f.repo, "push", "-q", "origin", "refs/tags/v1")
	if err := f.g.DeleteTag(ctx, f.repo, TagRef{Name: "v1", Object: f.refAt(f.repo, "refs/tags/v1")}, false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := f.g.Fetch(ctx, f.repo); err != nil {
			t.Fatal(err)
		}
		if f.refAt(f.repo, "refs/tags/v1") != "" {
			t.Fatalf("background fetch %d brought back a tag deleted locally", i+1)
		}
	}
	if f.refAt(f.origin, "refs/tags/v1") == "" {
		t.Fatal("a local deletion must leave the remote's tag")
	}
}

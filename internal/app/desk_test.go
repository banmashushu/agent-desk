package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/internal/notify"
	"agent-desk/internal/quota"
)

type fakeQuotas struct {
	mu       sync.Mutex
	snaps    []quota.Snapshot
	refresh  chan struct{}
	redeemed chan string
	changes  notify.Notifier
}

func newFakeQuotas() *fakeQuotas {
	return &fakeQuotas{
		snaps:    []quota.Snapshot{{Provider: agent.Codex, Configured: true}},
		refresh:  make(chan struct{}, 4),
		redeemed: make(chan string, 4),
	}
}

func (f *fakeQuotas) Snapshots() []quota.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]quota.Snapshot(nil), f.snaps...)
}

func (f *fakeQuotas) Refresh(ctx context.Context) {
	if _, ok := ctx.Deadline(); !ok {
		panic("refresh without a deadline")
	}
	f.refresh <- struct{}{}
	f.changes.Notify()
}

func (f *fakeQuotas) Redeem(ctx context.Context, id string) error {
	if _, ok := ctx.Deadline(); !ok {
		panic("redeem without a deadline")
	}
	f.redeemed <- id
	return nil
}

func (f *fakeQuotas) Subscribe(fn func()) func() { return f.changes.Subscribe(fn) }

func waitFor[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
		var zero T
		return zero
	}
}

func TestDeskCombinesSessionsAndQuotas(t *testing.T) {
	demo := NewDemo(fixedNow)
	q := newFakeQuotas()
	d := NewDesk(demo, q)

	if len(d.Sessions()) != len(demo.Sessions()) {
		t.Fatal("sessions not passed through")
	}
	if got := d.Quotas(); len(got) != 1 || got[0].Provider != agent.Codex {
		t.Fatalf("quotas = %+v", got)
	}
	if err := d.Send(demo.Sessions()[0].ID, "hi"); err != nil {
		t.Fatal(err)
	}
}

func TestDeskQuotaActionsRunInTheBackground(t *testing.T) {
	q := newFakeQuotas()
	d := NewDesk(NewDemo(fixedNow), q)

	d.RefreshQuotas()
	waitFor(t, q.refresh)

	d.RedeemResetCard("credit-1")
	if got := waitFor(t, q.redeemed); got != "credit-1" {
		t.Fatalf("redeemed %q", got)
	}
}

func TestDeskSubscribeCoversBothSources(t *testing.T) {
	demo := NewDemo(fixedNow)
	q := newFakeQuotas()
	d := NewDesk(demo, q)
	calls := make(chan struct{}, 8)
	cancel := d.Subscribe(func() { calls <- struct{}{} })

	_ = demo.Send(demo.Sessions()[0].ID, "x")
	waitFor(t, calls)
	q.changes.Notify()
	waitFor(t, calls)

	cancel()
	q.changes.Notify()
	select {
	case <-calls:
		t.Fatal("called after cancel")
	default:
	}
}

func TestDeskWithoutQuotas(t *testing.T) {
	d := NewDesk(NewDemo(fixedNow), nil)
	if got := d.Quotas(); got != nil {
		t.Fatalf("quotas = %+v", got)
	}
	d.RefreshQuotas()
	d.RedeemResetCard("x")
	d.Subscribe(func() {})()
}

func TestDeskPassesSessionControlsThrough(t *testing.T) {
	demo := NewDemo(fixedNow)
	d := NewDesk(demo, nil)
	id, err := d.NewSession(NewSessionRequest{Provider: agent.Claude, Cwd: "/w", Model: "opus"})
	if err != nil {
		t.Fatal(err)
	}
	if got := byID(d.Sessions(), id); got.ID != id || got.Model != "opus" || got.ModelChoice != "opus" {
		t.Fatalf("session = %+v", got)
	}
	if err := d.Interrupt(id); err != nil {
		t.Fatal(err)
	}
	if got := d.Providers(); len(got) != 2 || got[0] != agent.Codex {
		t.Fatalf("providers = %v", got)
	}
	if got := d.Models(agent.Codex); len(got) != 1 || len(got[0].Efforts) != 2 {
		t.Fatalf("models = %+v", got)
	}
	if err := d.SetModel(id, "demo-smart", ""); err != nil {
		t.Fatal(err)
	}
	if got := byID(d.Sessions(), id); got.ModelChoice != "demo-smart" {
		t.Fatalf("session = %+v", got)
	}
	if err := d.SetModel("missing", "x", ""); err == nil {
		t.Fatal("an unknown session is refused")
	}
	if err := d.Respond(id, "x", agent.Deny); err == nil {
		t.Fatal("the demo has no approvals")
	}
}

type fakeWorktrees struct {
	err       error
	removed   *[]string
	entries   []gitx.Entry
	listErr   error
	discarded *[]string
	restored  *[]gitx.Worktree
}

func (f fakeWorktrees) Merge(_ context.Context, from gitx.Worktree, into string) (int, error) {
	switch from.Path {
	case "/wt/clash":
		return 0, gitx.ErrMergeConflict
	}
	*f.discarded = append(*f.discarded, "merged "+from.Path+" into "+into)
	return 3, nil
}

func (f fakeWorktrees) RevertFile(_ context.Context, _, _ string) error  { return f.err }
func (f fakeWorktrees) RevertPatch(_ context.Context, _, _ string) error { return f.err }

func (f fakeWorktrees) RestoreCheckpoint(_ context.Context, _, _ string) error { return f.err }
func (f fakeWorktrees) DiffCheckpoint(_ context.Context, _, _ string) ([]gitx.FileChange, error) {
	return nil, f.err
}

func (f fakeWorktrees) CommitAll(_ context.Context, _, _ string) (string, error) {
	return "abc1234", f.err
}

func (f fakeWorktrees) CreatePR(_ context.Context, _ string, _ gitx.CreatePRRequest) (string, error) {
	return "https://github.com/example/repo/pull/1", f.err
}

func (f fakeWorktrees) LoadTree(_ context.Context, _ string, _ int) (gitx.GitTree, error) {
	return gitx.GitTree{Branch: "main"}, f.err
}

func (f fakeWorktrees) CommitDetail(_ context.Context, _, hash string) (gitx.CommitDetail, error) {
	return gitx.CommitDetail{Hash: hash}, f.err
}

func (f fakeWorktrees) SwitchBranch(_ context.Context, _, _ string) error { return f.err }
func (f fakeWorktrees) SmartSwitchBranch(_ context.Context, _, _ string, _ bool) (gitx.SmartSwitchResult, error) {
	return gitx.SmartSwitchResult{}, f.err
}
func (f fakeWorktrees) CreateBranch(_ context.Context, _, _ string) error { return f.err }
func (f fakeWorktrees) DeleteBranch(_ context.Context, _, _ string) error { return f.err }
func (f fakeWorktrees) MergeBranch(_ context.Context, _, _ string) error  { return f.err }
func (f fakeWorktrees) AbortMerge(_ context.Context, _ string) error      { return f.err }
func (f fakeWorktrees) Fetch(_ context.Context, _ string) error           { return f.err }
func (f fakeWorktrees) Pull(_ context.Context, _ string) error            { return f.err }
func (f fakeWorktrees) Push(_ context.Context, _ string) error            { return f.err }
func (f fakeWorktrees) PushPreview(_ context.Context, _ string) (gitx.PushPreview, error) {
	return gitx.PushPreview{}, f.err
}
func (f fakeWorktrees) PushConfirmed(_ context.Context, _ string, _ gitx.PushPlan) error {
	return f.err
}
func (f fakeWorktrees) RemoteTags(_ context.Context, _ string) (gitx.RemoteTagList, error) {
	return gitx.RemoteTagList{Remote: "origin"}, f.err
}
func (f fakeWorktrees) CreateTag(_ context.Context, _, _, _, _ string) error     { return f.err }
func (f fakeWorktrees) PushTag(_ context.Context, _ string, _ gitx.TagRef) error { return f.err }
func (f fakeWorktrees) PushTags(_ context.Context, _ string, _ []gitx.TagRef) error {
	return f.err
}
func (f fakeWorktrees) FetchTag(_ context.Context, _ string, _ gitx.TagRef) error { return f.err }
func (f fakeWorktrees) DeleteTag(_ context.Context, _ string, _ gitx.TagRef, _ bool) error {
	return f.err
}
func (f fakeWorktrees) CreateBranchAt(_ context.Context, _, _, _ string) error { return f.err }
func (f fakeWorktrees) ForceDeleteBranch(_ context.Context, _, _ string) error { return f.err }
func (f fakeWorktrees) RebaseBranch(_ context.Context, _, _ string) error      { return f.err }
func (f fakeWorktrees) CherryPick(_ context.Context, _, _ string) error        { return f.err }
func (f fakeWorktrees) RevertCommit(_ context.Context, _, _ string) error      { return f.err }
func (f fakeWorktrees) ResetToCommit(_ context.Context, _, _ string, _ gitx.ResetMode) error {
	return f.err
}
func (f fakeWorktrees) StashApply(_ context.Context, _, _ string) error { return f.err }
func (f fakeWorktrees) StashPop(_ context.Context, _, _ string) error   { return f.err }
func (f fakeWorktrees) StashDrop(_ context.Context, _, _ string) error  { return f.err }
func (f fakeWorktrees) ListIssues(_ context.Context, _ string, _ int) ([]gitx.GitHubIssue, error) {
	return nil, f.err
}
func (f fakeWorktrees) CurrentPRReview(_ context.Context, _ string) (gitx.PRContext, error) {
	return gitx.PRContext{}, f.err
}
func (f fakeWorktrees) ListCIRuns(_ context.Context, _, _ string, _ int) ([]gitx.CIRun, error) {
	return nil, f.err
}
func (f fakeWorktrees) FailedCILogs(_ context.Context, _ string, _ int64) (string, error) {
	return "", f.err
}
func (f fakeWorktrees) AutoDraftPR(_ context.Context, _ string) (string, string, error) {
	return "", "", f.err
}

func (f fakeWorktrees) Restore(_ context.Context, wt gitx.Worktree) error {
	if wt.Repo == "" {
		return errors.New("no repository")
	}
	*f.restored = append(*f.restored, wt)
	return nil
}

func (f fakeWorktrees) List(context.Context) ([]gitx.Entry, error) { return f.entries, f.listErr }

func (f fakeWorktrees) Discard(_ context.Context, wt gitx.Worktree, keepBranch bool) (bool, error) {
	if wt.Path == "/wt/stuck" {
		return false, errors.New("git refused")
	}
	note := wt.Path
	if keepBranch {
		note += " (branch kept)"
	}
	*f.discarded = append(*f.discarded, note)
	return keepBranch, nil
}

func (f fakeWorktrees) Create(_ context.Context, dir, _ string) (gitx.Worktree, error) {
	if f.err != nil {
		return gitx.Worktree{}, f.err
	}
	return gitx.Worktree{Path: "/wt/r-1", Cwd: "/wt/r-1/sub", Branch: "agent-desk/task-1", Base: "abc1234"}, nil
}

func (f fakeWorktrees) Remove(_ context.Context, wt gitx.Worktree) error {
	if f.removed != nil {
		*f.removed = append(*f.removed, wt.Path)
	}
	return errors.New("kept")
}

func TestASessionCanStartInItsOwnWorktree(t *testing.T) {
	demo := NewDemo(fixedNow)
	d := NewDesk(demo, nil).WithWorktrees(fakeWorktrees{})
	id, err := d.NewSession(NewSessionRequest{Provider: agent.Codex, Cwd: "/repo/sub", Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	if s := byID(d.Sessions(), id); s.Cwd != "/wt/r-1/sub" {
		t.Fatalf("session = %+v", s)
	}
	bad := NewDesk(demo, nil).WithWorktrees(fakeWorktrees{err: ErrNotRepo})
	if _, err := bad.NewSession(NewSessionRequest{Provider: agent.Codex, Cwd: "/tmp", Worktree: true}); !errors.Is(err, ErrNotRepo) {
		t.Fatalf("outside a repository = %v", err)
	}
	if _, err := NewDesk(demo, nil).NewSession(NewSessionRequest{Provider: agent.Codex, Cwd: "/r", Worktree: true}); err == nil {
		t.Fatal("without git there are no worktrees")
	}
	var removed []string
	failing := NewDesk(demo, nil).WithWorktrees(fakeWorktrees{removed: &removed})
	if _, err := failing.NewSession(NewSessionRequest{Provider: "gemini", Cwd: "/repo", Worktree: true}); err == nil {
		t.Fatal("an agent that is not there is refused")
	}
	if len(removed) != 1 || removed[0] != "/wt/r-1" {
		t.Fatalf("the unused worktree is taken back: %v", removed)
	}
}

type fakeChanges struct {
	refreshed int
	subs      notify.Notifier
}

func (f *fakeChanges) Get(agent.Snapshot) changes.Result {
	return changes.Result{State: changes.Ready, Changes: gitx.Changes{Files: []gitx.FileChange{{Path: "a.go"}}}}
}
func (f *fakeChanges) Refresh(agent.Snapshot)              { f.refreshed++ }
func (f *fakeChanges) Subscribe(fn func()) (cancel func()) { return f.subs.Subscribe(fn) }

func TestDeskPassesChangesThrough(t *testing.T) {
	plain := NewDesk(NewDemo(fixedNow), nil)
	if r := plain.Changes(agent.Snapshot{}); r.State != changes.Unknown {
		t.Fatalf("without a source = %+v", r)
	}
	plain.RefreshChanges(agent.Snapshot{})
	src := &fakeChanges{}
	d := plain.WithChanges(src)
	if r := d.Changes(agent.Snapshot{}); r.State != changes.Ready || len(r.Changes.Files) != 1 {
		t.Fatalf("changes = %+v", r)
	}
	d.RefreshChanges(agent.Snapshot{})
	calls := 0
	cancel := d.Subscribe(func() { calls++ })
	src.subs.Notify()
	cancel()
	if src.refreshed != 1 || calls != 1 {
		t.Fatalf("refreshed %d, notified %d", src.refreshed, calls)
	}
}

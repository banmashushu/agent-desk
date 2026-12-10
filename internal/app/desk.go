package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/internal/quota"
	"agent-desk/internal/session"
)

const (
	refreshTimeout = time.Minute
	redeemTimeout  = time.Minute
)

// SessionSource runs agent sessions; see session.Manager.
type SessionSource interface {
	Sessions() []agent.Snapshot
	Providers() []agent.Provider
	Models(p agent.Provider) []agent.Model
	Skills(p agent.Provider, cwd string) []agent.Skill
	SetModel(sessionID, model, effort string) error
	SetServiceTier(sessionID, tier string) error
	Create(spec session.Spec) (string, error)
	Send(sessionID, text string) error
	SendFiles(sessionID, text string, files []string) error
	Interrupt(sessionID string) error
	Compact(sessionID string) error
	CancelQueued(sessionID, queueID string) error
	SendQueuedNow(sessionID, queueID string) error
	InterruptAndSend(sessionID, text string, files []string) error
	Fork(sessionID string) (string, error)
	Respond(sessionID, approvalID string, d agent.Decision) error
	Answer(sessionID, approvalID string, answers map[string][]string) error
	Subscribe(fn func()) (cancel func())
	Archive(sessionID string) error
	Unarchive(sessionID string) ([]agent.Snapshot, error)
	Archived() []agent.Snapshot
	SearchSessions(query string, includeArchived bool, limit int) []agent.SessionSearchHit
	DeleteArchived(sessionID string) error
	ListExternal(ctx context.Context) ([]agent.ExternalSession, error)
	Import(ext agent.ExternalSession) (string, error)
	SyncSession(ctx context.Context, sessionID string) error
	LoadBackgroundTask(ctx context.Context, sessionID, taskID string) (agent.BackgroundTaskDetail, error)
	Rename(sessionID, title string) error
	SetPinned(sessionID string, pinned bool) error
	SetBranch(sessionID, branch string) error
	SetPermission(sessionID string, p agent.Permission) error
	SetPlanMode(sessionID string, on bool) error
	Record(sessionID string, notes []agent.Item) error
}

// QuotaSource tracks quota; see quota.Service.
type QuotaSource interface {
	Snapshots() []quota.Snapshot
	Refresh(ctx context.Context)
	Redeem(ctx context.Context, creditID string) error
	Subscribe(fn func()) (cancel func())
}

// Worktrees cuts sessions' own git worktrees, and takes back one nothing
// was done in; see gitx.Worktrees.
type Worktrees interface {
	Create(ctx context.Context, dir, title string) (gitx.Worktree, error)
	Remove(ctx context.Context, wt gitx.Worktree) error
	List(ctx context.Context) ([]gitx.Entry, error)
	Discard(ctx context.Context, wt gitx.Worktree, keepBranch bool) (kept bool, err error)
	Restore(ctx context.Context, wt gitx.Worktree) error
	MarkArchived(ctx context.Context, wt gitx.Worktree, key string) error
	ArchivedPlace(ctx context.Context, repo, key string) (gitx.Place, bool, error)
	ForgetArchived(ctx context.Context, repo, key string) error
	Merge(ctx context.Context, from gitx.Worktree, intoDir string) (int, error)
	RevertFile(ctx context.Context, dir, relPath string) error
	RevertPatch(ctx context.Context, dir, patch string) error
	RestoreCheckpoint(ctx context.Context, dir, ref string) error
	DiffCheckpoint(ctx context.Context, dir, ref string) ([]gitx.FileChange, error)
	CommitAll(ctx context.Context, dir, message string) (string, error)
	CreatePR(ctx context.Context, dir string, req gitx.CreatePRRequest) (string, error)
	LoadTree(ctx context.Context, dir string, maxCommits int) (gitx.GitTree, error)
	CommitDetail(ctx context.Context, dir, hash string) (gitx.CommitDetail, error)
	SwitchBranch(ctx context.Context, dir, branch string) error
	SmartSwitchBranch(ctx context.Context, dir, branch string, restoreStash bool) (gitx.SmartSwitchResult, error)
	CreateBranch(ctx context.Context, dir, branch string) error
	DeleteBranch(ctx context.Context, dir, branch string) error
	MergeBranch(ctx context.Context, dir, branch string) error
	AbortMerge(ctx context.Context, dir string) error
	Fetch(ctx context.Context, dir string) error
	Pull(ctx context.Context, dir string) error
	Push(ctx context.Context, dir string) error
	PushPreview(ctx context.Context, dir string) (gitx.PushPreview, error)
	PushConfirmed(ctx context.Context, dir string, plan gitx.PushPlan) error
	RemoteTags(ctx context.Context, dir string) (gitx.RemoteTagList, error)
	CreateTag(ctx context.Context, dir, name, target, message string) error
	PushTag(ctx context.Context, dir string, tag gitx.TagRef) error
	PushTags(ctx context.Context, dir string, tags []gitx.TagRef) error
	FetchTag(ctx context.Context, dir string, tag gitx.TagRef) error
	DeleteTag(ctx context.Context, dir string, tag gitx.TagRef, deleteRemote bool) error
	CreateBranchAt(ctx context.Context, dir, branch, startPoint string) error
	ForceDeleteBranch(ctx context.Context, dir, branch string) error
	RebaseBranch(ctx context.Context, dir, onto string) error
	CherryPick(ctx context.Context, dir, hash string) error
	RevertCommit(ctx context.Context, dir, hash string) error
	ResetToCommit(ctx context.Context, dir, hash string, mode gitx.ResetMode) error
	StashApply(ctx context.Context, dir, ref string) error
	StashPop(ctx context.Context, dir, ref string) error
	StashDrop(ctx context.Context, dir, ref string) error
	ListIssues(ctx context.Context, dir string, limit int) ([]gitx.GitHubIssue, error)
	CurrentPRReview(ctx context.Context, dir string) (gitx.PRContext, error)
	ListCIRuns(ctx context.Context, dir, branch string, limit int) ([]gitx.CIRun, error)
	FailedCILogs(ctx context.Context, dir string, runID int64) (string, error)
	AutoDraftPR(ctx context.Context, dir string) (string, string, error)
}

// worktreeTimeout bounds cutting a worktree for a new session.
const worktreeTimeout = time.Minute

// ChangeSource reads sessions' changes; see changes.Source.
type ChangeSource interface {
	Get(s agent.Snapshot) changes.Result
	Refresh(s agent.Snapshot)
	Subscribe(fn func()) (cancel func())
}

// Desk is the Core of the app: sessions from one source, quota from another.
type Desk struct {
	sessions  SessionSource
	quotas    QuotaSource
	worktrees Worktrees
	changes   ChangeSource
	delegator Delegator
	// cleaning makes cleaning worktrees and bringing sessions back one at
	// a time, so a cleaning never takes a worktree a session just got back.
	// The copies With makes share it.
	cleaning *sync.Mutex
	// archiving holds the sessions being archived, until they show as
	// archived, so a cleaning in between does not take their worktrees.
	archiving *archivingSet
}

// WithChanges returns d, reading sessions' changes from src.
func (d *Desk) WithChanges(src ChangeSource) *Desk {
	c := *d
	c.changes = src
	return &c
}

func (d *Desk) Changes(s agent.Snapshot) changes.Result {
	if d.changes == nil {
		return changes.Result{}
	}
	return d.changes.Get(s)
}

func (d *Desk) RefreshChanges(s agent.Snapshot) {
	if d.changes != nil {
		d.changes.Refresh(s)
	}
}

// NewDesk returns a Desk. quotas may be nil when no agent's quota can be read.
func NewDesk(sessions SessionSource, quotas QuotaSource) *Desk {
	return &Desk{sessions: sessions, quotas: quotas, cleaning: &sync.Mutex{}, archiving: newArchivingSet()}
}

func (d *Desk) Sessions() []agent.Snapshot { return d.sessions.Sessions() }

// EnsureLoaded triggers lazy transcript loading for an older active session.
func (d *Desk) EnsureLoaded(sessionID string) {
	type loader interface {
		EnsureLoaded(sessionID string)
	}
	if l, ok := d.sessions.(loader); ok {
		l.EnsureLoaded(sessionID)
	}
}

func (d *Desk) Providers() []agent.Provider { return d.sessions.Providers() }

func (d *Desk) Models(p agent.Provider) []agent.Model { return d.sessions.Models(p) }

func (d *Desk) Skills(p agent.Provider, cwd string) []agent.Skill {
	return d.sessions.Skills(p, cwd)
}

func (d *Desk) SetModel(sessionID, model, effort string) error {
	return d.sessions.SetModel(sessionID, model, effort)
}

func (d *Desk) SetServiceTier(sessionID, tier string) error {
	return d.sessions.SetServiceTier(sessionID, tier)
}

// WithWorktrees returns d, able to start sessions in their own worktrees.
func (d *Desk) WithWorktrees(w Worktrees) *Desk {
	c := *d
	c.worktrees = w
	return &c
}

// NewSession creates a session; one asked to work in its own worktree gets
// it first, in the same place inside the repository. Cutting a worktree
// runs git, which may take a while: callers on the main thread run such a
// request in the background.
func (d *Desk) NewSession(req NewSessionRequest) (string, error) {
	spec := session.Spec{
		Provider: req.Provider, Cwd: req.Cwd, Model: req.Model,
		Effort: req.Effort, ServiceTier: req.ServiceTier, PlanMode: req.PlanMode,
		Permission: req.Permission, Env: req.Env,
		WorkflowRunID: req.WorkflowRunID, WorkflowNodeID: req.WorkflowNodeID,
	}
	if !req.Worktree {
		return d.sessions.Create(spec)
	}
	if d.worktrees == nil {
		return "", errors.New("app: git is not available for worktrees")
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	wt, err := d.worktrees.Create(ctx, req.Cwd, "")
	if err != nil {
		return "", err
	}
	if script := strings.TrimSpace(req.SetupScript); script != "" {
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script)
		cmd.Dir = wt.Path
		cmd.Env = append(os.Environ(), req.Env...)
		if out, err := cmd.CombinedOutput(); err != nil {
			if rmErr := d.worktrees.Remove(ctx, wt); rmErr != nil {
				slog.Warn("app: an unused worktree stays", "worktree", wt.Path, "error", rmErr)
			}
			msg := strings.TrimSpace(string(out))
			if len(msg) > 200 {
				msg = msg[len(msg)-200:]
			}
			if msg != "" {
				return "", fmt.Errorf("app: worktree setup failed: %w: %s", err, msg)
			}
			return "", fmt.Errorf("app: worktree setup failed: %w", err)
		}
	}
	spec.Cwd, spec.Worktree, spec.Branch, spec.Base, spec.Repo = wt.Cwd, wt.Path, wt.Branch, wt.Base, wt.Repo
	id, err := d.sessions.Create(spec)
	if err != nil {
		if rmErr := d.worktrees.Remove(ctx, wt); rmErr != nil {
			slog.Warn("app: an unused worktree stays", "worktree", wt.Path, "error", rmErr)
		}
		return "", err
	}
	return id, nil
}

func (d *Desk) Send(sessionID, text string) error { return d.sessions.Send(sessionID, text) }

// SendFiles sends the user's text with the files they attached.
func (d *Desk) SendFiles(sessionID, text string, files []string) error {
	return d.sessions.SendFiles(sessionID, text, files)
}

func (d *Desk) Record(sessionID string, notes []agent.Item) error {
	return d.sessions.Record(sessionID, notes)
}

func (d *Desk) Interrupt(sessionID string) error { return d.sessions.Interrupt(sessionID) }

func (d *Desk) Compact(sessionID string) error { return d.sessions.Compact(sessionID) }

func (d *Desk) CancelQueued(sessionID, queueID string) error {
	return d.sessions.CancelQueued(sessionID, queueID)
}

func (d *Desk) SendQueuedNow(sessionID, queueID string) error {
	return d.sessions.SendQueuedNow(sessionID, queueID)
}

func (d *Desk) InterruptAndSend(sessionID, text string, files []string) error {
	return d.sessions.InterruptAndSend(sessionID, text, files)
}

func (d *Desk) Fork(sessionID string) (string, error) {
	return d.sessions.Fork(sessionID)
}

func (d *Desk) DeleteArchived(sessionID string) error {
	tree := archivedTree(d.sessions.Archived(), sessionID)
	if err := d.sessions.DeleteArchived(sessionID); err != nil {
		return err
	}
	d.forgetPlaces(tree)
	return nil
}

func (d *Desk) ListExternal(ctx context.Context) ([]agent.ExternalSession, error) {
	return d.sessions.ListExternal(ctx)
}

func (d *Desk) ImportSession(ext agent.ExternalSession) (string, error) {
	return d.sessions.Import(ext)
}

func (d *Desk) SyncSession(ctx context.Context, sessionID string) error {
	return d.sessions.SyncSession(ctx, sessionID)
}

func (d *Desk) LoadBackgroundTask(ctx context.Context, sessionID, taskID string) (agent.BackgroundTaskDetail, error) {
	return d.sessions.LoadBackgroundTask(ctx, sessionID, taskID)
}

func (d *Desk) RevertFile(sessionID, relPath string) error {
	if d.worktrees == nil {
		return errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	if err := d.worktrees.RevertFile(ctx, s.Cwd, relPath); err != nil {
		return err
	}
	d.RefreshChanges(s)
	return nil
}

func (d *Desk) RevertPatch(sessionID, patch string) error {
	if d.worktrees == nil {
		return errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return fmt.Errorf("%w: %q", agent.ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	if err := d.worktrees.RevertPatch(ctx, s.Cwd, patch); err != nil {
		return err
	}
	d.RefreshChanges(s)
	return nil
}

func (d *Desk) RestoreCheckpoint(sessionID, ref string) error {
	if d.worktrees == nil {
		return errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	if err := d.worktrees.RestoreCheckpoint(ctx, s.Cwd, ref); err != nil {
		return err
	}
	d.RefreshChanges(s)
	return nil
}

func (d *Desk) DiffCheckpoint(sessionID, ref string) ([]gitx.FileChange, error) {
	if d.worktrees == nil {
		return nil, errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return d.worktrees.DiffCheckpoint(ctx, s.Cwd, ref)
}

func (d *Desk) CommitChanges(sessionID, message string) (string, error) {
	if d.worktrees == nil {
		return "", errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	sha, err := d.worktrees.CommitAll(ctx, s.Cwd, message)
	if err != nil {
		return "", err
	}
	d.RefreshChanges(s)
	return sha, nil
}

func (d *Desk) CreatePR(sessionID string, req gitx.CreatePRRequest) (string, error) {
	if d.worktrees == nil {
		return "", errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return d.worktrees.CreatePR(ctx, s.Cwd, req)
}

func (d *Desk) LoadGitTree(sessionID string) (gitx.GitTree, error) {
	if d.worktrees == nil {
		return gitx.GitTree{}, errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return gitx.GitTree{}, fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return d.worktrees.LoadTree(ctx, s.Cwd, 80)
}

func (d *Desk) CommitDetail(sessionID, hash string) (gitx.CommitDetail, error) {
	if d.worktrees == nil {
		return gitx.CommitDetail{}, errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return gitx.CommitDetail{}, fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return d.worktrees.CommitDetail(ctx, s.Cwd, hash)
}

func (d *Desk) SwitchBranch(sessionID, branch string) error {
	if d.worktrees == nil {
		return errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	if err := d.worktrees.SwitchBranch(ctx, s.Cwd, branch); err != nil {
		return err
	}
	d.RefreshChanges(s)
	return nil
}

func (d *Desk) SmartSwitchBranch(sessionID, branch string, restoreStash bool) (gitx.SmartSwitchResult, error) {
	if d.worktrees == nil {
		return gitx.SmartSwitchResult{}, errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return gitx.SmartSwitchResult{}, fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	res, err := d.worktrees.SmartSwitchBranch(ctx, s.Cwd, branch, restoreStash)
	if err != nil {
		return gitx.SmartSwitchResult{}, err
	}
	d.RefreshChanges(s)
	return res, nil
}

func (d *Desk) CreateBranch(sessionID, branch string) error {
	if d.worktrees == nil {
		return errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	if err := d.worktrees.CreateBranch(ctx, s.Cwd, branch); err != nil {
		return err
	}
	d.RefreshChanges(s)
	return nil
}

func (d *Desk) DeleteBranch(sessionID, branch string) error {
	if d.worktrees == nil {
		return errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	return d.worktrees.DeleteBranch(ctx, s.Cwd, branch)
}

func (d *Desk) MergeBranch(sessionID, branch string) error {
	if d.worktrees == nil {
		return errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	err := d.worktrees.MergeBranch(ctx, s.Cwd, branch)
	d.RefreshChanges(s)
	return err
}

func (d *Desk) AbortMerge(sessionID string) error {
	if d.worktrees == nil {
		return errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	if err := d.worktrees.AbortMerge(ctx, s.Cwd); err != nil {
		return err
	}
	d.RefreshChanges(s)
	return nil
}

func (d *Desk) findSession(id string) (agent.Snapshot, bool) {
	for _, s := range d.sessions.Sessions() {
		if s.ID == id {
			return s, true
		}
	}
	return agent.Snapshot{}, false
}

func (d *Desk) Rename(sessionID, title string) error { return d.sessions.Rename(sessionID, title) }

func (d *Desk) SetPinned(sessionID string, pinned bool) error {
	return d.sessions.SetPinned(sessionID, pinned)
}

func (d *Desk) SetPermission(sessionID string, p agent.Permission) error {
	return d.sessions.SetPermission(sessionID, p)
}

func (d *Desk) SetPlanMode(sessionID string, on bool) error {
	return d.sessions.SetPlanMode(sessionID, on)
}

func (d *Desk) Respond(sessionID, approvalID string, decision agent.Decision) error {
	return d.sessions.Respond(sessionID, approvalID, decision)
}

func (d *Desk) Answer(sessionID, approvalID string, answers map[string][]string) error {
	return d.sessions.Answer(sessionID, approvalID, answers)
}

func (d *Desk) Quotas() []quota.Snapshot {
	if d.quotas == nil {
		return nil
	}
	return d.quotas.Snapshots()
}

func (d *Desk) RefreshQuotas() {
	if d.quotas == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
		defer cancel()
		d.quotas.Refresh(ctx)
	}()
}

func (d *Desk) RedeemResetCard(creditID string) {
	if d.quotas == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), redeemTimeout)
		defer cancel()
		if err := d.quotas.Redeem(ctx, creditID); err != nil {
			slog.Warn("app: using a reset credit failed", "error", err)
		}
	}()
}

func (d *Desk) Subscribe(fn func()) (cancel func()) {
	cancels := []func(){d.sessions.Subscribe(fn)}
	if d.quotas != nil {
		cancels = append(cancels, d.quotas.Subscribe(fn))
	}
	if d.changes != nil {
		cancels = append(cancels, d.changes.Subscribe(fn))
	}
	return func() {
		for _, c := range cancels {
			c()
		}
	}
}

// Package app is the boundary between the interface and the engine that
// runs agent sessions. The interface depends only on Core, so its tests run
// against a fake and the engine can change behind it.
package app

import (
	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/internal/orchestrator"
	"agent-desk/internal/quota"
	"agent-desk/internal/session"
	"context"
	"errors"
)

var (
	// ErrUnknownSession is returned for a session ID the core does not know.
	ErrUnknownSession = agent.ErrUnknownSession
	// ErrEmptyMessage is returned when the text to send is blank.
	ErrEmptyMessage = agent.ErrEmptyMessage
	// ErrBadAttachment is returned for attached files that are not
	// absolute paths, or too many of them.
	ErrBadAttachment = session.ErrBadAttachment
	// ErrCannotFork is returned for a fork the session's agent cannot make.
	ErrCannotFork = session.ErrCannotFork
	// MaxAttachments caps the files one message carries.
	MaxAttachments = session.MaxAttachments
	// ErrNotRepo is returned for a worktree asked for outside a repository,
	// and ErrNoCommits for one asked for in a repository with no commit.
	ErrNotRepo   = gitx.ErrNotRepo
	ErrNoCommits = gitx.ErrNoCommits
	// ErrBusy is returned when archiving a session at work, or one under it.
	ErrBusy = session.ErrBusy
	// ErrFreerThanParent is returned for a permission freer than the
	// session's parent works with.
	ErrFreerThanParent = session.ErrFreerThanParent
	// ErrTooDeep, ErrTooMany and ErrOutOfTime say why a task could not be
	// handed on: the session is too deep, its tree has all the agents it
	// may, or the tree's agents used up their time.
	ErrTooDeep   = orchestrator.ErrTooDeep
	ErrTooMany   = orchestrator.ErrTooMany
	ErrOutOfTime = orchestrator.ErrOutOfTime
	// ErrMergeConflict, ErrNothingToMerge and ErrMergePreviewStale say why
	// an agent's changes were not merged.
	ErrMergeConflict     = gitx.ErrMergeConflict
	ErrNothingToMerge    = gitx.ErrNothingToMerge
	ErrMergePreviewStale = gitx.ErrMergePreviewStale
	// ErrWorktreeNotRestored is returned when archived sessions came back
	// but one's cleaned worktree could not be made again.
	ErrWorktreeNotRestored = errors.New("app: a worktree could not be made again")
)

// NewSessionRequest describes a session the user starts.
type NewSessionRequest struct {
	Provider agent.Provider
	Cwd      string
	// Model is the agent's default when empty.
	Model string
	// Effort is the reasoning effort chosen, "" for the default.
	Effort string
	// ServiceTier is the speed tier chosen (e.g. Codex Fast Mode), "" for default.
	ServiceTier string
	// PlanMode starts the session in orthogonal read-only planning mode.
	PlanMode bool
	// Worktree makes the session work in its own git worktree, cut from the
	// commit Cwd's checkout is on.
	Worktree bool
	// Permission is how freely the session's agent works; its default
	// when empty.
	Permission agent.Permission
	// Env are optional extra KEY=VALUE environment variables from the
	// session's project environment.
	Env []string
	// SetupScript is an optional shell command run in a newly created
	// worktree before starting the session.
	SetupScript string
	// WorkflowRunID and WorkflowNodeID associate an internal worker session
	// with the workflow run & node that spawned it.
	WorkflowRunID  string
	WorkflowNodeID string
}

// Core runs agent sessions and tracks quota for the interface.
//
// Its methods never block on an agent or the network: Send records the
// user's message right away, and the quota actions run in the background.
// What they return are snapshots the caller may keep; they do not change.
type Core interface {
	// Sessions returns every session, newest activity first.
	Sessions() []agent.Snapshot
	// Providers returns the agents new sessions can run, Codex first.
	Providers() []agent.Provider
	// Models returns an agent's models as far as they are known; reading
	// them goes on in the background, and Subscribe hears when they arrive.
	Models(p agent.Provider) []agent.Model
	// Skills returns skills and agent-native commands available for p in
	// cwd; reading them goes on in the background, and Subscribe hears when
	// they arrive.
	Skills(p agent.Provider, cwd string) []agent.Skill
	// SetModel chooses a session's model and reasoning effort, "" for the
	// agent's defaults.
	SetModel(sessionID, model, effort string) error
	// SetServiceTier switches a session's speed tier (e.g. Codex Fast Mode).
	SetServiceTier(sessionID, tier string) error
	// Changes returns what is known of a session's changes in its folder;
	// reading them goes on in the background.
	Changes(s agent.Snapshot) changes.Result
	// RefreshChanges reads a session's changes again.
	RefreshChanges(s agent.Snapshot)
	// NewSession creates an idle session as req says and returns its ID.
	NewSession(req NewSessionRequest) (string, error)
	// Worktrees lists the sessions' git worktrees and who works in each.
	// It runs git: callers on the main thread run it in the background.
	Worktrees(ctx context.Context) ([]WorktreeInfo, error)
	// RemoveUnusedWorktrees removes the worktrees no session works in and
	// nothing would be lost from, and returns how many went.
	RemoveUnusedWorktrees(ctx context.Context) (int, error)
	// Archive puts away a session the user started, with the sessions
	// under it; ErrBusy while one is at work.
	Archive(sessionID string) error
	// Unarchive brings back an archived session the user started, with
	// the sessions under it, and makes their cleaned worktrees again; it
	// runs git, so callers on the main thread run it in the background.
	// ErrWorktreeNotRestored says the sessions are back but a worktree is
	// not.
	Unarchive(sessionID string) error
	// ArchivedSessions returns the archived sessions, without transcripts.
	ArchivedSessions() []agent.Snapshot
	// DeleteArchived permanently deletes an archived session and the
	// sessions under it along with their transcripts.
	DeleteArchived(sessionID string) error
	// ListExternal lists existing external CLI sessions (Codex & Claude)
	// that can be imported into agent-desk. Runs off the main thread.
	ListExternal(ctx context.Context) ([]agent.ExternalSession, error)
	// ImportSession creates an agent-desk session wired to resume ext.
	ImportSession(ext agent.ExternalSession) (string, error)
	// SyncSession pulls newer turns and context usage from the external CLI.
	SyncSession(ctx context.Context, sessionID string) error
	// LoadBackgroundTask loads the live or completed transcript/output for a
	// background task (such as a Claude Code subagent or background shell).
	LoadBackgroundTask(ctx context.Context, sessionID, taskID string) (agent.BackgroundTaskDetail, error)
	// MergeChild brings an agent's changes, from its own worktree, into its
	// parent's folder as changes not yet committed; all of them or none,
	// ErrMergeConflict when they clash. It runs git, so callers on the main
	// thread run it in the background. It returns how many files changed.
	MergeChild(childID string) (int, error)
	// CheckMergeChild dry-runs merging childID's worktree into its parent's
	// working tree without modifying files, returning conflicting paths if any.
	CheckMergeChild(childID string) ([]string, error)
	// ChildPatchFile writes exactly the changes MergeChild would bring from
	// childID's worktree to a read-only file, and returns it and the files
	// it changes. It runs git.
	ChildPatchFile(childID string) (string, []string, error)
	// SearchSessions searches across active and optionally archived sessions'
	// titles and transcripts for query (case-insensitive).
	SearchSessions(query string, includeArchived bool, limit int) []agent.SessionSearchHit
	// RevertFile discards changes to relPath in sessionID's repository.
	RevertFile(sessionID, relPath string) error
	// RevertPatch reverse-applies a single unified diff hunk patch in sessionID's repository.
	RevertPatch(sessionID, patch string) error
	// RestoreCheckpoint restores sessionID's working tree to a hidden turn
	// checkpoint ref captured before an earlier user turn.
	RestoreCheckpoint(sessionID, ref string) error
	// DiffCheckpoint reports which files changed between ref and sessionID's
	// current working tree so the user can preview what rolling back reverts.
	DiffCheckpoint(sessionID, ref string) ([]gitx.FileChange, error)
	// CommitChanges stages all changes in sessionID's repository and commits
	// them with message, returning the short commit SHA.
	CommitChanges(sessionID, message string) (string, error)
	// CreatePR pushes sessionID's branch and creates a GitHub pull request via gh.
	CreatePR(sessionID string, req gitx.CreatePRRequest) (string, error)
	// LoadGitTree reads local branches, worktrees, and the commit graph for
	// sessionID's repository.
	LoadGitTree(sessionID string) (gitx.GitTree, error)
	// CommitDetail returns metadata and unified patch for commit hash.
	CommitDetail(sessionID, hash string) (gitx.CommitDetail, error)
	// SwitchBranch checks out branch in sessionID's repository.
	SwitchBranch(sessionID, branch string) error
	// SmartSwitchBranch stashes dirty local changes, checks out branch, and
	// optionally pops the stash onto the target branch.
	SmartSwitchBranch(sessionID, branch string, restoreStash bool) (gitx.SmartSwitchResult, error)
	// CreateBranch creates and checks out a new local branch at HEAD.
	CreateBranch(sessionID, branch string) error
	// DeleteBranch safely deletes a merged local branch.
	DeleteBranch(sessionID, branch string) error
	// MergeBranch merges branch into the checked-out branch without an editor.
	MergeBranch(sessionID, branch string) error
	// AbortMerge aborts an in-progress git merge, rebase, cherry-pick, or revert.
	AbortMerge(sessionID string) error
	// FetchGit updates and prunes the remote-tracking branches of every
	// remote in sessionID's repository, leaving local tags alone.
	FetchGit(sessionID string) error
	// FetchTag fetches the one remote tag named by tag.Remote and tag.Name.
	FetchTag(sessionID string, tag gitx.TagRef) error
	// PullGit runs `git pull --ff-only` in sessionID's repository.
	PullGit(sessionID string) error
	// PushGit pushes plan, the plan of a push preview of sessionID's
	// repository the user confirmed, only while it is still what a push
	// would send; otherwise it fails with gitx.ErrPushChanged.
	PushGit(sessionID string, plan gitx.PushPlan) error
	// PushPreview returns the outgoing commits and changed files that a push
	// of sessionID's checked-out branch would send, with its plan.
	PushPreview(sessionID string) (gitx.PushPreview, error)
	// RemoteTags queries the repository's tag remote for its tags.
	RemoteTags(sessionID string) (gitx.RemoteTagList, error)
	// CreateTag creates a local tag at target (or HEAD when target is empty).
	CreateTag(sessionID, name, target, message string) error
	// PushTag pushes exactly the one local tag shown, as the object shown, to
	// the remote shown with it.
	PushTag(sessionID string, tag gitx.TagRef) error
	// PushTags pushes exactly the local tags listed, as the objects shown, to
	// the remote they were shown with.
	PushTags(sessionID string, tags []gitx.TagRef) error
	// DeleteTag removes the local tag shown or, when deleteRemote is true,
	// deletes it from the remote shown, while it still names the object shown.
	DeleteTag(sessionID string, tag gitx.TagRef, deleteRemote bool) error
	// CreateBranchAt creates and checks out a branch from startPoint (branch or SHA).
	CreateBranchAt(sessionID, branch, startPoint string) error
	// ForceDeleteBranch force-deletes a local branch (`git branch -D`).
	ForceDeleteBranch(sessionID, branch string) error
	// RebaseBranch rebases the current branch onto target branch.
	RebaseBranch(sessionID, onto string) error
	// CherryPick applies a single commit onto the current branch.
	CherryPick(sessionID, hash string) error
	// RevertCommit creates a commit reverting hash.
	RevertCommit(sessionID, hash string) error
	// ResetToCommit resets the current branch to hash (soft, mixed, or hard).
	ResetToCommit(sessionID, hash string, mode gitx.ResetMode) error
	// StashApply applies a stash entry without dropping it.
	StashApply(sessionID, ref string) error
	// StashPop applies and removes a stash entry.
	StashPop(sessionID, ref string) error
	// StashDrop permanently removes a stash entry.
	StashDrop(sessionID, ref string) error
	// ListGitHubIssues lists open issues for sessionID's repository via gh.
	ListGitHubIssues(sessionID string) ([]gitx.GitHubIssue, error)
	// CurrentPRReview fetches the current branch's PR and inline review comments via gh.
	CurrentPRReview(sessionID string) (gitx.PRContext, error)
	// ListCIRuns lists recent GitHub Actions workflow runs for sessionID's repo via gh.
	ListCIRuns(sessionID string) ([]gitx.CIRun, error)
	// FailedCILogs fetches the failed step logs for runID via gh.
	FailedCILogs(sessionID string, runID int64) (string, error)
	// AutoDraftPR builds a starter PR title and body from recent branch commits & diff stat.
	AutoDraftPR(sessionID string) (title, body string, err error)
	// Send sends the user's text to a session.
	Send(sessionID, text string) error
	// SendFiles sends the user's text with the files they attached, by
	// absolute path; files alone make a message too.
	SendFiles(sessionID, text string, files []string) error
	// Interrupt stops a session's running turn.
	Interrupt(sessionID string) error
	// Compact asks a session's agent to compact its conversation context.
	Compact(sessionID string) error
	// CancelQueued removes a queued follow-up message before it is sent.
	CancelQueued(sessionID, queueID string) error
	// SendQueuedNow interrupts the running turn and sends the queued message immediately.
	SendQueuedNow(sessionID, queueID string) error
	// InterruptAndSend interrupts any running turn and sends the edited prompt immediately.
	InterruptAndSend(sessionID, text string, files []string) error
	// Fork creates a new session forked from sessionID's conversation.
	Fork(sessionID string) (string, error)
	// Rename gives a session the user's title; a blank one is refused.
	Rename(sessionID, title string) error
	// SetPinned pins or unpins a session at the top of its project group.
	SetPinned(sessionID string, pinned bool) error
	// SetPermission changes how freely a session's agent works, from its
	// next step or turn.
	SetPermission(sessionID string, p agent.Permission) error
	// SetPlanMode toggles read-only planning mode independently of the
	// session's approval permission (ask / edit / auto).
	SetPlanMode(sessionID string, on bool) error
	// Delegate hands the user's task to each of agents, as children of the
	// session, whose results come back to it. It may cut worktrees, so
	// callers on the main thread run it in the background. It returns the
	// agents the task went to, and why it did not go to the others.
	Delegate(sessionID string, agents []agent.Provider, task string) ([]agent.Provider, error)
	// DelegateReview hands reviewer an independent review of what the
	// session changed: the fixed patch and the commits holding it, without
	// the session's conversation. It runs git and may cut a worktree.
	DelegateReview(sessionID string, reviewer agent.Provider) error
	// Respond answers one of a session's waiting approvals. Only the
	// user's own click may call it.
	Respond(sessionID, approvalID string, d agent.Decision) error
	// Answer submits the user's answers to one of a session's waiting
	// ApprovalQuestion requests, keyed by Question.ID.
	Answer(sessionID, approvalID string, answers map[string][]string) error
	// Quotas returns each agent's quota, Codex first.
	Quotas() []quota.Snapshot
	// RefreshQuotas reads the quota again.
	RefreshQuotas()
	// RedeemResetCard uses a Codex reset credit; the outcome shows in
	// Quotas. The interface asks the user before calling it.
	RedeemResetCard(creditID string)
	// Subscribe calls fn after sessions or quota change, on the goroutine
	// that changed them, and returns a function that stops the calls. fn
	// must not block; the interface coalesces the calls into frames.
	Subscribe(fn func()) (cancel func())
}

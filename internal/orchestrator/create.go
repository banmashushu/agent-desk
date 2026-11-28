package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/internal/session"
)

// Worktrees cuts a session's own git worktree, and takes back one nothing
// was done in; see gitx.Worktrees.
type Worktrees interface {
	Create(ctx context.Context, dir, title string) (gitx.Worktree, error)
	Remove(ctx context.Context, wt gitx.Worktree) error
}

// CreateResult is the child created: where it works, when that is its own
// worktree, and whether the parent's uncommitted changes stayed behind.
type CreateResult struct {
	ID               string
	Worktree, Branch string
	SourceDirty      bool
}

// worktreeTimeout bounds cutting a child's worktree.
const worktreeTimeout = time.Minute

// CreateRequest is what an agent asks for.
type CreateRequest struct {
	// Agent is "codex" or "claude".
	Agent  string
	Prompt string
	Title  string
}

// CreateAgent starts a child of the caller's session on a task: in its own
// worktree of the caller's repository, or else in the caller's folder.
func (o *Orchestrator) CreateAgent(callerID string, req CreateRequest) (CreateResult, error) {
	provider, err := o.checkRequest(req)
	if err != nil {
		return CreateResult{}, err
	}
	o.createMu.Lock()
	defer o.createMu.Unlock()
	tree := index(o.s.Sessions())
	caller, ok := tree[callerID]
	if !ok {
		return CreateResult{}, fmt.Errorf("%w: %q", agent.ErrUnknownSession, callerID)
	}
	if err := o.mayCreate(tree, callerID); err != nil {
		return CreateResult{}, err
	}
	title := tidyTitle(req.Title, req.Prompt)
	wt, err := o.worktree(caller.Cwd, title)
	if err != nil {
		return CreateResult{}, err
	}
	cwd := caller.Cwd
	if wt.Path != "" {
		cwd = wt.Cwd
	}
	// Cutting the worktree takes a while: the user may have stopped the
	// caller meanwhile.
	if err := o.stillGoing(callerID); err != nil {
		o.dropWorktree(wt)
		return CreateResult{}, err
	}
	id, err := o.s.Create(session.Spec{
		Provider: provider, Cwd: cwd, ParentID: callerID, Title: title,
		Restricted: asksForEverything(caller), Reporting: true,
		Worktree: wt.Path, Branch: wt.Branch, Base: wt.Base, Repo: wt.Repo,
	})
	if err != nil {
		o.dropWorktree(wt)
		return CreateResult{}, err
	}
	o.mu.Lock()
	o.awaiting[id], o.parentOf[id], o.tasks[id] = true, callerID, 1
	o.startClockLocked(root(tree, callerID))
	o.mu.Unlock()
	task := agent.Item{Kind: agent.ItemNote, Code: agent.NoteTask, Text: req.Prompt}
	if err := o.s.Deliver(id, []agent.Item{task}, taskMessage(caller, req.Prompt, newNonce(), wt)); err != nil {
		o.unassign(id)
		return CreateResult{}, err
	}
	return CreateResult{ID: id, Worktree: wt.Path, Branch: wt.Branch, SourceDirty: wt.SourceDirty}, nil
}

// mayCreate checks that the caller may have another child: not too deep,
// not too many in its tree, and the tree still has time.
func (o *Orchestrator) mayCreate(tree map[string]agent.Snapshot, callerID string) error {
	if depth(tree, callerID)+1 > MaxDepth {
		return ErrTooDeep
	}
	rootID := root(tree, callerID)
	if children(tree, rootID) >= MaxChildren {
		return ErrTooMany
	}
	if err := o.stillGoing(callerID); err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.budgets[rootID].expired {
		return ErrOutOfTime
	}
	return nil
}

// stillGoing checks that the caller was not stopped.
func (o *Orchestrator) stillGoing(callerID string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.muted[callerID] {
		return ErrCallerStopped
	}
	return nil
}

// dropWorktree takes back a worktree cut for a child that never started.
func (o *Orchestrator) dropWorktree(wt gitx.Worktree) {
	if wt.Path == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	if err := o.wt.Remove(ctx, wt); err != nil {
		o.log.Warn("orchestrator: an unused worktree stays", "worktree", wt.Path, "error", err)
	}
}

// worktree cuts a child's own worktree when dir is in a repository with a
// commit to cut it from; otherwise the child shares dir.
func (o *Orchestrator) worktree(dir, title string) (gitx.Worktree, error) {
	if o.wt == nil {
		return gitx.Worktree{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	wt, err := o.wt.Create(ctx, dir, title)
	if errors.Is(err, gitx.ErrNotRepo) || errors.Is(err, gitx.ErrNoCommits) {
		return gitx.Worktree{}, nil
	}
	if err != nil {
		return gitx.Worktree{}, fmt.Errorf("orchestrator: could not make the agent's git worktree: %w", err)
	}
	return wt, nil
}

// asksForEverything reports whether a session asks the user before every
// change: Claude sessions do, and restricted ones. Their children must too,
// so handing work on never buys more freedom than the session had.
func asksForEverything(s agent.Snapshot) bool {
	return s.Provider == agent.Claude || s.Restricted
}

func (o *Orchestrator) checkRequest(req CreateRequest) (agent.Provider, error) {
	if err := checkPrompt(req.Prompt); err != nil {
		return "", err
	}
	p := agent.Provider(strings.ToLower(strings.TrimSpace(req.Agent)))
	if !slices.Contains(o.s.Providers(), p) {
		return "", fmt.Errorf("orchestrator: agent %q is not available", req.Agent)
	}
	return p, nil
}

func checkPrompt(prompt string) error {
	if strings.TrimSpace(prompt) == "" {
		return errors.New("orchestrator: the task is empty")
	}
	if len(prompt) > maxPrompt {
		return fmt.Errorf("orchestrator: the task is longer than %d bytes", maxPrompt)
	}
	return nil
}

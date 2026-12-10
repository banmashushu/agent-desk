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
	"agent-desk/internal/router"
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
	Provider         agent.Provider
	RoutedFrom       agent.Provider
	Worktree, Branch string
	SourceDirty      bool
}

// worktreeTimeout bounds cutting a child's worktree.
const worktreeTimeout = time.Minute

// dirtyCarrier is optionally implemented by Worktrees to snapshot uncommitted
// parent changes into a newly cut child worktree.
type dirtyCarrier interface {
	CarryDirty(ctx context.Context, wt gitx.Worktree, fromDir string) (gitx.Worktree, error)
}

// CreateRequest is what an agent asks for.
type CreateRequest struct {
	// Agent is "codex" or "claude".
	Agent string
	// Profile optionally names a reusable Agent Profile by ID or name; applies
	// its provider, model, permission ceiling, and system instructions.
	Profile string
	Prompt  string
	Title   string
	// CarryDirty snapshots uncommitted parent changes into the child's worktree
	// base commit when the parent checkout is dirty. When that fails the
	// child is not started.
	CarryDirty bool
	// NoContext leaves the parent's recent conversation out of a task the
	// user hands on, for a task that says all it needs, as a review of a
	// fixed diff does.
	NoContext bool
	// StartAt is a commit of the caller's repository the child's worktree
	// is cut from, instead of the caller's checkout and its working state:
	// for a task about fixed content, as a review of a frozen diff is. Only
	// the user's own hand-offs may set it.
	StartAt string
}

// startAtCreator is optionally implemented by Worktrees to cut a worktree
// from a given commit.
type startAtCreator interface {
	CreateAt(ctx context.Context, dir, title, commit string) (gitx.Worktree, error)
}

// CreateAgent starts a child of the caller's session on a task: in its own
// worktree of the caller's repository, or else in the caller's folder.
func (o *Orchestrator) CreateAgent(callerID string, req CreateRequest) (CreateResult, error) {
	return o.createAgent(callerID, req, false)
}

// createAgent starts the child; byUser marks a task the user handed on,
// which the child is told comes from the user.
func (o *Orchestrator) createAgent(callerID string, req CreateRequest, byUser bool) (CreateResult, error) {
	var profile ProfileSpec
	hasProfile := false
	if profQuery := strings.TrimSpace(req.Profile); profQuery != "" {
		if o.resolveProfile == nil {
			return CreateResult{}, errors.New("orchestrator: agent profiles are not configured")
		}
		spec, ok := o.resolveProfile(profQuery)
		if !ok {
			return CreateResult{}, fmt.Errorf("orchestrator: unknown agent profile %q", profQuery)
		}
		profile = spec
		hasProfile = true
		if strings.TrimSpace(req.Agent) == "" && spec.Provider != "" {
			req.Agent = string(spec.Provider)
		}
	}
	dec, err := o.checkRequest(req, byUser)
	if err != nil {
		return CreateResult{}, err
	}
	provider := dec.Provider
	if dec.FallbackFrom != "" && dec.FallbackFrom != provider {
		o.log.Info("orchestrator: quota-routed child agent", "from", dec.FallbackFrom, "to", provider, "reason", dec.Reason, "headroom", dec.Headroom)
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
	startAt := ""
	if byUser {
		startAt = req.StartAt
	}
	wt, err := o.worktree(caller.Cwd, title, req.CarryDirty, startAt)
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
	model := o.childModel(provider)
	perm := childPermission(caller, provider)
	deliverPrompt := req.Prompt
	if hasProfile {
		if m := strings.TrimSpace(profile.Model); m != "" {
			model = m
		}
		perm = childPermissionForProfile(caller, provider, profile.Permission)
		if inst := strings.TrimSpace(profile.Instructions); inst != "" {
			name := strings.TrimSpace(profile.Name)
			if name == "" {
				name = strings.TrimSpace(req.Profile)
			}
			deliverPrompt = fmt.Sprintf("[Agent Profile: %s]\n%s\n\n%s", name, inst, req.Prompt)
		}
	}
	id, err := o.s.Create(session.Spec{
		Provider: provider, Cwd: cwd, ParentID: callerID, Title: title, Model: model,
		WorkflowRunID: caller.WorkflowRunID, WorkflowNodeID: caller.WorkflowNodeID,
		Permission: perm, Reporting: true,
		Worktree: wt.Path, Branch: wt.Branch, Base: wt.Base, Repo: wt.Repo,
		Env: childEnv(caller, provider),
	})
	if err != nil {
		o.dropWorktree(wt)
		return CreateResult{}, err
	}
	o.adoptChild(tree, callerID, id, req.Prompt, byUser)
	task := agent.Item{Kind: agent.ItemNote, Code: agent.NoteTask, Text: req.Prompt}
	if byUser && req.NoContext {
		// Nothing of the conversation goes, not even the title its first
		// message gave the session.
		caller.Items, caller.Live, caller.Title = nil, nil, ""
	}
	if err := o.s.Deliver(id, []agent.Item{task}, taskMessage(caller, deliverPrompt, newNonce(), wt, byUser)); err != nil {
		o.unassign(id)
		if rerr := o.s.Reported(id); rerr != nil {
			o.log.Debug("orchestrator: clearing debt after failed initial delivery failed", "session", id, "error", rerr)
		}
		return CreateResult{}, err
	}
	return CreateResult{ID: id, Provider: provider, RoutedFrom: dec.FallbackFrom, Worktree: wt.Path, Branch: wt.Branch, SourceDirty: wt.SourceDirty}, nil
}

// adoptChild makes the new child owe its caller its task's result, and
// starts the tree's clock.
func (o *Orchestrator) adoptChild(tree map[string]agent.Snapshot, callerID, id, prompt string, byUser bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.awaiting[id], o.parentOf[id], o.tasks[id] = true, callerID, 1
	if byUser {
		o.handed[id] = prompt
	}
	o.startClockLocked(root(tree, callerID))
}

// mayCreate checks that the caller may have another child: not too deep,
// not too many in its tree, the tree still has time, and estimated spend is
// within any configured USD guardrail.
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
	if err := o.checkTreeSpend(rootID); err != nil {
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
func (o *Orchestrator) worktree(dir, title string, carryDirty bool, startAt string) (gitx.Worktree, error) {
	if o.wt == nil {
		if startAt != "" {
			return gitx.Worktree{}, errors.New("orchestrator: no worktrees to cut one at the given commit")
		}
		return gitx.Worktree{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	if startAt != "" {
		at, ok := o.wt.(startAtCreator)
		if !ok {
			return gitx.Worktree{}, errors.New("orchestrator: worktrees cannot be cut at a given commit")
		}
		wt, err := at.CreateAt(ctx, dir, title, startAt)
		if err != nil {
			return gitx.Worktree{}, fmt.Errorf("orchestrator: could not make the agent's git worktree: %w", err)
		}
		return wt, nil
	}
	wt, err := o.wt.Create(ctx, dir, title)
	if errors.Is(err, gitx.ErrNotRepo) || errors.Is(err, gitx.ErrNoCommits) {
		return gitx.Worktree{}, nil
	}
	if err != nil {
		return gitx.Worktree{}, fmt.Errorf("orchestrator: could not make the agent's git worktree: %w", err)
	}
	if carryDirty && wt.SourceDirty {
		if carrier, ok := o.wt.(dirtyCarrier); ok {
			synced, cerr := carrier.CarryDirty(ctx, wt, dir)
			if cerr != nil {
				// The child would work on a state that is not the
				// parent's, and its first changes would be the parent's.
				o.dropWorktree(wt)
				return gitx.Worktree{}, fmt.Errorf("orchestrator: could not bring the uncommitted changes into the agent's worktree: %w", cerr)
			}
			wt = synced
		}
	}
	return wt, nil
}

// childEnv is the project environment a child starts with. A child on the
// caller's own agent uses the caller's, so it reaches the same service and
// account the caller's conversation, which its task may quote, went to. A
// child on another agent gets the caller's minus the settings only the
// caller's agent reads, as a session of its agent in the project does.
func childEnv(caller agent.Snapshot, child agent.Provider) []string {
	if caller.Env == nil {
		return nil
	}
	if caller.Provider == child {
		return slices.Clone(caller.Env)
	}
	out := []string{}
	for _, kv := range caller.Env {
		k, _, _ := strings.Cut(kv, "=")
		if !agent.OwnsEnv(caller.Provider, k) || agent.OwnsEnv(child, k) {
			out = append(out, kv)
		}
	}
	return out
}

// childPermission is how freely a child works: as its parent does, as
// far as its agent can without working more freely than the parent, as
// freedom compares across agents. So a reviewer answering for the parent
// answers for its children, and handing work on never buys more freedom
// than the session had.
func childPermission(caller agent.Snapshot, child agent.Provider) agent.Permission {
	return agent.Within(child, agent.Freedom(caller.Provider, caller.Permission))
}

// childPermissionForProfile applies a profile's requested permission only when
// it stays strictly within the caller's freedom ceiling (never escalating).
func childPermissionForProfile(caller agent.Snapshot, child agent.Provider, profilePerm agent.Permission) agent.Permission {
	base := childPermission(caller, child)
	if profilePerm == "" || !profilePerm.Valid() {
		return base
	}
	callerLimit := agent.Freedom(caller.Provider, caller.Permission)
	fitted := agent.FitPermission(child, profilePerm)
	if agent.Freedom(child, fitted) <= callerLimit && agent.Freedom(child, fitted) <= agent.Freedom(child, base) {
		return fitted
	}
	return base
}

// childModel is the model the user chose for children of agent p: its
// default when none.
func (o *Orchestrator) childModel(p agent.Provider) string {
	if o.model == nil {
		return ""
	}
	return strings.TrimSpace(o.model(p))
}

func (o *Orchestrator) checkRequest(req CreateRequest, byUser bool) (router.Decision, error) {
	if err := checkPrompt(req.Prompt); err != nil {
		return router.Decision{}, err
	}
	p := agent.Provider(strings.ToLower(strings.TrimSpace(req.Agent)))
	isAuto := p == "" || p == router.AutoProvider
	allowFallback := !byUser || isAuto
	if o.route != nil && allowFallback {
		dec, err := o.route(p, true)
		if err != nil {
			return router.Decision{}, err
		}
		if !slices.Contains(o.s.Providers(), dec.Provider) {
			return router.Decision{}, fmt.Errorf("orchestrator: agent %q is not available", dec.Provider)
		}
		return dec, nil
	}
	if isAuto {
		ps := o.s.Providers()
		if len(ps) == 0 {
			return router.Decision{}, fmt.Errorf("orchestrator: agent %q is not available", req.Agent)
		}
		return router.Decision{Provider: ps[0], Reason: router.ReasonBestHeadroom}, nil
	}
	if !slices.Contains(o.s.Providers(), p) {
		return router.Decision{}, fmt.Errorf("orchestrator: agent %q is not available", req.Agent)
	}
	return router.Decision{Provider: p, Reason: router.ReasonRequested}, nil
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

package workflow

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	"agent-desk/internal/router"
	"agent-desk/internal/session"
)

// AgentRunner is the session backend used by Engine to drive Agent nodes
// (implemented by *app.Desk).
type AgentRunner interface {
	Providers() []agent.Provider
	NewSession(req app.NewSessionRequest) (string, error)
	Rename(sessionID, title string) error
	Send(sessionID, text string) error
	Interrupt(sessionID string) error
	Sessions() []agent.Snapshot
	Subscribe(fn func()) (cancel func())
}

// WorktreeCreator creates isolated git worktrees for workflow runs
// (implemented by *gitx.Worktrees).
type WorktreeCreator interface {
	Create(ctx context.Context, dir, title string) (gitx.Worktree, error)
}

type worktreeRemover interface {
	Remove(ctx context.Context, wt gitx.Worktree) error
}

type worktreeForceRemover interface {
	ForceRemove(ctx context.Context, wt gitx.Worktree) error
}

type worktreeDirtyCarrier interface {
	CarryDirty(ctx context.Context, wt gitx.Worktree, fromDir string) (gitx.Worktree, error)
}

type worktreeMerger interface {
	Merge(ctx context.Context, from gitx.Worktree, intoDir string) (int, error)
}

type worktreeChangesReader interface {
	Changes(ctx context.Context, dir, base string) (gitx.Changes, error)
}

const (
	worktreeCleanupTimeout = 15 * time.Second
	worktreeCreateTimeout  = 30 * time.Second
	worktreeMergeTimeout   = 30 * time.Second
	maxMergeConflictBytes  = 4 << 10
)

// EngineOptions configures a headless workflow Engine.
type EngineOptions struct {
	Agents            AgentRunner
	Worktrees         WorktreeCreator
	Store             *RunStore
	Shell             ShellRunner
	DefaultPermission func(agent.Provider) agent.Permission
	// Route optionally chooses or falls back to a healthy provider using live
	// quota headroom and fallback chains (called for "auto", exhausted nodes,
	// and once after a 429/quota Send failure).
	Route  func(preferred agent.Provider, background bool, exclude []agent.Provider) (router.Decision, error)
	Logger *slog.Logger
	Now    func() time.Time
}

// Engine orchestrates concurrent headless and interactive workflow runs.
type Engine struct {
	agents    AgentRunner
	worktrees WorktreeCreator
	store     *RunStore
	shell     ShellRunner
	permFn    func(agent.Provider) agent.Permission
	route     func(preferred agent.Provider, background bool, exclude []agent.Provider) (router.Decision, error)
	logger    *slog.Logger
	now       func() time.Time

	mu     sync.Mutex
	runs   map[string]*activeRun
	subs   map[int]func(RunRecord)
	nextID int
	unsub  func()
}

// NewEngine creates a headless workflow Engine.
func NewEngine(opts EngineOptions) *Engine {
	shell := opts.Shell
	if shell == nil {
		shell = DefaultShellRunner
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	e := &Engine{
		agents:    opts.Agents,
		worktrees: opts.Worktrees,
		store:     opts.Store,
		shell:     shell,
		permFn:    opts.DefaultPermission,
		route:     opts.Route,
		logger:    logger,
		now:       now,
		runs:      map[string]*activeRun{},
		subs:      map[int]func(RunRecord){},
	}
	if e.agents != nil {
		e.unsub = e.agents.Subscribe(e.onSessionsChanged)
	}
	return e
}

// Close stops all active runs and unsubscribes from the session backend.
func (e *Engine) Close() {
	if e == nil {
		return
	}
	if e.unsub != nil {
		e.unsub()
		e.unsub = nil
	}
	e.mu.Lock()
	active := make([]*activeRun, 0, len(e.runs))
	for _, r := range e.runs {
		active = append(active, r)
	}
	e.mu.Unlock()
	for _, r := range active {
		e.Stop(r.id)
	}
}

// Subscribe registers fn to be invoked on every workflow run state transition.
func (e *Engine) Subscribe(fn func(RunRecord)) (cancel func()) {
	e.mu.Lock()
	e.nextID++
	id := e.nextID
	e.subs[id] = fn
	e.mu.Unlock()
	return func() {
		e.mu.Lock()
		delete(e.subs, id)
		e.mu.Unlock()
	}
}

// Start validates req, optionally creates a run-level git worktree, and begins
// executing the workflow graph asynchronously.
func (e *Engine) Start(ctx context.Context, req RunRequest) (RunRecord, error) {
	graph := req.Graph.Clone()
	if len(graph.Nodes) == 0 {
		return RunRecord{}, errors.New("workflow: graph has no nodes")
	}
	if config.WorkflowHasCycle(graph) {
		return RunRecord{}, config.ErrBadWorkflow
	}
	cwd := strings.TrimSpace(req.Cwd)
	if cwd == "" {
		return RunRecord{}, errors.New("workflow: working directory is required")
	}

	workCwd := cwd
	var wtDir, wtPath, wtRepo, wtRef, wtBase string
	var wtCarriedDirty bool
	wantRunWT := req.Worktree || graph.Worktree
	if wantRunWT && e.worktrees != nil {
		title := graph.Name
		if title == "" {
			title = "workflow"
		}
		wt, err := e.worktrees.Create(ctx, cwd, title)
		if err != nil {
			return RunRecord{}, fmt.Errorf("workflow: create worktree: %w", err)
		}
		wtPath = wt.Path
		wtRepo = wt.Repo
		wtBase = wt.Base
		wtCarriedDirty = wt.CarriedDirty
		wtDir = wt.Cwd
		if wtDir == "" {
			wtDir = wt.Path
		}
		wtRef = wt.Branch
		workCwd = wtDir
	}

	runID := newRunID()
	now := e.now().UTC()
	nodes := make(map[string]*NodeState, len(graph.Nodes))
	nodeByID := make(map[string]config.WorkflowNode, len(graph.Nodes))
	for _, n := range graph.Nodes {
		nodes[n.ID] = &NodeState{
			NodeID: n.ID,
			Status: NodeIdle,
		}
		nodeByID[n.ID] = n
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = session.InitialTitle(req.Task)
	}
	rec := RunRecord{
		ID:                   runID,
		Title:                title,
		WorkflowID:           graph.ID,
		WorkflowName:         graph.Name,
		Task:                 req.Task,
		Cwd:                  cwd,
		WorktreeDir:          wtDir,
		WorktreePath:         wtPath,
		WorktreeRepo:         wtRepo,
		WorktreeRef:          wtRef,
		WorktreeBase:         wtBase,
		WorktreeCarriedDirty: wtCarriedDirty,
		Trigger:              req.Trigger,
		Status:               RunRunning,
		StartedAt:            now,
		Nodes:                nodes,
		LoopCounts:           map[string]int{},
		Graph:                graph,
	}

	ar := &activeRun{
		id:               runID,
		eng:              e,
		rec:              rec,
		workCwd:          workCwd,
		runHasWorktree:   wtDir != "",
		env:              cloneStrings(req.Env),
		autoApproveGates: req.AutoApproveGates,
		nodeByID:         nodeByID,
		nodeGen:          map[string]int{},
		pendingGen:       map[string]int{},
		loopFeedback:     map[string]string{},
		agentWatch:       map[string]*agentWatchState{},
		cancels:          map[string]context.CancelFunc{},
		doneCh:           make(chan struct{}),
	}

	e.mu.Lock()
	e.runs[runID] = ar
	e.mu.Unlock()

	ar.step()
	return ar.snapshot(), nil
}

// Get returns the live or persisted RunRecord for runID.
func (e *Engine) Get(runID string) (RunRecord, bool) {
	e.mu.Lock()
	ar := e.runs[runID]
	e.mu.Unlock()
	if ar != nil {
		return ar.snapshot(), true
	}
	return e.store.Get(runID)
}

// List returns recent runs, merging live active runs with persisted history.
func (e *Engine) List(limit int) []RunRecord {
	byID := map[string]RunRecord{}
	var order []string
	if e.store != nil {
		for _, r := range e.store.List(limit) {
			byID[r.ID] = r
			order = append(order, r.ID)
		}
	}
	e.mu.Lock()
	for id, ar := range e.runs {
		snap := ar.snapshot()
		if _, ok := byID[id]; !ok {
			order = append([]string{id}, order...)
		}
		byID[id] = snap
	}
	e.mu.Unlock()
	out := make([]RunRecord, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// ApproveGate unpauses a waiting Human Gate node with optional guidance note.
func (e *Engine) ApproveGate(runID, nodeID, note string) error {
	e.mu.Lock()
	ar := e.runs[runID]
	e.mu.Unlock()
	if ar == nil {
		return fmt.Errorf("workflow: run %q is not active", runID)
	}
	return ar.approveGate(nodeID, note)
}

// Stop cancels all running shells and interrupts active agent sessions in runID.
func (e *Engine) Stop(runID string) {
	e.mu.Lock()
	ar := e.runs[runID]
	e.mu.Unlock()
	if ar == nil {
		return
	}
	ar.stop()
}

// RenameRun updates the human-facing title of an active or persisted run.
func (e *Engine) RenameRun(runID, title string) (RunRecord, error) {
	if e == nil || runID == "" {
		return RunRecord{}, errors.New("workflow: run ID is required")
	}
	clean := strings.TrimSpace(strings.ReplaceAll(title, "\n", " "))
	if runes := []rune(clean); len(runes) > 60 {
		clean = strings.TrimSpace(string(runes[:60]))
	}
	if clean == "" {
		return RunRecord{}, errors.New("workflow: title cannot be empty")
	}

	e.mu.Lock()
	ar := e.runs[runID]
	e.mu.Unlock()
	if ar != nil {
		ar.mu.Lock()
		ar.rec.Title = clean
		snap := ar.rec.Clone()
		ar.mu.Unlock()
		e.publish(snap)
		return snap, nil
	}
	if e.store == nil {
		return RunRecord{}, fmt.Errorf("workflow: unknown run %q", runID)
	}
	rec, ok := e.store.Get(runID)
	if !ok {
		return RunRecord{}, fmt.Errorf("workflow: unknown run %q", runID)
	}
	rec.Title = clean
	if err := e.store.Save(rec); err != nil {
		return RunRecord{}, err
	}
	e.publish(rec)
	return rec, nil
}

// DeleteRun stops runID if active, removes it from persisted history, and
// cleans up its run-level git worktree if no other run still references it.
func (e *Engine) DeleteRun(runID string) error {
	if e == nil || runID == "" {
		return nil
	}
	prev, had := e.Get(runID)
	e.Stop(runID)
	e.mu.Lock()
	delete(e.runs, runID)
	e.mu.Unlock()
	if e.store != nil {
		if err := e.store.Delete(runID); err != nil {
			return err
		}
	}
	if had {
		e.cleanupRunWorktrees([]RunRecord{prev})
	}
	return nil
}

// ClearFinishedRuns removes all terminal (done/failed/stopped) runs from both
// in-memory active tracking and persisted history without touching active runs,
// and cleans up any unreferenced run-level git worktrees.
func (e *Engine) ClearFinishedRuns() (int, error) {
	if e == nil {
		return 0, nil
	}
	removedByID := map[string]RunRecord{}
	e.mu.Lock()
	for id, ar := range e.runs {
		snap := ar.snapshot()
		if snap.Status.Terminal() {
			delete(e.runs, id)
			removedByID[id] = snap
		}
	}
	e.mu.Unlock()
	if e.store != nil {
		storeRemoved, err := e.store.ClearTerminalRecords()
		if err != nil {
			return 0, err
		}
		for _, r := range storeRemoved {
			removedByID[r.ID] = r
		}
	}
	removed := make([]RunRecord, 0, len(removedByID))
	for _, r := range removedByID {
		removed = append(removed, r)
	}
	e.cleanupRunWorktrees(removed)
	return len(removed), nil
}

// RunChanges reads the git diff of runID's isolated worktree (or working
// directory when not isolated) so the UI can preview all code changes made by
// the workflow run before merging them back into the main checkout.
func (e *Engine) RunChanges(ctx context.Context, runID string) (gitx.Changes, error) {
	if e == nil || e.worktrees == nil {
		return gitx.Changes{}, errors.New("workflow: git changes unavailable")
	}
	reader, ok := e.worktrees.(worktreeChangesReader)
	if !ok {
		return gitx.Changes{}, errors.New("workflow: worktree diff reader unavailable")
	}
	rec, found := e.Get(runID)
	if !found {
		return gitx.Changes{}, fmt.Errorf("workflow: unknown run %q", runID)
	}
	if wt, _, ok := runWorktreeSpec(rec); ok {
		return reader.Changes(ctx, wt.Path, wt.Base)
	}
	if strings.TrimSpace(rec.Cwd) == "" {
		return gitx.Changes{}, errors.New("workflow: run has no working directory")
	}
	return reader.Changes(ctx, rec.Cwd, "")
}

// MergeRun merges a finished run's isolated git worktree back into its main
// repository checkout (rec.Cwd) and records the merge outcome on the run.
func (e *Engine) MergeRun(ctx context.Context, runID string) (int, error) {
	if e == nil || e.worktrees == nil {
		return 0, errors.New("workflow: git worktrees unavailable")
	}
	merger, ok := e.worktrees.(worktreeMerger)
	if !ok {
		return 0, errors.New("workflow: worktree merge unavailable")
	}
	rec, found := e.Get(runID)
	if !found {
		return 0, fmt.Errorf("workflow: unknown run %q", runID)
	}
	if !rec.Status.Terminal() {
		return 0, fmt.Errorf("workflow: run %q is still active", runID)
	}
	wt, _, ok := runWorktreeSpec(rec)
	if !ok {
		return 0, errors.New("workflow: run has no isolated worktree to merge")
	}
	if strings.TrimSpace(rec.Cwd) == "" {
		return 0, errors.New("workflow: run has no target checkout directory")
	}
	nFiles, err := merger.Merge(ctx, wt, rec.Cwd)
	if errors.Is(err, gitx.ErrNothingToMerge) {
		nFiles = 0
		err = nil
	}
	if err != nil {
		return 0, err
	}

	e.mu.Lock()
	ar := e.runs[runID]
	e.mu.Unlock()
	if ar != nil {
		ar.mu.Lock()
		ar.rec.WorktreeMerged = true
		ar.rec.WorktreeMergeFiles = nFiles
		rec = ar.rec.Clone()
		ar.mu.Unlock()
	} else {
		rec.WorktreeMerged = true
		rec.WorktreeMergeFiles = nFiles
	}
	e.publish(rec)
	return nFiles, nil
}

func runWorktreeSpec(rec RunRecord) (gitx.Worktree, string, bool) {
	path := strings.TrimSpace(rec.WorktreePath)
	if path == "" {
		path = strings.TrimSpace(rec.WorktreeDir)
	}
	if path == "" {
		return gitx.Worktree{}, "", false
	}
	repo := strings.TrimSpace(rec.WorktreeRepo)
	if repo == "" {
		repo = strings.TrimSpace(rec.Cwd)
	}
	if repo == "" {
		return gitx.Worktree{}, "", false
	}
	cleanKey := filepath.Clean(path)
	return gitx.Worktree{
		Repo:         repo,
		Path:         path,
		Cwd:          rec.WorktreeDir,
		Branch:       rec.WorktreeRef,
		Base:         rec.WorktreeBase,
		CarriedDirty: rec.WorktreeCarriedDirty,
	}, cleanKey, true
}

func nodeWorktreeSpec(rec RunRecord, st *NodeState) (gitx.Worktree, string, bool) {
	if st == nil {
		return gitx.Worktree{}, "", false
	}
	path := strings.TrimSpace(st.WorktreePath)
	if path == "" {
		return gitx.Worktree{}, "", false
	}
	repo := strings.TrimSpace(st.WorktreeRepo)
	if repo == "" {
		repo = strings.TrimSpace(rec.WorktreeRepo)
	}
	if repo == "" {
		repo = strings.TrimSpace(rec.Cwd)
	}
	if repo == "" {
		return gitx.Worktree{}, "", false
	}
	return gitx.Worktree{
		Repo:         repo,
		Path:         path,
		Cwd:          st.WorktreeDir,
		Branch:       st.WorktreeRef,
		Base:         st.WorktreeBase,
		CarriedDirty: st.WorktreeCarriedDirty,
	}, filepath.Clean(path), true
}

func (e *Engine) cleanupRunWorktrees(removed []RunRecord) {
	if e == nil || len(removed) == 0 || e.worktrees == nil {
		return
	}
	forceRem, hasForce := e.worktrees.(worktreeForceRemover)
	plainRem, hasPlain := e.worktrees.(worktreeRemover)
	if !hasForce && !hasPlain {
		return
	}
	inUse := map[string]bool{}
	for _, rem := range e.List(0) {
		if _, key, ok := runWorktreeSpec(rem); ok {
			inUse[key] = true
		}
		for _, st := range rem.Nodes {
			if _, key, ok := nodeWorktreeSpec(rem, st); ok {
				inUse[key] = true
			}
		}
	}
	cleaned := map[string]bool{}
	removeOne := func(runID string, wt gitx.Worktree, key string) {
		if inUse[key] || cleaned[key] {
			return
		}
		cleaned[key] = true
		ctx, cancel := context.WithTimeout(context.Background(), worktreeCleanupTimeout)
		var err error
		if hasForce {
			err = forceRem.ForceRemove(ctx, wt)
		} else {
			err = plainRem.Remove(ctx, wt)
		}
		cancel()
		if err != nil {
			e.logger.Warn("workflow: remove run worktree failed", "run", runID, "path", wt.Path, "error", err)
		}
	}
	for _, rec := range removed {
		for _, st := range rec.Nodes {
			if wt, key, ok := nodeWorktreeSpec(rec, st); ok {
				removeOne(rec.ID, wt, key)
			}
		}
		if wt, key, ok := runWorktreeSpec(rec); ok {
			removeOne(rec.ID, wt, key)
		}
	}
}

// RetryFromFailed resumes a failed or stopped run in-place on the same
// RunRecord ID (without creating a duplicate entry in the Runs list):
// all already-completed (NodeDone) steps keep their outputs and timestamps,
// while failed/skipped/incomplete steps (and optionally fromNodeID plus its
// downstream descendants) are reset to NodeIdle and re-dispatched.
func (e *Engine) RetryFromFailed(ctx context.Context, prevRunID, fromNodeID string, env []string) (RunRecord, error) {
	if e == nil {
		return RunRecord{}, errors.New("workflow: engine unavailable")
	}
	prev, ok := e.Get(prevRunID)
	if !ok {
		return RunRecord{}, fmt.Errorf("workflow: unknown run %q", prevRunID)
	}
	if !prev.Status.Terminal() {
		return RunRecord{}, fmt.Errorf("workflow: run %q is still active", prevRunID)
	}
	graph := prev.Graph.Clone()
	if len(graph.Nodes) == 0 {
		return RunRecord{}, errors.New("workflow: graph has no nodes")
	}
	if config.WorkflowHasCycle(graph) {
		return RunRecord{}, config.ErrBadWorkflow
	}
	cwd := strings.TrimSpace(prev.Cwd)
	if cwd == "" {
		return RunRecord{}, errors.New("workflow: working directory is required")
	}

	// Determine which nodes must be reset: any node that did not finish cleanly
	// (plus fromNodeID and its downstream non-loop descendants if specified).
	resetSet := map[string]bool{}
	if fromNodeID != "" {
		resetSet[fromNodeID] = true
		queue := []string{fromNodeID}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, edge := range graph.Edges {
				if edge.Loop || edge.From != cur {
					continue
				}
				if !resetSet[edge.To] {
					resetSet[edge.To] = true
					queue = append(queue, edge.To)
				}
			}
		}
	}
	for _, n := range graph.Nodes {
		st := prev.Nodes[n.ID]
		if st == nil || st.Status != NodeDone {
			resetSet[n.ID] = true
		}
	}
	if len(resetSet) == 0 {
		return RunRecord{}, errors.New("workflow: no failed or incomplete nodes to retry")
	}
	// Also reset any downstream descendant of a reset node so stale results
	// never mix with retried upstream outputs.
	queue := make([]string, 0, len(resetSet))
	for id := range resetSet {
		queue = append(queue, id)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, edge := range graph.Edges {
			if edge.Loop || edge.From != cur {
				continue
			}
			if !resetSet[edge.To] {
				resetSet[edge.To] = true
				queue = append(queue, edge.To)
			}
		}
	}

	// Reuse the prior worktree directory when it still exists on disk so
	// completed upstream edits are preserved; otherwise fall back cleanly.
	workCwd := cwd
	wtDir := ""
	wtPath := ""
	wtRepo := ""
	wtRef := ""
	wtBase := ""
	wtCarriedDirty := false
	if prev.WorktreeDir != "" {
		if info, err := os.Stat(prev.WorktreeDir); err == nil && info.IsDir() {
			wtDir = prev.WorktreeDir
			wtPath = prev.WorktreePath
			if wtPath == "" {
				wtPath = prev.WorktreeDir
			}
			wtRepo = prev.WorktreeRepo
			if wtRepo == "" {
				wtRepo = prev.Cwd
			}
			wtRef = prev.WorktreeRef
			wtBase = prev.WorktreeBase
			wtCarriedDirty = prev.WorktreeCarriedDirty
			workCwd = wtDir
		}
	}
	if wtDir == "" && graph.Worktree && e.worktrees != nil {
		title := graph.Name
		if title == "" {
			title = "workflow"
		}
		wt, err := e.worktrees.Create(ctx, cwd, title)
		if err != nil {
			return RunRecord{}, fmt.Errorf("workflow: create worktree: %w", err)
		}
		wtPath = wt.Path
		wtRepo = wt.Repo
		wtBase = wt.Base
		wtCarriedDirty = wt.CarriedDirty
		wtDir = wt.Cwd
		if wtDir == "" {
			wtDir = wt.Path
		}
		wtRef = wt.Branch
		workCwd = wtDir
	}

	runID := prev.ID
	startedAt := prev.StartedAt
	if startedAt.IsZero() {
		startedAt = e.now().UTC()
	}
	trigger := prev.Trigger
	if trigger == "" {
		trigger = "retry"
	}
	nodes := make(map[string]*NodeState, len(graph.Nodes))
	nodeByID := make(map[string]config.WorkflowNode, len(graph.Nodes))
	for _, n := range graph.Nodes {
		nodeByID[n.ID] = n
		prevSt := prev.Nodes[n.ID]
		if !resetSet[n.ID] && prevSt != nil && prevSt.Status == NodeDone {
			nodes[n.ID] = prevSt.Clone()
			continue
		}
		attempts := 0
		if prevSt != nil {
			attempts = prevSt.Attempts
		}
		nodes[n.ID] = &NodeState{
			NodeID:   n.ID,
			Status:   NodeIdle,
			Attempts: attempts,
		}
	}

	rec := RunRecord{
		ID:                   runID,
		Title:                prev.DisplayTitle(),
		WorkflowID:           graph.ID,
		WorkflowName:         graph.Name,
		Task:                 prev.Task,
		Cwd:                  cwd,
		WorktreeDir:          wtDir,
		WorktreePath:         wtPath,
		WorktreeRepo:         wtRepo,
		WorktreeRef:          wtRef,
		WorktreeBase:         wtBase,
		WorktreeCarriedDirty: wtCarriedDirty,
		WorktreeMerged:       false,
		WorktreeMergeFiles:   0,
		Trigger:              trigger,
		Status:               RunRunning,
		StartedAt:            startedAt,
		FinishedAt:           time.Time{},
		Error:                "",
		Nodes:                nodes,
		LoopCounts:           map[string]int{},
		Graph:                graph,
	}

	ar := &activeRun{
		id:             runID,
		eng:            e,
		rec:            rec,
		workCwd:        workCwd,
		runHasWorktree: wtDir != "",
		env:            cloneStrings(env),
		nodeByID:       nodeByID,
		nodeGen:        map[string]int{},
		pendingGen:     map[string]int{},
		loopFeedback:   map[string]string{},
		agentWatch:     map[string]*agentWatchState{},
		cancels:        map[string]context.CancelFunc{},
		doneCh:         make(chan struct{}),
	}

	e.mu.Lock()
	if existing := e.runs[runID]; existing != nil && !existing.snapshot().Status.Terminal() {
		e.mu.Unlock()
		return RunRecord{}, fmt.Errorf("workflow: run %q is still active", runID)
	}
	e.runs[runID] = ar
	e.mu.Unlock()

	e.publish(rec)
	ar.step()
	return ar.snapshot(), nil
}

// Wait blocks until runID reaches a terminal state or ctx is canceled.
func (e *Engine) Wait(ctx context.Context, runID string) (RunRecord, error) {
	e.mu.Lock()
	ar := e.runs[runID]
	e.mu.Unlock()
	if ar == nil {
		if rec, ok := e.store.Get(runID); ok {
			return rec, nil
		}
		return RunRecord{}, fmt.Errorf("workflow: unknown run %q", runID)
	}
	select {
	case <-ar.doneCh:
		return ar.snapshot(), nil
	case <-ctx.Done():
		return ar.snapshot(), ctx.Err()
	}
}

func (e *Engine) publish(rec RunRecord) {
	if e.store != nil {
		if err := e.store.Save(rec); err != nil {
			e.logger.Warn("workflow: persist run failed", "run", rec.ID, "error", err)
		}
	}
	e.mu.Lock()
	subs := make([]func(RunRecord), 0, len(e.subs))
	for _, fn := range e.subs {
		subs = append(subs, fn)
	}
	e.mu.Unlock()
	for _, fn := range subs {
		fn(rec)
	}
}

func (e *Engine) onSessionsChanged() {
	e.mu.Lock()
	active := make([]*activeRun, 0, len(e.runs))
	for _, r := range e.runs {
		active = append(active, r)
	}
	e.mu.Unlock()
	if len(active) == 0 || e.agents == nil {
		return
	}
	snaps := e.agents.Sessions()
	byID := make(map[string]agent.Snapshot, len(snaps))
	for _, s := range snaps {
		byID[s.ID] = s
	}
	for _, ar := range active {
		ar.syncAgents(byID)
	}
}

type agentWatchState struct {
	sessionID        string
	provider         agent.Provider
	op               dispatchOp
	beforeReplies    int
	beforeTranscript int
	sawWorking       bool
	sending          bool
	sawAction        bool
}

type dispatchOp struct {
	node         config.WorkflowNode
	prompt       string
	sessionID    string
	attempt      int
	gen          int
	fallbackFrom agent.Provider
	quotaFailure string
}

// fallback keeps the same rendered prompt and DAG attempt. Only a fresh
// session is routed, excluding the provider that actually failed.
func (w *agentWatchState) fallback(reason string) dispatchOp {
	op := w.op
	op.sessionID = ""
	op.fallbackFrom = w.provider
	op.quotaFailure = reason
	return op
}

// safeToReplay checks only the portion of the transcript produced since
// dispatch. Any work, other user input, or uncertain history prevents replay.
func (w *agentWatchState) safeToReplay(s agent.Snapshot) bool {
	if w.op.fallbackFrom != "" || w.provider == "" || w.sawAction || s.ID != w.sessionID || len(s.Items) < w.beforeTranscript {
		return false
	}
	seenUser := false
	for _, item := range s.Items[w.beforeTranscript:] {
		switch item.Kind {
		case agent.ItemUser:
			if seenUser || strings.TrimSpace(item.Text) != strings.TrimSpace(w.op.prompt) {
				return false
			}
			seenUser = true
		case agent.ItemNote:
			if item.Code != agent.NoteAgentError && !(item.Local && item.Code == agent.NoteSendRateLimited) {
				return false
			}
		case agent.ItemThinking:
		default:
			return false
		}
	}
	return true
}

func (w *agentWatchState) failureReason(s agent.Snapshot) string {
	if s.Status == agent.StatusInterrupted {
		return "interrupted"
	}
	if len(s.Items) > w.beforeTranscript {
		last := s.Items[len(s.Items)-1]
		if last.Kind == agent.ItemNote && last.Local && last.Code == agent.NoteSendRateLimited {
			return agent.ErrProviderQuota.Error()
		}
		if last.Kind == agent.ItemNote && last.Code == agent.NoteAgentError && last.Text != "" {
			return last.Text
		}
	}
	return "failed"
}

type activeRun struct {
	id               string
	eng              *Engine
	workCwd          string
	runHasWorktree   bool
	env              []string
	autoApproveGates bool
	// wtMu serializes git worktree create/carry/merge operations on this run so
	// parallel isolated branches never contend on git lock files.
	wtMu     sync.Mutex
	nodeByID map[string]config.WorkflowNode

	mu           sync.Mutex
	rec          RunRecord
	stopped      bool
	loopCycle    int
	nodeGen      map[string]int
	pendingGen   map[string]int
	loopFeedback map[string]string
	agentWatch   map[string]*agentWatchState
	cancels      map[string]context.CancelFunc
	doneOnce     sync.Once
	doneCh       chan struct{}
}

func (r *activeRun) snapshot() RunRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rec.Clone()
}

func (r *activeRun) approveGate(nodeID, note string) error {
	r.mu.Lock()
	if r.stopped || r.rec.Status.Terminal() {
		r.mu.Unlock()
		return errors.New("workflow: run already finished")
	}
	st := r.rec.Nodes[nodeID]
	if st == nil || st.Status != NodeWaitingGate {
		r.mu.Unlock()
		return fmt.Errorf("workflow: node %q is not waiting at gate", nodeID)
	}
	st.GateNote = strings.TrimSpace(note)
	st.Output = formatGateOutput(r.upstreamSummaryLocked(nodeID), st.GateNote)
	st.Status = NodeDone
	st.FinishedAt = r.eng.now().UTC()
	r.rec.Status = RunRunning
	ops, snap := r.advanceLocked()
	r.mu.Unlock()

	r.publishAndMaybeClose(snap)
	r.executeOps(ops)
	return nil
}

func (r *activeRun) stop() {
	r.mu.Lock()
	if r.stopped || r.rec.Status.Terminal() {
		r.mu.Unlock()
		return
	}
	r.stopped = true
	cancels := make([]context.CancelFunc, 0, len(r.cancels))
	for id, cancel := range r.cancels {
		cancels = append(cancels, cancel)
		delete(r.cancels, id)
	}
	var sessions []string
	for _, st := range r.rec.Nodes {
		if st.Status == NodeRunning && st.SessionID != "" {
			sessions = append(sessions, st.SessionID)
		}
		if st.Status == NodeRunning || st.Status == NodeWaitingGate || st.Status == NodeIdle {
			st.Status = NodeSkipped
		}
	}
	r.rec.Status = RunStopped
	r.rec.FinishedAt = r.eng.now().UTC()
	snap := r.rec.Clone()
	r.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	if r.eng.agents != nil {
		for _, sid := range sessions {
			_ = r.eng.agents.Interrupt(sid)
		}
	}
	r.publishAndMaybeClose(snap)
}

func (r *activeRun) publishAndMaybeClose(snap RunRecord) {
	r.eng.publish(snap)
	if snap.Status.Terminal() {
		r.doneOnce.Do(func() { close(r.doneCh) })
	}
}

func (r *activeRun) step() {
	r.mu.Lock()
	if r.stopped || r.rec.Status.Terminal() {
		r.mu.Unlock()
		return
	}
	ops, snap := r.advanceLocked()
	r.mu.Unlock()

	r.publishAndMaybeClose(snap)
	r.executeOps(ops)
}

func (r *activeRun) syncAgents(byID map[string]agent.Snapshot) {
	r.mu.Lock()
	if r.stopped || r.rec.Status.Terminal() {
		r.mu.Unlock()
		return
	}
	progressed := false
	outputChanged := false
	var ops []dispatchOp
	var merges []nodeMergeOp
	canMerge := r.runHasWorktree && r.hasWorktreeMerger()
	for nodeID, w := range r.agentWatch {
		st := r.rec.Nodes[nodeID]
		if st == nil || st.Status != NodeRunning || w.sessionID == "" {
			delete(r.agentWatch, nodeID)
			continue
		}
		s, ok := byID[w.sessionID]
		if !ok {
			continue
		}
		if s.Cwd != "" && st.WorktreeDir == "" {
			st.WorktreeDir = s.Cwd
		}
		if txt := latestAgentText(s); txt != "" && txt != st.Output {
			st.Output = txt
			outputChanged = true
		}
		atWork := s.AtWork()
		if atWork {
			w.sawWorking = true
		}
		liveWork := s.Live != nil && (s.Live.Kind == agent.ItemTool || s.Live.Kind == agent.ItemAgent)
		if liveWork || s.Status == agent.StatusWaiting || len(s.Approvals) > 0 || s.BackgroundRunning() > 0 || s.ReportDue {
			w.sawAction = true
		}
		if atWork || w.sending {
			continue
		}
		completeNode := func() {
			delete(r.agentWatch, nodeID)
			if canMerge && st.WorktreePath != "" && !st.WorktreeMerged {
				if wt, _, ok := nodeWorktreeSpec(r.rec, st); ok {
					merges = append(merges, nodeMergeOp{nodeID: nodeID, gen: w.op.gen, wt: wt})
					return
				}
			}
			st.Status = NodeDone
			st.FinishedAt = r.eng.now().UTC()
			r.onNodeCompletedLocked(nodeID)
			progressed = true
		}
		switch s.Status {
		case agent.StatusDone:
			if w.sawWorking || countAgentItems(s) > w.beforeReplies {
				completeNode()
			}
		case agent.StatusIdle:
			if countAgentItems(s) > w.beforeReplies {
				completeNode()
			}
		case agent.StatusFailed, agent.StatusInterrupted:
			if !w.sawWorking && len(s.Items) <= w.beforeTranscript {
				continue
			}
			reason := w.failureReason(s)
			if r.eng.route != nil && router.IsQuotaErrorText(reason) && w.safeToReplay(s) {
				delete(r.agentWatch, nodeID)
				ops = append(ops, w.fallback(reason))
				continue
			}
			st.Status = NodeFailed
			st.ErrText = reason
			st.FinishedAt = r.eng.now().UTC()
			delete(r.agentWatch, nodeID)
			r.onNodeCompletedLocked(nodeID)
			progressed = true
		}
	}
	if !progressed && !outputChanged && len(ops) == 0 && len(merges) == 0 {
		r.mu.Unlock()
		return
	}
	var snap RunRecord
	if progressed {
		var next []dispatchOp
		next, snap = r.advanceLocked()
		ops = append(ops, next...)
	} else {
		snap = r.rec.Clone()
	}
	r.mu.Unlock()

	r.publishAndMaybeClose(snap)
	r.executeOps(ops)
	for _, m := range merges {
		go r.finishNodeWithMerge(m)
	}
}

type nodeMergeOp struct {
	nodeID string
	gen    int
	wt     gitx.Worktree
}

func (r *activeRun) hasWorktreeMerger() bool {
	if r.eng == nil || r.eng.worktrees == nil {
		return false
	}
	_, ok := r.eng.worktrees.(worktreeMerger)
	return ok
}

// finishNodeWithMerge merges a completed per-node isolated worktree back into
// the run's shared worktree (serialized by wtMu) before marking the node Done
// and unlocking downstream nodes. If a conflict occurs, the node completes with
// merge conflict metadata so downstream nodes can inspect/reconcile both branches.
func (r *activeRun) finishNodeWithMerge(m nodeMergeOp) {
	merger, ok := r.eng.worktrees.(worktreeMerger)
	if !ok {
		return
	}
	r.wtMu.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), worktreeMergeTimeout)
	nFiles, err := merger.Merge(ctx, m.wt, r.workCwd)
	cancel()
	r.wtMu.Unlock()

	r.mu.Lock()
	if r.stopped || r.rec.Status.Terminal() || r.nodeGen[m.nodeID] != m.gen {
		r.mu.Unlock()
		return
	}
	st := r.rec.Nodes[m.nodeID]
	if st == nil || st.Status != NodeRunning {
		r.mu.Unlock()
		return
	}
	switch {
	case err == nil:
		st.WorktreeMerged = true
		st.WorktreeMergeFiles = nFiles
		st.WorktreeMergeErr = ""
		st.WorktreeMergeConflict = ""
	case errors.Is(err, gitx.ErrNothingToMerge):
		st.WorktreeMerged = true
		st.WorktreeMergeFiles = 0
		st.WorktreeMergeErr = ""
		st.WorktreeMergeConflict = ""
	default:
		st.WorktreeMerged = false
		st.WorktreeMergeErr = err.Error()
		var mc *gitx.MergeConflictError
		if errors.As(err, &mc) && len(mc.Patch) > 0 {
			patch := strings.TrimSpace(string(mc.Patch))
			if len(patch) > maxMergeConflictBytes {
				patch = patch[:maxMergeConflictBytes] + "\n… (truncated)"
			}
			st.WorktreeMergeConflict = patch
		}
		r.eng.logger.Warn("workflow: merge isolated node worktree failed", "run", r.id, "node", m.nodeID, "branch", m.wt.Branch, "error", err)
	}
	st.Status = NodeDone
	st.FinishedAt = r.eng.now().UTC()
	r.onNodeCompletedLocked(m.nodeID)
	ops, snap := r.advanceLocked()
	r.mu.Unlock()

	r.publishAndMaybeClose(snap)
	r.executeOps(ops)
}

// onNodeCompletedLocked evaluates bounded loop back-edges AND re-triggerable
// downstream nodes inside an active loop cycle whenever nodeID finishes.
func (r *activeRun) onNodeCompletedLocked(nodeID string) {
	srcNode := r.nodeByID[nodeID]
	srcState := r.rec.Nodes[nodeID]
	if srcState == nil {
		return
	}

	// 1. Check outgoing bounded loop back-edges first.
	for _, e := range r.rec.Graph.Edges {
		if !e.Loop || e.From != nodeID {
			continue
		}
		if !r.edgeMatchesLocked(e, srcNode.Kind, srcState) {
			continue
		}
		key := edgeIDKey(e)
		if r.rec.LoopCounts[key] >= e.EffectiveMaxIterations() {
			continue
		}
		r.rec.LoopCounts[key]++
		r.loopCycle++
		gen := r.loopCycle

		r.loopFeedback[e.To] = formatNodeSection(srcNode, srcState)
		loopSet := nodesInLoop(r.rec.Graph, e.To, e.From)
		for nid := range loopSet {
			r.pendingGen[nid] = gen
		}
		// Reset the loop target back to NodeIdle so it dispatches immediately.
		if target := r.rec.Nodes[e.To]; target != nil {
			target.Status = NodeIdle
			target.ErrText = ""
		}
		return
	}

	// 2. If nodeID ran in a newer loop generation, re-queue matching downstream
	// forward nodes that belong to this loop generation and haven't run yet.
	srcGen := r.nodeGen[nodeID]
	for _, e := range r.rec.Graph.Edges {
		if e.Loop || e.From != nodeID {
			continue
		}
		target := r.rec.Nodes[e.To]
		if target == nil || !target.Status.Terminal() {
			continue
		}
		if r.pendingGen[e.To] > r.nodeGen[e.To] && srcGen >= r.pendingGen[e.To] {
			if r.edgeMatchesLocked(e, srcNode.Kind, srcState) {
				target.Status = NodeIdle
				target.ErrText = ""
			}
		}
	}
}

func (r *activeRun) advanceLocked() ([]dispatchOp, RunRecord) {
	var ops []dispatchOp

	// Loop to convergence so instantaneous nodes (Input, auto-approved Gate,
	// empty Shell) unlock their successors in the same scheduling pass.
	for {
		changed := false
		for _, n := range r.rec.Graph.Nodes {
			st := r.rec.Nodes[n.ID]
			if st == nil || st.Status != NodeIdle {
				continue
			}
			ready, skip := r.evaluateReadinessLocked(n.ID)
			if skip {
				// Only mark skipped if no currently running/idle loop path can still feed this node.
				if !r.canBeReachedByActiveWorkLocked(n.ID) {
					st.Status = NodeSkipped
					changed = true
				}
				continue
			}
			if !ready {
				continue
			}

			gen := max(r.pendingGen[n.ID], r.loopCycle)
			r.nodeGen[n.ID] = gen
			st.Attempts++
			st.StartedAt = r.eng.now().UTC()
			st.ErrText = ""

			switch n.Kind {
			case config.NodeInput:
				st.Output = r.rec.Task
				st.Status = NodeDone
				st.FinishedAt = r.eng.now().UTC()
				r.onNodeCompletedLocked(n.ID)
				changed = true

			case config.NodeGate:
				up := r.upstreamSummaryLocked(n.ID)
				if r.autoApproveGates {
					st.Output = up
					st.Status = NodeDone
					st.FinishedAt = r.eng.now().UTC()
					r.onNodeCompletedLocked(n.ID)
					changed = true
				} else {
					st.Output = up
					st.Status = NodeWaitingGate
					changed = true
				}

			case config.NodeShell:
				if strings.TrimSpace(n.Command) == "" {
					st.ExitCode = 0
					st.HasExit = true
					st.Status = NodeDone
					st.FinishedAt = r.eng.now().UTC()
					r.onNodeCompletedLocked(n.ID)
					changed = true
				} else {
					st.Status = NodeRunning
					ops = append(ops, dispatchOp{node: n, attempt: st.Attempts, gen: gen})
					changed = true
				}

			case config.NodeAgent:
				st.Status = NodeRunning
				prompt := r.renderPromptLocked(n, st.Attempts)
				ops = append(ops, dispatchOp{
					node:      n,
					prompt:    prompt,
					sessionID: st.SessionID,
					attempt:   st.Attempts,
					gen:       gen,
				})
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	// Second pass: if nothing is running or waiting, any remaining Idle nodes
	// whose incoming branches never fired become Skipped.
	hasActive := false
	hasGate := false
	for _, st := range r.rec.Nodes {
		if st.Status == NodeRunning {
			hasActive = true
		}
		if st.Status == NodeWaitingGate {
			hasGate = true
		}
	}
	if !hasActive && !hasGate {
		for _, st := range r.rec.Nodes {
			if st.Status == NodeIdle {
				st.Status = NodeSkipped
			}
		}
		r.finalizeRunLocked()
	} else if !hasActive && hasGate {
		r.rec.Status = RunWaitingGate
	} else {
		r.rec.Status = RunRunning
	}

	return ops, r.rec.Clone()
}

func (r *activeRun) finalizeRunLocked() {
	anyFailed := false
	for _, n := range r.rec.Graph.Nodes {
		st := r.rec.Nodes[n.ID]
		if st == nil || st.Status != NodeFailed {
			continue
		}
		// If a failed node's failure was explicitly handled by a downstream
		// on_failure branch that succeeded, don't mark the whole run failed
		// unless the failure remained unresolved (e.g. loop exhausted).
		handled := false
		for _, e := range r.rec.Graph.Edges {
			if e.From == n.ID && !e.Loop && e.Condition == config.EdgeOnFailure {
				if dst := r.rec.Nodes[e.To]; dst != nil && dst.Status == NodeDone {
					handled = true
					break
				}
			}
		}
		if !handled {
			anyFailed = true
			if r.rec.Error == "" {
				if st.ErrText != "" {
					r.rec.Error = fmt.Sprintf("%s: %s", n.Title, st.ErrText)
				} else if st.HasExit && st.ExitCode != 0 {
					r.rec.Error = fmt.Sprintf("%s exited with code %d", n.Title, st.ExitCode)
				} else {
					r.rec.Error = fmt.Sprintf("%s failed", n.Title)
				}
			}
		}
	}
	if anyFailed {
		r.rec.Status = RunFailed
	} else {
		r.rec.Status = RunDone
	}
	r.rec.FinishedAt = r.eng.now().UTC()
}

func (r *activeRun) evaluateReadinessLocked(nodeID string) (ready bool, skip bool) {
	var inEdges []config.WorkflowEdge
	hasCond := false
	for _, e := range r.rec.Graph.Edges {
		if e.Loop || e.To != nodeID {
			continue
		}
		inEdges = append(inEdges, e)
		if e.Condition != config.EdgeAlways {
			hasCond = true
		}
	}
	if len(inEdges) == 0 {
		return true, false
	}

	allTerminal := true
	matchedCount := 0
	allMatched := true
	for _, e := range inEdges {
		prt := r.rec.Nodes[e.From]
		if prt == nil || !prt.Status.Terminal() {
			allTerminal = false
			allMatched = false
			continue
		}
		// If predecessor belongs to an older generation than our pending loop
		// cycle AND predecessor itself is scheduled to re-run, wait for it!
		if r.pendingGen[e.From] > r.nodeGen[e.From] {
			allTerminal = false
			allMatched = false
			continue
		}
		if r.edgeMatchesLocked(e, r.nodeByID[e.From].Kind, prt) {
			matchedCount++
		} else {
			allMatched = false
		}
	}
	if !allTerminal {
		return false, false
	}
	if hasCond {
		if matchedCount > 0 {
			return true, false
		}
		return false, true
	}
	if allMatched {
		return true, false
	}
	return false, true
}

func (r *activeRun) edgeMatchesLocked(e config.WorkflowEdge, srcKind string, src *NodeState) bool {
	if src == nil || src.Status == NodeSkipped {
		return false
	}
	switch e.Condition {
	case config.EdgeOnSuccess:
		return src.Status == NodeDone && (!src.HasExit || src.ExitCode == 0)
	case config.EdgeOnFailure:
		return src.Status == NodeFailed || (src.HasExit && src.ExitCode != 0)
	default: // EdgeAlways
		if src.Status == NodeDone {
			return true
		}
		if src.Status == NodeFailed && srcKind == config.NodeShell && !r.hasConditionalOutgoingLocked(e.From) {
			return true
		}
		return false
	}
}

func (r *activeRun) hasConditionalOutgoingLocked(nodeID string) bool {
	for _, e := range r.rec.Graph.Edges {
		if e.From == nodeID && e.Condition != config.EdgeAlways {
			return true
		}
	}
	return false
}

// canBeReachedByActiveWorkLocked returns true if any Running/WaitingGate node
// can still reach nodeID through forward edges or unexhausted loop back-edges.
func (r *activeRun) canBeReachedByActiveWorkLocked(nodeID string) bool {
	var queue []string
	visited := map[string]bool{}
	for id, st := range r.rec.Nodes {
		if st.Status == NodeRunning || st.Status == NodeWaitingGate {
			queue = append(queue, id)
			visited[id] = true
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, e := range r.rec.Graph.Edges {
			if e.From != cur {
				continue
			}
			if e.Loop && r.rec.LoopCounts[edgeIDKey(e)] >= e.EffectiveMaxIterations() {
				continue
			}
			if e.To == nodeID {
				return true
			}
			if !visited[e.To] {
				visited[e.To] = true
				queue = append(queue, e.To)
			}
		}
	}
	return false
}

func (r *activeRun) executeOps(ops []dispatchOp) {
	for _, op := range ops {
		switch op.node.Kind {
		case config.NodeShell:
			go r.runShellOp(op)
		case config.NodeAgent:
			go r.runAgentOp(op)
		}
	}
}

func (r *activeRun) runShellOp(op dispatchOp) {
	ctx, cancel := context.WithCancel(context.Background())
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		cancel()
		return
	}
	r.cancels[op.node.ID] = cancel
	r.mu.Unlock()

	var buf strings.Builder
	code := r.eng.shell(ctx, r.workCwd, strings.TrimSpace(op.node.Command), r.env, func(line string) {
		if buf.Len() > 0 {
			buf.WriteByte('\n')
		}
		buf.WriteString(line)
	})

	r.mu.Lock()
	delete(r.cancels, op.node.ID)
	canceled := r.stopped || ctx.Err() != nil
	cancel()
	if canceled {
		r.mu.Unlock()
		return
	}
	st := r.rec.Nodes[op.node.ID]
	if st == nil {
		r.mu.Unlock()
		return
	}
	st.ExitCode = code
	st.HasExit = true
	st.FinishedAt = r.eng.now().UTC()
	out := strings.TrimSpace(buf.String())
	if code != 0 {
		st.Output = fmt.Sprintf("$ %s\n[exit code %d]\n%s", op.node.Command, code, out)
		st.Status = NodeFailed
		st.ErrText = fmt.Sprintf("exit code %d", code)
	} else {
		st.Output = fmt.Sprintf("$ %s\n%s", op.node.Command, out)
		st.Status = NodeDone
	}
	r.onNodeCompletedLocked(op.node.ID)
	nextOps, snap := r.advanceLocked()
	r.mu.Unlock()

	r.publishAndMaybeClose(snap)
	r.executeOps(nextOps)
}

func (r *activeRun) agentOpActiveLocked(op dispatchOp) bool {
	st := r.rec.Nodes[op.node.ID]
	return !r.stopped && st != nil && st.Status == NodeRunning && st.Attempts == op.attempt
}

func (r *activeRun) agentOpActive(op dispatchOp) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.agentOpActiveLocked(op)
}

func (r *activeRun) newAgentSession(op dispatchOp) (string, agent.Provider, *gitx.Worktree, error) {
	p := agent.Provider(op.node.Provider)
	if r.eng.route != nil {
		var exclude []agent.Provider
		if op.fallbackFrom != "" {
			p = op.fallbackFrom
			exclude = []agent.Provider{p}
		}
		background := r.rec.Trigger == config.TriggerCron || r.rec.Trigger == config.TriggerGitHubCIFailure
		dec, err := r.eng.route(p, background, exclude)
		if err != nil {
			return "", "", nil, err
		}
		p = dec.Provider
		if p == "" || p == op.fallbackFrom {
			return "", "", nil, router.ErrNoAvailableProvider
		}
		if dec.FallbackFrom != "" && dec.FallbackFrom != p {
			r.eng.logger.Info("workflow: quota-routed node", "node", op.node.ID, "from", dec.FallbackFrom, "to", p, "reason", dec.Reason)
		}
	} else if p == router.AutoProvider || !p.Valid() {
		p = agent.Claude
		if ps := r.eng.agents.Providers(); len(ps) > 0 {
			p = ps[0]
		}
	}
	if !r.agentOpActive(op) {
		return "", "", nil, context.Canceled
	}

	cwd := r.workCwd
	delegateWT := false
	var nodeWT *gitx.Worktree
	removeIfUnused := func(wt *gitx.Worktree) {
		if wt == nil || r.eng.worktrees == nil {
			return
		}
		if rem, ok := r.eng.worktrees.(worktreeRemover); ok {
			ctx, cancel := context.WithTimeout(context.Background(), worktreeCleanupTimeout)
			_ = rem.Remove(ctx, *wt)
			cancel()
		}
	}

	if op.node.Worktree {
		if r.eng.worktrees != nil {
			title := strings.TrimSpace(op.node.Title)
			if title == "" {
				title = op.node.ID
			}
			r.wtMu.Lock()
			ctx, cancel := context.WithTimeout(context.Background(), worktreeCreateTimeout)
			wt, err := r.eng.worktrees.Create(ctx, r.workCwd, title)
			if err == nil {
				if carrier, ok := r.eng.worktrees.(worktreeDirtyCarrier); ok {
					var carryErr error
					wt, carryErr = carrier.CarryDirty(ctx, wt, r.workCwd)
					if carryErr != nil {
						err = carryErr
						removeIfUnused(&wt)
					}
				}
			}
			cancel()
			r.wtMu.Unlock()
			if err != nil {
				return "", "", nil, fmt.Errorf("workflow: node %s worktree: %w", op.node.ID, err)
			}
			if !r.agentOpActive(op) {
				removeIfUnused(&wt)
				return "", "", nil, context.Canceled
			}
			wtCwd := wt.Cwd
			if wtCwd == "" {
				wtCwd = wt.Path
			}
			cwd = wtCwd
			nodeWT = &wt
		} else {
			delegateWT = true
		}
	}

	id, err := r.eng.agents.NewSession(app.NewSessionRequest{
		Provider:       p,
		Cwd:            cwd,
		Worktree:       delegateWT,
		Permission:     op.node.AgentPermission(p, r.eng.permFn),
		Env:            r.env,
		WorkflowRunID:  r.id,
		WorkflowNodeID: op.node.ID,
	})
	if err != nil {
		removeIfUnused(nodeWT)
		return "", "", nil, err
	}
	if title := strings.TrimSpace(op.node.Title); title != "" {
		_ = r.eng.agents.Rename(id, "[WF] "+title)
	}
	return id, p, nodeWT, nil
}

func (r *activeRun) agentSnapshot(id string) agent.Snapshot {
	for _, s := range r.eng.agents.Sessions() {
		if s.ID == id {
			return s
		}
	}
	return agent.Snapshot{}
}

func (r *activeRun) runAgentOp(op dispatchOp) {
	if !r.agentOpActive(op) {
		return
	}
	if r.eng.agents == nil {
		r.failNode(op, "agent backend unavailable")
		return
	}
	sid := op.sessionID
	var provider agent.Provider
	var nodeWT *gitx.Worktree
	if sid == "" {
		var err error
		sid, provider, nodeWT, err = r.newAgentSession(op)
		if err != nil {
			reason := err.Error()
			if op.quotaFailure != "" {
				reason = fmt.Sprintf("%s (fallback: %v)", op.quotaFailure, err)
			}
			r.failNode(op, reason)
			return
		}
	}
	// A loop may send another turn to the previous session. Its old errors,
	// replies, and tools say nothing about whether this attempt can replay.
	before := r.agentSnapshot(sid)
	if provider == "" {
		provider = before.Provider
	}
	w := &agentWatchState{
		sessionID: sid, provider: provider, op: op, sending: true,
		beforeReplies: countAgentItems(before), beforeTranscript: len(before.Items),
	}
	r.mu.Lock()
	if !r.agentOpActiveLocked(op) {
		r.mu.Unlock()
		return
	}
	st := r.rec.Nodes[op.node.ID]
	if st.SessionID != sid {
		st.WorktreeDir = ""
		st.WorktreePath = ""
		st.WorktreeRepo = ""
		st.WorktreeRef = ""
		st.WorktreeBase = ""
		st.WorktreeCarriedDirty = false
		st.Output = ""
	}
	if nodeWT != nil {
		wtCwd := nodeWT.Cwd
		if wtCwd == "" {
			wtCwd = nodeWT.Path
		}
		st.WorktreeDir = wtCwd
		st.WorktreePath = nodeWT.Path
		st.WorktreeRepo = nodeWT.Repo
		st.WorktreeRef = nodeWT.Branch
		st.WorktreeBase = nodeWT.Base
		st.WorktreeCarriedDirty = nodeWT.CarriedDirty
	}
	st.WorktreeMerged = false
	st.WorktreeMergeFiles = 0
	st.WorktreeMergeErr = ""
	st.WorktreeMergeConflict = ""
	st.SessionID = sid
	r.agentWatch[op.node.ID] = w
	snap := r.rec.Clone()
	r.mu.Unlock()
	r.eng.publish(snap)

	// Subscribers, routing, and session creation can all let Stop win before
	// Send. A Stop racing the enqueue must also interrupt after it returns.
	if !r.agentOpActive(op) {
		return
	}
	err := r.eng.agents.Send(sid, op.prompt)
	var failed agent.Snapshot
	if err != nil {
		failed = r.agentSnapshot(sid)
	}
	r.mu.Lock()
	if !r.agentOpActiveLocked(op) {
		stopped := r.stopped
		r.mu.Unlock()
		if stopped && err == nil {
			_ = r.eng.agents.Interrupt(sid)
		}
		return
	}
	w.sending = false
	if err != nil {
		delete(r.agentWatch, op.node.ID)
		retry := r.eng.route != nil && router.IsQuotaError(err) && w.safeToReplay(failed)
		r.mu.Unlock()
		if retry {
			r.runAgentOp(w.fallback(err.Error()))
		} else {
			r.failNode(op, err.Error())
		}
		return
	}
	r.mu.Unlock()
	// Deliver any terminal snapshot that arrived before Send acknowledged
	// the enqueue, including a backend that completed the turn inline.
	r.syncAgents(map[string]agent.Snapshot{sid: r.agentSnapshot(sid)})
}

func (r *activeRun) failNode(op dispatchOp, reason string) {
	r.mu.Lock()
	if !r.agentOpActiveLocked(op) {
		r.mu.Unlock()
		return
	}
	nodeID := op.node.ID
	delete(r.agentWatch, nodeID)
	st := r.rec.Nodes[nodeID]
	st.Status = NodeFailed
	st.ErrText = reason
	st.Output = reason
	st.FinishedAt = r.eng.now().UTC()
	r.onNodeCompletedLocked(nodeID)
	ops, snap := r.advanceLocked()
	r.mu.Unlock()

	r.publishAndMaybeClose(snap)
	r.executeOps(ops)
}

func (r *activeRun) renderPromptLocked(n config.WorkflowNode, attempt int) string {
	up := r.upstreamSummaryLocked(n.ID)
	exitCode := r.lastUpstreamExitCodeLocked(n.ID)
	tmpl := strings.TrimSpace(n.Prompt)
	if tmpl == "" {
		if up != "" {
			return up
		}
		return r.rec.Task
	}
	replacer := strings.NewReplacer(
		"{{task}}", r.rec.Task,
		"{{upstream}}", up,
		"{{iteration}}", strconv.Itoa(attempt),
		"{{exit_code}}", strconv.Itoa(exitCode),
	)
	out := replacer.Replace(tmpl)
	if !strings.Contains(tmpl, "{{upstream}}") && up != "" {
		out += "\n\n---\n上游节点输出：\n" + up
	}
	return out
}

func (r *activeRun) upstreamSummaryLocked(nodeID string) string {
	var parts []string
	seen := map[string]bool{}
	for _, e := range r.rec.Graph.Edges {
		if e.Loop || e.To != nodeID || seen[e.From] {
			continue
		}
		seen[e.From] = true
		if st := r.rec.Nodes[e.From]; st != nil && strings.TrimSpace(st.Output) != "" {
			parts = append(parts, formatNodeSection(r.nodeByID[e.From], st))
		}
	}
	if fb := strings.TrimSpace(r.loopFeedback[nodeID]); fb != "" {
		parts = append(parts, "### Loop Feedback\n"+fb)
	}
	return strings.Join(parts, "\n\n")
}

func (r *activeRun) lastUpstreamExitCodeLocked(nodeID string) int {
	for _, e := range r.rec.Graph.Edges {
		if e.To != nodeID {
			continue
		}
		if st := r.rec.Nodes[e.From]; st != nil && st.HasExit {
			return st.ExitCode
		}
	}
	return 0
}

func formatNodeSection(n config.WorkflowNode, st *NodeState) string {
	title := strings.TrimSpace(n.Title)
	if title == "" {
		title = n.ID
	}
	var b strings.Builder
	fmt.Fprintf(&b, "### %s\n", title)
	if st.WorktreePath != "" {
		switch {
		case st.WorktreeMerged:
			fmt.Fprintf(&b, "[Isolated worktree merged into workflow workspace (%d file(s)), branch: %s]\n", st.WorktreeMergeFiles, st.WorktreeRef)
		case st.WorktreeMergeErr != "":
			fmt.Fprintf(&b, "[Isolated worktree merge conflict — path: %s, branch: %s, error: %s]\n", st.WorktreeDir, st.WorktreeRef, st.WorktreeMergeErr)
			if st.WorktreeMergeConflict != "" {
				fmt.Fprintf(&b, "```diff\n%s\n```\n", st.WorktreeMergeConflict)
			}
		default:
			fmt.Fprintf(&b, "[Isolated worktree — path: %s, branch: %s]\n", st.WorktreeDir, st.WorktreeRef)
		}
	}
	b.WriteString(strings.TrimSpace(st.Output))
	return strings.TrimSpace(b.String())
}

func formatGateOutput(up, note string) string {
	switch {
	case up != "" && note != "":
		return up + "\n\n### Human Gate Guidance\n" + note
	case note != "":
		return note
	default:
		return up
	}
}

func nodesInLoop(g config.WorkflowGraph, loopStart, loopEnd string) map[string]bool {
	// Forward adjacency ignoring loop edges.
	fwd := map[string][]string{}
	rev := map[string][]string{}
	for _, e := range g.Edges {
		if e.Loop {
			continue
		}
		fwd[e.From] = append(fwd[e.From], e.To)
		rev[e.To] = append(rev[e.To], e.From)
	}
	fromStart := bfsReach(fwd, loopStart)
	toEnd := bfsReach(rev, loopEnd)
	res := map[string]bool{loopStart: true, loopEnd: true}
	for id := range fromStart {
		if toEnd[id] {
			res[id] = true
		}
	}
	return res
}

func bfsReach(adj map[string][]string, root string) map[string]bool {
	vis := map[string]bool{root: true}
	q := []string{root}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		for _, nxt := range adj[cur] {
			if !vis[nxt] {
				vis[nxt] = true
				q = append(q, nxt)
			}
		}
	}
	return vis
}

func edgeIDKey(e config.WorkflowEdge) string {
	if e.ID != "" {
		return e.ID
	}
	return e.From + "->" + e.To
}

func latestAgentText(s agent.Snapshot) string {
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Items[i].Kind == agent.ItemAgent && strings.TrimSpace(s.Items[i].Text) != "" {
			return strings.TrimSpace(s.Items[i].Text)
		}
	}
	return ""
}

func countAgentItems(s agent.Snapshot) int {
	n := 0
	for _, it := range s.Items {
		if it.Kind == agent.ItemAgent {
			n++
		}
	}
	return n
}

func newRunID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "run-" + hex.EncodeToString(b[:])
}

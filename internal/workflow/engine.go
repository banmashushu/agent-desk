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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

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

// sessionArchiver is optionally implemented by AgentRunner (e.g. *app.Desk)
// to automatically archive internal workflow worker sessions when a run finishes
// or is deleted so they never bloat the active session list.
type sessionArchiver interface {
	Archive(sessionID string) error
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

type worktreePRCreator interface {
	CreatePR(ctx context.Context, dir string, req gitx.CreatePRRequest) (string, error)
}

const (
	worktreeCleanupTimeout = 15 * time.Second
	worktreeCreateTimeout  = 30 * time.Second
	worktreeMergeTimeout   = 30 * time.Second
	maxMergeConflictBytes  = 4 << 10
	maxShellOutputBytes    = 256 << 10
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
	Route func(preferred agent.Provider, background bool, exclude []agent.Provider) (router.Decision, error)
	// ProfileLookup optionally resolves a node's Profile ID or name into an AgentProfile.
	ProfileLookup func(nameOrID string) (config.AgentProfile, bool)
	// BindSessionDossier optionally associates a newly created worker session
	// with a TaskDossier and step ID before its first prompt is dispatched.
	BindSessionDossier func(sessionID, dossierID, runID, nodeID string)
	// RenderNodePrompt optionally re-projects a live prompt from the run's
	// TaskDossier right before dispatching an agent node.
	RenderNodePrompt func(run RunRecord, node config.WorkflowNode, upstream string, attempt int) (string, bool)
	// OnNodeDone optionally archives a completed node's output or human gate
	// decision back into the TaskDossier before downstream nodes are dispatched.
	OnNodeDone func(run RunRecord, node config.WorkflowNode, st NodeState)
	Logger     *slog.Logger
	Now        func() time.Time
}

type rerunGuard struct {
	canceled bool
	done     chan struct{}
}

// Engine orchestrates concurrent headless and interactive workflow runs.
type Engine struct {
	agents             AgentRunner
	worktrees          WorktreeCreator
	store              *RunStore
	shell              ShellRunner
	permFn             func(agent.Provider) agent.Permission
	route              func(preferred agent.Provider, background bool, exclude []agent.Provider) (router.Decision, error)
	profileLookup      func(nameOrID string) (config.AgentProfile, bool)
	bindSessionDossier func(sessionID, dossierID, runID, nodeID string)
	renderNodePrompt   func(run RunRecord, node config.WorkflowNode, upstream string, attempt int) (string, bool)
	onNodeDone         func(run RunRecord, node config.WorkflowNode, st NodeState)
	logger             *slog.Logger
	now                func() time.Time

	mu        sync.Mutex
	runs      map[string]*activeRun
	rerunning map[string]*rerunGuard
	merging   map[string]int
	subs      map[int]func(RunRecord)
	nextID    int
	unsub     func()

	publishMu        sync.Mutex
	lastPublishedRev map[string]uint64

	bgMu     sync.Mutex
	bgCond   *sync.Cond
	bgActive int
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
		agents:           opts.Agents,
		worktrees:        opts.Worktrees,
		store:            opts.Store,
		shell:            shell,
		permFn:           opts.DefaultPermission,
		route:              opts.Route,
		profileLookup:      opts.ProfileLookup,
		bindSessionDossier: opts.BindSessionDossier,
		renderNodePrompt:   opts.RenderNodePrompt,
		onNodeDone:         opts.OnNodeDone,
		logger:             logger,
		now:              now,
		runs:             map[string]*activeRun{},
		rerunning:        map[string]*rerunGuard{},
		merging:          map[string]int{},
		subs:             map[int]func(RunRecord){},
		lastPublishedRev: map[string]uint64{},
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
	e.mu.Lock()
	unsub := e.unsub
	e.unsub = nil
	active := make([]*activeRun, 0, len(e.runs))
	for _, r := range e.runs {
		active = append(active, r)
	}
	e.mu.Unlock()
	if unsub != nil {
		unsub()
	}
	for _, r := range active {
		e.Stop(r.id)
	}
	e.waitBG()
}

func (e *Engine) enterBG() {
	e.bgMu.Lock()
	e.bgActive++
	e.bgMu.Unlock()
}

func (e *Engine) leaveBG() {
	e.bgMu.Lock()
	e.bgActive--
	if e.bgActive == 0 && e.bgCond != nil {
		e.bgCond.Broadcast()
	}
	e.bgMu.Unlock()
}

func (e *Engine) waitBG() {
	e.bgMu.Lock()
	if e.bgCond == nil {
		e.bgCond = sync.NewCond(&e.bgMu)
	}
	for e.bgActive > 0 {
		e.bgCond.Wait()
	}
	e.bgMu.Unlock()
}

// ActiveBackgroundOps returns the count of in-flight engine background tasks
// and session notification callbacks (0 once Close returns).
func (e *Engine) ActiveBackgroundOps() int {
	if e == nil {
		return 0
	}
	e.bgMu.Lock()
	defer e.bgMu.Unlock()
	return e.bgActive
}

func (e *Engine) spawnBG(fn func()) {
	if e == nil {
		go fn()
		return
	}
	e.enterBG()
	go func() {
		defer e.leaveBG()
		fn()
	}()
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
	if err := validateShellPolicy(graph, req.DisallowShell); err != nil {
		return RunRecord{}, err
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
		DossierID:            strings.TrimSpace(req.DossierID),
		CustomGraph:          req.CustomGraph,
		Status:               RunRunning,
		StartedAt:            now,
		Nodes:                nodes,
		LoopCounts:           map[string]int{},
		Graph:                graph,
	}

	runCtx, runCancel := context.WithCancel(context.Background())
	ar := &activeRun{
		id:               runID,
		eng:              e,
		rec:              rec,
		workCwd:          workCwd,
		runHasWorktree:   wtDir != "",
		env:              cloneStrings(req.Env),
		autoApproveGates: req.AutoApproveGates,
		permCeiling:      req.PermissionCeiling,
		disallowShell:    req.DisallowShell,
		runCtx:           runCtx,
		runCancel:        runCancel,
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

// RequestReplan attaches a pending mid-flight adaptive pivot to an active run,
// pausing dispatch of any further downstream nodes once currently running nodes
// finish until the user calls ApplyReplan or DismissReplan.
func (e *Engine) RequestReplan(runID string, info PendingReplanInfo) error {
	e.mu.Lock()
	ar := e.runs[runID]
	e.mu.Unlock()
	if ar == nil {
		return fmt.Errorf("workflow: run %q is not active", runID)
	}
	return ar.requestReplan(info)
}

// ApplyReplan replaces the remaining pending graph of an active paused run with
// newGraph while preserving completed upstream nodes and the isolated worktree,
// then immediately resumes scheduling.
func (e *Engine) ApplyReplan(runID string, newGraph config.WorkflowGraph) (RunRecord, error) {
	e.mu.Lock()
	ar := e.runs[runID]
	e.mu.Unlock()
	if ar == nil {
		return RunRecord{}, fmt.Errorf("workflow: run %q is not active", runID)
	}
	return ar.applyReplan(newGraph)
}

// DismissReplan clears a pending mid-flight replan proposal and resumes the
// original remaining nodes of runID.
func (e *Engine) DismissReplan(runID string) (RunRecord, error) {
	e.mu.Lock()
	ar := e.runs[runID]
	e.mu.Unlock()
	if ar == nil {
		return RunRecord{}, fmt.Errorf("workflow: run %q is not active", runID)
	}
	return ar.dismissReplan()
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
		rev, snap := ar.nextSnapLocked()
		ar.mu.Unlock()
		if ar.publishIfCurrent(rev, snap) {
			return snap, nil
		}
		if e.store == nil {
			return snap, nil
		}
	}
	if e.store == nil {
		return RunRecord{}, fmt.Errorf("workflow: unknown run %q", runID)
	}
	e.publishMu.Lock()
	rec, ok := e.store.Get(runID)
	if !ok {
		e.publishMu.Unlock()
		return RunRecord{}, fmt.Errorf("workflow: unknown run %q", runID)
	}
	rec.Title = clean
	if err := e.store.Save(rec); err != nil {
		e.publishMu.Unlock()
		return RunRecord{}, err
	}
	e.lastPublishedRev[runID]++
	e.notifySubscribersLocked(rec)
	e.publishMu.Unlock()
	return rec, nil
}

// DeleteRun stops runID if active, removes it from persisted history, and
// cleans up its run-level git worktree if no other run still references it.
func (e *Engine) DeleteRun(runID string) error {
	if e == nil || runID == "" {
		return nil
	}
	prev, had := e.Get(runID)
	e.mu.Lock()
	if g := e.rerunning[runID]; g != nil {
		g.canceled = true
	}
	ar := e.runs[runID]
	delete(e.runs, runID)
	e.mu.Unlock()
	if ar != nil {
		ar.stop()
		ar.finalizeAbortedStop(false)
		ar.waitWorktreeOps()
	}
	e.publishMu.Lock()
	var delErr error
	if e.store != nil {
		delErr = e.store.Delete(runID)
	}
	if delErr == nil {
		delete(e.lastPublishedRev, runID)
	}
	e.publishMu.Unlock()
	if delErr != nil {
		return delErr
	}
	if had {
		e.cleanupRunWorktrees([]RunRecord{prev})
		e.archiveRunSessions(prev)
	}
	return nil
}

// archiveRunSessions archives all non-busy internal worker sessions belonging
// to rec. Safe to call multiple times; sessions already archived or unknown
// are silently skipped.
func (e *Engine) archiveRunSessions(rec RunRecord) {
	if e == nil || e.agents == nil {
		return
	}
	arch, ok := e.agents.(sessionArchiver)
	if !ok {
		return
	}
	targets := make(map[string]bool)
	for _, st := range rec.Nodes {
		if st != nil && st.SessionID != "" {
			targets[st.SessionID] = true
		}
	}
	live := e.agents.Sessions()
	liveByID := make(map[string]agent.Snapshot, len(live))
	for _, s := range live {
		liveByID[s.ID] = s
		if rec.ID != "" && s.WorkflowRunID == rec.ID {
			targets[s.ID] = true
		}
	}
	// Archive root sessions first so their entire child subtrees are archived together.
	var roots, rest []string
	for id := range targets {
		s, ok := liveByID[id]
		if !ok {
			continue
		}
		if s.ParentID == "" || !targets[s.ParentID] {
			roots = append(roots, id)
		} else {
			rest = append(rest, id)
		}
	}
	tryArchive := func(id string) bool {
		err := arch.Archive(id)
		return err == nil || errors.Is(err, agent.ErrUnknownSession)
	}
	var busy []string
	for _, id := range append(roots, rest...) {
		if !tryArchive(id) {
			busy = append(busy, id)
		}
	}
	// Interrupted sessions may still be winding down for a brief moment; retry
	// once or twice before giving up so stopped runs still clean up cleanly.
	for attempt := 0; len(busy) > 0 && attempt < 4; attempt++ {
		time.Sleep(150 * time.Millisecond)
		next := busy[:0]
		for _, id := range busy {
			if !tryArchive(id) {
				next = append(next, id)
			}
		}
		busy = next
	}
}

// ClearFinishedRuns removes all terminal (done/failed/stopped) runs from both
// in-memory active tracking and persisted history without touching active runs
// or runs currently restarting in-place, and cleans up any unreferenced
// run-level git worktrees.
func (e *Engine) ClearFinishedRuns() (int, error) {
	if e == nil {
		return 0, nil
	}
	removedByID := map[string]RunRecord{}
	skip := map[string]bool{}
	e.mu.Lock()
	for id := range e.rerunning {
		skip[id] = true
	}
	for id := range e.merging {
		skip[id] = true
	}
	for id, ar := range e.runs {
		if skip[id] {
			continue
		}
		snap := ar.snapshot()
		if snap.Status.Terminal() {
			delete(e.runs, id)
			removedByID[id] = snap
		}
	}
	e.mu.Unlock()
	e.publishMu.Lock()
	if e.store != nil {
		storeRemoved, err := e.store.ClearTerminalRecordsExcept(skip)
		if err != nil {
			e.publishMu.Unlock()
			return 0, err
		}
		for _, r := range storeRemoved {
			removedByID[r.ID] = r
		}
	}
	for id := range removedByID {
		delete(e.lastPublishedRev, id)
	}
	e.publishMu.Unlock()
	removed := make([]RunRecord, 0, len(removedByID))
	for _, r := range removedByID {
		removed = append(removed, r)
	}
	e.cleanupRunWorktrees(removed)
	for _, rec := range removed {
		e.archiveRunSessions(rec)
	}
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

// CreateRunPR pushes runID's isolated worktree branch and creates a GitHub PR
// via gh, persisting the resulting PR URL on the RunRecord.
func (e *Engine) CreateRunPR(ctx context.Context, runID string, req gitx.CreatePRRequest) (string, error) {
	if e == nil || e.worktrees == nil {
		return "", errors.New("workflow: git PR creation unavailable")
	}
	creator, ok := e.worktrees.(worktreePRCreator)
	if !ok {
		return "", errors.New("workflow: worktree PR creator unavailable")
	}
	rec, found := e.Get(runID)
	if !found {
		return "", fmt.Errorf("workflow: unknown run %q", runID)
	}
	dir := strings.TrimSpace(rec.WorktreeDir)
	if dir == "" {
		dir = strings.TrimSpace(rec.WorktreePath)
	}
	if dir == "" {
		dir = strings.TrimSpace(rec.Cwd)
	}
	if dir == "" {
		return "", errors.New("workflow: run has no working directory")
	}
	if strings.TrimSpace(req.Title) == "" {
		req.Title = rec.DisplayTitle()
	}
	url, err := creator.CreatePR(ctx, dir, req)
	if err != nil {
		return "", err
	}
	rec.PRURL = url
	e.mu.Lock()
	if ar := e.runs[runID]; ar != nil {
		ar.mu.Lock()
		ar.rec.PRURL = url
		rec = ar.rec.Clone()
		ar.mu.Unlock()
	}
	e.mu.Unlock()
	e.publish(0, rec)
	return url, nil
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
	e.mu.Lock()
	if e.rerunning[runID] != nil {
		e.mu.Unlock()
		return 0, fmt.Errorf("workflow: run %q is currently restarting", runID)
	}
	ar := e.runs[runID]
	e.merging[runID]++
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		if e.merging[runID] <= 1 {
			delete(e.merging, runID)
		} else {
			e.merging[runID]--
		}
		e.mu.Unlock()
	}()

	if ar != nil {
		ar.wtMu.Lock()
	}
	var rec RunRecord
	var found bool
	if ar != nil {
		e.mu.Lock()
		stillCurrent := e.runs[runID] == ar && e.rerunning[runID] == nil
		e.mu.Unlock()
		if !stillCurrent {
			ar.wtMu.Unlock()
			return 0, fmt.Errorf("workflow: run %q is currently restarting", runID)
		}
		rec, found = ar.snapshot(), true
	} else {
		rec, found = e.store.Get(runID)
	}
	if !found {
		if ar != nil {
			ar.wtMu.Unlock()
		}
		return 0, fmt.Errorf("workflow: unknown run %q", runID)
	}
	if !rec.Status.Terminal() {
		if ar != nil {
			ar.wtMu.Unlock()
		}
		return 0, fmt.Errorf("workflow: run %q is still active", runID)
	}
	wt, _, ok := runWorktreeSpec(rec)
	if !ok {
		if ar != nil {
			ar.wtMu.Unlock()
		}
		return 0, errors.New("workflow: run has no isolated worktree to merge")
	}
	if strings.TrimSpace(rec.Cwd) == "" {
		if ar != nil {
			ar.wtMu.Unlock()
		}
		return 0, errors.New("workflow: run has no target checkout directory")
	}
	nFiles, err := merger.Merge(ctx, wt, rec.Cwd)
	if ar != nil {
		ar.wtMu.Unlock()
	}
	if errors.Is(err, gitx.ErrNothingToMerge) {
		nFiles = 0
		err = nil
	}
	if err != nil {
		return 0, err
	}

	e.mu.Lock()
	curAR := e.runs[runID]
	restarting := e.rerunning[runID] != nil
	e.mu.Unlock()
	if restarting {
		return nFiles, nil
	}
	if curAR != nil {
		curAR.mu.Lock()
		curAR.rec.WorktreeMerged = true
		curAR.rec.WorktreeMergeFiles = nFiles
		rev, snap := curAR.nextSnapLocked()
		curAR.mu.Unlock()
		curAR.publishIfCurrent(rev, snap)
	} else {
		rec.WorktreeMerged = true
		rec.WorktreeMergeFiles = nFiles
		e.publish(0, rec)
	}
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

func (e *Engine) cleanupWorktrees(runID string, wts []gitx.Worktree) {
	if e == nil || len(wts) == 0 || e.worktrees == nil {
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
	for _, wt := range wts {
		key := filepath.Clean(wt.Path)
		if key == "" || inUse[key] || cleaned[key] {
			continue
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
			e.logger.Warn("workflow: remove worktree failed", "run", runID, "path", wt.Path, "error", err)
		}
	}
}

// PlanRerun computes which nodes in rec will be preserved, reset, and pulled in
// as incomplete upstream prerequisites when re-running in-place from fromNodeID
// (or retrying failed/incomplete nodes when fromNodeID is empty).
func PlanRerun(rec RunRecord, fromNodeID string) (RerunPlan, error) {
	return PlanRerunWithGraph(rec, fromNodeID, nil)
}

// PlanRerunWithGraph computes an in-place rerun plan for rec, optionally
// targeting an updated template graph override instead of rec.Graph.
func PlanRerunWithGraph(rec RunRecord, fromNodeID string, override *config.WorkflowGraph) (RerunPlan, error) {
	graph := rec.Graph
	graphChanged := false
	if override != nil {
		graph = override.Clone()
		graphChanged = config.WorkflowGraphSemanticFingerprint(graph) != config.WorkflowGraphSemanticFingerprint(rec.Graph)
	}
	if len(graph.Nodes) == 0 {
		return RerunPlan{}, errors.New("workflow: graph has no nodes")
	}
	if err := validateRerunGraph(graph, override != nil); err != nil {
		return RerunPlan{}, err
	}
	if config.WorkflowHasCycle(graph) {
		return RerunPlan{}, config.ErrBadWorkflow
	}
	fromNodeID = strings.TrimSpace(fromNodeID)

	nodeByID := make(map[string]config.WorkflowNode, len(graph.Nodes))
	fwd := make(map[string][]string, len(graph.Nodes))
	inFwd := make(map[string][]config.WorkflowEdge, len(graph.Nodes))
	hasCondOut := make(map[string]bool, len(graph.Nodes))
	var loopEdges []config.WorkflowEdge
	for _, n := range graph.Nodes {
		nodeByID[n.ID] = n
	}
	for _, e := range graph.Edges {
		if e.Condition != config.EdgeAlways {
			hasCondOut[e.From] = true
		}
		if e.Loop {
			loopEdges = append(loopEdges, e)
			continue
		}
		fwd[e.From] = append(fwd[e.From], e.To)
		inFwd[e.To] = append(inFwd[e.To], e)
	}
	if fromNodeID != "" {
		if _, ok := nodeByID[fromNodeID]; !ok {
			return RerunPlan{}, fmt.Errorf("workflow: unknown node %q", fromNodeID)
		}
	}

	addedSet := map[string]bool{}
	var removedTitles []string
	if override != nil {
		prevIDs := make(map[string]bool, len(rec.Graph.Nodes))
		for _, n := range rec.Graph.Nodes {
			prevIDs[n.ID] = true
		}
		for _, n := range graph.Nodes {
			if !prevIDs[n.ID] {
				addedSet[n.ID] = true
			}
		}
		for _, n := range rec.Graph.Nodes {
			if _, ok := nodeByID[n.ID]; !ok {
				title := strings.TrimSpace(n.Title)
				if title == "" {
					title = n.ID
				}
				removedTitles = append(removedTitles, title)
			}
		}
	}

	edgeSatisfiedByPrev := func(e config.WorkflowEdge) bool {
		src := rec.Nodes[e.From]
		if src == nil || !src.Status.Terminal() || src.Status == NodeSkipped {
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
			if src.Status == NodeFailed && !hasCondOut[e.From] {
				if nodeByID[e.From].Kind == config.NodeShell || src.WorktreeMergeConflict != "" {
					return true
				}
			}
			return false
		}
	}

	resetSet := map[string]bool{}
	prereqSet := map[string]bool{}
	interruptedSet := map[string]bool{}
	loopPendingSet := map[string]bool{}
	loopExitSet := map[string]bool{}

	if fromNodeID == "" {
		if rec.Status == RunDone && !graphChanged {
			return RerunPlan{}, errors.New("workflow: run already completed; specify a stage node ID to rerun")
		}
		var changedIDs map[string]bool
		if rec.Status == RunDone && override != nil {
			changedIDs = ChangedNodeIDs(rec.Graph, graph)
		}
		for _, n := range graph.Nodes {
			st := rec.Nodes[n.ID]
			if rec.Status == RunDone {
				// On an already-completed run upgraded with a newer template, seed
				// newly added / non-terminal stages and any already-executed stage
				// whose definition or edges changed; untaken conditional branches
				// (NodeSkipped) remain skipped unless pulled in downstream.
				if st == nil || !st.Status.Terminal() || (st.Status == NodeDone && changedIDs[n.ID]) {
					resetSet[n.ID] = true
				}
				continue
			}
			if st == nil || st.Status != NodeDone {
				resetSet[n.ID] = true
			}
		}
		if len(resetSet) == 0 {
			if rec.Status == RunDone {
				return RerunPlan{}, errors.New("workflow: run already completed; specify a stage node ID to rerun")
			}
			return RerunPlan{}, errors.New("workflow: no failed or incomplete nodes to retry")
		}
		// Forward closure from all reset nodes so stale downstream results never mix.
		queue := make([]string, 0, len(resetSet))
		for id := range resetSet {
			queue = append(queue, id)
		}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, nxt := range fwd[cur] {
				if !resetSet[nxt] {
					resetSet[nxt] = true
					queue = append(queue, nxt)
				}
			}
		}
	} else {
		resetSet[fromNodeID] = true
		addReset := func(id string) bool {
			if resetSet[id] {
				return false
			}
			resetSet[id] = true
			return true
		}
		addPrereq := func(id string) bool {
			changed := false
			if id != fromNodeID && !prereqSet[id] {
				prereqSet[id] = true
				delete(interruptedSet, id)
				changed = true
			}
			if addReset(id) {
				changed = true
			}
			return changed
		}

		runClosure := func() {
			for {
				changed := false
				// 1. Forward non-loop closure from all reset nodes.
				queue := make([]string, 0, len(resetSet))
				for id := range resetSet {
					queue = append(queue, id)
				}
				for len(queue) > 0 {
					cur := queue[0]
					queue = queue[1:]
					for _, nxt := range fwd[cur] {
						if addReset(nxt) {
							if interruptedSet[cur] && !prereqSet[nxt] && !addedSet[nxt] && nxt != fromNodeID {
								interruptedSet[nxt] = true
							}
							changed = true
							queue = append(queue, nxt)
						}
					}
				}

				// 2. Track nodes that will be re-executed via a loop back-edge from resetSet,
				//    and reset any downstream loop-exit nodes (e.g. review after test<-loop-fix)
				//    so they stay Idle and fire once the loop succeeds.
				willRunViaLoop := map[string]bool{}
				for _, le := range loopEdges {
					if !resetSet[le.From] {
						continue
					}
					body := nodesInLoop(graph, le.To, le.From)
					for id := range body {
						willRunViaLoop[id] = true
					}
					reach := bfsReach(fwd, le.To)
					for id := range reach {
						if !body[id] && addReset(id) {
							changed = true
						}
					}
				}

				// 3. Pull in any incomplete upstream prerequisites blocking a node in resetSet.
				for _, n := range graph.Nodes {
					if !resetSet[n.ID] {
						continue
					}
					inEdges := inFwd[n.ID]
					if len(inEdges) == 0 {
						continue
					}
					hasCond := false
					for _, e := range inEdges {
						if e.Condition != config.EdgeAlways {
							hasCond = true
							break
						}
					}
					if !hasCond {
						for _, e := range inEdges {
							if resetSet[e.From] || willRunViaLoop[e.From] {
								continue
							}
							if !edgeSatisfiedByPrev(e) {
								if addPrereq(e.From) {
									changed = true
								}
							}
						}
						continue
					}
					anySatisfiedOrPending := false
					for _, e := range inEdges {
						if resetSet[e.From] || willRunViaLoop[e.From] {
							anySatisfiedOrPending = true
							continue
						}
						src := rec.Nodes[e.From]
						if src == nil || !src.Status.Terminal() {
							if addPrereq(e.From) {
								changed = true
							}
							anySatisfiedOrPending = true
							continue
						}
						if edgeSatisfiedByPrev(e) {
							anySatisfiedOrPending = true
						}
					}
					if !anySatisfiedOrPending {
						for _, e := range inEdges {
							if resetSet[e.From] || willRunViaLoop[e.From] {
								continue
							}
							src := rec.Nodes[e.From]
							if src == nil || src.Status != NodeDone {
								if addPrereq(e.From) {
									changed = true
								}
							}
						}
					}
				}
				if !changed {
					break
				}
			}
		}

		runClosure()

		// 4. Any remaining non-terminal node (e.g. a parallel Running/WaitingGate/Idle
		//    sibling branch stopped when rewinding an active run, or a newly added stage
		//    from an updated template) will also be reset and dispatched when the run
		//    restarts; include it explicitly so PlanRerun and RerunFromNode match 1:1.
		addedNonTerminal := false
		for _, n := range graph.Nodes {
			if resetSet[n.ID] {
				continue
			}
			st := rec.Nodes[n.ID]
			if st == nil || !st.Status.Terminal() {
				resetSet[n.ID] = true
				if !addedSet[n.ID] {
					interruptedSet[n.ID] = true
				}
				addedNonTerminal = true
			}
		}
		if addedNonTerminal {
			runClosure()
		}

		// 5. Identify loop-body predecessors outside ResetIDs that will be re-triggered
		//    by a loop edge from ResetIDs (e.g. test when rerunning from fix) and the
		//    loop-exit nodes that must wait for that new loop cycle before dispatching.
		for _, le := range loopEdges {
			if !resetSet[le.From] || resetSet[le.To] {
				continue
			}
			body := nodesInLoop(graph, le.To, le.From)
			for id := range body {
				if !resetSet[id] {
					loopPendingSet[id] = true
				}
			}
			reach := bfsReach(fwd, le.To)
			for id := range reach {
				if body[id] || !resetSet[id] {
					continue
				}
				for _, e := range inFwd[id] {
					if loopPendingSet[e.From] {
						loopExitSet[id] = true
						break
					}
				}
			}
		}
	}

	delete(prereqSet, fromNodeID)
	delete(interruptedSet, fromNodeID)
	preserved := make(map[string]bool, len(graph.Nodes))
	for _, n := range graph.Nodes {
		if resetSet[n.ID] || loopPendingSet[n.ID] {
			continue
		}
		if st := rec.Nodes[n.ID]; st != nil && st.Status == NodeDone {
			preserved[n.ID] = true
		}
	}

	return RerunPlan{
		FromNodeID:      fromNodeID,
		ResetIDs:        resetSet,
		PrereqIDs:       prereqSet,
		InterruptedIDs:  interruptedSet,
		AddedIDs:        addedSet,
		RemovedTitles:   removedTitles,
		LoopPendingIDs:  loopPendingSet,
		LoopExitIDs:     loopExitSet,
		PreservedIDs:    preserved,
		InterruptActive: !rec.Status.Terminal(),
	}, nil
}

func validateRerunGraph(g config.WorkflowGraph, strict bool) error {
	if strict && len(g.Nodes) > config.MaxWorkflowNodes {
		return config.ErrBadWorkflow
	}
	seen := make(map[string]bool, len(g.Nodes))
	for _, n := range g.Nodes {
		if strings.TrimSpace(n.ID) == "" || (strict && strings.TrimSpace(n.ID) != n.ID) || seen[n.ID] {
			return config.ErrBadWorkflow
		}
		if strict {
			switch n.Kind {
			case config.NodeInput, config.NodeAgent, config.NodeShell, config.NodeGate:
			default:
				return config.ErrBadWorkflow
			}
		}
		seen[n.ID] = true
	}
	if strict {
		for _, e := range g.Edges {
			if e.From == "" || e.To == "" || e.From == e.To || !seen[e.From] || !seen[e.To] {
				return config.ErrBadWorkflow
			}
			switch e.Condition {
			case config.EdgeAlways, config.EdgeOnSuccess, config.EdgeOnFailure:
			default:
				return config.ErrBadWorkflow
			}
			if e.MaxIterations < 0 || e.MaxIterations > config.MaxLoopIterations {
				return config.ErrBadWorkflow
			}
		}
	}
	return nil
}

// ChangedNodeIDs returns node IDs in next whose execution definition (kind,
// provider, permission, prompt, command, worktree, maxRetries) or connected
// incoming forward / loop edges differ from prev. Pure layout (X/Y) or title
// tweaks are ignored.
func ChangedNodeIDs(prev, next config.WorkflowGraph) map[string]bool {
	prevNodes := make(map[string]config.WorkflowNode, len(prev.Nodes))
	for _, n := range prev.Nodes {
		prevNodes[n.ID] = n
	}
	prevEdges := nodeEdgeSignatures(prev.Edges)
	nextEdges := nodeEdgeSignatures(next.Edges)
	out := map[string]bool{}
	for _, n := range next.Nodes {
		pn, ok := prevNodes[n.ID]
		if !ok {
			out[n.ID] = true
			continue
		}
		if nodeExecDefinitionChanged(pn, n) || !slices.Equal(prevEdges[n.ID], nextEdges[n.ID]) {
			out[n.ID] = true
		}
	}
	return out
}

func nodeExecConfigChanged(a, b config.WorkflowNode) bool {
	return a.Kind != b.Kind ||
		a.Provider != b.Provider ||
		a.Permission != b.Permission ||
		a.PlanMode != b.PlanMode ||
		a.Worktree != b.Worktree
}

func nodeExecDefinitionChanged(a, b config.WorkflowNode) bool {
	return nodeExecConfigChanged(a, b) ||
		a.Prompt != b.Prompt ||
		a.Command != b.Command ||
		a.MaxRetries != b.MaxRetries
}

func nodeEdgeSignatures(edges []config.WorkflowEdge) map[string][]string {
	out := map[string][]string{}
	for _, e := range edges {
		if e.Loop {
			sig := fmt.Sprintf("loop:%s->%s:%s:%d", e.From, e.To, e.Condition, e.EffectiveMaxIterations())
			out[e.From] = append(out[e.From], sig)
			out[e.To] = append(out[e.To], sig)
			continue
		}
		out[e.To] = append(out[e.To], fmt.Sprintf("in:%s:%s", e.From, e.Condition))
	}
	for id := range out {
		slices.Sort(out[id])
	}
	return out
}

// RetryFromFailed resumes a failed or stopped run in-place on the same
// RunRecord ID (without creating a duplicate entry in the Runs list):
// all already-completed (NodeDone) steps keep their outputs and timestamps,
// while failed/skipped/incomplete steps (and optionally fromNodeID plus its
// downstream descendants) are reset to NodeIdle and re-dispatched.
func (e *Engine) RetryFromFailed(ctx context.Context, prevRunID, fromNodeID string, env []string) (RunRecord, error) {
	return e.RerunFromNode(ctx, RerunRequest{
		RunID:      prevRunID,
		FromNodeID: fromNodeID,
		Env:        env,
	})
}

// RerunFromNode restarts an existing workflow run in-place on the same
// RunRecord ID starting from req.FromNodeID (or from failed/incomplete nodes
// when req.FromNodeID is empty). Completed upstream stages are preserved and
// the run's isolated git worktree is reused. When req.FromNodeID is specified
// on an active run (running or waiting at a human gate), active work is
// cleanly stopped before restarting from that stage.
func (e *Engine) RerunFromNode(ctx context.Context, req RerunRequest) (RunRecord, error) {
	if e == nil {
		return RunRecord{}, errors.New("workflow: engine unavailable")
	}
	prevRunID := strings.TrimSpace(req.RunID)
	if prevRunID == "" {
		return RunRecord{}, errors.New("workflow: run ID is required")
	}
	fromNodeID := strings.TrimSpace(req.FromNodeID)

	e.mu.Lock()
	if e.rerunning[prevRunID] != nil {
		e.mu.Unlock()
		return RunRecord{}, fmt.Errorf("workflow: run %q is already restarting", prevRunID)
	}
	if e.merging[prevRunID] > 0 {
		e.mu.Unlock()
		return RunRecord{}, fmt.Errorf("workflow: run %q is currently merging", prevRunID)
	}
	guard := &rerunGuard{done: make(chan struct{})}
	e.rerunning[prevRunID] = guard
	oldAR := e.runs[prevRunID]
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.rerunning, prevRunID)
		e.mu.Unlock()
		close(guard.done)
	}()

	var prev RunRecord
	var ok bool
	if oldAR != nil {
		prev, ok = oldAR.snapshot(), true
	} else {
		prev, ok = e.store.Get(prevRunID)
	}
	if !ok {
		return RunRecord{}, fmt.Errorf("workflow: unknown run %q", prevRunID)
	}
	if fromNodeID == "" && !prev.Status.Terminal() {
		return RunRecord{}, fmt.Errorf("workflow: run %q is still active", prevRunID)
	}
	if strings.TrimSpace(prev.Cwd) == "" {
		return RunRecord{}, errors.New("workflow: working directory is required")
	}
	// Validate before stopping any active work.
	if _, err := PlanRerunWithGraph(prev, fromNodeID, req.Graph); err != nil {
		return RunRecord{}, err
	}
	graph := prev.Graph.Clone()
	if req.Graph != nil {
		graph = req.Graph.Clone()
	}
	if err := validateShellPolicy(graph, req.DisallowShell); err != nil {
		return RunRecord{}, err
	}
	cwd := strings.TrimSpace(prev.Cwd)

	// Reuse the prior worktree directory when it still exists on disk so
	// completed upstream edits are preserved; otherwise fall back cleanly.
	// Resolve worktree before stopping oldAR so a worktree creation failure
	// never leaves an active run silently killed.
	workCwd := cwd
	wtDir := ""
	wtPath := ""
	wtRepo := ""
	wtRef := ""
	wtBase := ""
	wtCarriedDirty := false
	var createdWT *gitx.Worktree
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
	if wtDir == "" && (graph.Worktree || prev.WorktreeDir != "") && e.worktrees != nil {
		title := graph.Name
		if title == "" {
			title = "workflow"
		}
		wt, err := e.worktrees.Create(ctx, cwd, title)
		if err != nil {
			return RunRecord{}, fmt.Errorf("workflow: create worktree: %w", err)
		}
		wtCopy := wt
		createdWT = &wtCopy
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

	// If the run is currently active and the caller explicitly chose a stage,
	// silently stop in-flight work, wait for any git worktree create/merge to
	// exit, and capture the exact quiescent snapshot.
	stoppedOldAR := false
	if oldAR != nil {
		if !prev.Status.Terminal() {
			prev = oldAR.stopSilentAndSnapshot()
			stoppedOldAR = true
		} else {
			oldAR.waitWorktreeOps()
		}
	}

	plan, err := PlanRerunWithGraph(prev, fromNodeID, req.Graph)
	if err != nil {
		if stoppedOldAR {
			oldAR.finalizeAbortedStop(true)
		}
		if createdWT != nil {
			wt := *createdWT
			e.spawnBG(func() { e.cleanupWorktrees(prevRunID, []gitx.Worktree{wt}) })
		}
		return RunRecord{}, err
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
	var replacedNodeWTs []gitx.Worktree
	prevNodeByID := make(map[string]config.WorkflowNode, len(prev.Graph.Nodes))
	for _, pn := range prev.Graph.Nodes {
		prevNodeByID[pn.ID] = pn
	}
	nodes := make(map[string]*NodeState, len(graph.Nodes))
	nodeByID := make(map[string]config.WorkflowNode, len(graph.Nodes))
	for _, n := range graph.Nodes {
		nodeByID[n.ID] = n
		prevSt := prev.Nodes[n.ID]
		if !plan.ResetIDs[n.ID] && prevSt != nil && prevSt.Status.Terminal() {
			cloned := prevSt.Clone()
			// If a preserved loop-body node will be re-triggered via a loop back-edge
			// and its execution config changed in the synced template, drop the stale
			// SessionID (and old node worktree when toggled) so the next loop iteration
			// creates a fresh session matching the updated provider/permission/worktree.
			if req.Graph != nil && plan.LoopPendingIDs[n.ID] {
				if prevN, hadPrev := prevNodeByID[n.ID]; hadPrev && nodeExecConfigChanged(prevN, n) {
					cloned.SessionID = ""
					if prevN.Worktree != n.Worktree {
						if wt, _, ok := nodeWorktreeSpec(prev, prevSt); ok {
							replacedNodeWTs = append(replacedNodeWTs, wt)
						}
						cloned.WorktreeDir = ""
						cloned.WorktreePath = ""
						cloned.WorktreeRepo = ""
						cloned.WorktreeRef = ""
						cloned.WorktreeBase = ""
						cloned.WorktreeCarriedDirty = false
						cloned.WorktreeMerged = false
						cloned.WorktreeMergeFiles = 0
						cloned.WorktreeMergeErr = ""
						cloned.WorktreeMergeConflict = ""
					}
				}
			}
			nodes[n.ID] = cloned
			continue
		}
		if wt, _, ok := nodeWorktreeSpec(prev, prevSt); ok {
			replacedNodeWTs = append(replacedNodeWTs, wt)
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
	// Clean up per-node worktrees belonging to nodes dropped by an updated template.
	for nid, prevSt := range prev.Nodes {
		if _, exists := nodeByID[nid]; exists {
			continue
		}
		if wt, _, ok := nodeWorktreeSpec(prev, prevSt); ok {
			replacedNodeWTs = append(replacedNodeWTs, wt)
		}
	}

	// Only allow force-starting fromNodeID on the initial scheduling pass when
	// none of its incoming forward predecessors are being reset (so a failed
	// prerequisite can never be bypassed).
	forceReady := ""
	if fromNodeID != "" {
		allPredsPreserved := true
		for _, e := range graph.Edges {
			if e.Loop || e.To != fromNodeID {
				continue
			}
			if plan.ResetIDs[e.From] {
				allPredsPreserved = false
				break
			}
			if ps := prev.Nodes[e.From]; ps == nil || !ps.Status.Terminal() {
				allPredsPreserved = false
				break
			}
		}
		if allPredsPreserved {
			forceReady = fromNodeID
		}
	}

	wfID := strings.TrimSpace(graph.ID)
	if wfID == "" {
		wfID = prev.WorkflowID
	}
	wfName := strings.TrimSpace(graph.Name)
	if wfName == "" {
		wfName = prev.WorkflowName
	}

	customGraph := prev.CustomGraph
	if req.Graph != nil {
		customGraph = false
	}

	rec := RunRecord{
		ID:                   runID,
		Title:                prev.DisplayTitle(),
		WorkflowID:           wfID,
		WorkflowName:         wfName,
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
		DossierID:            prev.DossierID,
		CustomGraph:          customGraph,
		Status:               RunRunning,
		StartedAt:            startedAt,
		FinishedAt:           time.Time{},
		Error:                "",
		Nodes:                nodes,
		LoopCounts:           map[string]int{},
		Graph:                graph,
	}

	rerunNotes := map[string]string{}
	if note := strings.TrimSpace(req.Note); note != "" && fromNodeID != "" {
		rerunNotes[fromNodeID] = note
	}
	e.publishMu.Lock()
	baseRev := e.lastPublishedRev[runID]
	e.publishMu.Unlock()
	if oldAR != nil {
		if oldRev := oldAR.currentRev(); oldRev > baseRev {
			baseRev = oldRev
		}
	}

	runCtx, runCancel := context.WithCancel(context.Background())
	ar := &activeRun{
		id:               runID,
		eng:              e,
		rec:              rec,
		rev:              baseRev,
		workCwd:          workCwd,
		runHasWorktree:   wtDir != "",
		env:              cloneStrings(req.Env),
		autoApproveGates: req.AutoApproveGates,
		permCeiling:      req.PermissionCeiling,
		disallowShell:    req.DisallowShell,
		runCtx:           runCtx,
		runCancel:        runCancel,
		forceReadyNode:   forceReady,
		rerunNotes:       rerunNotes,
		waitLoopPreds:    plan.LoopPendingIDs,
		waitLoopTargets:  plan.LoopExitIDs,
		nodeByID:         nodeByID,
		nodeGen:          map[string]int{},
		pendingGen:       map[string]int{},
		loopFeedback:     map[string]string{},
		agentWatch:       map[string]*agentWatchState{},
		cancels:          map[string]context.CancelFunc{},
		doneCh:           make(chan struct{}),
	}

	e.mu.Lock()
	if guard.canceled {
		e.mu.Unlock()
		runCancel()
		if stoppedOldAR {
			oldAR.finalizeAbortedStop(false)
		}
		if createdWT != nil {
			wt := *createdWT
			e.spawnBG(func() { e.cleanupWorktrees(runID, []gitx.Worktree{wt}) })
		}
		return RunRecord{}, fmt.Errorf("workflow: run %q was deleted", prevRunID)
	}
	e.runs[runID] = ar
	e.mu.Unlock()

	ar.step()
	if len(replacedNodeWTs) > 0 {
		e.spawnBG(func() { e.cleanupWorktrees(runID, replacedNodeWTs) })
	}
	return ar.snapshot(), nil
}

// Wait blocks until runID reaches a terminal state or ctx is canceled.
// If runID is restarted in-place via RerunFromNode while Wait is blocked, Wait
// seamlessly follows the replacement activeRun until it reaches a terminal state.
func (e *Engine) Wait(ctx context.Context, runID string) (RunRecord, error) {
	for {
		e.mu.Lock()
		ar := e.runs[runID]
		e.mu.Unlock()
		if ar == nil {
			if rec, ok := e.store.Get(runID); ok {
				if rec.Status.Terminal() {
					return rec, nil
				}
				return rec, fmt.Errorf("workflow: run %q is no longer active", runID)
			}
			return RunRecord{}, fmt.Errorf("workflow: unknown run %q", runID)
		}
		select {
		case <-ar.doneCh:
			snap := ar.snapshot()
			e.mu.Lock()
			next := e.runs[runID]
			guard := e.rerunning[runID]
			e.mu.Unlock()
			if next != nil && next != ar {
				continue
			}
			if guard != nil && !snap.Status.Terminal() {
				select {
				case <-guard.done:
					continue
				case <-ctx.Done():
					return snap, ctx.Err()
				}
			}
			if !snap.Status.Terminal() {
				return snap, fmt.Errorf("workflow: run %q terminated without reaching a final state", runID)
			}
			return snap, nil
		case <-ctx.Done():
			return ar.snapshot(), ctx.Err()
		}
	}
}

func (e *Engine) publish(rev uint64, rec RunRecord) bool {
	e.publishMu.Lock()
	defer e.publishMu.Unlock()
	return e.publishLocked(rev, rec)
}

func (e *Engine) publishRun(ar *activeRun, rev uint64, rec RunRecord) bool {
	e.publishMu.Lock()
	defer e.publishMu.Unlock()
	e.mu.Lock()
	current := e.runs[rec.ID]
	e.mu.Unlock()
	if current != ar {
		return false
	}
	return e.publishLocked(rev, rec)
}

func (e *Engine) publishLocked(rev uint64, rec RunRecord) bool {
	if rev > 0 && rev <= e.lastPublishedRev[rec.ID] {
		return false
	}
	if rev > 0 {
		e.lastPublishedRev[rec.ID] = rev
	} else {
		e.lastPublishedRev[rec.ID]++
	}
	saved := true
	if e.store != nil {
		if err := e.store.Save(rec); err != nil {
			saved = false
			e.logger.Warn("workflow: persist run failed", "run", rec.ID, "error", err)
		}
	}
	e.notifySubscribersLocked(rec)
	return saved
}

func (e *Engine) notifySubscribersLocked(rec RunRecord) {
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
	e.enterBG()
	defer e.leaveBG()
	e.mu.Lock()
	active := make([]*activeRun, 0, len(e.runs))
	for _, r := range e.runs {
		select {
		case <-r.doneCh:
			continue
		default:
		}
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
	permCeiling      agent.Permission
	disallowShell    bool
	runCtx           context.Context
	runCancel        context.CancelFunc
	// wtMu serializes git worktree create/carry/merge operations on this run so
	// parallel isolated branches never contend on git lock files.
	wtMu     sync.Mutex
	nodeByID map[string]config.WorkflowNode

	mu                sync.Mutex
	rec               RunRecord
	rev               uint64
	stopped           bool
	loopCycle         int
	forceReadyNode    string
	rerunNotes        map[string]string
	waitLoopPreds     map[string]bool
	waitLoopTargets   map[string]bool
	nodeGen           map[string]int
	pendingGen        map[string]int
	loopFeedback      map[string]string
	agentWatch        map[string]*agentWatchState
	cancels           map[string]context.CancelFunc
	pendingCleanupWTs []gitx.Worktree
	doneOnce          sync.Once
	doneCh            chan struct{}
}

func (r *activeRun) nextSnapLocked() (uint64, RunRecord) {
	r.rev++
	return r.rev, r.rec.Clone()
}

func (r *activeRun) currentRev() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rev
}

func (r *activeRun) drainCleanupWTs() {
	r.mu.Lock()
	wts := r.pendingCleanupWTs
	r.pendingCleanupWTs = nil
	r.mu.Unlock()
	if len(wts) > 0 {
		r.eng.spawnBG(func() { r.eng.cleanupWorktrees(r.id, wts) })
	}
}

func (r *activeRun) removeUnusedWorktree(wt *gitx.Worktree) {
	if wt == nil || r.eng == nil || r.eng.worktrees == nil {
		return
	}
	r.wtMu.Lock()
	defer r.wtMu.Unlock()
	r.removeUnusedWorktreeLocked(wt)
}

func (r *activeRun) removeUnusedWorktreeLocked(wt *gitx.Worktree) {
	if wt == nil || r.eng == nil || r.eng.worktrees == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeCleanupTimeout)
	defer cancel()
	if forceRem, ok := r.eng.worktrees.(worktreeForceRemover); ok {
		_ = forceRem.ForceRemove(ctx, *wt)
		return
	}
	if plainRem, ok := r.eng.worktrees.(worktreeRemover); ok {
		_ = plainRem.Remove(ctx, *wt)
	}
}

func (r *activeRun) finalizeAbortedStop(publish bool) {
	r.mu.Lock()
	if r.rec.Status.Terminal() {
		r.mu.Unlock()
		return
	}
	for _, st := range r.rec.Nodes {
		if st.Status == NodeRunning || st.Status == NodeWaitingGate || st.Status == NodeIdle {
			st.Status = NodeSkipped
		}
	}
	r.rec.Status = RunStopped
	r.rec.FinishedAt = r.eng.now().UTC()
	rev, snap := r.nextSnapLocked()
	r.mu.Unlock()
	if publish {
		r.publishAndMaybeClose(rev, snap)
	}
}

func (r *activeRun) baseCtx() context.Context {
	if r.runCtx != nil {
		return r.runCtx
	}
	return context.Background()
}

func (r *activeRun) isStopped() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopped
}

func (r *activeRun) waitWorktreeOps() {
	r.wtMu.Lock()
	r.wtMu.Unlock()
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
	if r.eng.onNodeDone != nil && r.rec.DossierID != "" {
		r.eng.onNodeDone(r.rec.Clone(), r.nodeByID[nodeID], *st)
	}
	r.rec.Status = RunRunning
	ops, rev, snap := r.advanceLocked()
	r.mu.Unlock()

	r.publishAndMaybeClose(rev, snap)
	r.drainCleanupWTs()
	r.executeOps(ops)
	return nil
}

func (r *activeRun) requestReplan(info PendingReplanInfo) error {
	r.mu.Lock()
	if r.stopped || r.rec.Status.Terminal() {
		r.mu.Unlock()
		return errors.New("workflow: run already finished")
	}
	if info.RequestedAt.IsZero() {
		info.RequestedAt = r.eng.now().UTC()
	}
	r.rec.PendingReplan = info.Clone()
	hasActive := false
	for _, st := range r.rec.Nodes {
		if st != nil && st.Status == NodeRunning {
			hasActive = true
			break
		}
	}
	if !hasActive {
		r.rec.Status = RunWaitingGate
	}
	rev, snap := r.nextSnapLocked()
	r.mu.Unlock()
	r.publishAndMaybeClose(rev, snap)
	return nil
}

func (r *activeRun) applyReplan(newGraph config.WorkflowGraph) (RunRecord, error) {
	if len(newGraph.Nodes) == 0 || config.WorkflowHasCycle(newGraph) {
		return RunRecord{}, config.ErrBadWorkflow
	}
	r.mu.Lock()
	if r.stopped || r.rec.Status.Terminal() {
		r.mu.Unlock()
		return RunRecord{}, errors.New("workflow: run already finished")
	}
	if r.rec.PendingReplan == nil {
		r.mu.Unlock()
		return RunRecord{}, errors.New("workflow: no pending replan on this run")
	}
	needWT := newGraph.Worktree && !r.runHasWorktree
	cwd := r.rec.Cwd
	wtTitle := strings.TrimSpace(newGraph.Name)
	if wtTitle == "" {
		wtTitle = strings.TrimSpace(r.rec.WorkflowName)
	}
	if wtTitle == "" {
		wtTitle = "workflow"
	}
	r.mu.Unlock()

	var createdWT *gitx.Worktree
	if needWT {
		if r.eng.worktrees == nil {
			return RunRecord{}, errors.New("workflow: worktree creator unavailable for replan requiring worktree isolation")
		}
		wt, err := r.eng.worktrees.Create(r.runCtx, cwd, wtTitle)
		if err != nil {
			return RunRecord{}, fmt.Errorf("workflow: create worktree for replan: %w", err)
		}
		createdWT = &wt
	}

	r.mu.Lock()
	if r.stopped || r.rec.Status.Terminal() || r.rec.PendingReplan == nil {
		r.mu.Unlock()
		if createdWT != nil {
			r.removeUnusedWorktree(createdWT)
		}
		return RunRecord{}, errors.New("workflow: run state changed while preparing replan worktree")
	}
	if createdWT != nil && !r.runHasWorktree {
		wtDir := createdWT.Cwd
		if wtDir == "" {
			wtDir = createdWT.Path
		}
		r.rec.WorktreePath = createdWT.Path
		r.rec.WorktreeRepo = createdWT.Repo
		r.rec.WorktreeBase = createdWT.Base
		r.rec.WorktreeCarriedDirty = createdWT.CarriedDirty
		r.rec.WorktreeDir = wtDir
		r.rec.WorktreeRef = createdWT.Branch
		r.workCwd = wtDir
		r.runHasWorktree = true
	} else if createdWT != nil {
		r.removeUnusedWorktree(createdWT)
	}

	g := newGraph.Clone()
	nextNodes := make(map[string]*NodeState, len(g.Nodes))
	nextByID := make(map[string]config.WorkflowNode, len(g.Nodes))
	for _, n := range g.Nodes {
		nextByID[n.ID] = n
		if prev := r.rec.Nodes[n.ID]; prev != nil && (prev.Status == NodeDone || prev.Status == NodeRunning) {
			nextNodes[n.ID] = prev.Clone()
		} else {
			nextNodes[n.ID] = &NodeState{NodeID: n.ID, Status: NodeIdle}
		}
	}
	r.rec.Graph = g
	r.rec.Nodes = nextNodes
	r.nodeByID = nextByID
	r.rec.PendingReplan = nil
	r.rec.Status = RunRunning
	ops, rev, snap := r.advanceLocked()
	r.mu.Unlock()

	r.publishAndMaybeClose(rev, snap)
	r.drainCleanupWTs()
	r.executeOps(ops)
	return snap, nil
}

func (r *activeRun) dismissReplan() (RunRecord, error) {
	r.mu.Lock()
	if r.stopped || r.rec.Status.Terminal() {
		r.mu.Unlock()
		return RunRecord{}, errors.New("workflow: run already finished")
	}
	r.rec.PendingReplan = nil
	r.rec.Status = RunRunning
	ops, rev, snap := r.advanceLocked()
	r.mu.Unlock()

	r.publishAndMaybeClose(rev, snap)
	r.drainCleanupWTs()
	r.executeOps(ops)
	return snap, nil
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
	rev, snap := r.nextSnapLocked()
	runCancel := r.runCancel
	r.mu.Unlock()

	if runCancel != nil {
		runCancel()
	}
	for _, cancel := range cancels {
		cancel()
	}
	if r.eng.agents != nil {
		for _, sid := range sessions {
			_ = r.eng.agents.Interrupt(sid)
		}
	}
	r.publishAndMaybeClose(rev, snap)
}

// stopSilentAndSnapshot stops in-flight shells, cancels any in-flight worktree
// operations, interrupts running agent sessions without publishing an
// intermediate RunStopped state, and waits for active git worktree ops to exit
// before returning the exact quiescent RunRecord captured prior to stopping.
func (r *activeRun) stopSilentAndSnapshot() RunRecord {
	r.mu.Lock()
	snap := r.rec.Clone()
	if r.stopped {
		r.mu.Unlock()
		r.waitWorktreeOps()
		return snap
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
	}
	runCancel := r.runCancel
	r.mu.Unlock()

	if runCancel != nil {
		runCancel()
	}
	for _, cancel := range cancels {
		cancel()
	}
	if r.eng.agents != nil {
		for _, sid := range sessions {
			_ = r.eng.agents.Interrupt(sid)
		}
	}
	r.waitWorktreeOps()
	r.doneOnce.Do(func() { close(r.doneCh) })
	return snap
}

func (r *activeRun) publishIfCurrent(rev uint64, snap RunRecord) bool {
	return r.eng.publishRun(r, rev, snap)
}

func (r *activeRun) publishAndMaybeClose(rev uint64, snap RunRecord) {
	saved := r.publishIfCurrent(rev, snap)
	if snap.Status.Terminal() {
		if saved && r.eng.store != nil {
			r.eng.mu.Lock()
			if r.eng.runs[r.id] == r && r.eng.rerunning[r.id] == nil {
				delete(r.eng.runs, r.id)
			}
			r.eng.mu.Unlock()
		}
		r.doneOnce.Do(func() {
			if r.runCancel != nil {
				r.runCancel()
			}
			close(r.doneCh)
			// Auto-archive internal worker sessions for completed or stopped runs
			// so multi-step workflows never accumulate in active sessions. Failed
			// runs keep their worker sessions live for full log inspection until
			// retried, deleted, or cleared.
			if snap.Status == RunDone || snap.Status == RunStopped {
				r.eng.spawnBG(func() { r.eng.archiveRunSessions(snap) })
			}
		})
	}
}

func (r *activeRun) step() {
	r.mu.Lock()
	if r.stopped || r.rec.Status.Terminal() {
		r.mu.Unlock()
		return
	}
	ops, rev, snap := r.advanceLocked()
	r.mu.Unlock()

	r.publishAndMaybeClose(rev, snap)
	r.drainCleanupWTs()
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
		if s.Usage.Tokens() > 0 && s.Usage != st.Usage {
			st.Usage = s.Usage
			st.CostUSD = agent.EstimateCostUSD(s.Provider, s.Model, s.Usage)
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
	var rev uint64
	var snap RunRecord
	if progressed {
		var next []dispatchOp
		next, rev, snap = r.advanceLocked()
		ops = append(ops, next...)
	} else {
		rev, snap = r.nextSnapLocked()
	}
	r.mu.Unlock()

	r.publishAndMaybeClose(rev, snap)
	r.drainCleanupWTs()
	r.executeOps(ops)
	for _, m := range merges {
		mergeOp := m
		r.eng.spawnBG(func() { r.finishNodeWithMerge(mergeOp) })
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
	if r.isStopped() {
		r.wtMu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(r.baseCtx(), worktreeMergeTimeout)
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
		st.Status = NodeDone
	case errors.Is(err, gitx.ErrNothingToMerge):
		st.WorktreeMerged = true
		st.WorktreeMergeFiles = 0
		st.WorktreeMergeErr = ""
		st.WorktreeMergeConflict = ""
		st.Status = NodeDone
	default:
		st.WorktreeMerged = false
		st.WorktreeMergeErr = err.Error()
		st.ErrText = err.Error()
		var mc *gitx.MergeConflictError
		if errors.As(err, &mc) && len(mc.Patch) > 0 {
			patch := strings.TrimSpace(string(mc.Patch))
			if len(patch) > maxMergeConflictBytes {
				patch = patch[:maxMergeConflictBytes] + "\n… (truncated)"
			}
			st.WorktreeMergeConflict = patch
		}
		st.Status = NodeFailed
		r.eng.logger.Warn("workflow: merge isolated node worktree failed", "run", r.id, "node", m.nodeID, "branch", m.wt.Branch, "error", err)
	}
	st.FinishedAt = r.eng.now().UTC()
	r.onNodeCompletedLocked(m.nodeID)
	ops, rev, snap := r.advanceLocked()
	r.mu.Unlock()

	r.publishAndMaybeClose(rev, snap)
	r.drainCleanupWTs()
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
	if (srcState.Status == NodeDone || (srcState.Status == NodeFailed && srcNode.Kind == config.NodeShell)) && r.eng.onNodeDone != nil && r.rec.DossierID != "" {
		r.eng.onNodeDone(r.rec.Clone(), srcNode, *srcState)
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
		r.resetNodeForLoopLocked(e.To)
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
				r.resetNodeForLoopLocked(e.To)
			}
		}
	}
}

func (r *activeRun) resetNodeForLoopLocked(nid string) {
	target := r.rec.Nodes[nid]
	if target == nil {
		return
	}
	target.Status = NodeIdle
	target.ErrText = ""
	if r.nodeByID[nid].Worktree {
		if wt, _, ok := nodeWorktreeSpec(r.rec, target); ok {
			r.pendingCleanupWTs = append(r.pendingCleanupWTs, wt)
		}
		// Cut a fresh per-node worktree from the updated run workspace on the
		// next loop attempt so attempt 2+ never re-applies attempt 1's diff.
		target.SessionID = ""
		target.WorktreeDir = ""
		target.WorktreePath = ""
		target.WorktreeRepo = ""
		target.WorktreeRef = ""
		target.WorktreeBase = ""
		target.WorktreeCarriedDirty = false
		target.WorktreeMerged = false
		target.WorktreeMergeFiles = 0
		target.WorktreeMergeErr = ""
		target.WorktreeMergeConflict = ""
	}
}

func (r *activeRun) advanceLocked() ([]dispatchOp, uint64, RunRecord) {
	var ops []dispatchOp

	// Loop to convergence so instantaneous nodes (Input, auto-approved Gate,
	// empty Shell) unlock their successors in the same scheduling pass.
	// Dispatch all ready Idle nodes before marking unreachable Idle nodes
	// Skipped so newly started nodes are visible to canBeReachedByActiveWorkLocked.
	// When a mid-flight adaptive Re-plan is pending human approval, pause
	// scheduling of any new Idle nodes so obsolete downstream stages do not start.
	for r.rec.PendingReplan == nil {
		changed := false
		for _, n := range r.rec.Graph.Nodes {
			st := r.rec.Nodes[n.ID]
			if st == nil || st.Status != NodeIdle {
				continue
			}
			ready, _ := r.evaluateReadinessLocked(n.ID)
			if !ready {
				continue
			}

			if r.forceReadyNode == n.ID {
				r.forceReadyNode = ""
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
				note := strings.TrimSpace(r.rerunNotes[n.ID])
				delete(r.rerunNotes, n.ID)
				if r.autoApproveGates {
					st.GateNote = note
					st.Output = formatGateOutput(up, note)
					st.Status = NodeDone
					st.FinishedAt = r.eng.now().UTC()
					r.onNodeCompletedLocked(n.ID)
					changed = true
				} else {
					st.GateNote = note
					st.Output = formatGateOutput(up, note)
					st.Status = NodeWaitingGate
					changed = true
				}

			case config.NodeShell:
				if r.disallowShell {
					st.Status = NodeFailed
					st.ErrText = "shell nodes are disallowed without auto permission"
					st.Output = st.ErrText
					st.FinishedAt = r.eng.now().UTC()
					r.onNodeCompletedLocked(n.ID)
					changed = true
					continue
				}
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
		for _, n := range r.rec.Graph.Nodes {
			st := r.rec.Nodes[n.ID]
			if st == nil || st.Status != NodeIdle {
				continue
			}
			_, skip := r.evaluateReadinessLocked(n.ID)
			if skip && !r.canBeReachedByActiveWorkLocked(n.ID) {
				st.Status = NodeSkipped
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	// forceReadyNode only applies to the initial scheduling pass of a stage rerun;
	// never let it persist across asynchronous node completions.
	r.forceReadyNode = ""

	// Second pass: if nothing is running or waiting, any remaining Idle nodes
	// whose incoming branches never fired become Skipped.
	hasActive := false
	hasGate := r.rec.PendingReplan != nil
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

	rev, snap := r.nextSnapLocked()
	return ops, rev, snap
}

func (r *activeRun) finalizeRunLocked() {
	anyFailed := false
	for _, n := range r.rec.Graph.Nodes {
		st := r.rec.Nodes[n.ID]
		if st == nil || st.Status != NodeFailed {
			continue
		}
		// If a failed node's failure was explicitly handled by a downstream
		// on_failure branch that succeeded (or a worktree merge conflict handed
		// off to an unconditional downstream reconciler that succeeded), don't
		// mark the whole run failed unless the failure remained unresolved.
		handled := false
		for _, e := range r.rec.Graph.Edges {
			if e.From != n.ID || e.Loop {
				continue
			}
			if e.Condition == config.EdgeOnFailure {
				if dst := r.rec.Nodes[e.To]; dst != nil && dst.Status == NodeDone {
					handled = true
					break
				}
			} else if e.Condition == config.EdgeAlways && st.WorktreeMergeConflict != "" && !r.hasConditionalOutgoingLocked(n.ID) {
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
		// If this node is a loop-exit downstream of a rerun start inside a loop,
		// wait until the loop-body predecessor executes in loop cycle >= 1 instead
		// of firing immediately on stale pre-rerun output.
		if r.waitLoopTargets[nodeID] && r.waitLoopPreds[e.From] && r.nodeGen[e.From] < 1 {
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
		if nodeID == r.forceReadyNode {
			return true, false
		}
		return false, true
	}
	if allMatched {
		return true, false
	}
	if nodeID == r.forceReadyNode {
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
		if src.Status == NodeFailed && !r.hasConditionalOutgoingLocked(e.From) {
			if srcKind == config.NodeShell || src.WorktreeMergeConflict != "" {
				return true
			}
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
		curOp := op
		switch curOp.node.Kind {
		case config.NodeShell:
			r.eng.spawnBG(func() { r.runShellOp(curOp) })
		case config.NodeAgent:
			r.eng.spawnBG(func() { r.runAgentOp(curOp) })
		}
	}
}

func (r *activeRun) shellOpActiveLocked(op dispatchOp) bool {
	st := r.rec.Nodes[op.node.ID]
	return !r.stopped && !r.rec.Status.Terminal() && r.nodeGen[op.node.ID] == op.gen && st != nil && st.Status == NodeRunning && st.Attempts == op.attempt
}

func (r *activeRun) runShellOp(op dispatchOp) {
	ctx, cancel := context.WithCancel(r.baseCtx())
	r.mu.Lock()
	if !r.shellOpActiveLocked(op) {
		r.mu.Unlock()
		cancel()
		return
	}
	r.cancels[op.node.ID] = cancel
	r.mu.Unlock()

	var buf strings.Builder
	truncated := false
	code := r.eng.shell(ctx, r.workCwd, strings.TrimSpace(op.node.Command), r.env, func(line string) {
		if truncated {
			return
		}
		extra := len(line)
		if buf.Len() > 0 {
			extra++
		}
		if buf.Len()+extra > maxShellOutputBytes {
			rem := maxShellOutputBytes - buf.Len()
			if buf.Len() > 0 && rem > 0 {
				buf.WriteByte('\n')
				rem--
			}
			if rem > 0 {
				buf.WriteString(trimUTF8Prefix(line, rem))
			}
			truncated = true
			return
		}
		if buf.Len() > 0 {
			buf.WriteByte('\n')
		}
		buf.WriteString(line)
	})

	r.mu.Lock()
	active := r.shellOpActiveLocked(op)
	if active {
		delete(r.cancels, op.node.ID)
	}
	canceled := r.stopped || ctx.Err() != nil
	cancel()
	if canceled || !active {
		r.mu.Unlock()
		return
	}
	st := r.rec.Nodes[op.node.ID]
	st.ExitCode = code
	st.HasExit = true
	st.FinishedAt = r.eng.now().UTC()
	out := strings.TrimSpace(buf.String())
	if truncated {
		if out != "" {
			out += "\n… (output truncated)"
		} else {
			out = "… (output truncated)"
		}
	}
	if code != 0 {
		st.Output = fmt.Sprintf("$ %s\n[exit code %d]\n%s", op.node.Command, code, out)
		st.Status = NodeFailed
		st.ErrText = fmt.Sprintf("exit code %d", code)
	} else {
		st.Output = fmt.Sprintf("$ %s\n%s", op.node.Command, out)
		st.Status = NodeDone
	}
	r.onNodeCompletedLocked(op.node.ID)
	nextOps, rev, snap := r.advanceLocked()
	r.mu.Unlock()

	r.publishAndMaybeClose(rev, snap)
	r.drainCleanupWTs()
	r.executeOps(nextOps)
}

func trimUTF8Prefix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func (r *activeRun) agentOpActiveLocked(op dispatchOp) bool {
	st := r.rec.Nodes[op.node.ID]
	return !r.stopped && !r.rec.Status.Terminal() && r.nodeGen[op.node.ID] == op.gen && st != nil && st.Status == NodeRunning && st.Attempts == op.attempt
}

func (r *activeRun) agentOpActive(op dispatchOp) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.agentOpActiveLocked(op)
}

func (r *activeRun) resolveNodeProfile(n config.WorkflowNode) (config.AgentProfile, bool) {
	if strings.TrimSpace(n.Profile) == "" || r.eng == nil || r.eng.profileLookup == nil {
		return config.AgentProfile{}, false
	}
	return r.eng.profileLookup(n.Profile)
}

func (r *activeRun) newAgentSession(op dispatchOp) (string, agent.Provider, *gitx.Worktree, error) {
	profile, hasProfile := r.resolveNodeProfile(op.node)
	p := agent.Provider(op.node.Provider)
	if !p.Valid() && hasProfile && profile.Provider.Valid() {
		p = profile.Provider
	}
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

	if op.node.Worktree {
		if r.eng.worktrees != nil {
			title := strings.TrimSpace(op.node.Title)
			if title == "" {
				title = op.node.ID
			}
			r.wtMu.Lock()
			if r.isStopped() {
				r.wtMu.Unlock()
				return "", "", nil, context.Canceled
			}
			ctx, cancel := context.WithTimeout(r.baseCtx(), worktreeCreateTimeout)
			wt, err := r.eng.worktrees.Create(ctx, r.workCwd, title)
			nonGitFallback := errors.Is(err, gitx.ErrNotRepo) || errors.Is(err, gitx.ErrNoCommits)
			if nonGitFallback {
				err = nil
			} else if err == nil {
				if carrier, ok := r.eng.worktrees.(worktreeDirtyCarrier); ok {
					var carryErr error
					wt, carryErr = carrier.CarryDirty(ctx, wt, r.workCwd)
					if carryErr != nil {
						err = carryErr
						r.removeUnusedWorktreeLocked(&wt)
					}
				}
			}
			cancel()
			r.wtMu.Unlock()
			if err != nil {
				return "", "", nil, fmt.Errorf("workflow: node %s worktree: %w", op.node.ID, err)
			}
			if !nonGitFallback {
				if !r.agentOpActive(op) {
					r.removeUnusedWorktree(&wt)
					return "", "", nil, context.Canceled
				}
				wtCwd := wt.Cwd
				if wtCwd == "" {
					wtCwd = wt.Path
				}
				cwd = wtCwd
				nodeWT = &wt
			}
		} else {
			delegateWT = true
		}
	}

	model := strings.TrimSpace(op.node.Model)
	if model == "" && hasProfile {
		model = strings.TrimSpace(profile.Model)
	}
	effort := strings.TrimSpace(op.node.Effort)
	nodeForPerm := op.node
	// Compiled CapabilityBlocks with empty Permission explicitly inherit each
	// provider's Settings permission (r.eng.permFn); only non-block nodes fall
	// back to an attached AgentProfile's default permission.
	if nodeForPerm.Permission == "" && nodeForPerm.BlockID == "" && hasProfile && profile.Permission != "" {
		nodeForPerm.Permission = string(profile.Permission)
	}

	req := app.NewSessionRequest{
		Provider:       p,
		Cwd:            cwd,
		Model:          model,
		Effort:         effort,
		PlanMode:       op.node.PlanMode && agent.CapabilitiesFor(p).OrthogonalPlanMode,
		Worktree:       delegateWT,
		Permission:     clampPermission(nodeForPerm.AgentPermission(p, r.eng.permFn), r.permCeiling),
		Env:            r.env,
		WorkflowRunID:  r.id,
		WorkflowNodeID: op.node.ID,
	}
	id, err := r.eng.agents.NewSession(req)
	if err != nil && req.Worktree && (errors.Is(err, app.ErrNotRepo) || errors.Is(err, app.ErrNoCommits)) {
		req.Worktree = false
		id, err = r.eng.agents.NewSession(req)
	}
	if err != nil {
		r.removeUnusedWorktree(nodeWT)
		return "", "", nil, err
	}
	if title := strings.TrimSpace(op.node.Title); title != "" {
		_ = r.eng.agents.Rename(id, "[WF] "+title)
	}
	if r.eng.bindSessionDossier != nil && r.rec.DossierID != "" {
		r.eng.bindSessionDossier(id, r.rec.DossierID, r.id, op.node.ID)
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
	if sid != "" && r.agentSnapshot(sid).ID == "" {
		// Persisted session from a prior run/restart is no longer loaded;
		// create a fresh worker session rather than failing on Send.
		sid = ""
	}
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
		r.removeUnusedWorktree(nodeWT)
		return
	}
	var replacedWT *gitx.Worktree
	st := r.rec.Nodes[op.node.ID]
	if st.SessionID != sid {
		if prevWT, prevKey, ok := nodeWorktreeSpec(r.rec, st); ok {
			if nodeWT == nil || filepath.Clean(nodeWT.Path) != prevKey {
				wtCopy := prevWT
				replacedWT = &wtCopy
			}
		}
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
	rev, snap := r.nextSnapLocked()
	r.mu.Unlock()
	r.publishIfCurrent(rev, snap)
	if replacedWT != nil {
		r.eng.cleanupWorktrees(r.id, []gitx.Worktree{*replacedWT})
	}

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
	ops, rev, snap := r.advanceLocked()
	r.mu.Unlock()

	r.publishAndMaybeClose(rev, snap)
	r.drainCleanupWTs()
	r.executeOps(ops)
}

func (r *activeRun) renderPromptLocked(n config.WorkflowNode, attempt int) string {
	up := r.upstreamSummaryLocked(n.ID)
	exitCode := r.lastUpstreamExitCodeLocked(n.ID)
	var out string
	if r.eng.renderNodePrompt != nil && r.rec.DossierID != "" {
		if rendered, ok := r.eng.renderNodePrompt(r.rec.Clone(), n, up, attempt); ok {
			out = rendered
		}
	}
	if out == "" {
		tmpl := strings.TrimSpace(n.Prompt)
		if tmpl == "" {
			if up != "" {
				out = up
			} else {
				out = r.rec.Task
			}
		} else {
			replacer := strings.NewReplacer(
				"{{task}}", r.rec.Task,
				"{{upstream}}", up,
				"{{iteration}}", strconv.Itoa(attempt),
				"{{exit_code}}", strconv.Itoa(exitCode),
			)
			out = replacer.Replace(tmpl)
			if !strings.Contains(tmpl, "{{upstream}}") && up != "" {
				out += "\n\n---\n上游节点输出：\n" + up
			}
		}
	}
	if note := strings.TrimSpace(r.rerunNotes[n.ID]); note != "" {
		delete(r.rerunNotes, n.ID)
		if out != "" {
			out += "\n\n### Rerun Guidance\n" + note
		} else {
			out = note
		}
	}
	if profile, ok := r.resolveNodeProfile(n); ok {
		if inst := strings.TrimSpace(profile.Instructions); inst != "" {
			name := strings.TrimSpace(profile.Name)
			if name == "" {
				name = strings.TrimSpace(n.Profile)
			}
			prefix := fmt.Sprintf("[Agent Profile: %s]\n%s", name, inst)
			if out != "" {
				out = prefix + "\n\n" + out
			} else {
				out = prefix
			}
		}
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

func validateShellPolicy(graph config.WorkflowGraph, disallowShell bool) error {
	if !disallowShell {
		return nil
	}
	for _, n := range graph.Nodes {
		if n.Kind == config.NodeShell {
			return fmt.Errorf("workflow: shell node %q is disallowed without auto permission", n.ID)
		}
	}
	return nil
}

// clampPermission enforces that an agent node's requested permission never
// exceeds ceiling under Plan < Ask < Edit < Auto ordering.
func clampPermission(requested, ceiling agent.Permission) agent.Permission {
	if ceiling == "" {
		return requested
	}
	if !ceiling.Valid() {
		return agent.PermissionPlan
	}
	if requested == "" {
		return ceiling
	}
	if !requested.Valid() {
		return agent.PermissionPlan
	}
	return requested.Stricter(ceiling)
}

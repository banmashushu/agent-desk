package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/blocks"
	"agent-desk/internal/config"
	"agent-desk/internal/dossier"
	"agent-desk/internal/gitx"
	"agent-desk/internal/mcpserver"
	"agent-desk/internal/store"
	"agent-desk/internal/workflow"
)

const (
	maxBlackboardKeys      = 128
	maxBlackboardValueSize = 64 * 1024
	maxBlackboardBoards    = 100
	maxAgentDiffChars      = 32 * 1024
)

type blackboardRecord struct {
	Values    map[string]string `json:"values"`
	UpdatedAt time.Time         `json:"updatedAt"`
}

// workspaceControlPlane implements mcpserver.WorkspaceControlPlane by bridging
// MCP tool calls to Agent Desk's project memory store, per-tree multi-agent
// shared blackboard, git diff inspector, headless workflow engine, and GitHub CI.
type workspaceControlPlane struct {
	eng *engine

	mu                   sync.RWMutex
	memories             *config.MemoryStore
	wfCatalog            *config.Workflows
	dossiers             *dossier.Store
	blockReg             *blocks.Registry
	blockCatalog         *blocks.CatalogStore
	sessionDossiers      map[string]sessionDossierBinding
	automations          *config.Automations
	runAutomation        func(ctx context.Context, id string) (string, error)
	onAutomationsChanged func()
	boardPath            string
	// boardErr is why the file at boardPath could not be read: until it
	// reads, no write goes to it, so a file this did not understand is
	// never replaced with what little the process holds.
	boardErr error
	// boards maps root session ID -> persistent blackboard record for multi-agent state exchange.
	boards map[string]blackboardRecord
	// wfRunOwners maps workflow run ID -> root session ID of the MCP caller that started it.
	wfRunOwners map[string]string
	// sessions lists the sessions, and gitOverride is the git, in place of
	// the engine's, in tests.
	sessions         func() []agent.Snapshot
	gitOverride      *gitx.Git
	discoverExternal func() ([]config.ExternalAutomation, error)
}

func newWorkspaceControlPlane(eng *engine) *workspaceControlPlane {
	return &workspaceControlPlane{
		eng:             eng,
		boards:          map[string]blackboardRecord{},
		wfRunOwners:     map[string]string{},
		sessionDossiers: map[string]sessionDossierBinding{},
	}
}

func (w *workspaceControlPlane) attachStores(memories *config.MemoryStore, wfCatalog *config.Workflows) {
	w.mu.Lock()
	w.memories = memories
	w.wfCatalog = wfCatalog
	w.mu.Unlock()
}

func (w *workspaceControlPlane) attachAutomations(st *config.Automations, runNow func(ctx context.Context, id string) (string, error), onChange func()) {
	w.mu.Lock()
	w.automations = st
	w.runAutomation = runNow
	w.onAutomationsChanged = onChange
	w.mu.Unlock()
}

// attachBlackboard binds a JSON file path for persisting per-tree multi-agent
// blackboards across app restarts and loads any existing entries. A missing
// or empty file is an empty blackboard. A file that cannot be read or
// parsed is not: the error is returned and kept, writes are refused until
// a later attempt reads it, and the file is left as it is. With no path the
// blackboard lives in memory only.
func (w *workspaceControlPlane) attachBlackboard(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.boardPath = path
	return w.loadBoardsLocked()
}

// loadBoardsLocked reads boardPath into the boards not held yet, and keeps
// in boardErr why it could not.
func (w *workspaceControlPlane) loadBoardsLocked() error {
	loaded, err := readBlackboard(w.boardPath)
	if err != nil {
		w.boardErr = fmt.Errorf("shared blackboard %s is unreadable: %w", w.boardPath, err)
		return w.boardErr
	}
	w.boardErr = nil
	for root, rec := range loaded {
		if len(rec.Values) == 0 {
			continue
		}
		if _, exists := w.boards[root]; !exists {
			w.boards[root] = rec
		}
	}
	return nil
}

// readBlackboard is the blackboards saved at path: none when the file is
// missing or blank.
func readBlackboard(path string) (map[string]blackboardRecord, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, nil
	}
	var loaded map[string]blackboardRecord
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return nil, err
	}
	return loaded, nil
}

// buildSessionContext returns a token-budgeted progressive disclosure knowledge
// block for Turn 1 of a fresh session, or "" when no active memories exist.
func (w *workspaceControlPlane) buildSessionContext(projectDir, userText string, files []string) string {
	w.mu.RLock()
	mem := w.memories
	w.mu.RUnlock()
	if mem == nil {
		return ""
	}
	return mem.BuildSessionContext(projectDir, userText, files)
}

// captureTurnPitfalls runs zero-token deterministic pitfall/correction detection
// on a finished turn and files unique matches into the candidate draft inbox.
func (w *workspaceControlPlane) captureTurnPitfalls(snap agent.Snapshot) {
	w.mu.RLock()
	mem := w.memories
	w.mu.RUnlock()
	if mem == nil {
		return
	}
	drafts := detectSessionPitfalls(snap)
	if len(drafts) == 0 {
		return
	}
	for _, d := range drafts {
		_, _, _ = mem.AddDraft(d)
	}
}

// allSessions are the engine's sessions, or the test's.
func (w *workspaceControlPlane) allSessions() ([]agent.Snapshot, bool) {
	if w.sessions != nil {
		return w.sessions(), true
	}
	if w.eng == nil || w.eng.sessions == nil {
		return nil, false
	}
	return w.eng.sessions.Sessions(), true
}

func (w *workspaceControlPlane) sessionByID(id string) (agent.Snapshot, bool) {
	all, ok := w.allSessions()
	if !ok {
		return agent.Snapshot{}, false
	}
	for _, s := range all {
		if s.ID == id {
			return s, true
		}
	}
	return agent.Snapshot{}, false
}

// rootSessionID walks ParentID links so a parent session and all its children
// share the same blackboard namespace.
func (w *workspaceControlPlane) rootSessionID(sessionID string) string {
	all, ok := w.allSessions()
	if !ok {
		return sessionID
	}
	byID := make(map[string]agent.Snapshot, len(all))
	for _, s := range all {
		byID[s.ID] = s
	}
	cur := sessionID
	for range 8 {
		s, ok := byID[cur]
		if !ok || s.ParentID == "" {
			break
		}
		cur = s.ParentID
	}
	return cur
}

func (w *workspaceControlPlane) projectDir(sessionID string) string {
	s, ok := w.sessionByID(sessionID)
	if !ok {
		return ""
	}
	if s.Repo != "" {
		return filepath.Clean(s.Repo)
	}
	if s.Cwd != "" {
		return filepath.Clean(s.Cwd)
	}
	return ""
}

func (w *workspaceControlPlane) SearchMemory(sessionID, query string) ([]mcpserver.MemoryHit, error) {
	w.mu.RLock()
	mem := w.memories
	w.mu.RUnlock()
	if mem == nil {
		return nil, nil
	}
	proj := w.projectDir(sessionID)
	matches := mem.Search(proj, query, nil, 20)
	hits := make([]mcpserver.MemoryHit, 0, len(matches))
	hitIDs := make([]string, 0, len(matches))
	for _, entry := range matches {
		hits = append(hits, mcpserver.MemoryHit{
			ID:       entry.ID,
			Category: string(entry.Category),
			Title:    entry.Title,
			Content:  entry.Content,
			Source:   entry.Source,
		})
		hitIDs = append(hitIDs, entry.ID)
	}
	if len(hitIDs) > 0 && strings.TrimSpace(query) != "" {
		mem.RecordHits(hitIDs)
	}
	return hits, nil
}

func (w *workspaceControlPlane) SaveMemory(sessionID, category, title, content string) (mcpserver.MemoryHit, error) {
	w.mu.RLock()
	mem := w.memories
	w.mu.RUnlock()
	if mem == nil {
		return mcpserver.MemoryHit{}, errors.New("project memory store unavailable")
	}
	// Only the four supported categories (or their aliases) are accepted; the
	// category also names the export directory, so unknown values are refused
	// here and again by the store.
	var cat config.MemoryCategory
	if strings.TrimSpace(category) != "" {
		norm, ok := config.NormalizeMemoryCategory(category)
		if !ok {
			return mcpserver.MemoryHit{}, fmt.Errorf("unknown memory category %q: use pitfall, architecture, build, or convention", category)
		}
		cat = norm
	}
	proj := w.projectDir(sessionID)
	if proj == "" {
		return mcpserver.MemoryHit{}, errors.New("cannot determine session workspace directory")
	}
	source := "mcp"
	if s, ok := w.sessionByID(sessionID); ok && s.Title != "" {
		source = s.Title
	}
	saved, err := mem.Upsert(config.MemoryEntry{
		Project:  proj,
		Category: cat,
		Title:    title,
		Content:  content,
		Source:   source,
	})
	if err != nil {
		return mcpserver.MemoryHit{}, err
	}
	return mcpserver.MemoryHit{
		ID:       saved.ID,
		Category: string(saved.Category),
		Title:    saved.Title,
		Content:  saved.Content,
		Source:   saved.Source,
	}, nil
}

func (w *workspaceControlPlane) KVGet(sessionID, key string) (string, bool, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", false, errors.New("key is required")
	}
	root := w.rootSessionID(sessionID)
	w.mu.RLock()
	val, ok := w.boards[root].Values[key]
	w.mu.RUnlock()
	return val, ok, nil
}

// KVSet stores value under key on the caller's tree's blackboard. With a
// file bound, the new blackboards are written first and take effect only
// once written: a failed write leaves the old values, and the boards the
// limit would evict, in place, and says so.
func (w *workspaceControlPlane) KVSet(sessionID, key, value string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("key is required")
	}
	if len(value) > maxBlackboardValueSize {
		return fmt.Errorf("value exceeds %d bytes limit", maxBlackboardValueSize)
	}
	root := w.rootSessionID(sessionID)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.boardErr != nil {
		// Read the file again: it may have been fixed since.
		if err := w.loadBoardsLocked(); err != nil {
			return err
		}
	}
	old := w.boards[root]
	if _, exists := old.Values[key]; !exists && len(old.Values) >= maxBlackboardKeys {
		return fmt.Errorf("blackboard reached maximum of %d keys", maxBlackboardKeys)
	}
	values := make(map[string]string, len(old.Values)+1)
	for k, v := range old.Values {
		values[k] = v
	}
	values[key] = value
	next := make(map[string]blackboardRecord, len(w.boards)+1)
	for r, rec := range w.boards {
		next[r] = rec
	}
	next[root] = blackboardRecord{Values: values, UpdatedAt: time.Now().UTC()}
	next = prunedBoards(next)
	if err := w.saveBoardsLocked(next); err != nil {
		return fmt.Errorf("shared blackboard not saved: %w", err)
	}
	w.boards = next
	return nil
}

func (w *workspaceControlPlane) KVList(sessionID string) (map[string]string, error) {
	root := w.rootSessionID(sessionID)
	w.mu.RLock()
	defer w.mu.RUnlock()
	rec := w.boards[root]
	out := make(map[string]string, len(rec.Values))
	for k, v := range rec.Values {
		out[k] = v
	}
	return out, nil
}

// prunedBoards is boards with only the maxBlackboardBoards most recently
// updated kept; boards itself when within the limit.
func prunedBoards(boards map[string]blackboardRecord) map[string]blackboardRecord {
	if len(boards) <= maxBlackboardBoards {
		return boards
	}
	type pair struct {
		root string
		t    time.Time
	}
	pairs := make([]pair, 0, len(boards))
	for root, rec := range boards {
		pairs = append(pairs, pair{root: root, t: rec.UpdatedAt})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].t.After(pairs[j].t) })
	next := make(map[string]blackboardRecord, maxBlackboardBoards)
	for _, p := range pairs[:maxBlackboardBoards] {
		next[p.root] = boards[p.root]
	}
	return next
}

// saveBoardsLocked writes boards to boardPath, if one is bound.
func (w *workspaceControlPlane) saveBoardsLocked(boards map[string]blackboardRecord) error {
	if w.boardPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(w.boardPath), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(boards, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(w.boardPath, append(data, '\n'))
}

// AgentDiff is what agentID, a session in the caller's tree, changed in its
// folder since its base, or HEAD when it has none: committed, staged and
// unstaged edits, and new files git does not track yet, ignored files left
// out, as the Changes panel shows them.
func (w *workspaceControlPlane) AgentDiff(callerID, agentID string) (string, error) {
	if strings.TrimSpace(agentID) == "" {
		return "", errors.New("agent_id is required")
	}
	// Verify agentID is under callerID's tree.
	callerRoot := w.rootSessionID(callerID)
	targetRoot := w.rootSessionID(agentID)
	if callerRoot != targetRoot {
		return "", fmt.Errorf("agent %q does not belong to this session tree", agentID)
	}
	s, ok := w.sessionByID(agentID)
	if !ok || s.Cwd == "" {
		return "", fmt.Errorf("agent session %q not found", agentID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return renderAgentDiff(ctx, w.git(), s.Cwd, s.Base)
}

// git is the git the engine found, as its worktrees use it.
func (w *workspaceControlPlane) git() gitx.Git {
	if w.gitOverride != nil {
		return *w.gitOverride
	}
	if w.eng != nil && w.eng.worktrees != nil {
		return w.eng.worktrees.Git
	}
	g := gitx.Git{Path: "git"}
	if w.eng != nil {
		if w.eng.tools.Git != "" {
			g.Path = w.eng.tools.Git
		}
		g.Env = w.eng.env
	}
	return g
}

// agentDiffLimits bound what AgentDiff reads: no more than its reply can
// show, and a list of new files long enough to count most trees.
var agentDiffLimits = gitx.SummaryLimits{
	PatchBytes:   maxAgentDiffChars,
	ListBytes:    1 << 20,
	NewFiles:     64,
	NewFileBytes: 16 << 10,
}

// agentDiffNoteRoom is kept free in a reply for the notes saying what was
// left out; every note is shorter.
const agentDiffNoteRoom = 160

// renderAgentDiff is what dir changed since base ("" for HEAD), at most
// maxAgentDiffChars bytes of it in all: the number of files, as many whole
// file lines as fit, how many more there are, then as much of the patch as
// fits, and whether it was cut.
func renderAgentDiff(ctx context.Context, g gitx.Git, dir, base string) (string, error) {
	sum, err := g.Summary(ctx, dir, base, agentDiffLimits)
	if err != nil {
		return "", fmt.Errorf("git diff failed: %w", err)
	}
	if len(sum.Files) == 0 {
		return "", nil
	}
	return formatAgentDiff(sum, maxAgentDiffChars), nil
}

// formatAgentDiff lays sum out within budget bytes.
func formatAgentDiff(sum gitx.ChangeSummary, budget int) string {
	var b strings.Builder
	added, deleted, uncounted := 0, 0, 0
	for _, f := range sum.Files {
		added += f.Added
		deleted += f.Deleted
		if f.Untracked && f.PatchTruncated {
			uncounted++ // its Added counts only what was read
		}
	}
	total := fmt.Sprintf("%d", len(sum.Files))
	if sum.ListTruncated {
		total = fmt.Sprintf("at least %d", len(sum.Files))
	}
	switch {
	case uncounted == 0 && !sum.ListTruncated:
		fmt.Fprintf(&b, "%s files changed, +%d -%d\n", total, added, deleted)
	case sum.ListTruncated:
		// New files only add lines: deletions are all counted.
		fmt.Fprintf(&b, "%s files changed, at least +%d -%d (new files not all listed or read)\n", total, added, deleted)
	default:
		fmt.Fprintf(&b, "%s files changed, at least +%d -%d (%d new files not fully read)\n", total, added, deleted, uncounted)
	}
	listed := 0
	for _, f := range sum.Files {
		line := agentDiffLine(f)
		if b.Len()+len(line)+agentDiffNoteRoom > budget {
			break
		}
		b.WriteString(line)
		listed++
	}
	allListed := listed == len(sum.Files) && !sum.ListTruncated
	if !allListed {
		more := fmt.Sprintf("%d", len(sum.Files)-listed)
		if sum.ListTruncated {
			more = "at least " + more
		}
		fmt.Fprintf(&b, " … %s more files not listed (%d listed)\n", more, listed)
	}
	b.WriteString("\n")
	patch := strings.TrimRight(sum.Patch, "\n")
	cut := sum.Truncated
	if room := budget - b.Len() - agentDiffNoteRoom; len(patch) > room {
		patch, cut = cutPatch(patch, max(room, 0)), true
	}
	b.WriteString(patch)
	if cut {
		if allListed {
			fmt.Fprintf(&b, "\n… (patch truncated; all %d changed files are listed above)", len(sum.Files))
		} else {
			b.WriteString("\n… (patch truncated; the file list above is incomplete too)")
		}
	}
	text := b.String()
	if len(text) > budget { // not reached: the notes fit agentDiffNoteRoom
		text = gitx.TrimPartialRune(text[:budget])
	}
	return text
}

// agentDiffLine is one file's line in an agent diff.
func agentDiffLine(f gitx.FileChange) string {
	mark := "M"
	switch f.Status {
	case "added":
		mark = "A"
	case "deleted":
		mark = "D"
	}
	note := fmt.Sprintf("+%d -%d", f.Added, f.Deleted)
	switch {
	case f.Binary:
		note = "binary"
	case f.Untracked && f.PatchTruncated:
		note = "not all read"
	}
	if f.Untracked {
		note += ", untracked"
	}
	if f.PatchTruncated {
		note += ", patch incomplete"
	}
	return fmt.Sprintf(" %s %s (%s)\n", mark, f.Path, note)
}

// cutPatch is at most n bytes of patch, ending at a line where one is near.
func cutPatch(patch string, n int) string {
	if n >= len(patch) {
		return patch
	}
	cut := gitx.TrimPartialRune(patch[:n])
	if i := strings.LastIndexByte(cut, '\n'); i > len(cut)/2 {
		cut = cut[:i]
	}
	return cut
}

func (w *workspaceControlPlane) RunWorkflow(ctx context.Context, callerID, workflowID, task string, worktree bool) (mcpserver.WorkflowRunInfo, error) {
	if w.eng == nil || w.eng.workflows == nil {
		return mcpserver.WorkflowRunInfo{}, errors.New("workflow engine unavailable")
	}
	cwd := w.projectDir(callerID)
	if cwd == "" {
		return mcpserver.WorkflowRunInfo{}, errors.New("cannot determine workspace directory")
	}
	graph, ok := w.findWorkflow(workflowID, cwd)
	if !ok {
		return mcpserver.WorkflowRunInfo{}, fmt.Errorf("workflow %q not found", workflowID)
	}
	_, callerPerm, hasCeiling := w.callerAutomationCeiling(callerID)
	var permCeiling agent.Permission
	var disallowShell bool
	if hasCeiling {
		permCeiling = callerPerm
		disallowShell = callerPerm != agent.PermissionAuto
	}
	rec, err := w.eng.workflows.Start(ctx, workflow.RunRequest{
		Graph:    graph,
		Task:     strings.TrimSpace(task),
		Cwd:      cwd,
		Worktree: worktree || graph.Worktree,
		Trigger:  "mcp",
		// Never auto-approve human gate nodes when triggered by an agent over MCP:
		// deployment/release gates exist specifically for human review in the UI.
		AutoApproveGates:  false,
		PermissionCeiling: permCeiling,
		DisallowShell:     disallowShell,
	})
	if err != nil {
		return mcpserver.WorkflowRunInfo{}, err
	}
	w.mu.Lock()
	if w.wfRunOwners == nil {
		w.wfRunOwners = map[string]string{}
	}
	w.wfRunOwners[rec.ID] = w.rootSessionID(callerID)
	w.mu.Unlock()
	return toMCPWorkflowInfo(rec), nil
}

func (w *workspaceControlPlane) RerunWorkflow(ctx context.Context, callerID, runID, fromNodeID, note string) (mcpserver.WorkflowRunInfo, error) {
	if w.eng == nil || w.eng.workflows == nil {
		return mcpserver.WorkflowRunInfo{}, errors.New("workflow engine unavailable")
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return mcpserver.WorkflowRunInfo{}, errors.New("run_id is required")
	}
	if _, ok := w.eng.workflows.Get(runID); !ok {
		return mcpserver.WorkflowRunInfo{}, fmt.Errorf("workflow run %q not found", runID)
	}
	w.mu.RLock()
	owner := w.wfRunOwners[runID]
	w.mu.RUnlock()
	if owner == "" || owner != w.rootSessionID(callerID) {
		return mcpserver.WorkflowRunInfo{}, fmt.Errorf("workflow run %q was not started by this session tree", runID)
	}
	_, callerPerm, hasCeiling := w.callerAutomationCeiling(callerID)
	var permCeiling agent.Permission
	var disallowShell bool
	if hasCeiling {
		permCeiling = callerPerm
		disallowShell = callerPerm != agent.PermissionAuto
	}
	rec, err := w.eng.workflows.RerunFromNode(ctx, workflow.RerunRequest{
		RunID:      runID,
		FromNodeID: strings.TrimSpace(fromNodeID),
		Note:       strings.TrimSpace(note),
		// Never auto-approve human gate nodes when triggered by an agent over MCP.
		AutoApproveGates:  false,
		PermissionCeiling: permCeiling,
		DisallowShell:     disallowShell,
	})
	if err != nil {
		return mcpserver.WorkflowRunInfo{}, err
	}
	return toMCPWorkflowInfo(rec), nil
}

func (w *workspaceControlPlane) WorkflowStatus(runID string) (mcpserver.WorkflowRunInfo, error) {
	if w.eng == nil || w.eng.workflows == nil {
		return mcpserver.WorkflowRunInfo{}, errors.New("workflow engine unavailable")
	}
	rec, ok := w.eng.workflows.Get(strings.TrimSpace(runID))
	if !ok {
		return mcpserver.WorkflowRunInfo{}, fmt.Errorf("workflow run %q not found", runID)
	}
	return toMCPWorkflowInfo(rec), nil
}

func (w *workspaceControlPlane) WorkflowStatusForCaller(callerID, runID string) (mcpserver.WorkflowRunInfo, error) {
	if w.eng == nil || w.eng.workflows == nil {
		return mcpserver.WorkflowRunInfo{}, errors.New("workflow engine unavailable")
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return mcpserver.WorkflowRunInfo{}, errors.New("run_id is required")
	}
	rec, ok := w.eng.workflows.Get(runID)
	if !ok {
		return mcpserver.WorkflowRunInfo{}, fmt.Errorf("workflow run %q not found", runID)
	}
	w.mu.RLock()
	owner := w.wfRunOwners[runID]
	w.mu.RUnlock()
	if owner == "" || owner != w.rootSessionID(callerID) {
		return mcpserver.WorkflowRunInfo{}, fmt.Errorf("workflow run %q was not started by this session tree", runID)
	}
	return toMCPWorkflowInfo(rec), nil
}

func (w *workspaceControlPlane) CancelWorkflow(callerID, runID string) (mcpserver.WorkflowRunInfo, error) {
	if w.eng == nil || w.eng.workflows == nil {
		return mcpserver.WorkflowRunInfo{}, errors.New("workflow engine unavailable")
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return mcpserver.WorkflowRunInfo{}, errors.New("run_id is required")
	}
	rec, ok := w.eng.workflows.Get(runID)
	if !ok {
		return mcpserver.WorkflowRunInfo{}, fmt.Errorf("workflow run %q not found", runID)
	}
	w.mu.RLock()
	owner := w.wfRunOwners[runID]
	w.mu.RUnlock()
	if owner == "" || owner != w.rootSessionID(callerID) {
		return mcpserver.WorkflowRunInfo{}, fmt.Errorf("workflow run %q was not started by this session tree", runID)
	}
	if !rec.Status.Terminal() {
		w.eng.workflows.Stop(runID)
		if updated, ok := w.eng.workflows.Get(runID); ok {
			rec = updated
		}
	}
	return toMCPWorkflowInfo(rec), nil
}

func (w *workspaceControlPlane) ListCIRuns(ctx context.Context, sessionID, branch string, limit int) ([]mcpserver.CIRunSummary, error) {
	if w.eng == nil || w.eng.worktrees == nil {
		return nil, errors.New("git/gh unavailable")
	}
	cwd := w.projectDir(sessionID)
	if cwd == "" {
		return nil, errors.New("cannot determine repository directory")
	}
	if limit <= 0 {
		limit = 10
	}
	runs, err := w.eng.worktrees.ListCIRuns(ctx, cwd, branch, limit)
	if err != nil {
		return nil, err
	}
	out := make([]mcpserver.CIRunSummary, 0, len(runs))
	for _, r := range runs {
		name := r.WorkflowName
		if name == "" {
			name = r.Name
		}
		out = append(out, mcpserver.CIRunSummary{
			RunID:        r.DatabaseID,
			WorkflowName: name,
			Branch:       r.HeadBranch,
			ShortSHA:     r.ShortSHA(),
			Status:       r.Status,
			Conclusion:   r.Conclusion,
			URL:          r.URL,
		})
	}
	return out, nil
}

func (w *workspaceControlPlane) FailedCILogs(ctx context.Context, sessionID string, runID int64) (string, error) {
	if w.eng == nil || w.eng.worktrees == nil {
		return "", errors.New("git/gh unavailable")
	}
	cwd := w.projectDir(sessionID)
	if cwd == "" {
		return "", errors.New("cannot determine repository directory")
	}
	return w.eng.worktrees.FailedCILogs(ctx, cwd, runID)
}

func (w *workspaceControlPlane) findWorkflow(ref, cwd string) (config.WorkflowGraph, bool) {
	w.mu.RLock()
	cat := w.wfCatalog
	w.mu.RUnlock()
	var providers []agent.Provider
	if w.eng != nil && w.eng.sessions != nil {
		providers = w.eng.sessions.Providers()
	}
	return cat.Catalog(cwd, providers).Find(ref)
}

func toMCPWorkflowInfo(rec workflow.RunRecord) mcpserver.WorkflowRunInfo {
	nodes := make(map[string]string, len(rec.Nodes))
	for id, st := range rec.Nodes {
		if st != nil {
			nodes[id] = string(st.Status)
		}
	}
	return mcpserver.WorkflowRunInfo{
		RunID:        rec.ID,
		WorkflowID:   rec.WorkflowID,
		WorkflowName: rec.WorkflowName,
		Status:       string(rec.Status),
		WorktreeDir:  rec.WorktreeDir,
		WorktreeRef:  rec.WorktreeRef,
		Error:        rec.Error,
		NodeStatuses: nodes,
	}
}

func (w *workspaceControlPlane) automationDeps() (*config.Automations, func(context.Context, string) (string, error), func()) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.automations, w.runAutomation, w.onAutomationsChanged
}

func (w *workspaceControlPlane) callerAutomationDefaults(callerID string) (cwd string, provider agent.Provider) {
	cwd = w.projectDir(callerID)
	if sn, ok := w.sessionByID(callerID); ok && sn.Provider.Valid() {
		provider = sn.Provider
	}
	if !provider.Valid() {
		provider = agent.Claude
	}
	return cwd, provider
}

func parseAutomationPermission(raw string) (agent.Permission, error) {
	p := strings.ToLower(strings.TrimSpace(raw))
	switch p {
	case "":
		return agent.PermissionAuto, nil
	case string(agent.PermissionAuto):
		return agent.PermissionAuto, nil
	case string(agent.PermissionEdit):
		return agent.PermissionEdit, nil
	case string(agent.PermissionPlan):
		return agent.PermissionPlan, nil
	case string(agent.PermissionAsk):
		return agent.PermissionAsk, nil
	default:
		return "", fmt.Errorf("invalid permission %q (want auto, edit, plan, or ask)", raw)
	}
}

func toMCPAutomationInfo(a config.Automation, includeHistory bool) mcpserver.AutomationInfo {
	info := mcpserver.AutomationInfo{
		ID:                  a.ID,
		Name:                a.Name,
		Trigger:             a.EffectiveTrigger(),
		Schedule:            a.Schedule,
		WorkflowID:          a.WorkflowID,
		Branch:              a.Branch,
		VerifyCommand:       a.VerifyCommand,
		Provider:            string(a.Provider),
		Permission:          string(a.EffectivePermission()),
		Cwd:                 a.Cwd,
		Prompt:              a.Prompt,
		Worktree:            a.Worktree,
		ReuseSession:        a.ReuseSession,
		Enabled:             a.Enabled,
		LastSessionID:       a.LastSessionID,
		LastError:           a.LastError,
		ConsecutiveFailures: a.ConsecutiveFailures,
		PausedReason:        a.PausedReason,
		ExternalSource:      a.ExternalSource,
		ExternalID:          a.ExternalID,
		HistoryCount:        len(a.History),
	}
	if !a.LastRunAt.IsZero() {
		info.LastRunAt = a.LastRunAt.UTC().Format(time.RFC3339)
	}
	if a.Enabled && a.EffectiveTrigger() == config.TriggerCron {
		if cs, err := config.ParseCron(a.Schedule); err == nil {
			if next, ok := cs.NextAfter(time.Now()); ok {
				info.NextRunAt = next.Format(time.RFC3339)
			}
		}
	}
	if includeHistory && len(a.History) > 0 {
		info.History = make([]mcpserver.AutomationRunInfo, 0, len(a.History))
		for _, h := range a.History {
			rh := mcpserver.AutomationRunInfo{
				ID:         h.ID,
				StartedAt:  h.StartedAt.UTC().Format(time.RFC3339),
				Trigger:    h.Trigger,
				Status:     h.Status,
				SessionID:  h.SessionID,
				WorkflowID: h.WorkflowID,
				RunID:      h.RunID,
				Summary:    h.Summary,
				Error:      h.Error,
			}
			if !h.FinishedAt.IsZero() {
				rh.FinishedAt = h.FinishedAt.UTC().Format(time.RFC3339)
			}
			info.History = append(info.History, rh)
		}
	}
	return info
}

func toMCPExternalAutomationInfo(e config.ExternalAutomation, includeHistory bool) mcpserver.ExternalAutomationInfo {
	info := mcpserver.ExternalAutomationInfo{
		Source:      e.Source,
		ID:          e.ID,
		Name:        e.Name,
		Schedule:    e.Schedule,
		RawSchedule: e.RawSchedule,
		Provider:    string(e.Provider),
		Cwd:         e.Cwd,
		Enabled:     e.Enabled,
		Status:      e.Status,
		ThreadID:    e.ThreadID,
		SourcePath:  e.SourcePath,
		RunCount:    len(e.Runs),
	}
	if !e.LastRunAt.IsZero() {
		info.LastRunAt = e.LastRunAt.UTC().Format(time.RFC3339)
	}
	if includeHistory && len(e.Runs) > 0 {
		info.Runs = make([]mcpserver.AutomationRunInfo, 0, len(e.Runs))
		for _, r := range e.Runs {
			rh := mcpserver.AutomationRunInfo{
				ID:        r.ID,
				StartedAt: r.StartedAt.UTC().Format(time.RFC3339),
				Trigger:   e.Source,
				Status:    r.Status,
				SessionID: r.SessionID,
				Summary:   r.Summary,
			}
			if !r.FinishedAt.IsZero() {
				rh.FinishedAt = r.FinishedAt.UTC().Format(time.RFC3339)
			}
			info.Runs = append(info.Runs, rh)
		}
	}
	return info
}

func (w *workspaceControlPlane) isKnownProvider(p agent.Provider) bool {
	if !p.Valid() {
		return false
	}
	if _, ok := agent.LookupProviderInfo(p); ok {
		return true
	}
	if w.eng != nil && w.eng.sessions != nil {
		for _, avail := range w.eng.sessions.Providers() {
			if avail == p {
				return true
			}
		}
	}
	return false
}

func (w *workspaceControlPlane) callerAutomationCeiling(callerID string) (agent.Provider, agent.Permission, bool) {
	sn, ok := w.sessionByID(callerID)
	if !ok || sn.Permission == "" {
		return "", "", false
	}
	return sn.Provider, sn.Permission, true
}

func defaultAutomationPermission(callerProv agent.Provider, callerPerm agent.Permission, hasCeiling bool, targetProv agent.Provider) agent.Permission {
	if !hasCeiling {
		return agent.PermissionAuto
	}
	limit := agent.Freedom(callerProv, callerPerm)
	if limit >= agent.Freedom(targetProv, agent.PermissionAuto) {
		return agent.PermissionAuto
	}
	return agent.Within(targetProv, limit)
}

func enforceAutomationCeiling(callerProv agent.Provider, callerPerm agent.Permission, hasCeiling bool, targetProv agent.Provider, perm agent.Permission, verifyCmd string) error {
	if !hasCeiling {
		return nil
	}
	limit := agent.Freedom(callerProv, callerPerm)
	if agent.Freedom(targetProv, perm) > limit {
		return fmt.Errorf("permission %q exceeds caller session permission %q", perm, callerPerm)
	}
	if strings.TrimSpace(verifyCmd) != "" && callerPerm != agent.PermissionAuto {
		return fmt.Errorf("setting verify_command via MCP requires caller permission %q (caller has %q)", agent.PermissionAuto, callerPerm)
	}
	return nil
}

func sameWorkspacePath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if runtime.GOOS == "windows" {
		if strings.EqualFold(ca, cb) {
			return true
		}
	} else if ca == cb {
		return true
	}
	ra, erra := filepath.EvalSymlinks(ca)
	rb, errb := filepath.EvalSymlinks(cb)
	if erra == nil && errb == nil {
		ra = filepath.Clean(ra)
		rb = filepath.Clean(rb)
		if runtime.GOOS == "windows" {
			return strings.EqualFold(ra, rb)
		}
		return ra == rb
	}
	return false
}

func isPathWithinRoot(root, target string) bool {
	root = filepath.Clean(root)
	target = filepath.Clean(target)
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
		target = strings.ToLower(target)
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func evalSymlinksClosest(p string) string {
	p = filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	var tail []string
	cur := p
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			out := filepath.Clean(resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				out = filepath.Join(out, tail[i])
			}
			return filepath.Clean(out)
		}
	}
}

func workspaceOwnsPath(callerCwd, target string) bool {
	callerCwd = strings.TrimSpace(callerCwd)
	target = strings.TrimSpace(target)
	if callerCwd == "" || target == "" || !filepath.IsAbs(target) {
		return false
	}
	if sameWorkspacePath(callerCwd, target) {
		return true
	}
	return isPathWithinRoot(evalSymlinksClosest(callerCwd), evalSymlinksClosest(target))
}

func readWorkspaceImportFile(defaultCwd, rawPath string) ([]byte, error) {
	if strings.TrimSpace(defaultCwd) == "" {
		return nil, errors.New("cannot import from file_path without a workspace directory")
	}
	resolvedRoot, err := filepath.EvalSymlinks(defaultCwd)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace directory: %w", err)
	}
	resolvedRoot = filepath.Clean(resolvedRoot)

	fp := strings.TrimSpace(rawPath)
	if !filepath.IsAbs(fp) {
		fp = filepath.Join(defaultCwd, fp)
	}
	resolvedPath, err := filepath.EvalSymlinks(fp)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", rawPath, err)
	}
	resolvedPath = filepath.Clean(resolvedPath)
	if !isPathWithinRoot(resolvedRoot, resolvedPath) {
		return nil, fmt.Errorf("file_path %q escapes workspace %q", rawPath, defaultCwd)
	}
	// Stat before opening so FIFOs/named pipes cannot block os.Open.
	info, err := os.Stat(resolvedPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", rawPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("import file %q must be a regular file", rawPath)
	}
	if info.Size() > maxImportAutomationsFileBytes {
		return nil, fmt.Errorf("import file %q exceeds 2 MiB limit", rawPath)
	}
	f, err := os.Open(resolvedPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", rawPath, err)
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", rawPath, err)
	}
	if !finfo.Mode().IsRegular() {
		return nil, fmt.Errorf("import file %q must be a regular file", rawPath)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxImportAutomationsFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", rawPath, err)
	}
	if len(data) > maxImportAutomationsFileBytes {
		return nil, fmt.Errorf("import file %q exceeds 2 MiB limit", rawPath)
	}
	return data, nil
}

func (w *workspaceControlPlane) ListAutomations(callerID string, cwdFilter string, includeHistory, includeExternal bool) (mcpserver.AutomationListOutput, error) {
	st, _, _ := w.automationDeps()
	if st == nil {
		return mcpserver.AutomationListOutput{}, errors.New("automations store unavailable")
	}
	if err := st.Reload(); err != nil {
		return mcpserver.AutomationListOutput{}, err
	}
	callerCwd := w.projectDir(callerID)
	filter := strings.TrimSpace(cwdFilter)
	all := st.List()
	items := make([]mcpserver.AutomationInfo, 0, len(all))
	for _, a := range all {
		if callerCwd != "" && !workspaceOwnsPath(callerCwd, a.Cwd) {
			continue
		}
		if filter != "" && !sameWorkspacePath(a.Cwd, filter) {
			continue
		}
		items = append(items, toMCPAutomationInfo(a, includeHistory))
	}
	out := mcpserver.AutomationListOutput{
		FilePath:    st.Path(),
		Automations: items,
	}
	if includeExternal {
		discover := w.discoverExternal
		if discover == nil {
			discover = config.DiscoverExternalAutomations
		}
		if extList, err := discover(); err == nil {
			for _, e := range extList {
				if callerCwd != "" && !workspaceOwnsPath(callerCwd, e.Cwd) {
					continue
				}
				if filter != "" && !sameWorkspacePath(e.Cwd, filter) {
					continue
				}
				out.External = append(out.External, toMCPExternalAutomationInfo(e, includeHistory))
			}
		}
	}
	return out, nil
}

func (w *workspaceControlPlane) requestToAutomation(req mcpserver.UpsertAutomationRequest, defaultCwd string, defaultProvider agent.Provider, callerProv agent.Provider, callerPerm agent.Permission, hasCeiling bool, existing *config.Automation) (config.Automation, error) {
	cwd := strings.TrimSpace(req.Cwd)
	if cwd == "" {
		if existing != nil && existing.Cwd != "" {
			cwd = existing.Cwd
		} else {
			cwd = defaultCwd
		}
	}
	rawProvider := strings.TrimSpace(req.Provider)
	var provider agent.Provider
	if rawProvider != "" {
		provider = agent.Provider(rawProvider)
		if !w.isKnownProvider(provider) {
			return config.Automation{}, fmt.Errorf("invalid provider %q", rawProvider)
		}
	} else if existing != nil && existing.Provider.Valid() {
		provider = existing.Provider
	} else {
		provider = defaultProvider
	}
	var perm agent.Permission
	if strings.TrimSpace(req.Permission) == "" {
		if existing != nil {
			perm = existing.EffectivePermission()
		} else {
			perm = defaultAutomationPermission(callerProv, callerPerm, hasCeiling, provider)
		}
	} else {
		var err error
		perm, err = parseAutomationPermission(req.Permission)
		if err != nil {
			return config.Automation{}, err
		}
	}
	if err := enforceAutomationCeiling(callerProv, callerPerm, hasCeiling, provider, perm, req.VerifyCommand); err != nil {
		return config.Automation{}, err
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	} else if existing != nil {
		enabled = existing.Enabled
	}
	return config.Automation{
		ID:            strings.TrimSpace(req.ID),
		Name:          req.Name,
		Trigger:       req.Trigger,
		Schedule:      req.Schedule,
		WorkflowID:    req.WorkflowID,
		Branch:        req.Branch,
		VerifyCommand: req.VerifyCommand,
		Provider:      provider,
		Permission:    perm,
		Cwd:           cwd,
		Prompt:        req.Prompt,
		Worktree:      req.Worktree,
		ReuseSession:  req.ReuseSession,
		Enabled:       enabled,
	}, nil
}

func (w *workspaceControlPlane) UpsertAutomation(callerID string, req mcpserver.UpsertAutomationRequest) (mcpserver.AutomationInfo, error) {
	st, _, onChange := w.automationDeps()
	if st == nil {
		return mcpserver.AutomationInfo{}, errors.New("automations store unavailable")
	}
	defaultCwd, defaultProvider := w.callerAutomationDefaults(callerID)
	callerProv, callerPerm, hasCeiling := w.callerAutomationCeiling(callerID)
	var existing *config.Automation
	if id := strings.TrimSpace(req.ID); id != "" {
		for _, a := range st.List() {
			if a.ID == id {
				cp := a
				existing = &cp
				break
			}
		}
	}
	if existing != nil && defaultCwd != "" && !workspaceOwnsPath(defaultCwd, existing.Cwd) {
		return mcpserver.AutomationInfo{}, fmt.Errorf("automation %q does not belong to this workspace", existing.ID)
	}
	item, err := w.requestToAutomation(req, defaultCwd, defaultProvider, callerProv, callerPerm, hasCeiling, existing)
	if err != nil {
		return mcpserver.AutomationInfo{}, err
	}
	if defaultCwd != "" && !workspaceOwnsPath(defaultCwd, item.Cwd) {
		return mcpserver.AutomationInfo{}, fmt.Errorf("cwd %q is outside caller workspace %q", item.Cwd, defaultCwd)
	}
	saved, err := st.Upsert(item)
	if err != nil {
		return mcpserver.AutomationInfo{}, err
	}
	if onChange != nil {
		onChange()
	}
	return toMCPAutomationInfo(saved, false), nil
}

const maxImportAutomationsFileBytes = 2 << 20

func (w *workspaceControlPlane) ImportAutomations(callerID string, req mcpserver.ImportAutomationsRequest) (mcpserver.ImportAutomationsOutput, error) {
	st, _, onChange := w.automationDeps()
	if st == nil {
		return mcpserver.ImportAutomationsOutput{}, errors.New("automations store unavailable")
	}
	defaultCwd, defaultProvider := w.callerAutomationDefaults(callerID)
	callerProv, callerPerm, hasCeiling := w.callerAutomationCeiling(callerID)

	var items []config.Automation
	for _, r := range req.Automations {
		a, err := w.requestToAutomation(r, defaultCwd, defaultProvider, callerProv, callerPerm, hasCeiling, nil)
		if err != nil {
			return mcpserver.ImportAutomationsOutput{}, err
		}
		items = append(items, a)
	}
	var rawParsed []config.Automation
	if raw := strings.TrimSpace(req.JSONText); raw != "" {
		parsed, err := config.ParseAutomationsJSON([]byte(raw))
		if err != nil {
			return mcpserver.ImportAutomationsOutput{}, fmt.Errorf("parse json_text: %w", err)
		}
		rawParsed = append(rawParsed, parsed...)
	}
	if fp := strings.TrimSpace(req.FilePath); fp != "" {
		data, err := readWorkspaceImportFile(defaultCwd, fp)
		if err != nil {
			return mcpserver.ImportAutomationsOutput{}, err
		}
		parsed, err := config.ParseAutomationsJSON(data)
		if err != nil {
			return mcpserver.ImportAutomationsOutput{}, fmt.Errorf("parse %s: %w", fp, err)
		}
		rawParsed = append(rawParsed, parsed...)
	}
	for i := range rawParsed {
		item := rawParsed[i]
		if strings.TrimSpace(item.Cwd) == "" {
			item.Cwd = defaultCwd
		}
		rawProv := strings.TrimSpace(string(item.Provider))
		if rawProv != "" {
			prov := agent.Provider(rawProv)
			if !w.isKnownProvider(prov) {
				return mcpserver.ImportAutomationsOutput{}, fmt.Errorf("item %d (%q): invalid provider %q", len(items)+1, item.Name, rawProv)
			}
			item.Provider = prov
		} else {
			item.Provider = defaultProvider
		}
		if strings.TrimSpace(string(item.Permission)) == "" {
			item.Permission = defaultAutomationPermission(callerProv, callerPerm, hasCeiling, item.Provider)
		} else {
			perm, err := parseAutomationPermission(string(item.Permission))
			if err != nil {
				return mcpserver.ImportAutomationsOutput{}, fmt.Errorf("item %d (%q): %w", len(items)+1, item.Name, err)
			}
			item.Permission = perm
		}
		if err := enforceAutomationCeiling(callerProv, callerPerm, hasCeiling, item.Provider, item.Permission, item.VerifyCommand); err != nil {
			return mcpserver.ImportAutomationsOutput{}, fmt.Errorf("item %d (%q): %w", len(items)+1, item.Name, err)
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return mcpserver.ImportAutomationsOutput{}, errors.New("provide at least one of automations, json_text, or file_path")
	}
	if defaultCwd != "" {
		existing := st.List()
		for i := range items {
			if !workspaceOwnsPath(defaultCwd, items[i].Cwd) {
				return mcpserver.ImportAutomationsOutput{}, fmt.Errorf("item %d (%q): cwd %q is outside caller workspace %q", i+1, items[i].Name, items[i].Cwd, defaultCwd)
			}
			if req.Overwrite {
				for _, ex := range existing {
					idMatch := items[i].ID != "" && ex.ID == items[i].ID
					extMatch := items[i].ExternalSource != "" && items[i].ExternalID != "" && ex.ExternalSource == items[i].ExternalSource && ex.ExternalID == items[i].ExternalID
					if (idMatch || extMatch) && !workspaceOwnsPath(defaultCwd, ex.Cwd) {
						return mcpserver.ImportAutomationsOutput{}, fmt.Errorf("item %d (%q): existing automation %q does not belong to this workspace", i+1, items[i].Name, ex.ID)
					}
				}
			}
		}
	}

	res, err := st.Import(items, req.Overwrite)
	if err != nil {
		return mcpserver.ImportAutomationsOutput{}, err
	}
	if (res.Added > 0 || res.Updated > 0) && onChange != nil {
		onChange()
	}
	outItems := make([]mcpserver.AutomationInfo, 0, len(res.Automations))
	for _, a := range res.Automations {
		outItems = append(outItems, toMCPAutomationInfo(a, false))
	}
	return mcpserver.ImportAutomationsOutput{
		Added:       res.Added,
		Updated:     res.Updated,
		Skipped:     res.Skipped,
		FilePath:    st.Path(),
		Automations: outItems,
	}, nil
}

func (w *workspaceControlPlane) ToggleAutomation(callerID string, id string, enabled bool) (mcpserver.AutomationInfo, error) {
	st, _, onChange := w.automationDeps()
	if st == nil {
		return mcpserver.AutomationInfo{}, errors.New("automations store unavailable")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return mcpserver.AutomationInfo{}, errors.New("automation id is required")
	}
	callerCwd := w.projectDir(callerID)
	var target config.Automation
	found := false
	for _, a := range st.List() {
		if a.ID == id {
			target = a
			found = true
			break
		}
	}
	if !found {
		return mcpserver.AutomationInfo{}, fmt.Errorf("automation %q not found", id)
	}
	if callerCwd != "" && !workspaceOwnsPath(callerCwd, target.Cwd) {
		return mcpserver.AutomationInfo{}, fmt.Errorf("automation %q does not belong to this workspace", id)
	}
	if err := st.SetEnabled(id, enabled); err != nil {
		return mcpserver.AutomationInfo{}, err
	}
	if onChange != nil {
		onChange()
	}
	for _, a := range st.List() {
		if a.ID == id {
			return toMCPAutomationInfo(a, false), nil
		}
	}
	return mcpserver.AutomationInfo{}, fmt.Errorf("automation %q not found", id)
}

func (w *workspaceControlPlane) DeleteAutomation(callerID string, id string) error {
	st, _, onChange := w.automationDeps()
	if st == nil {
		return errors.New("automations store unavailable")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("automation id is required")
	}
	callerCwd := w.projectDir(callerID)
	var target config.Automation
	found := false
	for _, a := range st.List() {
		if a.ID == id {
			target = a
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("automation %q not found", id)
	}
	if callerCwd != "" && !workspaceOwnsPath(callerCwd, target.Cwd) {
		return fmt.Errorf("automation %q does not belong to this workspace", id)
	}
	if err := st.Delete(id); err != nil {
		return err
	}
	if onChange != nil {
		onChange()
	}
	return nil
}

func (w *workspaceControlPlane) RunAutomation(ctx context.Context, callerID string, id string) (mcpserver.RunAutomationOutput, error) {
	st, runNow, onChange := w.automationDeps()
	if st == nil || runNow == nil {
		return mcpserver.RunAutomationOutput{}, errors.New("automation runner unavailable")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return mcpserver.RunAutomationOutput{}, errors.New("automation id is required")
	}
	callerCwd := w.projectDir(callerID)
	var job config.Automation
	found := false
	for _, a := range st.List() {
		if a.ID == id {
			job = a
			found = true
			break
		}
	}
	if !found {
		return mcpserver.RunAutomationOutput{}, fmt.Errorf("automation %q not found", id)
	}
	if callerCwd != "" && !workspaceOwnsPath(callerCwd, job.Cwd) {
		return mcpserver.RunAutomationOutput{}, fmt.Errorf("automation %q does not belong to this workspace", id)
	}
	targetID, err := runNow(withMCPAutomationTrigger(ctx), id)
	if err != nil {
		return mcpserver.RunAutomationOutput{}, err
	}
	if onChange != nil {
		onChange()
	}
	return mcpserver.RunAutomationOutput{
		AutomationID: job.ID,
		Name:         job.Name,
		TargetID:     targetID,
		IsWorkflow:   job.WorkflowID != "" || job.EffectiveTrigger() == config.TriggerGitHubCIFailure,
	}, nil
}

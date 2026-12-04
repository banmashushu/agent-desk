package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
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

	mu        sync.RWMutex
	memories  *config.MemoryStore
	wfCatalog *config.Workflows
	boardPath string
	// boards maps root session ID -> persistent blackboard record for multi-agent state exchange.
	boards map[string]blackboardRecord
}

func newWorkspaceControlPlane(eng *engine) *workspaceControlPlane {
	return &workspaceControlPlane{
		eng:    eng,
		boards: map[string]blackboardRecord{},
	}
}

func (w *workspaceControlPlane) attachStores(memories *config.MemoryStore, wfCatalog *config.Workflows) {
	w.mu.Lock()
	w.memories = memories
	w.wfCatalog = wfCatalog
	w.mu.Unlock()
}

// attachBlackboard binds a JSON file path for persisting per-tree multi-agent
// blackboards across app restarts and loads any existing entries.
func (w *workspaceControlPlane) attachBlackboard(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	var loaded map[string]blackboardRecord
	if raw, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		_ = json.Unmarshal(raw, &loaded)
	}
	w.mu.Lock()
	w.boardPath = path
	for root, rec := range loaded {
		if len(rec.Values) == 0 {
			continue
		}
		if _, exists := w.boards[root]; !exists {
			w.boards[root] = rec
		}
	}
	w.mu.Unlock()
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

func (w *workspaceControlPlane) sessionByID(id string) (agent.Snapshot, bool) {
	if w.eng == nil || w.eng.sessions == nil {
		return agent.Snapshot{}, false
	}
	for _, s := range w.eng.sessions.Sessions() {
		if s.ID == id {
			return s, true
		}
	}
	return agent.Snapshot{}, false
}

// rootSessionID walks ParentID links so a parent session and all its children
// share the same blackboard namespace.
func (w *workspaceControlPlane) rootSessionID(sessionID string) string {
	if w.eng == nil || w.eng.sessions == nil {
		return sessionID
	}
	all := w.eng.sessions.Sessions()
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
	rec := w.boards[root]
	if rec.Values == nil {
		rec.Values = map[string]string{}
	}
	if _, exists := rec.Values[key]; !exists && len(rec.Values) >= maxBlackboardKeys {
		return fmt.Errorf("blackboard reached maximum of %d keys", maxBlackboardKeys)
	}
	rec.Values[key] = value
	rec.UpdatedAt = time.Now().UTC()
	w.boards[root] = rec
	w.pruneBoardsLocked()
	_ = w.saveBoardsLocked()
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

func (w *workspaceControlPlane) pruneBoardsLocked() {
	if len(w.boards) <= maxBlackboardBoards {
		return
	}
	type pair struct {
		root string
		t    time.Time
	}
	pairs := make([]pair, 0, len(w.boards))
	for root, rec := range w.boards {
		pairs = append(pairs, pair{root: root, t: rec.UpdatedAt})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].t.After(pairs[j].t) })
	next := make(map[string]blackboardRecord, maxBlackboardBoards)
	for _, p := range pairs[:maxBlackboardBoards] {
		next[p.root] = w.boards[p.root]
	}
	w.boards = next
}

func (w *workspaceControlPlane) saveBoardsLocked() error {
	if w.boardPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(w.boardPath), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(w.boards, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(w.boardPath, append(data, '\n'))
}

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
	gitBin := w.eng.tools.Git
	if gitBin == "" {
		gitBin = "git"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var diffArgs []string
	if s.Base != "" {
		diffArgs = []string{"diff", "--stat", "--patch", s.Base}
	} else {
		diffArgs = []string{"diff", "--stat", "--patch", "HEAD"}
	}
	cmd := exec.CommandContext(ctx, gitBin, diffArgs...)
	cmd.Dir = s.Cwd
	cmd.Env = w.eng.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git diff failed: %s", strings.TrimSpace(string(out)))
	}
	text := strings.TrimSpace(string(out))
	if len(text) > maxAgentDiffChars {
		text = text[:maxAgentDiffChars] + "\n… (diff truncated at 32 KB)"
	}
	return text, nil
}

func (w *workspaceControlPlane) RunWorkflow(ctx context.Context, callerID, workflowID, task string, worktree bool) (mcpserver.WorkflowRunInfo, error) {
	if w.eng == nil || w.eng.workflows == nil {
		return mcpserver.WorkflowRunInfo{}, errors.New("workflow engine unavailable")
	}
	cwd := w.projectDir(callerID)
	if cwd == "" {
		return mcpserver.WorkflowRunInfo{}, errors.New("cannot determine workspace directory")
	}
	graph, ok := w.findWorkflow(workflowID)
	if !ok {
		return mcpserver.WorkflowRunInfo{}, fmt.Errorf("workflow %q not found", workflowID)
	}
	rec, err := w.eng.workflows.Start(ctx, workflow.RunRequest{
		Graph:            graph,
		Task:             strings.TrimSpace(task),
		Cwd:              cwd,
		Worktree:         worktree || graph.Worktree,
		Trigger:          "mcp",
		AutoApproveGates: true,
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

func (w *workspaceControlPlane) findWorkflow(ref string) (config.WorkflowGraph, bool) {
	ref = strings.TrimSpace(ref)
	w.mu.RLock()
	cat := w.wfCatalog
	w.mu.RUnlock()
	if cat != nil {
		for _, g := range cat.List() {
			if g.ID == ref || strings.EqualFold(g.Name, ref) {
				return g, true
			}
		}
	}
	var provs []string
	if w.eng != nil && w.eng.sessions != nil {
		for _, p := range w.eng.sessions.Providers() {
			provs = append(provs, string(p))
		}
	}
	for _, g := range config.BuiltInWorkflowGraphs(provs) {
		if g.ID == ref || strings.TrimPrefix(g.ID, "builtin:") == ref || strings.EqualFold(g.Name, ref) {
			return g, true
		}
	}
	return config.WorkflowGraph{}, false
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

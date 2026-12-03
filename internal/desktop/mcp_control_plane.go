package desktop

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/mcpserver"
	"agent-desk/internal/workflow"
)

const (
	maxBlackboardKeys      = 128
	maxBlackboardValueSize = 64 * 1024
	maxAgentDiffChars      = 32 * 1024
)

// workspaceControlPlane implements mcpserver.WorkspaceControlPlane by bridging
// MCP tool calls to Agent Desk's project memory store, per-tree multi-agent
// shared blackboard, git diff inspector, headless workflow engine, and GitHub CI.
type workspaceControlPlane struct {
	eng *engine

	mu        sync.RWMutex
	memories  *config.MemoryStore
	wfCatalog *config.Workflows
	// boards maps root session ID -> key -> value for multi-agent state exchange.
	boards map[string]map[string]string
}

func newWorkspaceControlPlane(eng *engine) *workspaceControlPlane {
	return &workspaceControlPlane{
		eng:    eng,
		boards: map[string]map[string]string{},
	}
}

func (w *workspaceControlPlane) attachStores(memories *config.MemoryStore, wfCatalog *config.Workflows) {
	w.mu.Lock()
	w.memories = memories
	w.wfCatalog = wfCatalog
	w.mu.Unlock()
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
	q := strings.ToLower(strings.TrimSpace(query))
	var hits []mcpserver.MemoryHit
	for _, entry := range mem.ListForProject(proj) {
		if q != "" &&
			!strings.Contains(strings.ToLower(entry.Title), q) &&
			!strings.Contains(strings.ToLower(entry.Content), q) &&
			!strings.Contains(strings.ToLower(string(entry.Category)), q) {
			continue
		}
		hits = append(hits, mcpserver.MemoryHit{
			ID:       entry.ID,
			Category: string(entry.Category),
			Title:    entry.Title,
			Content:  entry.Content,
			Source:   entry.Source,
		})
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
		Category: config.MemoryCategory(strings.ToLower(strings.TrimSpace(category))),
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
	val, ok := w.boards[root][key]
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
	b := w.boards[root]
	if b == nil {
		b = map[string]string{}
		w.boards[root] = b
	}
	if _, exists := b[key]; !exists && len(b) >= maxBlackboardKeys {
		return fmt.Errorf("blackboard reached maximum of %d keys", maxBlackboardKeys)
	}
	b[key] = value
	return nil
}

func (w *workspaceControlPlane) KVList(sessionID string) (map[string]string, error) {
	root := w.rootSessionID(sessionID)
	w.mu.RLock()
	defer w.mu.RUnlock()
	out := make(map[string]string, len(w.boards[root]))
	for k, v := range w.boards[root] {
		out[k] = v
	}
	return out, nil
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

package config

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

const (
	NodeInput = "input"
	NodeAgent = "agent"
	NodeShell = "shell"
	NodeGate  = "gate"

	EdgeAlways    = ""        // default: fire when source completes
	EdgeOnSuccess = "success" // fire only when source succeeds (exit 0 / agent done)
	EdgeOnFailure = "failure" // fire only when source fails (non-zero exit / agent failed)

	DefaultLoopMaxIterations = 3
	MaxLoopIterations        = 20

	// The previous independent stores admitted 60 graphs and 50 prompt templates.
	maxWorkflowGraphs = 60 + 50
	MaxWorkflowNodes  = 40
	maxWorkflowNodes  = MaxWorkflowNodes
	workflowsVersion  = 2
)

// WorkflowNode is one node on the 2D multi-agent workflow canvas.
type WorkflowNode struct {
	ID         string  `json:"id"`
	Kind       string  `json:"kind"` // "input", "agent", "shell", "gate"
	Title      string  `json:"title"`
	Provider   string  `json:"provider,omitempty"`   // any registered provider slug
	Model      string  `json:"model,omitempty"`      // optional per-node model override
	Effort     string  `json:"effort,omitempty"`     // optional per-node reasoning effort override
	Profile    string  `json:"profile,omitempty"`    // optional AgentProfile ID or name
	Permission string  `json:"permission,omitempty"` // "plan", "ask", "edit", "auto"
	PlanMode   bool    `json:"planMode,omitempty"`   // orthogonal read-only planning mode (on providers supporting OrthogonalPlanMode)
	Prompt     string  `json:"prompt,omitempty"`     // supports {{task}}, {{upstream}}, {{iteration}}, {{exit_code}}
	Command     string   `json:"command,omitempty"`     // for "shell" nodes
	BlockID     string   `json:"blockId,omitempty"`     // CapabilityBlock ID when compiled from a Smart Plan
	BlockGoal   string   `json:"blockGoal,omitempty"`   // step-level goal for live TaskDossier re-projection
	ExtraSkills []string `json:"extraSkills,omitempty"` // extra skill names mounted onto this block
	Worktree    bool     `json:"worktree,omitempty"`    // isolate this node in its own git worktree
	MaxRetries int     `json:"maxRetries,omitempty"` // optional bounded node retry count
	X          float32 `json:"x"`
	Y          float32 `json:"y"`
}

// AgentPermission resolves an omitted permission against the provider that
// actually runs this node, including a provider selected during fallback.
func (n WorkflowNode) AgentPermission(p agent.Provider, defaultFor func(agent.Provider) agent.Permission) agent.Permission {
	want := agent.Permission(n.Permission)
	if want == "" && defaultFor != nil {
		want = defaultFor(p)
	}
	return agent.FitPermission(p, want)
}

// WorkflowEdge directs output from one node into a downstream node.
type WorkflowEdge struct {
	ID            string `json:"id"`
	From          string `json:"from"`
	To            string `json:"to"`
	Condition     string `json:"condition,omitempty"`     // "", "success", "failure"
	Loop          bool   `json:"loop,omitempty"`          // explicit bounded retry/feedback back-edge
	MaxIterations int    `json:"maxIterations,omitempty"` // bounded loop limit (default 3)
}

// EffectiveMaxIterations returns the bounded iteration cap for a loop edge.
func (e WorkflowEdge) EffectiveMaxIterations() int {
	if e.MaxIterations <= 0 {
		return DefaultLoopMaxIterations
	}
	if e.MaxIterations > MaxLoopIterations {
		return MaxLoopIterations
	}
	return e.MaxIterations
}

// WorkflowGraph is a complete workflow graph supporting parallel fan-out,
// conditional branches, bounded retry loops, and git worktree isolation.
type WorkflowGraph struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Worktree    bool           `json:"worktree,omitempty"` // run entire workflow inside an isolated git worktree
	BuiltIn     bool           `json:"-"`
	FromProject bool           `json:"-"`
	Nodes       []WorkflowNode `json:"nodes"`
	Edges       []WorkflowEdge `json:"edges"`
}

// Clone returns a deep copy of g safe for independent editing.
func (g WorkflowGraph) Clone() WorkflowGraph {
	out := g
	out.Nodes = slices.Clone(g.Nodes)
	for i := range out.Nodes {
		out.Nodes[i].ExtraSkills = slices.Clone(out.Nodes[i].ExtraSkills)
	}
	out.Edges = slices.Clone(g.Edges)
	return out
}

var (
	// ErrBadWorkflow is returned for an invalid or cyclic workflow graph.
	ErrBadWorkflow = errors.New("config: workflow needs a name, valid nodes, and no cycles")
	// ErrWorkflowsUnreadable is returned when workflows.json was unreadable at startup.
	ErrWorkflowsUnreadable = errors.New("config: the workflows file could not be read")
	// ErrWorkflowConflict is returned by SaveChecked when the target workflow was
	// modified externally on disk after the caller loaded it.
	ErrWorkflowConflict = errors.New("config: workflow changed on disk since it was loaded")
)

// WorkflowGraphSemanticFingerprint returns a deterministic SHA-256 fingerprint
// of g's executable definition, ignoring transient BuiltIn / FromProject flags
// and canvas node layout coordinates (X, Y) so pure visual layout tweaks do not
// flag historical runs as outdated.
func WorkflowGraphSemanticFingerprint(g WorkflowGraph) string {
	norm := g.Clone()
	norm.BuiltIn = false
	norm.FromProject = false
	if len(norm.Nodes) == 0 {
		norm.Nodes = nil
	} else {
		for i := range norm.Nodes {
			norm.Nodes[i].X = 0
			norm.Nodes[i].Y = 0
		}
	}
	if len(norm.Edges) == 0 {
		norm.Edges = nil
	}
	raw, err := json.Marshal(norm)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// WorkflowGraphFingerprint returns a deterministic SHA-256 fingerprint of g's
// persisted definition (ignoring transient BuiltIn / FromProject flags) so UI
// editors can detect external changes without false positives.
func WorkflowGraphFingerprint(g WorkflowGraph) string {
	norm := g.Clone()
	norm.BuiltIn = false
	norm.FromProject = false
	if len(norm.Nodes) == 0 {
		norm.Nodes = nil
	}
	if len(norm.Edges) == 0 {
		norm.Edges = nil
	}
	raw, err := json.Marshal(norm)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Workflows persists the user's custom visual workflows in a private JSON file.
// Reads and writes automatically hot-reload external edits to workflows.json.
type Workflows struct {
	path string

	mu                    sync.Mutex
	list                  []WorkflowGraph
	broken                bool
	legacyTemplatesDigest string
	fileExists            bool
	modTime               time.Time
	size                  int64
	contentHash           [32]byte
}

type workflowFile struct {
	Version               int             `json:"version"`
	Workflows             []WorkflowGraph `json:"workflows"`
	LegacyTemplatesDigest string          `json:"legacyTemplatesDigest,omitempty"`
}

// OpenWorkflows loads saved workflow graphs from path; a missing file starts empty.
func OpenWorkflows(path string) (*Workflows, error) {
	w := &Workflows{path: path}
	if err := w.reloadLocked(true); err != nil {
		w.broken = true
		return w, err
	}
	return w, nil
}

// Reload forces a fresh read of workflows.json from disk.
func (w *Workflows) Reload() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reloadLocked(true)
}

func (w *Workflows) reloadLocked(force bool) error {
	if w.path == "" {
		return nil
	}
	fi, err := os.Stat(w.path)
	if errors.Is(err, fs.ErrNotExist) {
		w.list = nil
		w.legacyTemplatesDigest = ""
		w.broken = false
		w.fileExists = false
		w.modTime = time.Time{}
		w.size = 0
		w.contentHash = [32]byte{}
		return nil
	}
	if err != nil {
		return fmt.Errorf("config: read %s: %w", w.path, err)
	}
	if !force && w.fileExists && !w.broken && fi.ModTime().Equal(w.modTime) && fi.Size() == w.size {
		return nil
	}
	data, err := os.ReadFile(w.path)
	if errors.Is(err, fs.ErrNotExist) {
		w.list = nil
		w.legacyTemplatesDigest = ""
		w.broken = false
		w.fileExists = false
		w.modTime = time.Time{}
		w.size = 0
		w.contentHash = [32]byte{}
		return nil
	}
	if err != nil {
		return fmt.Errorf("config: read %s: %w", w.path, err)
	}
	sum := sha256.Sum256(data)
	if !force && w.fileExists && !w.broken && sum == w.contentHash {
		w.modTime = fi.ModTime()
		w.size = fi.Size()
		return nil
	}
	var f workflowFile
	if err := json.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("config: %s is unreadable: %w", w.path, err)
	}
	loaded := make([]WorkflowGraph, 0, len(f.Workflows))
	for _, g := range f.Workflows {
		if validWorkflowGraph(g) && len(loaded) < maxWorkflowGraphs {
			if g.ID == "" {
				g.ID = newWorkflowID()
			}
			g.BuiltIn = false
			loaded = append(loaded, g.Clone())
		}
	}
	w.list = loaded
	w.legacyTemplatesDigest = f.LegacyTemplatesDigest
	w.fileExists = true
	w.modTime = fi.ModTime()
	w.size = fi.Size()
	w.contentHash = sum
	w.broken = false
	return nil
}

// List returns clones of all saved custom workflows, transparently hot-reloading
// workflows.json when modified externally on disk.
func (w *Workflows) List() []WorkflowGraph {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.reloadLocked(false)
	out := make([]WorkflowGraph, len(w.list))
	for i, g := range w.list {
		out[i] = g.Clone()
	}
	return out
}

// Save creates or updates a custom workflow graph on disk after reloading the
// latest workflows.json so external edits to other workflows are preserved.
func (w *Workflows) Save(g WorkflowGraph) (WorkflowGraph, error) {
	return w.SaveChecked(g, "")
}

// SaveChecked behaves like Save, and when expectedDiskFingerprint is non-empty
// refuses to overwrite an existing workflow whose on-disk definition changed
// since the caller loaded it (returning ErrWorkflowConflict).
func (w *Workflows) SaveChecked(g WorkflowGraph, expectedDiskFingerprint string) (WorkflowGraph, error) {
	g = g.Clone()
	g.Name = strings.TrimSpace(g.Name)
	g.Description = strings.TrimSpace(g.Description)
	g.BuiltIn = false
	if !validWorkflowGraph(g) {
		return WorkflowGraph{}, ErrBadWorkflow
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.reloadLocked(true); err != nil {
		return WorkflowGraph{}, ErrWorkflowsUnreadable
	}
	if w.broken {
		return WorkflowGraph{}, ErrWorkflowsUnreadable
	}
	if g.FromProject || g.ID == "" || strings.HasPrefix(g.ID, "builtin:") {
		g.ID = newWorkflowID()
	} else if expectedDiskFingerprint != "" {
		if idx := slices.IndexFunc(w.list, func(item WorkflowGraph) bool { return item.ID == g.ID }); idx >= 0 {
			if WorkflowGraphFingerprint(w.list[idx]) != expectedDiskFingerprint {
				return WorkflowGraph{}, ErrWorkflowConflict
			}
		}
	}
	g.FromProject = false
	next := slices.Clone(w.list)
	idx := slices.IndexFunc(next, func(item WorkflowGraph) bool { return item.ID == g.ID })
	if idx >= 0 {
		next[idx] = g
	} else {
		if len(next) >= maxWorkflowGraphs {
			return WorkflowGraph{}, ErrBadWorkflow
		}
		next = append(next, g)
	}
	if err := w.saveLocked(next, w.legacyTemplatesDigest); err != nil {
		return WorkflowGraph{}, err
	}
	return g.Clone(), nil
}

// Delete removes the saved workflow with id after reloading the latest file on disk.
func (w *Workflows) Delete(id string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.reloadLocked(true); err != nil {
		return ErrWorkflowsUnreadable
	}
	if w.broken {
		return ErrWorkflowsUnreadable
	}
	idx := slices.IndexFunc(w.list, func(g WorkflowGraph) bool { return g.ID == id })
	if idx < 0 {
		return nil
	}
	next := append(slices.Clone(w.list[:idx]), w.list[idx+1:]...)
	return w.saveLocked(next, w.legacyTemplatesDigest)
}

func (w *Workflows) saveLocked(next []WorkflowGraph, legacyDigest string) error {
	f := workflowFile{Version: workflowsVersion, Workflows: next, LegacyTemplatesDigest: legacyDigest}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	raw := append(data, '\n')
	if err := store.WriteFileAtomic(w.path, raw); err != nil {
		return fmt.Errorf("config: save %s: %w", w.path, err)
	}
	w.list = next
	w.legacyTemplatesDigest = legacyDigest
	w.fileExists = true
	w.broken = false
	w.contentHash = sha256.Sum256(raw)
	if fi, err := os.Stat(w.path); err == nil {
		w.modTime = fi.ModTime()
		w.size = fi.Size()
	}
	return nil
}

func validWorkflowGraph(g WorkflowGraph) bool {
	if strings.TrimSpace(g.Name) == "" || len(g.Nodes) == 0 || len(g.Nodes) > maxWorkflowNodes {
		return false
	}
	seen := map[string]bool{}
	for _, n := range g.Nodes {
		if n.ID == "" || seen[n.ID] {
			return false
		}
		switch n.Kind {
		case NodeInput, NodeAgent, NodeShell, NodeGate:
		default:
			return false
		}
		seen[n.ID] = true
	}
	for _, e := range g.Edges {
		if e.From == "" || e.To == "" || e.From == e.To || !seen[e.From] || !seen[e.To] {
			return false
		}
		switch e.Condition {
		case EdgeAlways, EdgeOnSuccess, EdgeOnFailure:
		default:
			return false
		}
		if e.MaxIterations < 0 || e.MaxIterations > MaxLoopIterations {
			return false
		}
	}
	return !WorkflowHasCycle(g)
}

// WorkflowHasCycle reports whether g's non-loop forward edges contain a
// directed cycle. Explicit bounded Loop edges are allowed as feedback arcs.
func WorkflowHasCycle(g WorkflowGraph) bool {
	inDeg := make(map[string]int, len(g.Nodes))
	adj := make(map[string][]string, len(g.Nodes))
	for _, n := range g.Nodes {
		inDeg[n.ID] = 0
	}
	for _, e := range g.Edges {
		if e.Loop {
			continue
		}
		if _, ok1 := inDeg[e.From]; !ok1 {
			continue
		}
		if _, ok2 := inDeg[e.To]; !ok2 {
			continue
		}
		adj[e.From] = append(adj[e.From], e.To)
		inDeg[e.To]++
	}
	var queue []string
	for _, n := range g.Nodes {
		if inDeg[n.ID] == 0 {
			queue = append(queue, n.ID)
		}
	}
	visited := 0
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		visited++
		for _, nxt := range adj[cur] {
			inDeg[nxt]--
			if inDeg[nxt] == 0 {
				queue = append(queue, nxt)
			}
		}
	}
	return visited != len(g.Nodes)
}

// AutoLayoutWorkflow arranges nodes cleanly in left-to-right topological columns.
func AutoLayoutWorkflow(g *WorkflowGraph) {
	if len(g.Nodes) == 0 {
		return
	}
	rank := make(map[string]int, len(g.Nodes))
	// Longest-path layering across forward DAG edges (ignoring loop back-edges).
	for range len(g.Nodes) {
		changed := false
		for _, e := range g.Edges {
			if e.Loop {
				continue
			}
			if rank[e.To] <= rank[e.From] {
				rank[e.To] = rank[e.From] + 1
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	cols := map[int][]int{}
	maxCol := 0
	for i, n := range g.Nodes {
		c := rank[n.ID]
		if n.Kind == NodeInput {
			c = 0
		}
		cols[c] = append(cols[c], i)
		if c > maxCol {
			maxCol = c
		}
	}
	const (
		startX = float32(44)
		startY = float32(48)
		colGap = float32(280)
		rowGap = float32(156)
	)
	maxRows := 1
	for _, idxs := range cols {
		if len(idxs) > maxRows {
			maxRows = len(idxs)
		}
	}
	totalH := float32(maxRows) * rowGap
	for c := 0; c <= maxCol; c++ {
		idxs := cols[c]
		if len(idxs) == 0 {
			continue
		}
		colH := float32(len(idxs)) * rowGap
		offsetY := startY + (totalH-colH)/2
		for r, idx := range idxs {
			g.Nodes[idx].X = startX + float32(c)*colGap
			g.Nodes[idx].Y = offsetY + float32(r)*rowGap
		}
	}
}

// BuiltInWorkflowGraphs returns practical starter templates tailored to the
// available providers (e.g. Claude, Codex, Antigravity).
func BuiltInWorkflowGraphs(providers []string) []WorkflowGraph {
	if len(providers) == 0 {
		providers = []string{"claude", "codex"}
	}
	pAt := func(i int) string { return providers[i%len(providers)] }
	displayName := func(p string) string {
		switch p {
		case "claude":
			return "Claude"
		case "codex":
			return "Codex"
		case "antigravity":
			return "Antigravity"
		default:
			return p
		}
	}

	// 1. Multi-Agent Roundtable -> Synthesis -> Human Gate -> Execute.
	rt := WorkflowGraph{
		ID:          "builtin:roundtable",
		Name:        "多引擎方案圆桌讨论 → 人工确认 → 落地",
		Description: "多引擎只读阅读代码库并独立提案 → 交叉评审汇总定案 → 人工审核把关 → 落地实现",
		BuiltIn:     true,
		Nodes: []WorkflowNode{
			{ID: "start", Kind: NodeInput, Title: "任务与议题"},
		},
	}
	for i, p := range providers {
		nid := fmt.Sprintf("propose-%d", i+1)
		rt.Nodes = append(rt.Nodes, WorkflowNode{
			ID:         nid,
			Kind:       NodeAgent,
			Title:      displayName(p) + " 独立提案",
			Provider:   p,
			Permission: "plan",
			Prompt:     "请以只读方案模式阅读相关代码（严禁修改任何文件），针对以下议题提出清晰、可落地的技术方案，说明核心架构、涉及文件、边界风险与权衡取舍：\n\n{{task}}",
		})
		rt.Edges = append(rt.Edges, WorkflowEdge{ID: "e-in-" + nid, From: "start", To: nid})
		rt.Edges = append(rt.Edges, WorkflowEdge{ID: "e-" + nid + "-synth", From: nid, To: "synth"})
	}
	rt.Nodes = append(rt.Nodes,
		WorkflowNode{
			ID:         "synth",
			Kind:       NodeAgent,
			Title:      "交叉评审 & 汇总定案",
			Provider:   pAt(0),
			Permission: "plan",
			Prompt:     "你是本场技术方案圆桌评审主持人（严禁修改文件）。以下是多个引擎针对同一议题的独立方案。\n\n原始议题：\n{{task}}\n\n各方提案：\n{{upstream}}\n\n请完成：\n1. 逐一指出各方案的亮点、盲点与潜在风险；\n2. 综合最优设计收敛出一份《最终共识技术方案》；\n3. 给出清晰的改动文件清单与实施验证步骤。",
		},
		WorkflowNode{
			ID:    "gate",
			Kind:  NodeGate,
			Title: "人工确认定案",
		},
		WorkflowNode{
			ID:         "exec",
			Kind:       NodeAgent,
			Title:      "按定案落地实现",
			Provider:   pAt(0),
			Permission: "edit",
			Prompt:     "请严格按照经人工确认的最终技术方案实施代码改动并完成测试验证。\n\n原始议题：\n{{task}}\n\n确认后的方案与补充意见：\n{{upstream}}",
		},
	)
	rt.Edges = append(rt.Edges,
		WorkflowEdge{ID: "e-synth-gate", From: "synth", To: "gate"},
		WorkflowEdge{ID: "e-gate-exec", From: "gate", To: "exec"},
	)
	AutoLayoutWorkflow(&rt)

	// 2. Two-round deep peer debate (Propose -> Cross-Critique -> Final Consensus).
	p1, p2 := pAt(0), pAt(1)
	debate := WorkflowGraph{
		ID:          "builtin:debate",
		Name:        "双轮多引擎深度互评辩论",
		Description: "两家引擎先独立提案，再互相审视对方方案挑刺回应，最后收敛输出终版方案",
		BuiltIn:     true,
		Nodes: []WorkflowNode{
			{ID: "start", Kind: NodeInput, Title: "讨论议题"},
			{
				ID: "r1-a", Kind: NodeAgent, Title: displayName(p1) + " 第1轮提案",
				Provider: p1, Permission: "plan",
				Prompt: "只读分析代码（禁止修改文件），提出针对以下问题的技术方案与权衡：\n\n{{task}}",
			},
			{
				ID: "r1-b", Kind: NodeAgent, Title: displayName(p2) + " 第1轮提案",
				Provider: p2, Permission: "plan",
				Prompt: "只读分析代码（禁止修改文件），提出针对以下问题的技术方案与权衡：\n\n{{task}}",
			},
			{
				ID: "r2-a", Kind: NodeAgent, Title: displayName(p1) + " 评审与修订",
				Provider: p1, Permission: "plan",
				Prompt: "【第2轮交叉评审，禁止修改文件】请审视对方提案中的风险、漏洞与亮点，并给出你的修订版方案：\n\n原始议题：\n{{task}}\n\n上游方案：\n{{upstream}}",
			},
			{
				ID: "r2-b", Kind: NodeAgent, Title: displayName(p2) + " 评审与修订",
				Provider: p2, Permission: "plan",
				Prompt: "【第2轮交叉评审，禁止修改文件】请审视对方提案中的风险、漏洞与亮点，并给出你的修订版方案：\n\n原始议题：\n{{task}}\n\n上游方案：\n{{upstream}}",
			},
			{
				ID: "final", Kind: NodeAgent, Title: "终审共识定案",
				Provider: pAt(len(providers) - 1), Permission: "plan",
				Prompt: "综合两轮深度辩论结果，裁决争议点并输出最终可直接执行的《架构与实施定案》（禁止修改文件）：\n\n原始议题：\n{{task}}\n\n两轮评审记录：\n{{upstream}}",
			},
		},
		Edges: []WorkflowEdge{
			{ID: "d1", From: "start", To: "r1-a"},
			{ID: "d2", From: "start", To: "r1-b"},
			{ID: "d3", From: "r1-a", To: "r2-a"},
			{ID: "d4", From: "r1-b", To: "r2-a"},
			{ID: "d5", From: "r1-a", To: "r2-b"},
			{ID: "d6", From: "r1-b", To: "r2-b"},
			{ID: "d7", From: "r2-a", To: "final"},
			{ID: "d8", From: "r2-b", To: "final"},
		},
	}
	AutoLayoutWorkflow(&debate)

	// 3. Implement -> Test -> Bounded Auto-Fix Loop -> Cross-Engine Code Review.
	devLoop := WorkflowGraph{
		ID:          "builtin:dev-loop",
		Name:        "编码 → 跑测 → 自动循环修复 → 跨引擎 Review",
		Description: "在独立 Worktree 中编码并跑测试；失败自动循环修复（最多 3 轮），通过后由另一引擎做严格 Code Review",
		Worktree:    true,
		BuiltIn:     true,
		Nodes: []WorkflowNode{
			{ID: "start", Kind: NodeInput, Title: "开发需求"},
			{
				ID: "impl", Kind: NodeAgent, Title: displayName(p1) + " 实现功能",
				Provider: p1, Permission: "edit",
				Prompt: "请完成以下开发任务，保持改动聚焦清晰：\n\n{{task}}",
			},
			{
				ID: "test", Kind: NodeShell, Title: "运行测试验证",
				Command: "go test ./...",
			},
			{
				ID: "fix", Kind: NodeAgent, Title: displayName(p1) + " 自动修复失败测试",
				Provider: p1, Permission: "edit",
				Prompt: "第 {{iteration}} 轮自动修复：测试命令返回退出码 {{exit_code}}。请结合报错日志精准修复代码与测试，确保全部通过：\n\n原始需求：\n{{task}}\n\n失败日志：\n{{upstream}}",
			},
			{
				ID: "review", Kind: NodeAgent, Title: displayName(p2) + " 跨引擎 Code Review",
				Provider: p2, Permission: "plan",
				Prompt: "测试已全部通过。请作为严格的代码评审者（严禁修改文件），检查当前仓库中围绕以下需求的全部改动，列出潜在 Bug、竞态、边界条件与改进建议：\n\n{{task}}\n\n上游输出：\n{{upstream}}",
			},
		},
		Edges: []WorkflowEdge{
			{ID: "l1", From: "start", To: "impl"},
			{ID: "l2", From: "impl", To: "test"},
			{ID: "l3", From: "test", To: "fix", Condition: EdgeOnFailure},
			{ID: "l4", From: "fix", To: "test", Loop: true, MaxIterations: 3},
			{ID: "l5", From: "test", To: "review", Condition: EdgeOnSuccess},
		},
	}
	AutoLayoutWorkflow(&devLoop)

	// 4. GitHub CI Failure Auto-Fix Closed Loop (Worktree + Bounded Retry).
	ciAutoFix := WorkflowGraph{
		ID:          "builtin:ci-autofix",
		Name:        "GitHub CI 失败自动修复闭环",
		Description: "隔离 Worktree 分析 CI 失败日志 → 修复代码 → 本地验证（失败最多循环 3 次）→ 汇总修复报告",
		Worktree:    true,
		BuiltIn:     true,
		Nodes: []WorkflowNode{
			{ID: "start", Kind: NodeInput, Title: "CI 失败日志与上下文"},
			{
				ID: "fix", Kind: NodeAgent, Title: displayName(p1) + " 定位并修复 CI",
				Provider: p1, Permission: "edit",
				Prompt: "请根据以下 GitHub Actions CI 失败日志（第 {{iteration}} 轮）定位根因并修复代码，保持改动最小且清晰：\n\n{{task}}\n\n最近一次验证反馈：\n{{upstream}}",
			},
			{
				ID: "verify", Kind: NodeShell, Title: "本地复现与验证",
				Command: "go test ./...",
			},
			{
				ID: "summary", Kind: NodeAgent, Title: displayName(p2) + " 生成修复总结",
				Provider: p2, Permission: "plan",
				Prompt: "本地验证已通过（严禁修改文件）。请整理本次 CI 修复的根因、修改文件列表和验证结果，供提交 Commit 或更新 PR 使用：\n\n原始 CI 问题：\n{{task}}\n\n修复与验证记录：\n{{upstream}}",
			},
		},
		Edges: []WorkflowEdge{
			{ID: "c1", From: "start", To: "fix"},
			{ID: "c2", From: "fix", To: "verify"},
			{ID: "c3", From: "verify", To: "fix", Condition: EdgeOnFailure, Loop: true, MaxIterations: 3},
			{ID: "c4", From: "verify", To: "summary", Condition: EdgeOnSuccess},
		},
	}
	AutoLayoutWorkflow(&ciAutoFix)

	// 5. Blank starter canvas.
	blank := WorkflowGraph{
		ID:          "builtin:blank",
		Name:        "空白工作流",
		Description: "从零自由拖拽与连线编排自己的多引擎工作流",
		BuiltIn:     true,
		Nodes: []WorkflowNode{
			{ID: "start", Kind: NodeInput, Title: "任务输入"},
			{
				ID: "step-1", Kind: NodeAgent, Title: displayName(p1) + " 节点",
				Provider: p1, Permission: "plan",
				Prompt: "{{task}}",
			},
		},
		Edges: []WorkflowEdge{
			{ID: "b1", From: "start", To: "step-1"},
		},
	}
	AutoLayoutWorkflow(&blank)

	return []WorkflowGraph{rt, debate, devLoop, ciAutoFix, blank}
}

func newWorkflowID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "wf-" + hex.EncodeToString(b[:])
}

// MigrateLegacyTemplates converts any user-defined prompt templates in the
// legacy templates.json into standard 2-node DAG workflows (Input -> Agent) in
// wf, then renames templatesPath to templates.json.migrated so it is backed up
// and never re-imported.
func MigrateLegacyTemplates(templatesPath string, wf *Workflows) (int, error) {
	if templatesPath == "" || wf == nil {
		return 0, nil
	}
	wf.mu.Lock()
	defer wf.mu.Unlock()
	data, err := os.ReadFile(templatesPath)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("config: read legacy templates %s: %w", templatesPath, err)
	}
	if wf.broken {
		return 0, ErrWorkflowsUnreadable
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return 0, nil
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	migrated := 0
	if digest != wf.legacyTemplatesDigest {
		var legacy struct {
			Templates []struct {
				Name string `json:"name"`
				Text string `json:"text"`
			} `json:"templates"`
		}
		if err := json.Unmarshal(data, &legacy); err != nil {
			return 0, fmt.Errorf("config: parse legacy templates %s: %w", templatesPath, err)
		}
		// Earlier versions wrote one graph at a time. If that import stopped
		// halfway, count each already converted template once, including twins.
		imported := make(map[[2]string]int)
		for _, g := range wf.list {
			if g.Description == migratedTemplateDescription && len(g.Nodes) == 2 && g.Nodes[1].Kind == NodeAgent {
				imported[[2]string{g.Name, g.Nodes[1].Prompt}]++
			}
		}
		next := slices.Clone(wf.list)
		for _, tm := range legacy.Templates {
			name, text := strings.TrimSpace(tm.Name), strings.TrimSpace(tm.Text)
			if name == "" || text == "" {
				continue
			}
			g := workflowFromLegacyTemplate(name, text)
			key := [2]string{name, g.Nodes[1].Prompt}
			if imported[key] > 0 {
				imported[key]--
				continue
			}
			next = append(next, g)
		}
		if len(next) > maxWorkflowGraphs {
			return 0, fmt.Errorf("config: migration exceeds the limit of %d workflows", maxWorkflowGraphs)
		}
		migrated = len(next) - len(wf.list)
		// Persist the source digest with the graphs. A failed archive can
		// retry after restart even if the user edits or deletes an import.
		if err := wf.saveLocked(next, digest); err != nil {
			return 0, err
		}
	}
	backup := templatesPath + ".migrated"
	if _, err := os.Lstat(backup); err == nil {
		return migrated, fmt.Errorf("config: archive legacy templates to %s: %w", backup, fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return migrated, fmt.Errorf("config: check legacy templates backup %s: %w", backup, err)
	}
	if err := os.Rename(templatesPath, backup); err != nil {
		return migrated, fmt.Errorf("config: archive legacy templates to %s: %w", backup, err)
	}
	return migrated, nil
}

const migratedTemplateDescription = "Migrated from legacy prompt template"

func workflowFromLegacyTemplate(name, text string) WorkflowGraph {
	prompt := strings.ReplaceAll(text, "{task}", "{{task}}")
	if prompt == text {
		prompt += "\n\n{{task}}"
	}
	g := WorkflowGraph{
		ID: newWorkflowID(), Name: name, Description: migratedTemplateDescription,
		Nodes: []WorkflowNode{
			{ID: "in", Kind: NodeInput, Title: "Task Input"},
			{ID: "step-1", Kind: NodeAgent, Title: name, Provider: "auto", Prompt: prompt},
		},
		Edges: []WorkflowEdge{{ID: "e1", From: "in", To: "step-1"}},
	}
	AutoLayoutWorkflow(&g)
	return g
}

// WorkflowCatalog lists the built-in, personal and project graphs available
// for a particular working directory. An ID appears only once in the catalog.
type WorkflowCatalog []WorkflowGraph

func (w *Workflows) Catalog(projectDir string, providers []agent.Provider) WorkflowCatalog {
	slugs := make([]string, len(providers))
	for i, p := range providers {
		slugs[i] = string(p)
	}
	var catalog WorkflowCatalog
	positions := make(map[string]int)
	for _, graphs := range [][]WorkflowGraph{BuiltInWorkflowGraphs(slugs), w.List(), LoadProjectWorkflows(projectDir)} {
		for _, g := range graphs {
			if g.ID == "" {
				continue
			}
			if i, ok := positions[g.ID]; ok {
				// Older personal copies can retain a project's ID. In that
				// project the repository's graph owns the existing picker row.
				if g.FromProject && !catalog[i].BuiltIn && !catalog[i].FromProject {
					catalog[i] = g
				}
				continue
			}
			positions[g.ID] = len(catalog)
			catalog = append(catalog, g)
		}
	}
	return catalog
}

// Find prefers exact IDs before built-in aliases and case-insensitive names.
func (catalog WorkflowCatalog) Find(ref string) (WorkflowGraph, bool) {
	ref = strings.TrimSpace(ref)
	if ref != "" {
		for _, g := range catalog {
			if g.ID == ref {
				return g, true
			}
		}
		for _, g := range catalog {
			if (g.BuiltIn && strings.TrimPrefix(g.ID, "builtin:") == ref) || strings.EqualFold(g.Name, ref) {
				return g, true
			}
		}
	}
	return WorkflowGraph{}, false
}

// LoadProjectWorkflows reads Git-tracked workflow definitions from
// <projectDir>/.agent-desk/workflows/*.json so teams can version and share
// canvas workflows directly inside their repository.
func LoadProjectWorkflows(projectDir string) []WorkflowGraph {
	projectDir = strings.TrimSpace(projectDir)
	if projectDir == "" {
		return nil
	}
	dir := filepath.Join(filepath.Clean(projectDir), ".agent-desk", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []WorkflowGraph
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			continue
		}
		if len(out) >= 40 {
			break
		}
		fi, err := entry.Info()
		if err != nil || fi.Size() == 0 || fi.Size() > 512*1024 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var g WorkflowGraph
		if err := json.Unmarshal(raw, &g); err != nil {
			continue
		}
		if !validWorkflowGraph(g) {
			continue
		}
		if strings.TrimSpace(g.ID) == "" {
			base := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
			g.ID = "proj:" + base
		}
		g.FromProject = true
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

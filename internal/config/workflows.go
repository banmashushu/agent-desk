package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"

	"agent-desk/internal/store"
)

const (
	NodeInput = "input"
	NodeAgent = "agent"
	NodeShell = "shell"
	NodeGate  = "gate"

	maxWorkflowGraphs = 60
	maxWorkflowNodes  = 40
	workflowsVersion  = 1
)

// WorkflowNode is one node on the 2D multi-agent workflow canvas.
type WorkflowNode struct {
	ID         string  `json:"id"`
	Kind       string  `json:"kind"` // "input", "agent", "shell", "gate"
	Title      string  `json:"title"`
	Provider   string  `json:"provider,omitempty"`   // "claude", "codex", "antigravity"
	Permission string  `json:"permission,omitempty"` // "plan", "ask", "edit", "auto"
	Prompt     string  `json:"prompt,omitempty"`     // supports {{task}} and {{upstream}}
	Command    string  `json:"command,omitempty"`    // for "shell" nodes
	X          float32 `json:"x"`
	Y          float32 `json:"y"`
}

// WorkflowEdge directs output from one node into a downstream node.
type WorkflowEdge struct {
	ID   string `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
}

// WorkflowGraph is a complete DAG workflow that can be visually edited, saved,
// and executed across Claude, Codex, Antigravity, Shell, and Human Gate nodes.
type WorkflowGraph struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	BuiltIn     bool           `json:"-"`
	Nodes       []WorkflowNode `json:"nodes"`
	Edges       []WorkflowEdge `json:"edges"`
}

// Clone returns a deep copy of g safe for independent editing.
func (g WorkflowGraph) Clone() WorkflowGraph {
	out := g
	out.Nodes = slices.Clone(g.Nodes)
	out.Edges = slices.Clone(g.Edges)
	return out
}

var (
	// ErrBadWorkflow is returned for an invalid or cyclic workflow graph.
	ErrBadWorkflow = errors.New("config: workflow needs a name, valid nodes, and no cycles")
	// ErrWorkflowsUnreadable is returned when workflows.json was unreadable at startup.
	ErrWorkflowsUnreadable = errors.New("config: the workflows file could not be read")
)

// Workflows persists the user's custom visual workflows in a private JSON file.
type Workflows struct {
	path string

	mu     sync.Mutex
	list   []WorkflowGraph
	broken bool
}

// OpenWorkflows loads saved workflow graphs from path; a missing file starts empty.
func OpenWorkflows(path string) (*Workflows, error) {
	w := &Workflows{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return w, nil
	}
	if err != nil {
		w.broken = true
		return w, fmt.Errorf("config: read %s: %w", path, err)
	}
	var f struct {
		Workflows []WorkflowGraph `json:"workflows"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		w.broken = true
		return w, fmt.Errorf("config: %s is unreadable: %w", path, err)
	}
	for _, g := range f.Workflows {
		if validWorkflowGraph(g) && len(w.list) < maxWorkflowGraphs {
			if g.ID == "" {
				g.ID = newWorkflowID()
			}
			g.BuiltIn = false
			w.list = append(w.list, g.Clone())
		}
	}
	return w, nil
}

// List returns clones of all saved custom workflows.
func (w *Workflows) List() []WorkflowGraph {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]WorkflowGraph, len(w.list))
	for i, g := range w.list {
		out[i] = g.Clone()
	}
	return out
}

// Save creates or updates a custom workflow graph on disk.
func (w *Workflows) Save(g WorkflowGraph) (WorkflowGraph, error) {
	g = g.Clone()
	g.Name = strings.TrimSpace(g.Name)
	g.Description = strings.TrimSpace(g.Description)
	g.BuiltIn = false
	if !validWorkflowGraph(g) {
		return WorkflowGraph{}, ErrBadWorkflow
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.broken {
		return WorkflowGraph{}, ErrWorkflowsUnreadable
	}
	if g.ID == "" || strings.HasPrefix(g.ID, "builtin:") {
		g.ID = newWorkflowID()
	}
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
	if err := w.saveLocked(next); err != nil {
		return WorkflowGraph{}, err
	}
	return g.Clone(), nil
}

// Delete removes the saved workflow with id.
func (w *Workflows) Delete(id string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.broken {
		return ErrWorkflowsUnreadable
	}
	idx := slices.IndexFunc(w.list, func(g WorkflowGraph) bool { return g.ID == id })
	if idx < 0 {
		return nil
	}
	next := append(slices.Clone(w.list[:idx]), w.list[idx+1:]...)
	return w.saveLocked(next)
}

func (w *Workflows) saveLocked(next []WorkflowGraph) error {
	f := struct {
		Version   int             `json:"version"`
		Workflows []WorkflowGraph `json:"workflows"`
	}{Version: workflowsVersion, Workflows: next}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := store.WriteFileAtomic(w.path, append(data, '\n')); err != nil {
		return fmt.Errorf("config: save %s: %w", w.path, err)
	}
	w.list = next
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
	}
	return !WorkflowHasCycle(g)
}

// WorkflowHasCycle reports whether g contains a directed cycle.
func WorkflowHasCycle(g WorkflowGraph) bool {
	inDeg := make(map[string]int, len(g.Nodes))
	adj := make(map[string][]string, len(g.Nodes))
	for _, n := range g.Nodes {
		inDeg[n.ID] = 0
	}
	for _, e := range g.Edges {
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
	// Longest-path layering across DAG edges.
	for range len(g.Nodes) {
		changed := false
		for _, e := range g.Edges {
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
			Prompt: "请以只读方案模式阅读相关代码（严禁修改任何文件），针对以下议题提出清晰、可落地的技术方案，说明核心架构、涉及文件、边界风险与权衡取舍：\n\n{{task}}",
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
			Prompt: "你是本场技术方案圆桌评审主持人（严禁修改文件）。以下是多个引擎针对同一议题的独立方案。\n\n原始议题：\n{{task}}\n\n各方提案：\n{{upstream}}\n\n请完成：\n1. 逐一指出各方案的亮点、盲点与潜在风险；\n2. 综合最优设计收敛出一份《最终共识技术方案》；\n3. 给出清晰的改动文件清单与实施验证步骤。",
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
			Prompt: "请严格按照经人工确认的最终技术方案实施代码改动并完成测试验证。\n\n原始议题：\n{{task}}\n\n确认后的方案与补充意见：\n{{upstream}}",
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

	// 3. Implement -> Cross-Engine Code Review -> Shell Test -> Auto-Fix.
	devLoop := WorkflowGraph{
		ID:          "builtin:dev-loop",
		Name:        "编码 → 跨引擎 Review → 跑测 → 自动修复",
		Description: "一个引擎写代码，另一个引擎做严格 Code Review，Shell 跑测试，最后自动收敛修复",
		BuiltIn:     true,
		Nodes: []WorkflowNode{
			{ID: "start", Kind: NodeInput, Title: "开发需求"},
			{
				ID: "impl", Kind: NodeAgent, Title: displayName(p1) + " 实现功能",
				Provider: p1, Permission: "edit",
				Prompt: "请完成以下开发任务，保持改动聚焦清晰：\n\n{{task}}",
			},
			{
				ID: "review", Kind: NodeAgent, Title: displayName(p2) + " Code Review",
				Provider: p2, Permission: "plan",
				Prompt: "请作为严格的代码评审者（严禁修改文件），检查当前仓库中围绕以下需求的全部改动，列出 Bug、竞态、边界条件和可维护性问题：\n\n{{task}}\n\n实现说明：\n{{upstream}}",
			},
			{
				ID: "test", Kind: NodeShell, Title: "运行测试",
				Command: "go test ./...",
			},
			{
				ID: "fix", Kind: NodeAgent, Title: displayName(p1) + " 修复评审与测试问题",
				Provider: p1, Permission: "edit",
				Prompt: "请结合下游 Code Review 意见与测试结果，逐一修复所有问题并确保构建测试全绿：\n\n{{upstream}}",
			},
		},
		Edges: []WorkflowEdge{
			{ID: "l1", From: "start", To: "impl"},
			{ID: "l2", From: "impl", To: "review"},
			{ID: "l3", From: "impl", To: "test"},
			{ID: "l4", From: "review", To: "fix"},
			{ID: "l5", From: "test", To: "fix"},
		},
	}
	AutoLayoutWorkflow(&devLoop)

	// 4. Blank starter canvas.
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

	return []WorkflowGraph{rt, debate, devLoop, blank}
}

func newWorkflowID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "wf-" + hex.EncodeToString(b[:])
}

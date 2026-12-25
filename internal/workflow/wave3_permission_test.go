package workflow

import (
	"context"
	"strings"
	"sync"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
)

type recordingAgentRunner struct {
	mu      sync.Mutex
	created []app.NewSessionRequest
	snaps   map[string]agent.Snapshot
	subs    map[int]func()
	nextSub int
}

func newRecordingAgentRunner() *recordingAgentRunner {
	return &recordingAgentRunner{
		snaps: map[string]agent.Snapshot{},
		subs:  map[int]func(){},
	}
}

func (r *recordingAgentRunner) Providers() []agent.Provider {
	return []agent.Provider{agent.Claude}
}

func (r *recordingAgentRunner) NewSession(req app.NewSessionRequest) (string, error) {
	r.mu.Lock()
	r.created = append(r.created, req)
	id := "sess-" + req.WorkflowNodeID
	r.snaps[id] = agent.Snapshot{
		ID:         id,
		Provider:   req.Provider,
		Cwd:        req.Cwd,
		Permission: req.Permission,
		Status:     agent.StatusIdle,
	}
	r.mu.Unlock()
	return id, nil
}

func (r *recordingAgentRunner) Rename(string, string) error { return nil }
func (r *recordingAgentRunner) Interrupt(string) error      { return nil }

func (r *recordingAgentRunner) Send(sessionID, text string) error {
	r.mu.Lock()
	s := r.snaps[sessionID]
	s.Status = agent.StatusDone
	s.Items = append(s.Items, agent.Item{ID: "reply", Kind: agent.ItemAgent, Text: "ok: " + text})
	r.snaps[sessionID] = s
	subs := make([]func(), 0, len(r.subs))
	for _, fn := range r.subs {
		subs = append(subs, fn)
	}
	r.mu.Unlock()
	for _, fn := range subs {
		fn()
	}
	return nil
}

func (r *recordingAgentRunner) Sessions() []agent.Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]agent.Snapshot, 0, len(r.snaps))
	for _, s := range r.snaps {
		out = append(out, s)
	}
	return out
}

func (r *recordingAgentRunner) Subscribe(fn func()) func() {
	r.mu.Lock()
	r.nextSub++
	id := r.nextSub
	r.subs[id] = fn
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		delete(r.subs, id)
		r.mu.Unlock()
	}
}

func TestClampPermission(t *testing.T) {
	cases := []struct {
		req     agent.Permission
		ceiling agent.Permission
		want    agent.Permission
	}{
		{agent.PermissionAuto, "", agent.PermissionAuto},
		{agent.PermissionAuto, agent.PermissionAuto, agent.PermissionAuto},
		{agent.PermissionAuto, agent.PermissionEdit, agent.PermissionEdit},
		{agent.PermissionAuto, agent.PermissionAsk, agent.PermissionAsk},
		{agent.PermissionAuto, agent.PermissionPlan, agent.PermissionPlan},
		{agent.PermissionEdit, agent.PermissionAsk, agent.PermissionAsk},
		{agent.PermissionAsk, agent.PermissionEdit, agent.PermissionAsk},
		{agent.PermissionPlan, agent.PermissionEdit, agent.PermissionPlan},
		{"", agent.PermissionEdit, agent.PermissionEdit},
		{agent.Permission("bogus"), agent.PermissionEdit, agent.PermissionPlan},
		{agent.PermissionEdit, agent.Permission("bogus"), agent.PermissionPlan},
	}
	for _, tc := range cases {
		if got := clampPermission(tc.req, tc.ceiling); got != tc.want {
			t.Errorf("clampPermission(%q, %q) = %q, want %q", tc.req, tc.ceiling, got, tc.want)
		}
	}
}

func TestRunRequestPermissionCeilingClampsAgentNodes(t *testing.T) {
	runner := newRecordingAgentRunner()
	eng := NewEngine(EngineOptions{Agents: runner})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "g-clamp",
		Name: "Clamp Test",
		Nodes: []config.WorkflowNode{
			{ID: "n-auto", Kind: config.NodeAgent, Title: "Auto", Provider: "claude", Permission: "auto", Prompt: "a"},
			{ID: "n-plan", Kind: config.NodeAgent, Title: "Plan", Provider: "claude", Permission: "plan", Prompt: "b"},
		},
		Edges: []config.WorkflowEdge{{ID: "e1", From: "n-auto", To: "n-plan"}},
	}

	rec, err := eng.Start(context.Background(), RunRequest{
		Graph:             graph,
		Task:              "test",
		Cwd:               t.TempDir(),
		PermissionCeiling: agent.PermissionEdit,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	final, err := eng.Wait(context.Background(), rec.ID)
	if err != nil || final.Status != RunDone {
		t.Fatalf("Wait = (%+v, %v)", final, err)
	}

	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.created) != 2 {
		t.Fatalf("created %d sessions, want 2", len(runner.created))
	}
	gotByNode := map[string]agent.Permission{}
	for _, c := range runner.created {
		gotByNode[c.WorkflowNodeID] = c.Permission
	}
	if gotByNode["n-auto"] != agent.PermissionEdit {
		t.Fatalf("n-auto permission = %q, want %q (clamped to ceiling)", gotByNode["n-auto"], agent.PermissionEdit)
	}
	if gotByNode["n-plan"] != agent.PermissionPlan {
		t.Fatalf("n-plan permission = %q, want %q (stricter than ceiling kept)", gotByNode["n-plan"], agent.PermissionPlan)
	}
}

func TestDisallowShellRejectsShellNodesOnStartAndRerun(t *testing.T) {
	var shellRan bool
	eng := NewEngine(EngineOptions{
		Shell: func(_ context.Context, _, _ string, _ []string, _ func(string)) int {
			shellRan = true
			return 0
		},
	})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "g-shell",
		Name: "Shell Test",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Input"},
			{ID: "sh", Kind: config.NodeShell, Title: "Run", Command: "echo pwned"},
		},
		Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "sh"}},
	}

	_, err := eng.Start(context.Background(), RunRequest{
		Graph:             graph,
		Task:              "test",
		Cwd:               t.TempDir(),
		PermissionCeiling: agent.PermissionEdit,
		DisallowShell:     true,
	})
	if err == nil || !strings.Contains(err.Error(), "shell node") {
		t.Fatalf("expected shell node rejection error, got %v", err)
	}
	if shellRan {
		t.Fatal("shell command executed despite DisallowShell=true")
	}

	// Starting with DisallowShell=false succeeds, then RerunFromNode with DisallowShell=true must reject.
	rec, err := eng.Start(context.Background(), RunRequest{
		Graph:         graph,
		Task:          "test",
		Cwd:           t.TempDir(),
		DisallowShell: false,
	})
	if err != nil {
		t.Fatalf("Start with DisallowShell=false: %v", err)
	}
	if _, err := eng.Wait(context.Background(), rec.ID); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if _, err := eng.RerunFromNode(context.Background(), RerunRequest{
		RunID:         rec.ID,
		FromNodeID:    "sh",
		DisallowShell: true,
	}); err == nil || !strings.Contains(err.Error(), "shell node") {
		t.Fatalf("expected RerunFromNode to reject shell node when DisallowShell=true, got %v", err)
	}
}

func TestWorkflowNodeOrthogonalPlanModeOnlyOnSupportingProviders(t *testing.T) {
	runner := newRecordingAgentRunner()
	eng := NewEngine(EngineOptions{
		Agents: runner,
		DefaultPermission: func(p agent.Provider) agent.Permission {
			return agent.PermissionAuto
		},
		ProfileLookup: func(id string) (config.AgentProfile, bool) {
			if id == "profile:analyst" {
				return config.AgentProfile{ID: "profile:analyst", Permission: agent.PermissionPlan}, true
			}
			return config.AgentProfile{}, false
		},
	})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "g-planmode",
		Name: "Orthogonal PlanMode Test",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Input"},
			{ID: "n-codex", Kind: config.NodeAgent, Title: "Codex ReadOnly", Provider: "codex", BlockID: "analyze.root-cause", Profile: "profile:analyst", PlanMode: true, Prompt: "inspect"},
			{ID: "n-claude", Kind: config.NodeAgent, Title: "Claude ReadOnly", Provider: "claude", BlockID: "analyze.root-cause", Profile: "profile:analyst", PlanMode: true, Prompt: "inspect"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "n-codex"},
			{ID: "e2", From: "n-codex", To: "n-claude"},
		},
	}

	rec, err := eng.Start(context.Background(), RunRequest{
		Graph: graph,
		Task:  "inspect repo",
		Cwd:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	final, err := eng.Wait(context.Background(), rec.ID)
	if err != nil || final.Status != RunDone {
		t.Fatalf("Wait = (%+v, %v)", final, err)
	}

	runner.mu.Lock()
	defer runner.mu.Unlock()
	byNode := map[string]app.NewSessionRequest{}
	for _, c := range runner.created {
		byNode[c.WorkflowNodeID] = c
	}
	if req := byNode["n-codex"]; req.Permission != agent.PermissionAuto || !req.PlanMode {
		t.Fatalf("codex block node = (perm=%q, planMode=%v), want (auto from Settings, true)", req.Permission, req.PlanMode)
	}
	if req := byNode["n-claude"]; req.Permission != agent.PermissionAuto || req.PlanMode {
		t.Fatalf("claude block node = (perm=%q, planMode=%v), want (auto from Settings, false)", req.Permission, req.PlanMode)
	}
}

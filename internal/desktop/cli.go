package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/buildinfo"
	"agent-desk/internal/config"
	"agent-desk/internal/discovery"
	"agent-desk/internal/logx"
	"agent-desk/internal/workflow"
)

// RunCLI checks whether args invoke a headless CLI subcommand (`run`, `rerun`,
// `runs`, `ci-fix`, `agents`, `workflows`, `version`, `help`). When handled is
// false, main should proceed with normal desktop GUI startup.
func RunCLI(args []string) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	cmd := strings.TrimSpace(args[0])
	switch cmd {
	case "run", "rerun", "runs", "ci-fix", "agents", "workflows", "daemon", "--daemon", "version", "-h", "--help", "help":
	default:
		// Ignore macOS Finder -psn_* flags, agentdesk:// deep links, etc.
		return 0, false
	}
	return runCLIWithIO(args, os.Stdout, os.Stderr), true
}

func runCLIWithIO(args []string, stdout, stderr io.Writer) int {
	switch args[0] {
	case "-h", "--help", "help":
		printCLIUsage(stdout)
		return 0
	case "version":
		fmt.Fprintf(stdout, "agent-desk %s\n", buildinfo.Current().Label())
		return 0
	case "agents":
		return runCLIAgents(args[1:], stdout, stderr)
	case "workflows":
		return runCLIWorkflows(args[1:], stdout, stderr)
	case "runs":
		return runCLIRuns(args[1:], stdout, stderr)
	case "run":
		return runCLIWorkflow(args[1:], stdout, stderr)
	case "rerun":
		return runCLIRerun(args[1:], stdout, stderr)
	case "ci-fix":
		return runCLICIFix(args[1:], stdout, stderr)
	case "daemon":
		return runCLIDaemon(args[1:], stdout, stderr)
	case "--daemon":
		return runCLIDaemonStart(append([]string{"--foreground"}, args[1:]...), stdout, stderr)
	default:
		printCLIUsage(stderr)
		return 2
	}
}

func printCLIUsage(w io.Writer) {
	fmt.Fprintln(w, `Agent Desk — Headless Multi-Agent Workflow CLI

Usage:
  agent-desk run --workflow <id|file.json> --cwd <dir> --task <prompt> [--worktree] [--timeout 30m] [--json]
  agent-desk rerun --run-id <id> [--from <node-id>] [--note <guidance>] [--timeout 30m] [--json]
  agent-desk runs [--limit 20] [--json]
  agent-desk ci-fix --cwd <dir> [--branch <name>] [--run-id <id>] [--provider <slug>] [--verify <cmd>] [--max-loops 3] [--worktree] [--json]
  agent-desk daemon <start|status|stop> [--foreground] [--json]
  agent-desk --daemon
  agent-desk agents [--json]
  agent-desk workflows [--cwd <dir>] [--json]
  agent-desk version`)
}

func runCLIAgents(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agents", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	logger := slog.New(logx.NewHandler(io.Discard, slog.LevelInfo))
	env := agentEnv(logger)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var custom *config.CustomAgentsStore
	if dir, err := dataDir(); err == nil {
		custom = openCustomAgents(dir, logger)
	}
	discovered := discovery.Scan(ctx, discovery.Options{Env: env})
	if custom != nil {
		byID := map[agent.Provider]agent.ProviderInfo{}
		for _, a := range discovered {
			a.Enabled = !custom.IsDisabled(a.ID)
			byID[a.ID] = a
		}
		for _, ca := range custom.List() {
			byID[ca.ID] = agent.ProviderInfo{
				ID:       ca.ID,
				Name:     ca.Name,
				Protocol: ca.Protocol,
				Binary:   ca.Binary,
				Args:     ca.Args,
				Custom:   true,
				Enabled:  ca.Enabled && !custom.IsDisabled(ca.ID),
			}
		}
		discovered = discovered[:0]
		for _, a := range byID {
			discovered = append(discovered, a)
		}
	}

	var all []agent.ProviderInfo
	for _, bi := range []struct {
		id    agent.Provider
		name  string
		bin   string
		proto agent.Protocol
	}{
		{agent.Claude, "Claude", "claude", agent.ProtocolClaude},
		{agent.Codex, "Codex", "codex", agent.ProtocolCodex},
		{agent.Antigravity, "Antigravity", "agy", agent.ProtocolACP},
	} {
		if path, err := findTool(bi.bin, "", env, logger); err == nil {
			all = append(all, agent.ProviderInfo{
				ID: bi.id, Name: bi.name, Protocol: bi.proto, Binary: path, BuiltIn: true, Enabled: true,
			})
		}
	}
	all = append(all, discovered...)

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(all)
		return 0
	}
	for _, a := range all {
		status := "enabled"
		if !a.Enabled {
			status = "disabled"
		}
		fmt.Fprintf(stdout, "%-16s %-16s %-8s %-9s %s\n", a.ID, a.Name, a.Protocol, status, a.Binary)
	}
	return 0
}

func runCLIWorkflows(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("workflows", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "output JSON")
	cwd := fs.String("cwd", ".", "project directory to list workflows from")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	logger := slog.New(logx.NewHandler(io.Discard, slog.LevelInfo))
	var workflows *config.Workflows
	if dir, err := dataDir(); err == nil {
		workflows = openWorkflows(dir, logger)
	}
	list := workflows.Catalog(*cwd, []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity})
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(list)
		return 0
	}
	for _, g := range list {
		wt := ""
		if g.Worktree {
			wt = " [worktree]"
		}
		fmt.Fprintf(stdout, "%-20s %s (%d nodes, %d edges)%s\n", g.ID, g.Name, len(g.Nodes), len(g.Edges), wt)
	}
	return 0
}

func runCLIWorkflow(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	wfRef := fs.String("workflow", "", "workflow ID (e.g. builtin:dev-loop) or path to workflow JSON file")
	cwdFlag := fs.String("cwd", "", "workspace directory (defaults to current directory)")
	taskFlag := fs.String("task", "", "task prompt / input for the workflow")
	worktreeFlag := fs.Bool("worktree", false, "isolate the workflow run in a fresh git worktree")
	timeoutFlag := fs.Duration("timeout", 30*time.Minute, "maximum execution timeout")
	asJSON := fs.Bool("json", false, "output final RunRecord as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*wfRef) == "" {
		fmt.Fprintln(stderr, "error: --workflow is required")
		return 2
	}
	cwd := strings.TrimSpace(*cwdFlag)
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}

	eng, dir, cleanup, err := bootHeadlessEngine(stderr)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer cleanup()

	graph, err := loadWorkflowByRef(*wfRef, dir, cwd, eng.sessions.Providers())
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	ctx, stopSig := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	ctx, cancel := context.WithTimeout(ctx, *timeoutFlag)
	defer cancel()

	unsub := subscribeCLIProgress(eng.workflows, stderr, *asJSON)
	defer unsub()

	started, err := eng.workflows.Start(ctx, workflow.RunRequest{
		Graph:            graph,
		Task:             strings.TrimSpace(*taskFlag),
		Cwd:              cwd,
		Worktree:         *worktreeFlag || graph.Worktree,
		Trigger:          "cli",
		AutoApproveGates: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	final, err := eng.workflows.Wait(ctx, started.ID)
	if err != nil {
		eng.workflows.Stop(started.ID)
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return reportCLIRunResult(final, *asJSON, stdout, stderr)
}

func runCLIRuns(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("runs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	limitFlag := fs.Int("limit", 20, "maximum number of recent runs to list")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	logger := slog.New(logx.NewHandler(io.Discard, slog.LevelInfo))
	runs := []workflow.RunRecord{}
	if dir, err := dataDir(); err == nil {
		if st := openWorkflowRuns(dir, logger); st != nil {
			if listed := st.List(*limitFlag); len(listed) > 0 {
				runs = listed
			}
		}
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(runs)
		return 0
	}
	if len(runs) == 0 {
		fmt.Fprintln(stdout, "No workflow runs recorded.")
		return 0
	}
	for _, r := range runs {
		var nodes []string
		for _, n := range r.Graph.Nodes {
			st := workflow.NodeIdle
			if ns := r.Nodes[n.ID]; ns != nil {
				st = ns.Status
			}
			nodes = append(nodes, fmt.Sprintf("%s=%s", n.ID, st))
		}
		fmt.Fprintf(stdout, "%-18s %-12s %s — %s [%s]\n", r.ID, r.Status, r.WorkflowName, r.DisplayTitle(), strings.Join(nodes, ", "))
	}
	return 0
}

func runCLIRerun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("rerun", flag.ContinueOnError)
	fs.SetOutput(stderr)
	runIDFlag := fs.String("run-id", "", "existing workflow run ID to rerun in-place")
	fromFlag := fs.String("from", "", "stage/node ID to start re-running from (empty retries failed/incomplete stages)")
	noteFlag := fs.String("note", "", "optional extra guidance injected into the starting stage")
	timeoutFlag := fs.Duration("timeout", 30*time.Minute, "maximum execution timeout")
	asJSON := fs.Bool("json", false, "output final RunRecord as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	runID := strings.TrimSpace(*runIDFlag)
	if runID == "" {
		fmt.Fprintln(stderr, "error: --run-id is required")
		return 2
	}
	fromNode := strings.TrimSpace(*fromFlag)

	eng, _, cleanup, err := bootHeadlessEngine(stderr)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer cleanup()

	prev, ok := eng.workflows.Get(runID)
	if !ok {
		fmt.Fprintf(stderr, "error: workflow run %q not found\n", runID)
		return 1
	}
	if fromNode != "" {
		found := false
		var nodeIDs []string
		for _, n := range prev.Graph.Nodes {
			nodeIDs = append(nodeIDs, n.ID)
			if n.ID == fromNode {
				found = true
			}
		}
		if !found {
			fmt.Fprintf(stderr, "error: unknown node %q for run %s (available nodes: %s)\n", fromNode, runID, strings.Join(nodeIDs, ", "))
			return 2
		}
	}

	ctx, stopSig := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	ctx, cancel := context.WithTimeout(ctx, *timeoutFlag)
	defer cancel()

	unsub := subscribeCLIProgress(eng.workflows, stderr, *asJSON)
	defer unsub()

	restarted, err := eng.workflows.RerunFromNode(ctx, workflow.RerunRequest{
		RunID:            runID,
		FromNodeID:       fromNode,
		Note:             strings.TrimSpace(*noteFlag),
		AutoApproveGates: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	final, err := eng.workflows.Wait(ctx, restarted.ID)
	if err != nil {
		eng.workflows.Stop(restarted.ID)
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return reportCLIRunResult(final, *asJSON, stdout, stderr)
}

func runCLICIFix(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ci-fix", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cwdFlag := fs.String("cwd", "", "repository directory (defaults to current directory)")
	branchFlag := fs.String("branch", "", "branch to inspect for failed CI runs")
	runIDFlag := fs.Int64("run-id", 0, "specific GitHub Actions run ID (defaults to latest failed run)")
	providerFlag := fs.String("provider", "", "agent provider slug (e.g. claude, codex, zcode)")
	verifyFlag := fs.String("verify", "", "local verification command (auto-detected if omitted)")
	maxLoopsFlag := fs.Int("max-loops", config.DefaultLoopMaxIterations, "maximum fix-verify retry loops")
	worktreeFlag := fs.Bool("worktree", true, "run fix inside an isolated git worktree")
	timeoutFlag := fs.Duration("timeout", 30*time.Minute, "maximum execution timeout")
	asJSON := fs.Bool("json", false, "output final RunRecord as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cwd := strings.TrimSpace(*cwdFlag)
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}

	eng, _, cleanup, err := bootHeadlessEngine(stderr)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer cleanup()

	ctx, stopSig := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	ctx, cancel := context.WithTimeout(ctx, *timeoutFlag)
	defer cancel()

	unsub := subscribeCLIProgress(eng.workflows, stderr, *asJSON)
	defer unsub()

	started, ciRun, err := eng.triggerCIFix(ctx, CIFixRequest{
		Dir:           cwd,
		Branch:        strings.TrimSpace(*branchFlag),
		RunID:         *runIDFlag,
		Provider:      agent.Provider(strings.TrimSpace(*providerFlag)),
		VerifyCommand: strings.TrimSpace(*verifyFlag),
		MaxIterations: *maxLoopsFlag,
		Worktree:      *worktreeFlag,
		Trigger:       "cli:ci-fix",
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if !*asJSON {
		fmt.Fprintf(stderr, "CI Auto-Fix started for run #%d (%s on %s) -> workflow run %s\n",
			ciRun.DatabaseID, ciRun.WorkflowName, ciRun.HeadBranch, started.ID)
	}
	final, err := eng.workflows.Wait(ctx, started.ID)
	if err != nil {
		eng.workflows.Stop(started.ID)
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return reportCLIRunResult(final, *asJSON, stdout, stderr)
}

func bootHeadlessEngine(stderr io.Writer) (*engine, string, func(), error) {
	dir, err := dataDir()
	if err != nil {
		return nil, "", nil, err
	}
	logger := slog.New(logx.NewHandler(io.Discard, slog.LevelInfo))
	if os.Getenv("AGENT_DESK_DEBUG") == "1" {
		logger = slog.New(logx.NewHandler(stderr, slog.LevelDebug))
	}
	settings := openSettings(dir, logger)
	eng, err := newEngine(logger, settings)
	if err != nil {
		return nil, "", nil, err
	}
	eng.headless.Store(true)
	eng.setCustomAgents(openCustomAgents(dir, logger))
	// Synchronously discover third-party CLIs (e.g. zcode) before running.
	sctx, cancel := context.WithTimeout(eng.ctx, 10*time.Second)
	eng.syncDiscoveredAgents(sctx)
	cancel()
	if eng.codexPath != "" {
		go eng.startCodex()
	}
	if eng.agyPath != "" {
		go eng.startAntigravity()
	}
	return eng, dir, eng.shutdown, nil
}

func loadWorkflowByRef(ref, dir, cwd string, providers []agent.Provider) (config.WorkflowGraph, error) {
	ref = strings.TrimSpace(ref)
	if raw, err := os.ReadFile(ref); err == nil {
		var g config.WorkflowGraph
		if err := json.Unmarshal(raw, &g); err != nil {
			return config.WorkflowGraph{}, fmt.Errorf("parse workflow file %s: %w", ref, err)
		}
		if len(g.Nodes) == 0 {
			return config.WorkflowGraph{}, errors.New("workflow file has no nodes")
		}
		return g, nil
	}
	var workflows *config.Workflows
	if dir != "" {
		workflows = openWorkflows(dir, slog.New(logx.NewHandler(io.Discard, slog.LevelInfo)))
	}
	if g, ok := workflows.Catalog(cwd, providers).Find(ref); ok {
		return g, nil
	}
	return config.WorkflowGraph{}, fmt.Errorf("workflow %q not found", ref)
}

func subscribeCLIProgress(eng *workflow.Engine, w io.Writer, quiet bool) func() {
	if quiet || eng == nil {
		return func() {}
	}
	lastStatus := map[string]string{}
	return eng.Subscribe(func(rec workflow.RunRecord) {
		for _, n := range rec.Graph.Nodes {
			st := rec.Nodes[n.ID]
			if st == nil {
				continue
			}
			sig := fmt.Sprintf("%s#%d", st.Status, st.Attempts)
			if lastStatus[n.ID] != sig {
				lastStatus[n.ID] = sig
				fmt.Fprintf(w, "[%s] %s (%s, attempt %d)\n", rec.ID, n.Title, st.Status, st.Attempts)
			}
		}
	})
}

func reportCLIRunResult(final workflow.RunRecord, asJSON bool, stdout, stderr io.Writer) int {
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(final)
	} else {
		fmt.Fprintf(stdout, "Workflow %s (%s): %s\n", final.WorkflowName, final.ID, final.Status)
		if final.WorktreeDir != "" {
			fmt.Fprintf(stdout, "Worktree: %s (branch %s)\n", final.WorktreeDir, final.WorktreeRef)
		}
		if final.Error != "" {
			fmt.Fprintf(stderr, "Error: %s\n", final.Error)
		}
	}
	if final.Status != workflow.RunDone {
		return 1
	}
	return 0
}

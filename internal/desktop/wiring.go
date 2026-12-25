package desktop

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/antigravity"
	"agent-desk/internal/app"
	"agent-desk/internal/buildinfo"
	"agent-desk/internal/changes"
	"agent-desk/internal/chromeuse"
	"agent-desk/internal/claude"
	"agent-desk/internal/codex"
	"agent-desk/internal/computeruse"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	"agent-desk/internal/mcpserver"
	"agent-desk/internal/quota"
	"agent-desk/internal/remote"
	"agent-desk/internal/router"
	"agent-desk/internal/session"
	"agent-desk/internal/workflow"
)

const (
	appVersion       = buildinfo.DefaultVersion
	startTimeout     = 30 * time.Second
	shellTimeout     = 5 * time.Second
	shutdownTimeout  = 2500 * time.Millisecond
	quotaRefreshTick = 5 * time.Minute
	// maxCodexRestarts is how often a crashed app server is started again.
	maxCodexRestarts = 3
)

var (
	errCodexStarting       = errors.New("the Codex app server is not running")
	errAntigravityStarting = errors.New("the Antigravity ACP server is not running")
)

type lazyAntigravity struct {
	client atomic.Pointer[antigravity.Client]

	mu    sync.Mutex
	ready chan struct{}
	gone  chan struct{}
	once  sync.Once
}

func newLazyAntigravity() *lazyAntigravity {
	return &lazyAntigravity{ready: make(chan struct{}), gone: make(chan struct{})}
}

func (l *lazyAntigravity) set(c *antigravity.Client) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.client.Store(c)
	select {
	case <-l.ready:
		if c == nil {
			l.ready = make(chan struct{})
		}
	default:
		if c != nil {
			close(l.ready)
		}
	}
}

func (l *lazyAntigravity) giveUp() { l.once.Do(func() { close(l.gone) }) }

func (l *lazyAntigravity) Client(ctx context.Context) (*antigravity.Client, error) {
	for {
		if c := l.client.Load(); c != nil {
			return c, nil
		}
		l.mu.Lock()
		ready := l.ready
		l.mu.Unlock()
		select {
		case <-ready:
		case <-l.gone:
			return nil, errAntigravityStarting
		case <-ctx.Done():
			return nil, errAntigravityStarting
		}
	}
}

// lazyCodex is the Codex app server's client before, between and after its
// runs. Account calls fail at once while no server runs; sessions wait for
// one that is starting.
type lazyCodex struct {
	client atomic.Pointer[codex.Client]

	mu    sync.Mutex
	ready chan struct{} // closed while a client is set
	gone  chan struct{} // closed once no server will run again
	once  sync.Once
}

func newLazyCodex() *lazyCodex {
	return &lazyCodex{ready: make(chan struct{}), gone: make(chan struct{})}
}

// set makes c the client, or none when c is nil.
func (l *lazyCodex) set(c *codex.Client) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.client.Store(c)
	select {
	case <-l.ready:
		if c == nil {
			l.ready = make(chan struct{})
		}
	default:
		if c != nil {
			close(l.ready)
		}
	}
}

// giveUp tells waiting sessions that no server is coming.
func (l *lazyCodex) giveUp() { l.once.Do(func() { close(l.gone) }) }

// Client returns the running server's client, waiting while one starts.
func (l *lazyCodex) Client(ctx context.Context) (*codex.Client, error) {
	for {
		if c := l.client.Load(); c != nil {
			return c, nil
		}
		l.mu.Lock()
		ready := l.ready
		l.mu.Unlock()
		select {
		case <-ready:
		case <-l.gone:
			return nil, errCodexStarting
		case <-ctx.Done():
			return nil, errCodexStarting
		}
	}
}

func (l *lazyCodex) RateLimits(ctx context.Context) (codex.RateLimits, error) {
	c := l.client.Load()
	if c == nil {
		return codex.RateLimits{}, errCodexStarting
	}
	return c.RateLimits(ctx)
}

func (l *lazyCodex) ConsumeResetCredit(ctx context.Context, creditID, key string) (codex.Outcome, error) {
	c := l.client.Load()
	if c == nil {
		return "", errCodexStarting
	}
	return c.ConsumeResetCredit(ctx, creditID, key)
}

func (l *lazyCodex) Connectors(ctx context.Context) ([]agent.Connector, error) {
	c := l.client.Load()
	if c == nil {
		return nil, errCodexStarting
	}
	return c.Connectors(ctx)
}

// engine is what main starts and must stop.
type engine struct {
	logger    *slog.Logger
	env       []string
	codexPath string
	lazy      *lazyCodex
	agyPath   string
	lazyAgy   *lazyAntigravity
	quotas    *quota.Service
	sessions  *session.Manager
	agents    *orchestration
	desk      *app.Desk
	workflows *workflow.Engine
	workspace *workspaceControlPlane
	titler    *autoTitler
	todoSync  *todoSyncer
	remote    *remote.Bridge
	settings  *config.Store
	// tools are the programs found at start, which the settings page shows.
	tools      config.Tools
	worktrees  *gitx.Worktrees
	changesSrc *changes.Source
	chrome     *chromeuse.Manager
	computer  *computeruse.Manager
	onCompUse atomic.Pointer[func(computeruse.StatusUpdate)]
	// headless is true for CLI (`run`, `ci-fix`) and `--daemon` processes where
	// interactive desktop integrations like Claude in Chrome should stay off.
	headless atomic.Bool

	ctx    context.Context
	cancel context.CancelFunc

	mu            sync.Mutex
	server        *codex.Server
	codexStarting bool
	restarts      int
	agyServer     *antigravity.Server
	agyStarting   bool
	agyRestarts   int

	discoveryMu    sync.Mutex
	customAgents   *config.CustomAgentsStore
	discovered     []agent.ProviderInfo
	builtInDrivers map[agent.Provider]agent.Driver
	lazyACP        map[agent.Provider]*antigravity.LazyACPDriver
	activeSpec     map[agent.Provider]agentDriverKey
	scanAgents     func(context.Context) []agent.ProviderInfo
}

// newEngine sets up what the window needs without waiting on any agent:
// the Codex app server starts later, in start. The settings choose the
// programs it runs.
func newEngine(logger *slog.Logger, settings *config.Store) (*engine, error) {
	ctx, cancel := context.WithCancel(context.Background())
	e := &engine{logger: logger, env: agentEnv(logger), settings: settings, ctx: ctx, cancel: cancel}
	opts := quota.Options{Logger: logger}
	if l := openLedger(logger); l != nil {
		opts.Ledger = l
	}
	drivers := e.findAgents(settings.Get().Tools, &opts)
	if e.tools.Claude != "" {
		opts.Claude = quota.ClaudeCLI{Path: e.tools.Claude, Env: e.env}
	}
	if e.agyPath != "" {
		opts.Antigravity = quota.AntigravityCLI{Path: e.agyPath, Env: e.env}
	}
	e.quotas = quota.NewService(opts)
	sessions, err := openSessions(logger)
	if err != nil {
		cancel()
		return nil, err
	}
	if git, err := findTool("git", settings.Get().Tools.Git, e.env, logger); err == nil {
		e.tools.Git = git
	} else {
		logger.Warn("git not found; sessions cannot get their own worktrees", "error", err)
	}
	e.worktrees = findWorktrees(e.tools.Git, e.env)
	var saveCheckpoint func(ctx context.Context, dir, sessionID, turnID string) (string, error)
	if e.worktrees != nil {
		saveCheckpoint = e.worktrees.SaveCheckpoint
	}
	e.chrome = chromeuse.NewManager(func() config.BrowserUseSettings { return settings.Get().BrowserUse }, logger)
	e.computer = computeruse.NewManager(func() config.ComputerUseSettings { return settings.Get().ComputerUse }, logger, func(u computeruse.StatusUpdate) {
		if fn := e.onCompUse.Load(); fn != nil && *fn != nil {
			(*fn)(u)
		}
	})
	policy := func(sessionID string) mcpserver.SessionPolicy {
		cur := settings.Get()
		var planMode bool
		var planToolEnabled bool
		if e.sessions != nil {
			for _, snap := range e.sessions.Sessions() {
				if snap.ID == sessionID {
					planMode = snap.PlanMode
					planToolEnabled = snap.Provider == agent.Claude
					break
				}
			}
		}
		return mcpserver.SessionPolicy{
			PlanMode:           planMode,
			PlanToolEnabled:    planToolEnabled,
			BrowserEnabled:     cur.BrowserUse.Enabled,
			BrowserAllowEvalJS: cur.BrowserUse.AllowEvalJS,
			ComputerEnabled:    cur.ComputerUse.Enabled,
		}
	}
	e.workspace = newWorkspaceControlPlane(e)
	e.agents = startOrchestration(logger, e.workspace, e.chrome, e.computer, policy)
	e.sessions = session.NewManager(session.Options{
		Store: sessions, Drivers: drivers, Logger: logger,
		MCP:         e.agents.issue,
		OnTurnEnded: e.agents.turnEnded,
		// The finished turn's own snapshot, before a queued follow-up starts
		// the next turn: its pitfalls are captured from it, Turn 1 gets a
		// concise AI title, and the Chrome control/preview it held are let go.
		OnTurnFinished: func(snap agent.Snapshot) { e.boundary().finished(snap) },
		OnSend: func(id string) {
			e.computer.ClearEmergencyStop()
			e.chrome.ClearEmergencyStop()
			e.chrome.ClearSessionStop(id)
			e.agents.userSent(id)
		}, OnInterrupt: e.agents.interrupted, OnArchive: e.agents.archived, OnUnarchive: e.agents.unarchived,
		SaveCheckpoint:  saveCheckpoint,
		StartPermission: func(p agent.Provider) agent.Permission { return settings.Get().Permission(p) },
		PromptContext:   e.workspace.buildSessionContext,
	})
	e.desk = app.NewDesk(e.sessions, e.quotas).WithDelegator(e.agents)
	e.titler = newAutoTitler(e.ctx, e.sessions, func() config.Tools { return e.tools }, e.env, logger)
	e.todoSync = newTodoSyncer(func() config.Tools { return e.tools }, e.env, logger)
	childModel := func(p agent.Provider) string { return settings.Get().ChildModel(p) }
	orchRoute := func(preferred agent.Provider, allowFallback bool) (router.Decision, error) {
		return e.routeProvider(preferred, allowFallback, false, nil)
	}
	treeMaxCost := func() float64 { return settings.Get().Routing.TreeMaxCostUSD }
	if e.worktrees != nil {
		e.agents.attachWithRouting(e.sessions, logger, e.worktrees, childModel, orchRoute, treeMaxCost)
		e.changesSrc = changes.New(e.worktrees.Git, time.Now)
		e.desk = e.desk.WithWorktrees(e.worktrees).WithChanges(e.changesSrc)
	} else {
		e.agents.attachWithRouting(e.sessions, logger, nil, childModel, orchRoute, treeMaxCost)
	}
	var wfRuns *workflow.RunStore
	if dir, err := dataDir(); err == nil {
		wfRuns = openWorkflowRuns(dir, logger)
	}
	var wfWT workflow.WorktreeCreator
	if e.worktrees != nil {
		wfWT = e.worktrees
	}
	e.workflows = workflow.NewEngine(workflow.EngineOptions{
		Agents:            e.desk,
		Worktrees:         wfWT,
		Store:             wfRuns,
		DefaultPermission: func(p agent.Provider) agent.Permission { return settings.Get().Permission(p) },
		Route: func(preferred agent.Provider, background bool, exclude []agent.Provider) (router.Decision, error) {
			return e.routeProvider(preferred, true, background, exclude)
		},
		ProfileLookup: func(nameOrID string) (config.AgentProfile, bool) {
			st := e.agents.profiles.Load()
			if st == nil {
				st = config.NewMemoryProfilesStore()
			}
			q := strings.TrimSpace(nameOrID)
			for _, p := range st.Profiles() {
				if p.ID == q || strings.EqualFold(strings.TrimSpace(p.Name), q) {
					return p, true
				}
			}
			return config.AgentProfile{}, false
		},
		BindSessionDossier: func(sessionID, dossierID, runID, nodeID string) {
			if e.workspace != nil {
				e.workspace.bindSessionDossier(sessionID, dossierID, runID, nodeID)
			}
		},
		RenderNodePrompt: func(run workflow.RunRecord, node config.WorkflowNode, upstream string, attempt int) (string, bool) {
			if e.workspace == nil {
				return "", false
			}
			return e.workspace.renderWorkflowDossierPrompt(run, node, upstream, attempt)
		},
		OnNodeDone: func(run workflow.RunRecord, node config.WorkflowNode, st workflow.NodeState) {
			if e.workspace != nil {
				e.workspace.onWorkflowNodeDone(run, node, st)
			}
		},
		Logger: logger,
	})
	e.remote = remote.NewBridge(e.desk, logger)
	e.remote.AttachWorkflows(remoteWorkflowAdapter{eng: e.workflows})
	return e, nil
}

type remoteWorkflowAdapter struct {
	eng *workflow.Engine
}

func (a remoteWorkflowAdapter) PendingWorkflowGates() []remote.WorkflowGate {
	if a.eng == nil {
		return nil
	}
	runs := a.eng.List(50)
	var out []remote.WorkflowGate
	for _, r := range runs {
		if r.Status != workflow.RunWaitingGate && r.Status != workflow.RunRunning {
			continue
		}
		nodeTitles := make(map[string]string, len(r.Graph.Nodes))
		for _, n := range r.Graph.Nodes {
			title := strings.TrimSpace(n.Title)
			if title == "" {
				title = n.ID
			}
			nodeTitles[n.ID] = title
		}
		for id, st := range r.Nodes {
			if st == nil || st.Status != workflow.NodeWaitingGate {
				continue
			}
			runTitle := strings.TrimSpace(r.Title)
			if runTitle == "" {
				runTitle = strings.TrimSpace(r.WorkflowName)
			}
			summary := strings.TrimSpace(st.Output)
			if summary == "" {
				summary = strings.TrimSpace(r.Task)
			}
			if len(summary) > 240 {
				summary = summary[:240] + "…"
			}
			var started int64
			if !st.StartedAt.IsZero() {
				started = st.StartedAt.Unix()
			} else if !r.StartedAt.IsZero() {
				started = r.StartedAt.Unix()
			}
			out = append(out, remote.WorkflowGate{
				RunID:        r.ID,
				RunTitle:     runTitle,
				WorkflowName: r.WorkflowName,
				NodeID:       id,
				NodeTitle:    nodeTitles[id],
				Summary:      summary,
				StartedAt:    started,
			})
		}
	}
	return out
}

func (a remoteWorkflowAdapter) ApproveWorkflowGate(runID, nodeID, note string) error {
	if a.eng == nil {
		return errors.New("workflow engine unavailable")
	}
	return a.eng.ApproveGate(runID, nodeID, note)
}

// routeProvider resolves the healthiest eligible provider using live quotas,
// configured fallback chains, and today's estimated local USD spend.
func (e *engine) routeProvider(preferred agent.Provider, allowFallback, background bool, exclude []agent.Provider) (router.Decision, error) {
	cfg := config.DefaultRoutingSettings()
	if e.settings != nil {
		cfg = e.settings.Get().Routing
	}
	var avail []agent.Provider
	var dailySpend float64
	if e.sessions != nil {
		avail = e.sessions.Providers()
		if background && cfg.DailyBudgetUSD > 0 {
			dailySpend = router.DailySpendUSD(e.sessions.UsageSnapshots(), time.Now())
		}
	}
	var quotas []quota.Snapshot
	if e.quotas != nil {
		quotas = e.quotas.Snapshots()
	}
	return router.Select(router.Request{
		Preferred:     preferred,
		AllowFallback: allowFallback,
		Background:    background,
		Exclude:       exclude,
		Available:     avail,
		Quotas:        quotas,
		Settings:      cfg,
		DailySpendUSD: dailySpend,
	})
}

// findAgents makes a driver for each agent whose program is found, and
// records the programs in use.
func (e *engine) findAgents(chosen config.Tools, opts *quota.Options) map[agent.Provider]agent.Driver {
	drivers := map[agent.Provider]agent.Driver{}
	if path, err := findTool("codex", chosen.Codex, e.env, e.logger); err == nil {
		e.codexPath, e.tools.Codex, e.lazy = path, path, newLazyCodex()
		opts.Codex = e.lazy
		drivers[agent.Codex] = codex.NewDriver(e.lazy.Client)
	} else {
		e.logger.Warn("codex not found; Codex sessions and quota are off", "error", err)
	}
	if path, err := findTool("claude", chosen.Claude, e.env, e.logger); err == nil {
		e.tools.Claude = path
		drivers[agent.Claude] = &claude.Driver{
			Path: path, Env: e.env, Logger: e.logger,
			// Each session's usage events keep Claude's quota current.
			OnRateLimits: func(rl claude.RateLimits) { e.quotas.ApplyClaudeUpdate(rl) },
			Chrome:       func() bool { return !e.headless.Load() && e.settings.Get().ClaudeChrome },
		}
	} else {
		e.logger.Warn("claude not found; Claude sessions are off", "error", err)
	}
	if path, err := findTool("agy", chosen.Antigravity, e.env, e.logger); err == nil {
		e.agyPath, e.tools.Antigravity, e.lazyAgy = path, path, newLazyAntigravity()
		drivers[agent.Antigravity] = antigravity.NewDriver(e.lazyAgy.Client)
	} else {
		e.logger.Info("agy not found; Antigravity sessions are off", "error", err)
	}
	e.discoveryMu.Lock()
	e.builtInDrivers = make(map[agent.Provider]agent.Driver, len(drivers))
	for p, d := range drivers {
		e.builtInDrivers[p] = d
	}
	e.discoveryMu.Unlock()
	return drivers
}

// start starts the Codex app server and Antigravity ACP server, then keeps the
// quota fresh. It runs on its own goroutine; the window is already open.
func (e *engine) start() {
	go e.syncDiscoveredAgents(e.ctx)
	if e.remote != nil {
		if cfg := e.settings.Get().Remote; cfg.Enabled {
			if err := e.remote.Apply(cfg); err != nil {
				e.logger.Warn("remote approval bridge failed to start", "error", err)
			}
		}
	}
	if e.isBuiltInEnabled(agent.Claude) {
		go e.sessions.HydrateImported(e.ctx, agent.Claude)
	}
	if e.agyPath != "" && e.isBuiltInEnabled(agent.Antigravity) {
		go e.startAntigravity()
	}
	if e.codexPath != "" && e.isBuiltInEnabled(agent.Codex) {
		e.startCodex()
	}
	e.desk.RefreshQuotas()
	ticker := time.NewTicker(quotaRefreshTick)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			e.desk.RefreshQuotas()
		case <-e.ctx.Done():
			return
		}
	}
}

func (e *engine) startCodex() {
	e.mu.Lock()
	if e.server != nil || e.codexStarting || e.ctx.Err() != nil || !e.isBuiltInEnabled(agent.Codex) {
		e.mu.Unlock()
		return
	}
	e.codexStarting = true
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(e.ctx, startTimeout)
	defer cancel()
	home, _ := os.UserHomeDir()
	srv, err := codex.StartServer(ctx, codex.ServerOptions{
		Path: e.codexPath, Env: e.env, Dir: home, Version: buildinfo.Current().Version,
		Client: codex.Options{Logger: e.logger, OnRateLimitsUpdated: e.quotas.ApplyCodexUpdate},
	})
	e.mu.Lock()
	e.codexStarting = false
	if err != nil {
		e.lazy.giveUp()
		e.mu.Unlock()
		e.logger.Warn("codex app server did not start; Codex sessions and quota are off", "error", err)
		return
	}
	if e.ctx.Err() != nil || !e.isBuiltInEnabled(agent.Codex) {
		e.mu.Unlock()
		srv.Stop()
		return
	}
	e.server = srv
	e.lazy.set(srv.Client())
	e.mu.Unlock()
	go e.sessions.HydrateImported(e.ctx, agent.Codex)
	go e.watchCodex(srv)
}

// watchCodex starts the app server again when it stops on its own, a few
// times. Its sessions resume on their next message.
func (e *engine) watchCodex(srv *codex.Server) {
	select {
	case <-srv.Done():
	case <-e.ctx.Done():
		return
	}
	e.mu.Lock()
	if e.server != srv || e.ctx.Err() != nil {
		e.mu.Unlock()
		return
	}
	e.server = nil
	e.lazy.set(nil)
	enabled := e.isBuiltInEnabled(agent.Codex)
	var n int
	if enabled {
		e.desk.RefreshQuotas()
		e.restarts++
		n = e.restarts
		if n > maxCodexRestarts {
			e.lazy.giveUp()
		}
	}
	e.mu.Unlock()
	srv.Stop()
	if !enabled {
		return
	}
	if n > maxCodexRestarts {
		e.logger.Warn("the Codex app server keeps stopping; Codex is off until agent-desk restarts")
		return
	}
	e.logger.Warn("the Codex app server stopped; starting it again", "attempt", n)
	select {
	case <-time.After(time.Duration(n) * 2 * time.Second):
		e.startCodex()
	case <-e.ctx.Done():
	}
}

func (e *engine) startAntigravity() {
	e.mu.Lock()
	if e.agyServer != nil || e.agyStarting || e.ctx.Err() != nil || !e.isBuiltInEnabled(agent.Antigravity) {
		e.mu.Unlock()
		return
	}
	e.agyStarting = true
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(e.ctx, startTimeout)
	defer cancel()
	home, _ := os.UserHomeDir()
	srv, err := antigravity.StartServer(ctx, antigravity.ServerOptions{
		Path: e.agyPath, Env: e.env, Dir: home, Version: buildinfo.Current().Version,
		Client: antigravity.Options{Logger: e.logger},
	})
	e.mu.Lock()
	e.agyStarting = false
	if err != nil {
		e.lazyAgy.giveUp()
		e.mu.Unlock()
		e.logger.Warn("antigravity acp server did not start; Antigravity sessions are off", "error", err)
		return
	}
	if e.ctx.Err() != nil || !e.isBuiltInEnabled(agent.Antigravity) {
		e.mu.Unlock()
		srv.Stop()
		return
	}
	e.agyServer = srv
	e.lazyAgy.set(srv.Client())
	e.mu.Unlock()
	go e.sessions.HydrateImported(e.ctx, agent.Antigravity)
	go e.watchAntigravity(srv)
}

func (e *engine) watchAntigravity(srv *antigravity.Server) {
	select {
	case <-srv.Done():
	case <-e.ctx.Done():
		return
	}
	e.mu.Lock()
	if e.agyServer != srv || e.ctx.Err() != nil {
		e.mu.Unlock()
		return
	}
	e.agyServer = nil
	e.lazyAgy.set(nil)
	enabled := e.isBuiltInEnabled(agent.Antigravity)
	var n int
	if enabled {
		e.agyRestarts++
		n = e.agyRestarts
		if n > maxCodexRestarts {
			e.lazyAgy.giveUp()
		}
	}
	e.mu.Unlock()
	srv.Stop()
	if !enabled {
		return
	}
	if n > maxCodexRestarts {
		e.logger.Warn("the Antigravity ACP server keeps stopping; Antigravity is off until agent-desk restarts")
		return
	}
	e.logger.Warn("the Antigravity ACP server stopped; starting it again", "attempt", n)
	select {
	case <-time.After(time.Duration(n) * 2 * time.Second):
		e.startAntigravity()
	case <-e.ctx.Done():
	}
}

// shutdown cancels background loops first, then stops sessions, the MCP server,
// and the Codex & Antigravity subprocesses in parallel within a hard deadline
// so quitting while agents are busy can never freeze the main thread.
func (e *engine) shutdown() {
	e.cancel()
	e.mu.Lock()
	srv := e.server
	e.server = nil
	agySrv := e.agyServer
	e.agyServer = nil
	e.mu.Unlock()

	var wg sync.WaitGroup
	run := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
		}()
	}
	run(func() {
		if e.remote != nil {
			e.remote.Close()
		}
	})
	run(func() {
		if e.workflows != nil {
			e.workflows.Close()
		}
	})
	run(func() {
		if e.changesSrc != nil {
			e.changesSrc.Close()
		}
	})
	run(func() { e.sessions.Close() })
	run(func() {
		if e.agents != nil {
			if orch := e.agents.orch.Load(); orch != nil {
				orch.Close()
			}
			e.agents.close(e.logger)
		}
	})
	if e.chrome != nil {
		run(e.chrome.Close)
	}
	if e.computer != nil {
		run(e.computer.HideHUD)
	}
	if srv != nil {
		run(srv.Stop)
	}
	if agySrv != nil {
		run(agySrv.Stop)
	}
	run(e.closeLazyACP)
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(shutdownTimeout):
		e.logger.Warn("shutdown timed out; exiting immediately")
	}
}

// turnBoundary is what the end of a session's turn sets off, before any
// queued follow-up starts the next turn: the turn's pitfalls are captured
// from its own snapshot, and the Chrome debugger control and live preview it
// held are released. It never delivers anything (a parent's result goes on
// OnTurnEnded, as ever).
type turnBoundary struct {
	capture func(agent.Snapshot)
	retitle func(agent.Snapshot)
	chrome  interface{ ReleaseSession(sessionID string) }
}

func (e *engine) boundary() turnBoundary {
	b := turnBoundary{capture: e.workspace.captureTurnPitfalls}
	if e.titler != nil {
		b.retitle = e.titler.maybeRetitle
	}
	if e.chrome != nil {
		b.chrome = e.chrome
	}
	return b
}

// finished runs on the session's goroutine: capture writes a draft or
// two, retitle summarizes Turn 1 in a background goroutine, and ReleaseSession
// hands its detaching to goroutines of its own.
func (b turnBoundary) finished(snap agent.Snapshot) {
	if b.capture != nil {
		b.capture(snap)
	}
	if b.retitle != nil {
		b.retitle(snap)
	}
	if b.chrome != nil {
		b.chrome.ReleaseSession(snap.ID)
	}
}

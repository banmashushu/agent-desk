package view

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"

	"rsc.io/qr"
)

// worktreesTimeout bounds reading or cleaning the worktrees.
const worktreesTimeout = 2 * time.Minute

// Preferences keep the user's settings; see config.Store.
type Preferences interface {
	Get() config.Settings
	Save(config.Settings) error
}

// Settings is what the settings page needs from the app.
type Settings struct {
	Store Preferences
	// InUse are the programs found when agent-desk started.
	InUse config.Tools
	// Relaunch restarts agent-desk.
	Relaunch func()
	// Locale is the language chosen, "" while agent-desk follows the
	// system's; SetLocale chooses one.
	Locale    func() string
	SetLocale func(string)
	// Environments are the user's saved project environments.
	Environments *config.Environments
	// Snippets are the user's saved quick prompt snippets.
	Snippets *config.Snippets
	// Workflows are the user's saved visual multi-agent workflow graphs.
	Workflows *config.Workflows
	// Automations are the user's scheduled background agent jobs.
	Automations *config.Automations
	// Memories holds shared per-project engineering knowledge synced across engines.
	Memories *config.MemoryStore
	// PreviewAuth holds per-origin external browser keys/cookies for Web Preview.
	PreviewAuth *config.PreviewAuthStore
	// Automation wires Chrome Use & Computer Use diagnostics and emergency stop.
	Automation AutomationHooks
	// Agents wires AI agent auto-discovery, hot-plugging, and custom CLI management.
	Agents AgentsHooks
	// WorkflowsRun wires the headless workflow execution engine and GitHub CI auto-fix loop.
	WorkflowsRun WorkflowsHook
	// Remote wires the opt-in Remote Approval Web & Webhook bridge.
	Remote RemoteHooks
}

// RemoteHooks connects Settings UI to the desktop remote approval bridge.
type RemoteHooks struct {
	Apply       func(cfg config.RemoteSettings) error
	Status      func() (running bool, url string)
	TestWebhook func(ctx context.Context, webhookURL string) error
}

// WorkflowsHook connects Workflow Canvas and GitHub CI Auto-Fix UI to the
// headless internal/workflow Engine.
type WorkflowsHook struct {
	Start         func(ctx context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error)
	List          func(limit int) []wfengine.RunRecord
	ApproveGate   func(runID, nodeID, note string) error
	ApproveReplan func(runID, note string) (wfengine.RunRecord, error)
	DismissReplan func(runID string) (wfengine.RunRecord, error)
	Stop          func(runID string)
	Rename        func(runID, title string) (wfengine.RunRecord, error)
	Delete        func(runID string) error
	ClearFinished func() (int, error)
	RetryFailed   func(ctx context.Context, runID, fromNodeID string, env []string) (wfengine.RunRecord, error)
	RerunFromNode func(ctx context.Context, req wfengine.RerunRequest) (wfengine.RunRecord, error)
	Changes       func(ctx context.Context, runID string) (gitx.Changes, error)
	Merge         func(ctx context.Context, runID string) (int, error)
	CreatePR      func(ctx context.Context, runID string, req gitx.CreatePRRequest) (string, error)
	TriggerCIFix  func(ctx context.Context, dir, branch string, runID int64, provider agent.Provider) (wfengine.RunRecord, error)
	Subscribe     func(fn func(wfengine.RunRecord)) (cancel func())
}

// AgentsHooks connects Settings UI and Onboarding to the auto-discovery &
// custom AI agent registry without importing desktop runtime packages.
type AgentsHooks struct {
	List   func() []agent.ProviderInfo
	Rescan func(ctx context.Context) ([]agent.ProviderInfo, int)
	Toggle func(ctx context.Context, id agent.Provider, enabled bool) ([]agent.ProviderInfo, error)
	Save   func(ctx context.Context, ca config.CustomAgent) ([]agent.ProviderInfo, error)
	Delete func(ctx context.Context, id agent.Provider) ([]agent.ProviderInfo, error)
	Test   func(ctx context.Context, id agent.Provider) (string, error)
}

type agentTestResult struct {
	ok  bool
	msg string
}

// ComputerPerms reports native macOS TCC permission states for Settings UI.
type ComputerPerms struct {
	Supported       bool
	ScreenRecording bool
	Accessibility   bool
	Err             string
}

// AutomationHooks connects Settings UI and titlebar emergency stop to the
// desktop Chrome Use and Computer Use controllers without importing native packages.
type AutomationHooks struct {
	CheckChrome           func(ctx context.Context) (string, error)
	OpenChromeLogin       func() error
	OpenChromeRemoteDebug func() (copiedFallback bool, err error)
	BridgeStatus          func() (connected bool, port int)
	// BridgePaired reports whether a Chrome extension instance is paired.
	BridgePaired func() bool
	// PairChromeExtension returns a one-time code for the extension popup.
	PairChromeExtension func() (code string, err error)
	// UnpairChromeExtension forgets the paired extension instance.
	UnpairChromeExtension func() error
	OpenExtensionDir      func() error
	// FocusChromeTab focuses the Chrome tab of the session whose live
	// preview was clicked; it must not fall back to another session's tab.
	FocusChromeTab     func(sessionID string) error
	CheckPermissions   func() ComputerPerms
	RequestPermissions func(screen, accessibility bool) ComputerPerms
	EmergencyStop      func()
}

// settingsState is the settings page's own state.
type settingsState struct {
	hooks *Settings
	// launched are the programs the settings named at start.
	launched config.Tools
	language string
	// tools are the paths being edited, toolErr why one was refused.
	tools             config.Tools
	toolErr           map[string]string
	toolVersions      map[string]string
	toolLatest        map[string]string
	toolChecking      bool
	toolUpgrading     map[string]bool
	toolUpgradeCancel map[string]context.CancelFunc
	toolUpgradeSeq    map[string]uint64
	toolStatus        map[string]toolUpgradeStatus
	// failure is a save that failed, shown as a toast on the next frame.
	failure string

	worktrees                 []app.WorktreeInfo
	loading, readFailed       bool
	cleaning, confirmingClean bool
	// cleaned is a cleaning's outcome, shown as a toast on the next frame.
	cleaned, cleanFailure string
	// restoring is the archived session being brought back.
	restoring string

	// automation holds draft rule text inputs and live probe results.
	chromePortText    string
	chromeAllowedText string
	chromeDeniedText  string
	chromeStatus      string
	chromeStatusOK    bool
	chromeChecking    bool
	// chromePairCode is the one-time extension pairing code on display, until
	// chromePairUntil or until a first pairing succeeds (chromePairWasPaired
	// is the pairing state when the code was made).
	chromePairCode      string
	chromePairUntil     time.Time
	chromePairWasPaired bool
	compAllowedText     string
	compDeniedText      string
	compPerms           ComputerPerms
	compPermsLoaded     bool

	// discoveredAgents holds auto-discovered and custom third-party AI agents.
	discoveredAgents      []agent.ProviderInfo
	expandedAgents        map[agent.Provider]bool
	showUninstalledAgents bool
	builtInDisabled       map[agent.Provider]bool
	agentsScanning        bool
	agentsTesting         map[agent.Provider]bool
	agentsTestRes         map[agent.Provider]agentTestResult
	agentFormOpen         bool
	agentFormID           string
	agentFormName         string
	agentFormBinary       string
	agentFormProto        string
	agentFormArgs         string
	agentFormErr          string

	// remote holds draft text inputs and live webhook test state.
	remotePortText       string
	remoteWebhookURL     string
	remoteChannelSecret  string
	remoteAllowedSenders string
	remoteTesting        bool
	remoteStatusMsg      string
	remoteStatusErr      bool
	remoteQRURL          string
	remoteQRCode         *qr.Code

	// routing draft budget text inputs (parsed into config.RoutingSettings).
	routingTreeCapText  string
	routingDailyCapText string

	// dual-pane settings navigation & search state.
	activeTab   string
	searchQuery string

	// multi-account CRUD editor state inside Settings -> AI Agents & Accounts.
	acctEditID   string
	acctEditName string
	acctEditProv agent.Provider
	acctEditDir  string
	acctEditEnv  string
	acctPicking  bool
}

// UseSettings gives the window a settings page.
func (m *Model) UseSettings(s Settings) {
	m.settings = settingsState{hooks: &s, launched: s.Store.Get().Tools}
	m.loadSidebarProjects()
	m.latchSessionEnvs()
	m.initWorkflowRuns()
}

// OpenSettings shows the settings page, read afresh.
func (m *Model) OpenSettings() {
	h := m.settings.hooks
	if h == nil {
		return
	}
	m.settings.language = h.Locale()
	cur := h.Store.Get()
	m.settings.tools = cur.Tools
	m.settings.toolErr = nil
	m.settings.chromePortText = strconv.Itoa(cur.BrowserUse.EffectiveCDPPort())
	m.settings.chromeAllowedText = cur.BrowserUse.AllowedOrigins
	m.settings.chromeDeniedText = cur.BrowserUse.DeniedOrigins
	m.settings.compAllowedText = cur.ComputerUse.AllowedBundleIDs
	m.settings.compDeniedText = cur.ComputerUse.DeniedBundleIDs
	m.settings.remotePortText = strconv.Itoa(cur.Remote.EffectivePort())
	m.settings.remoteWebhookURL = cur.Remote.WebhookURL
	m.settings.remoteChannelSecret = cur.Remote.ChannelSecret
	m.settings.remoteAllowedSenders = strings.Join(cur.Remote.AllowedSenders, ", ")
	m.settings.remoteStatusMsg = ""
	m.settings.searchQuery = ""
	m.settings.chromeStatus = ""
	m.settings.routingTreeCapText = formatBudgetInput(cur.Routing.TreeMaxCostUSD)
	m.settings.routingDailyCapText = formatBudgetInput(cur.Routing.DailyBudgetUSD)
	m.settings.builtInDisabled = map[agent.Provider]bool{}
	for _, p := range []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity} {
		if info, ok := agent.LookupProviderInfo(p); ok && !info.Enabled {
			m.settings.builtInDisabled[p] = true
		}
	}
	m.settingsOpen, m.overviewOpen, m.inboxOpen = true, false, false
	m.loadWorktrees()
	m.probeToolVersions()
	m.refreshComputerPerms()
	m.refreshDiscoveredAgents()
}

// CloseSettings goes back to the session.
func (m *Model) CloseSettings() { m.settingsOpen = false }

// saveChoices keeps the page's switches as they are now; the programs'
// paths are saved with their own button.
func (m *Model) saveChoices(next config.Settings) {
	store := m.settings.hooks.Store
	next.Tools = store.Get().Tools
	if err := store.Save(next); err != nil {
		slog.Warn("saving the settings failed", "error", err)
		m.settings.failure = locales.SettingsSaveFailed()
	}
}

// saveTools checks and keeps the programs' paths.
func (m *Model) saveTools() {
	store := m.settings.hooks.Store
	next := store.Get()
	next.Tools = m.settings.tools
	m.settings.toolErr = nil
	err := store.Save(next)
	var bad *config.ToolError
	switch {
	case err == nil:
	case errors.As(err, &bad):
		m.settings.toolErr = map[string]string{bad.Tool: toolProblem(bad.Err)}
	default:
		slog.Warn("saving the settings failed", "error", err)
		m.settings.failure = locales.SettingsSaveFailed()
	}
}

// needsRestart reports whether the saved programs differ from those
// agent-desk started with.
func (m *Model) needsRestart() bool {
	h := m.settings.hooks
	return h != nil && h.Store.Get().Tools != m.settings.launched
}

func toolProblem(err error) string {
	switch {
	case errors.Is(err, config.ErrNotAbsolute):
		return locales.SettingsToolNotAbsolute()
	case errors.Is(err, config.ErrNotFound):
		return locales.SettingsToolMissing()
	default:
		return locales.SettingsToolNotProgram()
	}
}

// chooseLanguage switches the language when the page's choice changed.
func (m *Model) chooseLanguage(before string) {
	if m.settings.language != before {
		m.settings.hooks.SetLocale(m.settings.language)
	}
}

// loadWorktrees reads the worktrees off the main thread.
func (m *Model) loadWorktrees() {
	if m.settings.loading || m.post == nil {
		return
	}
	m.settings.loading = true
	core, post := m.core, m.post
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), worktreesTimeout)
		defer cancel()
		list, err := core.Worktrees(ctx)
		post(func() {
			m.settings.loading = false
			m.settings.readFailed = err != nil
			if err != nil {
				slog.Warn("reading the worktrees failed", "error", err)
				return
			}
			m.settings.worktrees = list
		})
	})
}

// cleanWorktrees removes the unused worktrees off the main thread, then
// reads them again.
func (m *Model) cleanWorktrees() {
	if m.settings.cleaning || m.post == nil {
		return
	}
	m.settings.cleaning = true
	core, post := m.core, m.post
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), worktreesTimeout)
		defer cancel()
		n, err := core.RemoveUnusedWorktrees(ctx)
		post(func() {
			m.settings.cleaning = false
			m.settings.cleaned = locales.SettingsWorktreesCleaned(strconv.Itoa(n))
			if err != nil {
				slog.Warn("cleaning the worktrees failed", "error", err)
				m.settings.cleanFailure = locales.SettingsWorktreesCleanFailed()
			}
			m.loadWorktrees()
		})
	})
}

// unusedWorktrees counts the worktrees cleaning would remove.
func (m *Model) unusedWorktrees() int {
	n := 0
	for _, w := range m.settings.worktrees {
		if w.Unused() {
			n++
		}
	}
	return n
}

// Package view is agent-desk's interface, drawn with MyGo's native UI and
// the Lobe MyGo kit. Model holds what the window shows and the interface's
// own state; it is read and written only on the main thread.
package view

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/blocks"
	"agent-desk/internal/config"
	"agent-desk/internal/daemon"
	"agent-desk/internal/dossier"
	"agent-desk/internal/intake"
	"agent-desk/internal/ports"
	"agent-desk/internal/quota"
	"agent-desk/internal/schedule"
	"agent-desk/internal/tasks"
	"agent-desk/internal/todos"
	"agent-desk/locales"
)

// ErrNoSession is returned when there is no session to send to.
var ErrNoSession = errors.New("no session selected")

const (
	defaultSidebarWidth = 260
	defaultPanelWidth   = 320
)

// Model is the state of the main window.
type Model struct {
	core         app.Core
	sessions     []agent.Snapshot
	selected     string
	prevSelected string

	// drafts are the composers' texts, one per session, attached the files
	// to send with them, and pastedBlocks large pasted text snippets collapsed
	// into Codex-style chips until sent.
	drafts       map[string]*string
	attached     map[string][]string
	editResend   map[string]bool
	pastedBlocks map[string][]pastedBlock
	// undonePastes are the pastes an undo took back, the last on top, for
	// a redo to bring back.
	undonePastes map[string][]pastedBlock
	// historyEdits note an Undo or Redo of a composer seen before the frame
	// that applies it.
	historyEdits      map[string]historyEdit
	pastedSeq         int
	pastePreview      pastePreviewState
	imagePreview      imagePreviewState
	artifactPreview   artifactPreviewState
	bgTaskModal       bgTaskModalState
	companionDlg      companionModalState
	companionFallback config.Companion
	imageCache        map[string]cachedImgEntry
	imageUse          uint64
	// newBuildReady lights up a subtle 1-click Relaunch pill in the title bar
	// when the running agent-desk binary has been rebuilt on disk.
	newBuildReady bool
	// computerActive lights up an emergency stop pill in the title bar while an
	// agent is actively executing macOS Computer Use actions.
	computerActive    bool
	computerActiveApp string
	// chromePreview renders the floating live browser PiP card while Chrome Use runs.
	chromePreview chromePreviewState
	// fileOver is set while files are dragged over the session.
	fileOver bool
	// sendFailure is shown as a toast on the next frame, then cleared.
	sendFailure string
	// toasts are shown on the next frame, then cleared.
	toasts []feedback.ToastProps
	// codePreviewDrafts keeps unsaved code preview edits by real file path.
	codePreviewDrafts   map[string]codePreviewDraft
	codePreviewDraftSeq uint64

	sidebarWidth float32
	sidebarOpen  bool
	panelWidth   float32
	panelOpen    bool
	// splitID is the optional second session shown side by side in split view.
	splitID string
	// inboxOpen shows every session's waiting actions.
	inboxOpen bool
	// settingsOpen shows the settings page in place of the session, and
	// overviewOpen the agents overview; overviewAll shows trees at rest too.
	settingsOpen, overviewOpen, overviewAll bool
	settings                                settingsState

	sessionList ui.ListState
	transcripts map[string]*ui.ListState

	// quotas is each agent's quota, as the core last reported it.
	quotas []quota.Snapshot
	// quotasRead is set once the quota was read for the first time.
	quotasRead bool
	// lastResultSeq is the newest reset result already noted.
	lastResultSeq int
	// resultToast is a reset result to show on the next frame.
	resultToast *quota.Result
	// quotaOpen shows the quota in full, over the window.
	quotaOpen bool
	// lingered is what each dialog last showed, as it plays its way out.
	lingered map[string]any
	// confirm is the reset credit waiting for the user's yes.
	confirm confirmation
	// now is the clock the panel counts down with.
	now func() time.Time

	// newSession is the new-session dialog.
	newSession newSessionForm
	// draftStash are other new-session drafts kept aside, each with its
	// folder, settings and content, as one an external link opened while
	// the user was writing their own: the user switches to one or drops it.
	draftStash []stashedDraft
	// importDlg is the external CLI session import modal.
	importDlg importDialogState
	// envDlg is the project environment add/edit modal.
	envDlg envForm
	// palette is the Cmd+K quick command & cross-session search modal.
	palette paletteState
	// prDlg is the GitHub Pull Request creation modal.
	prDlg prDialogState
	// github is the GitHub Issues & PR Review Comments modal.
	github githubDialogState
	// arena is the multi-engine parallel compare race modal.
	arena    arenaState
	arenaBox modalBoxSize
	// discussion is the Antumi-style multi-agent read-only group discussion page.
	discussion discussionState
	// scheduleStore persists quota-reset auto-resumes & scheduled delayed sends.
	scheduleStore         *schedule.Store
	scheduleMenuOpen      map[string]bool
	quotaPromptDismissed  map[string]int
	quotaAutoFailoverDone map[string]int
	// daemonStatus and daemonHooks expose the independent Agent Host Daemon in the status bar.
	daemonStatus   daemon.Status
	daemonHooks    *DaemonHooks
	daemonMenuOpen bool
	daemonBusy     bool
	// turnStarted tracks active turn start times per session for the live working bar.
	turnStarted map[string]time.Time
	// profilesStore and squads power reusable Agent Profiles & Squads.
	profilesStore *config.ProfilesStore
	squads        squadsPageState
	// helper and portsPanel drive the right inspector Helper & Ports tabs.
	helper         helperState
	portsPanel     portsPanelState
	listPorts      func(context.Context) ([]ports.Entry, error)
	killPortPID    func(int) error
	daemonAttached bool
	// tasksStore and taskBoard power the 4-column Kanban Task Board with dependency auto-start.
	tasksStore *tasks.Store
	taskBoard  taskBoardState
	// todosStore and todos power the Workbench Case Repository & Todos hub.
	todosStore    *todos.Store
	dossierStore  *dossier.Store
	blocksCatalog *blocks.CatalogStore
	smartPlanner  *blocks.Planner
	intakeEngine  *intake.Engine
	todos         todosPageState
	// accountsStore powers multi-account switching per provider.
	accountsStore    *config.AccountsStore
	accountsMenuOpen bool
	accountDraftName string
	accountDraftDir  string
	accountDraftProv agent.Provider
	// replyTranslations & replyAnnotations power 1-click reply translation and plan/reply batch annotations.
	replyTranslations    map[string]*replyTranslation
	translateText        func(text, targetLang string) (string, error)
	replyAnnotateOpen    map[string]bool
	replyAnnotateDraft   map[string]string
	replyAnnotateExcerpt map[string]string
	contextMenuOpen      map[string]bool
	moveDraftOpen        map[string]bool
	moveDraftQuery       map[string]string
	forwardMsgOpen       map[string]bool
	forwardMsgQuery      map[string]string
	splitFocusRight      bool
	focusSplitComposer   bool
	thinkingStart        map[string]time.Time
	thinkingDur          map[string]time.Duration
	findActiveKey        string
	replyAnnotations     map[string][]replyAnnotation
	annotationSeq        int
	// wfCanvas is the interactive 2D GPU multi-agent workflow canvas page.
	wfCanvas wfCanvasState
	// gitTree is the lazygit-style Git branches, worktrees & commit graph modal.
	gitTree       gitTreeState
	gitTreeBox    modalBoxSize
	gitTreeLeftW  float32
	gitTreeGraphH float32
	// termOpen toggles the built-in shell drawer; terms keeps per-session state.
	termOpen      bool
	termDrawerH   float32
	terms         map[string]*termState
	ptyTerms      map[string]*ptySessionState
	codePreview   codePreviewState
	codeSearch    codeSearchState
	fileTree      fileTreeState
	mcpMgr        mcpManagerState
	skillsDlg     skillsModalState
	autoDlg       automationsModalState
	memDlg        memoryModalState
	analyticsDlg  analyticsModalState
	voice         voiceState
	webPreview    webPreviewState
	quickAsk      quickAskState
	scriptCache   map[string]scriptCacheEntry
	handoff       handoffDialogState
	runShell      func(ctx context.Context, dir, cmd string, extraEnv []string, onLine func(string)) int
	rulesDlg      rulesDialogState
	shortcutsOpen bool
	onboarding    onboardingState
	syncing       string
	// home is where a new session works when no folder was used yet.
	home string
	// lastCwd is the folder the last new session works in.
	lastCwd string
	// post runs a function on the main thread and draws a frame; Follow
	// sets it.
	post func(func())
	// relay posts slow work's results to the window followed when they
	// come, not to the one followed when the work began.
	relay mainRelay
	// after runs a function after a delay, as time.AfterFunc does.
	after func(time.Duration, func())
	// background runs slow work, such as a system dialog, off the main thread.
	background func(func())
	// pickFolder shows the system's folder picker; "" when canceled.
	// pickFiles shows its picker for files to attach.
	// savePaste writes pasted clipboard PNG bytes to a file and returns its path.
	// listFiles walks a session's folder for @ file mentions.
	pickFolder func() (string, error)
	pickFiles  func() ([]string, error)
	savePaste  func([]byte) (string, error)
	saveExport func(string) (string, error)
	listFiles  func(string) []string
	fileIndex  map[string]*fileCache

	// Completion popup state for /, $, @ in the composer.
	completeIdx int
	// completeShown is the highlighted item last scrolled into sight.
	completeShown     int
	completeTab       int
	completeToken     string
	completeDismissed bool
	// panelGit caches the compact Branch & Commit Graph shown in the right side panel.
	panelGit           panelGitState
	composerInput      ui.Handle
	splitComposerInput ui.Handle
	focusComposer      bool
	// Prompt history browsing per session (0 = current draft, 1 = latest user item, ...).
	historyIdx   map[string]int
	historySaved map[string]string
	// foldedProjects and pinnedProjects are persisted sidebar project states;
	// expandedProjectAll tracks projects where the user clicked "Show more",
	// childTreeOverride records explicit expand/collapse of a parent's sub-agents,
	// and sidebarProject optionally focuses the sidebar on one project.
	foldedProjects     map[string]bool
	pinnedProjects     map[string]bool
	expandedProjectAll map[string]bool
	childTreeOverride  map[string]bool
	sidebarProject     string
	navCollapsed       bool
	probeCLI           func(ctx context.Context, bin string) string
	probeCLILatest     func(ctx context.Context, key, bin string) string
	upgradeCLI         func(ctx context.Context, key, bin string) (string, error)
	refineMemoryDraft  func(ctx context.Context, entry config.MemoryEntry) (config.MemoryEntry, error)
	retitleSession     func(ctx context.Context, sessionID string) (string, error)
	retitling          map[string]bool
	batchRetitling     map[string]bool
	// reveal shows a folder in the Finder; openTerminal opens a terminal
	// in one, and waits for that to start; openEditor opens a folder or file
	// in the user's preferred IDE.
	reveal       func(string)
	openTerminal func(string) error
	openEditor   func(editorID, target string) error
	openEditorAt func(editorID, target string, line int) error
	openExternal func(string) error

	// findOpen shows the find bar; findQuery is what it finds, findMatch
	// the match shown, and foundQuery the query last scrolled to.
	findOpen              bool
	findQuery, foundQuery string
	findMatch             int
	globalSearch          globalSearchState
	mergeCheck            mergeCheckState
	transcriptLimit       map[string]int
	// transcriptHold widens a session's transcript window to keep the
	// entries the reader is at, while they are away from its end.
	transcriptHold map[string]int
	// transcriptFound are the sessions whose transcript the find bar
	// last showed whole.
	transcriptFound map[string]bool
	changelogOpen   bool
	updateCheck     updateCheckState

	// openFiles are the changed files whose patch shows, by session and
	// path; patches are the sessions' parsed patches; diffOpen/diffFile
	// drive the full-size diff review modal and inline review comments.
	openFiles    map[string]bool
	patches      map[string]parsed
	diffOpen     bool
	diffModalBox modalBoxSize
	diffSidebarW float32
	// changesByFolder groups the panel's changed files by folder;
	// changesFolded are its folded groups and folders, by session.
	changesByFolder bool
	changesFolded   map[string]map[string]bool
	// diffUnified shows the diff in one column, not side by side.
	diffUnified bool
	// diffFlat lists the changed files flat rather than as a tree;
	// diffFolded are the tree's folded folders, by session; diffRevealed
	// is the file whose folders were last unfolded to show it.
	diffFlat             bool
	diffFolded           map[string]map[string]bool
	diffRevealed         string
	diffFile             string
	diffComments         map[string][]diffComment
	diffReviewed         map[string]map[string]bool
	checks               panelChecksState
	crossReviewOpen      map[string]bool
	diffCommentKey       string
	diffCommentDraft     string
	diffCommentEditID    string
	diffCommentEditDraft string
	revertTarget         revertReq
	checkpointTarget     checkpointReq
	commitMsg            string
	committing           bool

	// openTools are the tool calls whose whole output shows, by session
	// and item; openToolGroups are expanded consecutive tool bursts;
	// openThinking are the thinking blocks toggled by the user;
	// copied is the item whose text was copied last.
	openTools      map[string]bool
	openToolGroups map[string]bool
	openThinking   map[string]bool
	openUserMsgs   map[string]bool
	copied         string
	// Per-item caches avoid repeating regex scans and os.Stat checks on every
	// frame while scrolling long transcripts.
	replyCache   genCache[replyLinkCache]
	toolURLCache genCache[toolURLCacheEntry]
	// toolGroupURLs are the links a folded tool burst shows, by its row.
	toolGroupURLs genCache[toolGroupURLsEntry]
	// questions holds in-progress answers for waiting ApprovalQuestion cards,
	// keyed by approval ID.
	questions       map[string]*questionDraft
	dismissedAsyncQ map[string]bool
	// foldedChildren are the sessions whose strip of children is closed.
	foldedChildren map[string]bool
	// foldedSteps are the sessions whose live task checklist card is collapsed.
	foldedSteps map[string]bool
	// composerTargets are the agents or the workflow each session's next
	// message goes to, picked with @ or /.
	composerTargets map[string]composerTarget
	// delegateOpen shows the hand-off menu; delegating are the sessions
	// whose task is being handed on.
	delegateOpen    map[string]bool
	delegating      map[string]bool
	snippetOpen     map[string]bool
	plusOpen        map[string]bool
	modelMenuOpen   map[string]bool
	sessionMenuOpen map[string]bool
	snippetsDlg     snippetsDialogState
	// confirmMerge is the agent whose changes wait for the user's yes to
	// merge; merging the one being merged; mergeConflict the one whose merge
	// hit conflicts and can be handed to the parent agent.
	confirmMerge, merging, mergeConflict string
	// conflictPatch holds the very changes that clashed in mergeConflict's
	// merge, when the core kept them.
	conflictPatch *app.ConflictPatch

	// renamingSession* tracks the inline header title editor opened via the
	// header pencil button.
	renamingSessionID  string
	renameSessionText  string
	renameSessionFocus bool

	// seen is when the user last looked at each session; seeded is set once
	// the sessions there at start counted as seen. followUp holds user-flagged
	// "Follow up / 待继续" sessions, and attentionDismissed records the session
	// UpdatedAt at which automatic follow-up hints were explicitly dismissed.
	seen               map[string]time.Time
	followUp           map[string]bool
	attentionDismissed map[string]time.Time
	seeded             bool
	// expandedProjectArchived toggles the per-project archived sessions drawer
	// inline in the sidebar; settingsArchived* controls the grouped archive view in Settings.
	expandedProjectArchived map[string]bool
	settingsArchivedFolded  map[string]bool
	settingsArchivedQuery   string
	settingsArchivedShowWF  bool
	// archivedCache avoids O(A^2) per-frame grouping of archived sessions.
	archivedCache archivedIndexCache
	// previewArchived holds an archived session opened in read-only peek mode
	// (no unarchive or git worktree restore until the user clicks Restore).
	previewArchived        *agent.Snapshot
	previewArchivedLoading bool
	previewArchivedSeq     uint64
	// sidebarFilter and sidebarQuery narrow the sidebar's sessions;
	// searched keeps what searching each transcript found.
	sidebarFilter int
	sidebarQuery  string
	foldedActive  bool
	// filterKept is the session shown that the filter took; it stays.
	filterKept keptRow
	searched   map[string]searchHit
	// onSelect notifies the desktop shell whenever the active session changes
	// (e.g. to retarget the real-time workspace file watcher).
	onSelect func(agent.Snapshot, bool)
	// suggestions stores per-session ghost-text follow-up predictions.
	suggestions map[string]*sugState
	// sugCache optionally persists generated suggestions across restarts.
	sugCache SuggestionCache
	// predictors are the next-prompt predictors, one per provider.
	predictors map[agent.Provider]Predictor
	// sessionEnvs remembers the project environment captured when a session
	// without an explicit Snapshot.Env was first observed for its project, so
	// later edits to the project's environment profile do not reroute it.
	sessionEnvs map[sessionEnvKey][]string
	// composerBound/composerLast/pendingDraft keep programmatic composer
	// insertions (Tab ghost text, @ mentions, snippets, completions) routed
	// through ReplaceText so Cmd+Z / Shift+Cmd+Z undo & redo always work.
	composerBound map[string]*string
	composerLast  map[string]string
	pendingDraft  map[string]string
}

// NewModel returns the model of a window showing core's sessions, with the
// first one selected.
func NewModel(core app.Core) *Model {
	m := &Model{
		core:                    core,
		drafts:                  map[string]*string{},
		attached:                map[string][]string{},
		pastedBlocks:            map[string][]pastedBlock{},
		imageCache:              map[string]cachedImgEntry{},
		sessionEnvs:             map[sessionEnvKey][]string{},
		sidebarWidth:            defaultSidebarWidth,
		sidebarOpen:             true,
		panelWidth:              defaultPanelWidth,
		panelOpen:               true,
		sessionList:             ui.ListState{KeepOffset: true},
		transcripts:             map[string]*ui.ListState{},
		openTools:               map[string]bool{},
		openToolGroups:          map[string]bool{},
		openThinking:            map[string]bool{},
		openUserMsgs:            map[string]bool{},
		replyCache:              newGenCache[replyLinkCache](maxReplyCacheEntries),
		toolURLCache:            newGenCache[toolURLCacheEntry](maxToolURLCacheEntries),
		toolGroupURLs:           newGenCache[toolGroupURLsEntry](maxToolURLCacheEntries),
		questions:               map[string]*questionDraft{},
		foldedChildren:          map[string]bool{},
		delegating:              map[string]bool{},
		delegateOpen:            map[string]bool{},
		plusOpen:                map[string]bool{},
		modelMenuOpen:           map[string]bool{},
		seen:                    map[string]time.Time{},
		followUp:                map[string]bool{},
		attentionDismissed:      map[string]time.Time{},
		expandedProjectArchived: map[string]bool{},
		settingsArchivedFolded:  map[string]bool{},
		now:                     time.Now,
		after:                   func(d time.Duration, f func()) { time.AfterFunc(d, f) },
		background:              func(f func()) { go f() },
		pickFolder:              pickFolderDialog,
		pickFiles:               pickFilesDialog,
		saveExport:              saveExportDialog,
		listFiles:               listWorkspaceFiles,
		fileIndex:               map[string]*fileCache{},
		historyIdx:              map[string]int{},
		historySaved:            map[string]string{},
		foldedProjects:          map[string]bool{},
		pinnedProjects:          map[string]bool{},
		expandedProjectAll:      map[string]bool{},
		childTreeOverride:       map[string]bool{},
		reveal:                  revealInFinder,
		openTerminal:            terminalAt,
		openEditor:              openInIDE,
		openEditorAt:            openInIDEAtLine,
		openExternal:            mygo.Shell.OpenExternal,
		diffComments:            map[string][]diffComment{},
	}
	m.home, _ = os.UserHomeDir()
	home := m.home
	m.savePaste = func(png []byte) (string, error) { return savePastePNG(pasteDir(home), png) }
	m.Refresh()
	return m
}

// Follow refreshes the model when the core changes. post runs a function on
// the main thread and draws a frame, as Window.Update does. Changes that come
// close together, as a streamed reply's, are drawn in one frame. The returned
// function stops following; as the window goes with it, so does dictation
// into it.
func (m *Model) Follow(post func(func())) (cancel func()) {
	m.post = post
	unrelay := m.relay.follow(post)
	k := &coalescer{after: m.after, flush: func() { post(m.Refresh) }}
	unsubscribe := m.core.Subscribe(k.poke)
	return func() {
		unsubscribe()
		unrelay()
		m.StopVoice()
	}
}

// OnWindowClosed stops window-scoped background timers, searches, OAuth flows,
// running checks, and tears down the embedded web preview when the main window closes.
func (m *Model) OnWindowClosed() {
	m.stopGitAutoFetch()
	m.stopCodeSearch()
	m.cancelTodoSync()
	m.cancelAllChecks()
	if m.mcpMgr.oauthActive || m.mcpMgr.oauthCancel != nil {
		m.cancelMCPOAuth()
	}
	m.CloseWebPreview()
}

// Sessions returns the sessions the window shows.
func (m *Model) Sessions() []agent.Snapshot {
	return m.sessions
}

// Selected returns the selected session (or the active unsent draft session).
func (m *Model) Selected() (agent.Snapshot, bool) {
	if m.newSession.open && m.selected == draftSessionID {
		return m.draftSnapshot(), true
	}
	for _, s := range m.sessions {
		if s.ID == m.selected {
			return s, true
		}
	}
	return agent.Snapshot{}, false
}

// SetOnSelect registers a callback invoked whenever the selected session
// changes (including after Refresh).
func (m *Model) SetOnSelect(fn func(agent.Snapshot, bool)) {
	m.onSelect = fn
	if fn != nil {
		s, ok := m.Selected()
		fn(s, ok)
	}
}

// Select selects the session with the given ID, if there is one.
func (m *Model) Select(id string) {
	for _, s := range m.sessions {
		if s.ID == id {
			if m.newSession.open && !m.newSession.creating {
				m.newSession = newSessionForm{}
				m.clearDraftComposerState()
			}
			if m.selected != "" && m.selected != id && !isDraftSession(m.selected) {
				m.prevSelected = m.selected
			}
			if m.renamingSessionID != "" && m.renamingSessionID != id {
				m.renamingSessionID = ""
				m.renameSessionFocus = false
			}
			m.keepShown(id)
			m.previewArchived = nil
			m.previewArchivedLoading = false
			m.selected = id
			m.markSeen(id, s.UpdatedAt)
			if len(s.Items) == 0 {
				if loader, ok := m.core.(interface{ EnsureLoaded(string) }); ok {
					loader.EnsureLoaded(id)
				}
			}
			if m.onSelect != nil {
				m.onSelect(s, true)
			}
			return
		}
	}
}

// Refresh reads the sessions from the core again. The selection stays when
// its session still exists and falls back to the first session otherwise;
// the drafts and scroll states of sessions that are gone are dropped.
func (m *Model) Refresh() {
	m.refreshQuotas()
	m.archivedCache = archivedIndexCache{}
	m.sessions = m.core.Sessions()
	live := make(map[string]bool, len(m.sessions)+2)
	activeCwds := make(map[string]bool, len(m.sessions)+2)
	addActiveCwd := func(dir string) {
		if trimmed := strings.TrimSpace(dir); trimmed != "" {
			activeCwds[filepath.Clean(trimmed)] = true
		}
	}
	for _, s := range m.sessions {
		live[s.ID] = true
		addActiveCwd(s.Cwd)
		addActiveCwd(s.Repo)
	}
	if m.newSession.open {
		live[draftSessionID] = true
		addActiveCwd(m.newSession.cwd)
	}
	if m.previewArchived != nil {
		live[m.previewArchived.ID] = true
		addActiveCwd(m.previewArchived.Cwd)
		addActiveCwd(m.previewArchived.Repo)
	}
	for id := range m.transcripts {
		if !live[id] {
			delete(m.transcripts, id)
		}
	}
	for id, ps := range m.ptyTerms {
		if !live[id] {
			if ps != nil {
				for _, tab := range ps.tabs {
					if tab != nil && tab.term != nil {
						_ = tab.term.Close()
					}
				}
			}
			delete(m.ptyTerms, id)
		}
	}
	for id, st := range m.terms {
		if !live[id] {
			if st != nil && st.cancel != nil {
				st.cancel()
				st.cancel = nil
			}
			delete(m.terms, id)
		}
	}
	for id := range m.patches {
		if !live[id] {
			delete(m.patches, id)
		}
	}
	for id, st := range m.suggestions {
		if !live[id] {
			if st != nil && st.cancel != nil {
				st.cancel()
				st.cancel = nil
			}
			delete(m.suggestions, id)
		}
	}
	for id := range m.diffComments {
		if !live[id] {
			delete(m.diffComments, id)
		}
	}
	for id := range m.diffReviewed {
		if !live[id] {
			delete(m.diffReviewed, id)
		}
	}
	pruneBySessionPrefix(m.replyTranslations, live)
	for id := range m.replyAnnotations {
		if !live[id] {
			delete(m.replyAnnotations, id)
		}
	}
	for id := range m.seen {
		if !live[id] {
			delete(m.seen, id)
		}
	}
	for id := range m.historyIdx {
		if !live[id] {
			delete(m.historyIdx, id)
		}
	}
	for id := range m.transcriptLimit {
		if !live[id] {
			delete(m.transcriptLimit, id)
		}
	}
	for k := range m.sessionEnvs {
		if !live[k.id] {
			delete(m.sessionEnvs, k)
		}
	}
	m.latchSessionEnvs()
	pruneBySessionPrefix(m.openTools, live)
	pruneBySessionPrefix(m.openToolGroups, live)
	pruneBySessionPrefix(m.openThinking, live)
	pruneBySessionPrefix(m.openUserMsgs, live)
	pruneBySessionPrefix(m.replyAnnotateDraft, live)
	pruneBySessionPrefix(m.replyAnnotateExcerpt, live)
	pruneBySessionPrefix(m.replyAnnotateOpen, live)
	pruneBySessionPrefix(m.forwardMsgOpen, live)
	for k := range m.forwardMsgQuery {
		if sid, _, ok := strings.Cut(k, "/"); ok {
			if !live[sid] {
				delete(m.forwardMsgQuery, k)
			}
		} else if !live[k] {
			delete(m.forwardMsgQuery, k)
		}
	}
	pruneBySessionPrefix(m.thinkingDur, live)
	pruneBySessionPrefix(m.thinkingStart, live)
	for k := range m.dismissedAsyncQ {
		rest, ok := strings.CutPrefix(k, "async:")
		if !ok {
			delete(m.dismissedAsyncQ, k)
			continue
		}
		sid, _, hasSep := strings.Cut(rest, "/")
		if !hasSep || !live[sid] {
			delete(m.dismissedAsyncQ, k)
		}
	}
	for k := range m.questions {
		if rest, ok := strings.CutPrefix(k, "async:"); ok {
			sid, _, hasSep := strings.Cut(rest, "/")
			if !hasSep || !live[sid] {
				delete(m.questions, k)
			}
		}
	}
	for k := range m.openFiles {
		sid, _, ok := strings.Cut(k, "\x00")
		if !ok || !live[sid] {
			delete(m.openFiles, k)
		}
	}
	pruneLiveMap(m.composerBound, live)
	pruneLiveMap(m.composerLast, live)
	pruneLiveMap(m.pendingDraft, live)
	pruneLiveMap(m.historySaved, live)
	pruneLiveMap(m.searched, live)
	pruneLiveMap(m.contextMenuOpen, live)
	pruneLiveMap(m.plusOpen, live)
	pruneLiveMap(m.sessionMenuOpen, live)
	pruneLiveMap(m.crossReviewOpen, live)
	pruneLiveMap(m.moveDraftOpen, live)
	pruneLiveMap(m.moveDraftQuery, live)
	pruneLiveMap(m.delegateOpen, live)
	pruneLiveMap(m.delegating, live)
	pruneLiveMap(m.snippetOpen, live)
	pruneLiveMap(m.modelMenuOpen, live)
	pruneLiveMap(m.scheduleMenuOpen, live)
	pruneLiveMap(m.quotaPromptDismissed, live)
	pruneLiveMap(m.quotaAutoFailoverDone, live)
	pruneLiveMap(m.turnStarted, live)
	pruneLiveMap(m.editResend, live)
	pruneLiveMap(m.historyEdits, live)
	pruneLiveMap(m.transcriptHold, live)
	pruneLiveMap(m.transcriptFound, live)
	for k := range m.foldedChildren {
		if !live[strings.TrimPrefix(k, "bg:")] {
			delete(m.foldedChildren, k)
		}
	}
	pruneLiveMap(m.foldedSteps, live)
	pruneLiveMap(m.composerTargets, live)
	pruneLiveMap(m.childTreeOverride, live)
	pruneLiveMap(m.followUp, live)
	pruneLiveMap(m.attentionDismissed, live)
	pruneLiveMap(m.retitling, live)
	for k := range m.batchRetitling {
		trimmed := strings.TrimSpace(k)
		if !live[k] && (trimmed == "" || !activeCwds[filepath.Clean(trimmed)]) {
			delete(m.batchRetitling, k)
		}
	}
	pruneLiveMap(m.changesFolded, live)
	pruneLiveMap(m.diffFolded, live)
	for cwd, helperID := range m.helper.sessions {
		if !live[helperID] {
			delete(m.helper.sessions, cwd)
		}
	}
	m.pruneFileIndex(activeCwds)
	m.pruneFileTree(activeCwds)
	m.pruneChromePreview(live)
	m.pruneChecks(live, activeCwds)
	m.pruneScriptCache(activeCwds)
	m.replyCache.prune(live)
	m.toolURLCache.prune(live)
	m.toolGroupURLs.prune(live)
	m.stopVoiceIfGone(live)
	for id, d := range m.drafts {
		// A draft of an archived session waits for it to come back: its
		// text, its pastes and its files.
		if !live[id] && strings.TrimSpace(*d) == "" && len(m.pastedBlocks[id]) == 0 && len(m.attached[id]) == 0 {
			delete(m.drafts, id)
		}
	}
	for id := range m.attached {
		if _, kept := m.drafts[id]; !live[id] && !kept {
			delete(m.attached, id)
		}
	}
	for id := range m.pastedBlocks {
		if _, kept := m.drafts[id]; !live[id] && !kept {
			m.dropPastes(id)
		}
	}
	for id := range m.undonePastes {
		if !live[id] {
			d := m.drafts[id]
			if (d == nil || strings.TrimSpace(*d) == "") && len(m.pastedBlocks[id]) == 0 {
				delete(m.undonePastes, id)
			}
		}
	}
	if !live[m.selected] {
		m.selected = ""
		for _, s := range m.sessions {
			if !isWorkflowWorkerSession(s) {
				m.selected = s.ID
				break
			}
		}
		if m.selected == "" && len(m.sessions) > 0 {
			m.selected = m.sessions[0].ID
		}
	}
	m.look()
	if m.onSelect != nil {
		s, ok := m.Selected()
		m.onSelect(s, ok)
	}
}

// SendDraft sends the selected session's draft and clears it. On failure the
// text stays, so nothing the user typed is lost.
func (m *Model) SendDraft() error {
	s, ok := m.Selected()
	if !ok {
		return ErrNoSession
	}
	return m.sendComposed(s.ID)
}

func (m *Model) sendFrom(id string) error {
	if m.voice.active && m.voice.sessionID == id {
		m.StopVoice()
	}
	if m.runSlash(id) {
		return nil
	}
	return m.sendDraftBody(id)
}

func (m *Model) sendDraftBody(id string) error {
	text, files := m.draft(id), m.attached[id]
	composed := m.applyCompanionInstructions(id, m.composeMessageText(id, *text))
	if isDraftSession(id) {
		return m.sendDraftNewSession(composed, files)
	}
	interruptFirst := m.editResend[id]
	var err error
	switch {
	case interruptFirst:
		err = m.core.InterruptAndSend(id, composed, files)
	case len(files) > 0:
		err = m.core.SendFiles(id, composed, files)
	default:
		err = m.core.Send(id, composed)
	}
	if err != nil {
		return err
	}
	*text = ""
	delete(m.attached, id)
	delete(m.editResend, id)
	m.dropPastes(id)
	if m.followUp[id] || !m.attentionDismissed[id].IsZero() {
		delete(m.followUp, id)
		delete(m.attentionDismissed, id)
		m.saveSidebarAttention()
	}
	m.Refresh()
	return nil
}

// draft returns the composer text of a session.
func (m *Model) draft(id string) *string {
	if d, ok := m.drafts[id]; ok {
		return d
	}
	d := new(string)
	m.drafts[id] = d
	return d
}

// transcript returns the scroll state of a session's transcript.
func (m *Model) transcript(id string) *ui.ListState {
	if st, ok := m.transcripts[id]; ok {
		return st
	}
	st := &ui.ListState{FollowEnd: true, FollowAnimation: &ui.Smooth}
	m.transcripts[id] = st
	return st
}

func pruneLiveMap[V any](m map[string]V, live map[string]bool) {
	for id := range m {
		if !live[id] {
			delete(m, id)
		}
	}
}

// sendFailureMessage says why a message was not sent, in the user's
// language. Details of unexpected errors go to the log, never to the screen:
// they can carry paths or parts of an agent's output.
func sendFailureMessage(err error) string {
	switch {
	case errors.Is(err, errWorkflowMissing):
		return locales.WorkflowMenu() + " · " + locales.SettingsToolNotFound()
	case errors.Is(err, errWorkflowRunning):
		return locales.WfCanvasTitle() + " · " + locales.WfCanvasStatusRunning()
	case errors.Is(err, ErrNoSession):
		return locales.ComposerNoSession()
	case errors.Is(err, app.ErrUnknownSession):
		return locales.ComposerSessionMissing()
	default:
		slog.Warn("send failed", "error", err)
		return locales.ComposerSendFailedDetail()
	}
}

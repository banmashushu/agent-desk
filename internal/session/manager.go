// Package session runs agent sessions: one actor goroutine per session owns
// its state, takes the user's commands and the agent's events from an
// inbox, writes what finished to the store, and then publishes a snapshot.
package session

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/notify"
	"agent-desk/internal/store"
)

// closeWait bounds how long Close waits for sessions to wind down.
const (
	closeWait                      = 2 * time.Second
	defaultIdleTimeout             = 5 * time.Minute
	defaultMaxActiveSubprocesses   = 5
	defaultEagerStartupTranscripts = 12
	evictSlotTimeout               = 2 * time.Second
)

// Options configures a Manager.
type Options struct {
	// Store keeps sessions across restarts. Required.
	Store *store.Sessions
	// Drivers start sessions, by provider.
	Drivers map[agent.Provider]agent.Driver
	Now     func() time.Time
	Logger  *slog.Logger
	// IdleTimeout stops an idle Claude subprocess after this duration so
	// memory is freed; the next message resumes it via --resume. Zero uses
	// defaultIdleTimeout; negative disables eviction.
	IdleTimeout time.Duration
	// MaxActiveSubprocesses caps how many live driver subprocesses may stay
	// open concurrently. When a session starts a new subprocess at or above
	// this cap, the least-recently-used idle subprocess is gracefully closed
	// while keeping its transcript and ProviderID intact for seamless resume.
	// Zero uses defaultMaxActiveSubprocesses; negative disables cap eviction.
	MaxActiveSubprocesses int
	// EagerStartupTranscripts bounds how many of the most recently active
	// sessions read their full JSONL transcript eagerly at startup; older
	// sessions load their transcript lazily on first selection or message.
	// Zero uses defaultEagerStartupTranscripts; negative loads all eagerly.
	EagerStartupTranscripts int
	// MCP gives a session, each time its agent starts, its own way to
	// agent-desk's MCP server, and a function that ends it. It may return
	// nil.
	MCP func(sessionID string) (*agent.MCPServer, func())
	// OnTurnEnded sees a session after each of its turns, however the turn
	// ended: done, failed, stopped or cut off. It runs on the session's
	// goroutine and must not block.
	OnTurnEnded func(agent.Snapshot)
	// OnTurnFinished sees a session once each time a turn of it really
	// ended, with the snapshot of that turn, before anything waiting starts
	// the next one: also when a queued follow-up goes at once, where
	// OnTurnEnded does not run (the session is not idle then). It runs on
	// the session's goroutine, so the next turn waits for it: it must not
	// block.
	OnTurnFinished func(agent.Snapshot)
	// OnSend and OnInterrupt see the user write to, or stop, a session.
	// They must not block.
	OnSend      func(sessionID string)
	OnInterrupt func(sessionID string)
	// OnArchive sees the sessions put away together. It must not block.
	OnArchive func(sessionIDs []string)
	// OnUnarchive sees sessions brought back from the archive. It must not block.
	OnUnarchive func(snaps []agent.Snapshot)
	// BackgroundGrace is how long a session whose background work ended
	// waits for its agent's own turn reporting it; zero means
	// defaultBackgroundGrace.
	BackgroundGrace time.Duration
	// SaveCheckpoint optionally snapshots dir into a hidden git ref before a
	// user turn starts so the user can later revert the workspace to that turn.
	SaveCheckpoint func(ctx context.Context, dir, sessionID, turnID string) (string, error)
	// StartPermission is how the user starts sessions of an agent, which
	// an imported session works with too. Nil means the agent's default.
	StartPermission func(agent.Provider) agent.Permission
	// PromptContext optionally returns a compact project knowledge block
	// prepended only on Turn 1 of a fresh session when sending to the agent,
	// without altering the visible user transcript bubble.
	PromptContext func(projectDir, userText string, files []string) string
}

// Spec describes a new session.
type Spec struct {
	Provider agent.Provider
	Cwd      string
	// Model is the agent's default when empty.
	Model string
	// Effort is the reasoning effort chosen, "" for the default.
	Effort string
	// ServiceTier is the speed tier chosen (e.g. Codex Fast Mode), "" for default.
	ServiceTier string
	// PlanMode starts the session in orthogonal read-only planning mode.
	PlanMode bool
	// ParentID is the session that asked for this one, if an agent did.
	ParentID string
	// WorkflowRunID and WorkflowNodeID tag internal worker sessions created by
	// a workflow run so they stay grouped under the run instead of cluttering
	// the main sidebar.
	WorkflowRunID  string
	WorkflowNodeID string
	// Title names the session; its first message does when empty.
	Title string
	// Permission is how freely the session's agent works; the agent's
	// default when empty.
	Permission agent.Permission
	// Reporting marks a child that owes its parent its result.
	Reporting bool
	// Worktree, Branch and Base name the session's own git worktree, when
	// it works in one; Cwd is then inside Worktree. Repo is the checkout it
	// was cut from.
	Worktree, Branch, Base, Repo string
	// Env are optional extra KEY=VALUE variables from a project environment.
	Env []string
}

// Manager runs every session. Its methods only queue work for a session's
// actor, so they never wait on an agent.
type Manager struct {
	opts    Options
	ctx     context.Context
	cancel  context.CancelFunc
	changes notify.Notifier

	mu        sync.Mutex
	driversMu sync.RWMutex
	drivers   map[agent.Provider]agent.Driver
	actors    map[string]*actor
	// leaving are the actors of sessions being archived, until they stop.
	leaving map[string]*actor
	closed  bool
	// archiving makes archiving and bringing back one at a time.
	archiving sync.Mutex
	// models are the providers' models, fetched in the background.
	models     map[agent.Provider][]agent.Model
	fetching   map[agent.Provider]bool
	modelTried map[agent.Provider]time.Time
	// skills are cached per (provider, cwd), fetched in the background.
	skills map[skillKey]*skillCache
	// permits are the permissions set that snapshots may not show yet.
	permits   map[string]permit
	permitSeq uint64
	// plans are the sessions' own plan modes as of the last change, which
	// hold the sessions under them to plan mode too.
	plans map[string]bool
	// activitySeq breaks LRU ties deterministically when timestamps match.
	activitySeq atomic.Uint64
}

// NewManager loads the stored sessions. Turns that were running when
// agent-desk last stopped count as interrupted.
func NewManager(opts Options) *Manager {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.IdleTimeout == 0 {
		opts.IdleTimeout = defaultIdleTimeout
	}
	if opts.MaxActiveSubprocesses == 0 {
		opts.MaxActiveSubprocesses = defaultMaxActiveSubprocesses
	}
	if opts.BackgroundGrace <= 0 {
		opts.BackgroundGrace = defaultBackgroundGrace
	}
	drivers := make(map[agent.Provider]agent.Driver, len(opts.Drivers))
	for p, d := range opts.Drivers {
		if d != nil {
			drivers[p] = d
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		opts: opts, ctx: ctx, cancel: cancel, drivers: drivers,
		actors: map[string]*actor{}, leaving: map[string]*actor{}, permits: map[string]permit{}, plans: map[string]bool{},
		models: map[agent.Provider][]agent.Model{}, fetching: map[agent.Provider]bool{}, modelTried: map[agent.Provider]time.Time{},
	}
	var active []store.SessionMeta
	for _, saved := range opts.Store.List() {
		if !saved.Archived {
			active = append(active, saved)
		}
	}
	m.loadActiveClamped(active)
	return m
}

// loadActiveClamped starts actors for all active stored sessions in
// parent-first order, clamping any child whose stored permission exceeds its
// active ancestor's permission (e.g. after a crash or shutdown during
// downgrade/unarchive).
func (m *Manager) loadActiveClamped(active []store.SessionMeta) {
	if len(active) == 0 {
		return
	}
	byID := make(map[string]store.SessionMeta, len(active))
	kids := make(map[string][]store.SessionMeta, len(active))
	for _, sm := range active {
		byID[sm.ID] = sm
	}
	var ordered []store.SessionMeta
	seen := make(map[string]bool, len(active))
	for _, sm := range active {
		if sm.ParentID == "" {
			ordered = append(ordered, sm)
			seen[sm.ID] = true
		} else if _, ok := byID[sm.ParentID]; !ok {
			ordered = append(ordered, sm)
			seen[sm.ID] = true
		} else {
			kids[sm.ParentID] = append(kids[sm.ParentID], sm)
		}
	}
	for i := 0; i < len(ordered); i++ {
		for _, k := range kids[ordered[i].ID] {
			if !seen[k.ID] {
				seen[k.ID] = true
				ordered = append(ordered, k)
			}
		}
	}
	for _, sm := range active {
		if !seen[sm.ID] {
			ordered = append(ordered, sm)
		}
	}
	eagerLimit := m.opts.EagerStartupTranscripts
	if eagerLimit == 0 {
		eagerLimit = defaultEagerStartupTranscripts
	}
	eager := make(map[string]bool, len(active))
	if eagerLimit < 0 {
		for _, sm := range active {
			eager[sm.ID] = true
		}
	} else {
		// active is already sorted newest UpdatedAt first; eagerly load the
		// top recent sessions, plus pinned or interrupted sessions and any
		// children of eager roots.
		recent := 0
		for _, sm := range active {
			if sm.Pinned || sm.Status.Busy() || recent < eagerLimit {
				eager[sm.ID] = true
				if sm.ParentID == "" {
					recent++
				}
			}
		}
		for _, sm := range ordered {
			if sm.ParentID != "" && eager[sm.ParentID] {
				eager[sm.ID] = true
			}
		}
	}

	limit := make(map[string]int, len(ordered))
	for _, saved := range ordered {
		meta := saved
		if meta.Status.Busy() {
			meta.Status = agent.StatusInterrupted
		}
		perm := agent.FitPermission(meta.Provider, meta.Permission)
		free := agent.Freedom(meta.Provider, perm)
		if parentLimit, ok := limit[meta.ParentID]; ok {
			if free > parentLimit {
				perm = agent.Within(meta.Provider, parentLimit)
				free = agent.Freedom(meta.Provider, perm)
			}
			free = min(free, parentLimit)
		}
		meta.Permission = perm
		limit[meta.ID] = free
		if eager[saved.ID] {
			items, skipped, err := m.opts.Store.Items(saved.ID)
			if err != nil {
				m.opts.Logger.Warn("session: could not read a transcript", "session", saved.ID, "error", err)
			}
			if skipped > 0 {
				m.opts.Logger.Warn("session: skipped unreadable transcript lines", "session", saved.ID, "lines", skipped)
			}
			m.add(meta, saved, items)
		} else {
			m.addLazy(meta, saved)
		}
	}
}

// EnsureLoaded triggers on-demand transcript loading for a lazily initialized
// session actor and publishes its full snapshot once read.
func (m *Manager) EnsureLoaded(sessionID string) {
	if sessionID == "" {
		return
	}
	_ = m.queue(sessionID, cmdLoadTranscript{})
}

// load starts the actor of a stored session, with its transcript. Turns
// that were running when the session was stored count as interrupted.
func (m *Manager) load(saved store.SessionMeta) *actor {
	items, skipped, err := m.opts.Store.Items(saved.ID)
	if err != nil {
		m.opts.Logger.Warn("session: could not read a transcript", "session", saved.ID, "error", err)
	}
	if skipped > 0 {
		m.opts.Logger.Warn("session: skipped unreadable transcript lines", "session", saved.ID, "lines", skipped)
	}
	meta := saved
	if meta.Status.Busy() {
		meta.Status = agent.StatusInterrupted
	}
	meta.Permission = agent.FitPermission(meta.Provider, meta.Permission)
	return m.add(meta, saved, items)
}

func (m *Manager) driver(p agent.Provider) agent.Driver {
	m.driversMu.RLock()
	d := m.drivers[p]
	m.driversMu.RUnlock()
	return d
}

// RegisterDriver hot-plugs a driver for provider p at runtime and notifies
// subscribers so the UI immediately offers p without restarting.
func (m *Manager) RegisterDriver(p agent.Provider, d agent.Driver) {
	if !p.Valid() || d == nil {
		return
	}
	m.driversMu.Lock()
	m.drivers[p] = d
	m.driversMu.Unlock()
	m.mu.Lock()
	delete(m.models, p)
	delete(m.modelTried, p)
	m.mu.Unlock()
	m.changes.Notify()
}

// UnregisterDriver removes a non-built-in driver for provider p at runtime.
func (m *Manager) UnregisterDriver(p agent.Provider) {
	m.driversMu.Lock()
	_, existed := m.drivers[p]
	delete(m.drivers, p)
	m.driversMu.Unlock()
	if existed {
		m.mu.Lock()
		delete(m.models, p)
		delete(m.modelTried, p)
		m.mu.Unlock()
		m.changes.Notify()
	}
}

// Providers returns the agents with a registered driver: built-ins first
// (Codex, Claude, Antigravity), followed by auto-discovered & custom agents
// sorted alphabetically.
func (m *Manager) Providers() []agent.Provider {
	m.driversMu.RLock()
	defer m.driversMu.RUnlock()
	out := make([]agent.Provider, 0, len(m.drivers))
	seen := make(map[agent.Provider]bool, 3)
	for _, p := range []agent.Provider{agent.Codex, agent.Claude, agent.Antigravity} {
		if m.drivers[p] != nil {
			out = append(out, p)
			seen[p] = true
		}
	}
	var extra []agent.Provider
	for p, d := range m.drivers {
		if d != nil && !seen[p] {
			extra = append(extra, p)
		}
	}
	slices.Sort(extra)
	return append(out, extra...)
}

// NewSession creates an idle session of the given agent in cwd. An empty
// model means the agent's default.
func (m *Manager) NewSession(p agent.Provider, cwd, model string) (string, error) {
	return m.Create(Spec{Provider: p, Cwd: cwd, Model: model})
}

// Create creates an idle session as spec says.
func (m *Manager) Create(spec Spec) (string, error) {
	if m.driver(spec.Provider) == nil {
		return "", fmt.Errorf("session: no driver for %q", spec.Provider)
	}
	if !filepath.IsAbs(spec.Cwd) {
		return "", fmt.Errorf("session: working directory %q is not absolute", spec.Cwd)
	}
	if spec.Model != "" && !modelRE.MatchString(spec.Model) {
		return "", fmt.Errorf("session: model %q is not a model name", spec.Model)
	}
	if spec.ParentID != "" {
		if _, err := m.actor(spec.ParentID); err != nil {
			return "", err
		}
	}
	now := m.opts.Now()
	meta := store.SessionMeta{
		ID: newID(), Title: spec.Title, Provider: spec.Provider, Model: spec.Model, ModelChoice: spec.Model,
		Effort: spec.Effort, ServiceTier: spec.ServiceTier, PlanMode: spec.PlanMode, Cwd: filepath.Clean(spec.Cwd),
		ParentID: spec.ParentID, WorkflowRunID: spec.WorkflowRunID, WorkflowNodeID: spec.WorkflowNodeID,
		Permission: agent.FitPermission(spec.Provider, spec.Permission), Reporting: spec.Reporting,
		Worktree: spec.Worktree, Branch: spec.Branch, Base: spec.Base, Repo: spec.Repo, EnvText: strings.Join(spec.Env, "\n"),
		Status: agent.StatusIdle, CreatedAt: now, UpdatedAt: now,
		ContextPending: true, // its first real message gets the project's knowledge
	}
	if !m.addChild(meta) {
		return "", fmt.Errorf("session: new session: %w", agent.ErrClosed)
	}
	m.changes.Notify()
	return meta.ID, nil
}

// addChild starts the actor of a new session, held to its parent's
// permission as it is now: the parent may have come down since the spec
// was written, and its change reached the sessions under it then.
func (m *Manager) addChild(meta store.SessionMeta) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if parent, ok := m.actors[meta.ParentID]; ok {
		most := m.mostLocked(parent, meta.Provider)
		if agent.Freedom(meta.Provider, meta.Permission) > agent.Freedom(meta.Provider, most) {
			meta.Permission = most
		}
	}
	return m.addLocked(meta, store.SessionMeta{}, nil) != nil
}

// add starts an actor for a session. saved is the session as stored, so
// the actor writes what differs. It returns nil once the manager closed.
func (m *Manager) add(meta, saved store.SessionMeta, items []agent.Item) *actor {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.addLocked(meta, saved, items)
}

func (m *Manager) addLazy(meta, saved store.SessionMeta) *actor {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	a := newActor(m, meta, saved, nil)
	a.itemsUnloaded = true
	a.unloaded.Store(true)
	m.plans[meta.ID] = meta.PlanMode
	if parent, ok := m.actors[meta.ParentID]; ok && m.inPlanLocked(parent) {
		a.inheritedPlan = true
		snap := a.snapshot()
		a.published.Store(&snap)
	}
	m.actors[meta.ID] = a
	go a.run(m.ctx)
	return a
}

// addLocked is add with m.mu held.
func (m *Manager) addLocked(meta, saved store.SessionMeta, items []agent.Item) *actor {
	if m.closed {
		return nil
	}
	a := newActor(m, meta, saved, items)
	m.plans[meta.ID] = meta.PlanMode
	if parent, ok := m.actors[meta.ParentID]; ok && m.inPlanLocked(parent) {
		// Started under a session that plans: it plans too, from its
		// first turn, keeping its own permission for when the plan ends.
		a.inheritedPlan = true
		snap := a.snapshot()
		a.published.Store(&snap)
	}
	m.actors[meta.ID] = a
	go a.run(m.ctx)
	return a
}

// Sessions returns every session, newest activity first.
func (m *Manager) Sessions() []agent.Snapshot {
	m.mu.Lock()
	out := make([]agent.Snapshot, 0, len(m.actors))
	for _, a := range m.actors {
		out = append(out, *a.published.Load())
	}
	m.mu.Unlock()
	slices.SortFunc(out, func(a, b agent.Snapshot) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// UsageSnapshots includes active and archived sessions in spend estimates,
// including sessions moving between the two. Each session is counted once.
func (m *Manager) UsageSnapshots() []agent.Snapshot {
	m.mu.Lock()
	live := maps.Clone(m.leaving)
	maps.Copy(live, m.actors)
	m.mu.Unlock()

	saved := m.opts.Store.List()
	out := make([]agent.Snapshot, 0, len(saved))
	for _, a := range live {
		out = append(out, *a.published.Load())
	}
	for _, meta := range saved {
		if live[meta.ID] == nil {
			out = append(out, metaSnapshot(meta))
		}
	}
	return out
}

// Send sends the user's text to a session, starting or resuming its agent
// when needed. Failures show in the session as notes.
func (m *Manager) Send(sessionID, text string) error {
	return m.SendFiles(sessionID, text, nil)
}

// SendFiles sends the user's text with the files they attached, by
// absolute path; files alone make a message too.
func (m *Manager) SendFiles(sessionID, text string, files []string) error {
	out, err := newOutgoing(text, files)
	if err != nil {
		return err
	}
	if _, err := m.actor(sessionID); err != nil {
		return err
	}
	if m.opts.OnSend != nil {
		m.opts.OnSend(sessionID)
	}
	return m.queue(sessionID, cmdSend(out))
}

// InterruptAndSend stops any running turn in sessionID and immediately sends
// text (with optional files) once the interrupted turn finishes. If the
// session is idle, it behaves like SendFiles.
func (m *Manager) InterruptAndSend(sessionID, text string, files []string) error {
	out, err := newOutgoing(text, files)
	if err != nil {
		return err
	}
	if _, err := m.actor(sessionID); err != nil {
		return err
	}
	// Written down before it is taken: once this returns nil, the message
	// survives the agent going away and agent-desk stopping.
	rid := newID()
	out.itemID = resendItemID(rid)
	if _, err := m.keepResend(sessionID, rid, out); err != nil {
		return err
	}
	if m.opts.OnSend != nil {
		m.opts.OnSend(sessionID)
	}
	if err := m.queue(sessionID, cmdInterruptAndSend{out: out, resendID: rid}); err != nil {
		_ = m.opts.Store.RemoveResend(sessionID, rid)
		return err
	}
	return nil
}

// Deliver hands text to a session's agent as a message agent-desk sends,
// such as a task or a child's result. notes show it in the transcript, in
// place of a message from the user.
func (m *Manager) Deliver(sessionID string, notes []agent.Item, text string) error {
	return m.DeliverWithAck(sessionID, notes, text, nil)
}

// DeliverWithAck behaves like Deliver and invokes onPersisted only after
// notes have been durably appended to sessionID's transcript.
func (m *Manager) DeliverWithAck(sessionID string, notes []agent.Item, text string, onPersisted func()) error {
	if strings.TrimSpace(text) == "" {
		return agent.ErrEmptyMessage
	}
	return m.queue(sessionID, cmdDeliver{notes: slices.Clone(notes), text: text, onPersisted: onPersisted})
}

// Interrupt stops a session's running turn. Those who watch hear of the
// stop before it is queued, so nothing they deliver meanwhile wakes the
// session again.
func (m *Manager) Interrupt(sessionID string) error {
	if _, err := m.actor(sessionID); err != nil {
		return err
	}
	m.stopping(sessionID)
	return m.queue(sessionID, cmdInterrupt{})
}

// Compact asks a session's agent to compact its conversation context.
func (m *Manager) Compact(sessionID string) error {
	return m.queue(sessionID, cmdCompact{})
}

// CancelQueued removes a queued follow-up message before it is sent.
func (m *Manager) CancelQueued(sessionID, queueID string) error {
	return m.queue(sessionID, cmdCancelQueued{queueID: queueID})
}

// SendQueuedNow interrupts the running turn (if any) and sends the queued
// follow-up message immediately once the interrupted turn ends.
// The user's own message is written down before it is taken, as
// InterruptAndSend's, under a record ID fixed by its queue ID: clicking it
// again, or after a restart brought it back, names the same record. One kept
// already has its record; one agent-desk delivered (a task, a child's result)
// is not the user's to keep, and gets none.
func (m *Manager) SendQueuedNow(sessionID, queueID string) error {
	a, err := m.actor(sessionID)
	if err != nil {
		return err
	}
	rid, fresh := "", false
	for _, q := range a.published.Load().Queued {
		if q.ID != queueID {
			continue
		}
		r, kept := queuedResendID(queueID)
		if kept || q.Kept || !q.FromUser {
			break
		}
		out, err := newOutgoing(q.Text, q.Files)
		if err != nil {
			break // nothing a user could send: the actor sorts it out
		}
		// Its row: the one it has when recorded already, else the one it
		// gets under this record.
		out.itemID = q.ItemID
		if out.itemID == "" {
			out.itemID = resendItemID(r)
		}
		if fresh, err = m.keepResend(sessionID, r, out); err != nil {
			return err
		}
		rid = r
		break
	}
	if err := m.queue(sessionID, cmdSendQueuedNow{queueID: queueID, resendID: rid, fresh: fresh}); err != nil {
		// Only a record this click made is nobody else's: an earlier
		// click's may be of a message on its way, shown at the next start.
		if fresh {
			_ = m.opts.Store.RemoveResend(sessionID, rid)
		}
		return err
	}
	return nil
}

func (m *Manager) stopping(sessionID string) {
	if m.opts.OnInterrupt != nil {
		m.opts.OnInterrupt(sessionID)
	}
}

// Assigned notes that a child owes its parent a result again, as after
// its parent gave it another task.
func (m *Manager) Assigned(sessionID string) error {
	return m.queue(sessionID, cmdAssigned{})
}

// Reported notes that a child's result reached its parent.
func (m *Manager) Reported(sessionID string) error {
	return m.queue(sessionID, cmdReported{})
}

// QueuePendingReport persists a completed delegated report on a child session
// until its parent durably records it.
func (m *Manager) QueuePendingReport(sessionID string, rep agent.PendingReport) error {
	return m.queue(sessionID, cmdQueueReport{rep: rep})
}

// AckPendingReport removes one durably persisted report from a child session,
// clearing Reporting only when clearReporting is true and no other persisted
// reports remain.
func (m *Manager) AckPendingReport(sessionID, reportID string, clearReporting bool) error {
	return m.queue(sessionID, cmdAckReport{reportID: reportID, clearReporting: clearReporting})
}

// CancelPendingDelivery removes queued child-result deliveries for childIDs
// from parentID's in-memory pending queue before they wake parentID.
func (m *Manager) CancelPendingDelivery(parentID string, childIDs []string) error {
	if len(childIDs) == 0 {
		return nil
	}
	return m.queue(parentID, cmdCancelDelivery{childIDs: slices.Clone(childIDs)})
}

// Record adds notes to a session's transcript without waking its agent.
func (m *Manager) Record(sessionID string, notes []agent.Item) error {
	return m.RecordWithAck(sessionID, notes, nil)
}

// RecordWithAck adds notes to a session's transcript and invokes onPersisted
// once the notes have been durably written.
func (m *Manager) RecordWithAck(sessionID string, notes []agent.Item, onPersisted func()) error {
	return m.queue(sessionID, cmdDeliver{notes: slices.Clone(notes), onPersisted: onPersisted})
}

// Respond answers one of a session's waiting approvals.
func (m *Manager) Respond(sessionID, approvalID string, d agent.Decision) error {
	a, err := m.actor(sessionID)
	if err != nil {
		return err
	}
	if !d.Valid() {
		return fmt.Errorf("session: unknown decision %q", d)
	}
	snap := a.published.Load()
	i := slices.IndexFunc(snap.Approvals, func(x agent.Approval) bool { return x.ID == approvalID })
	if i < 0 {
		return agent.ErrNoApproval
	}
	if !snap.Approvals[i].Offers(d) {
		return fmt.Errorf("session: approval %s does not offer %q", approvalID, d)
	}
	if d == agent.DenyAndStop {
		m.stopping(sessionID) // the user stops the turn too
	}
	return m.queue(sessionID, cmdRespond{approvalID: approvalID, decision: d})
}

// Answer submits the user's answers to a waiting ApprovalQuestion.
func (m *Manager) Answer(sessionID, approvalID string, answers map[string][]string) error {
	a, err := m.actor(sessionID)
	if err != nil {
		return err
	}
	snap := a.published.Load()
	i := slices.IndexFunc(snap.Approvals, func(x agent.Approval) bool { return x.ID == approvalID })
	if i < 0 {
		return agent.ErrNoApproval
	}
	if snap.Approvals[i].Kind != agent.ApprovalQuestion {
		return fmt.Errorf("session: approval %s is not a question", approvalID)
	}
	cp := make(map[string][]string, len(answers))
	for k, v := range answers {
		cp[k] = slices.Clone(v)
	}
	return m.queue(sessionID, cmdAnswer{approvalID: approvalID, answers: cp})
}

// Subscribe calls fn after any session changes; fn must not block.
func (m *Manager) Subscribe(fn func()) (cancel func()) {
	return m.changes.Subscribe(fn)
}

// Close ends every session: running turns count as interrupted, and their
// agents' sessions are closed. Closing twice is fine.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	actors := make([]*actor, 0, len(m.actors)+len(m.leaving))
	for _, a := range m.actors {
		actors = append(actors, a)
	}
	// Sessions being archived finish writing themselves down too.
	for _, a := range m.leaving {
		actors = append(actors, a)
	}
	m.mu.Unlock()

	for _, a := range actors {
		a.inbox.push(cmdClose{})
		a.inbox.close()
	}
	// Abort calls in flight, such as a slow start, so the actors get to close.
	m.cancel()
	deadline := time.After(closeWait)
	for _, a := range actors {
		select {
		case <-a.done:
		case <-deadline:
			m.opts.Logger.Warn("session: a session did not close in time", "session", a.id)
			return
		}
	}
}

// queue hands msg to a session's actor. It holds the manager's lock while
// it does, so archiving, which takes the lock too, sees every message
// queued before it, and none comes after.
func (m *Manager) queue(sessionID string, msg any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.actors[sessionID]
	if !ok {
		return fmt.Errorf("%w: %q", agent.ErrUnknownSession, sessionID)
	}
	counted := startsWork(msg)
	if counted {
		a.pendingWork.Add(1)
	}
	if !a.inbox.push(msg) {
		if counted {
			a.pendingWork.Add(-1)
		}
		return agent.ErrClosed
	}
	return nil
}

func (m *Manager) actor(id string) (*actor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.actors[id]
	if !ok {
		return nil, fmt.Errorf("%w: %q", agent.ErrUnknownSession, id)
	}
	return a, nil
}

// acquireSubprocessSlot ensures fewer than MaxActiveSubprocesses other actors
// hold a live driver subprocess before requestingID spawns a new one. If at or
// above the cap, it evicts the least-recently-used idle subprocesses without
// holding m.mu across actor messaging, and never kills actively busy turns.
func (m *Manager) acquireSubprocessSlot(ctx context.Context, requestingID string) {
	maxActive := m.opts.MaxActiveSubprocesses
	if maxActive <= 0 {
		return
	}
	tried := map[string]bool{}
	for {
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		actors := make([]*actor, 0, len(m.actors))
		for _, a := range m.actors {
			actors = append(actors, a)
		}
		m.mu.Unlock()

		liveCount := 0
		var victim *actor
		var victimTime time.Time
		var victimSeq uint64

		for _, a := range actors {
			if a.id == requestingID {
				continue
			}
			st := a.procState.Load()
			if st == nil || !st.liveProc {
				continue
			}
			liveCount++
			if !st.evictable || a.pendingWork.Load() > 0 || tried[a.id] {
				continue
			}
			if victim == nil || st.lastActive.Before(victimTime) ||
				(st.lastActive.Equal(victimTime) && st.activeSeq < victimSeq) {
				victim = a
				victimTime = st.lastActive
				victimSeq = st.activeSeq
			}
		}

		if liveCount < maxActive {
			return
		}
		if victim == nil {
			m.opts.Logger.Info("session: all live subprocesses are busy; proceeding above concurrency cap",
				"requesting", requestingID, "live", liveCount, "max", maxActive)
			return
		}
		tried[victim.id] = true
		if victim.evictIfIdle(ctx) {
			m.opts.Logger.Debug("session: evicted LRU idle subprocess for concurrency slot",
				"evicted", victim.id, "requesting", requestingID, "max", maxActive)
		}
	}
}

// newID returns a random ID that is safe as a file name.
func newID() string { return strings.ToLower(rand.Text()) }

// titleFrom names a session after the user's explicit title (first line, up to 60 runes).
func titleFrom(text string) string {
	const max = 60
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > max {
		return string(r[:max]) + "…"
	}
	return line
}

package codex

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
)

// Sessions run with Codex's defaults for a supervised agent: it asks before
// leaving the workspace or the sandbox, and may write inside the workspace.
// Its questions come to the user, whatever the user's Codex configuration
// says, unless the user chose auto for the session.
const (
	approvalPolicy    = "on-request"
	sandboxMode       = "workspace-write"
	approvalsReviewer = "user"
	// A thread that asks does so before every change and every command
	// that is not plainly safe. Its sandbox may write, so file changes come
	// to the user as questions: in a read-only one Codex gives them up
	// unasked.
	restrictedPolicy  = "untrusted"
	restrictedSandbox = "workspace-write"
	planSandbox       = "read-only"
)

var errNoServer = errors.New("codex: the app server is not running")

// ClientFunc returns the client of the running app server, waiting for one
// that is starting as long as ctx allows.
type ClientFunc func(ctx context.Context) (*Client, error)

// Driver runs Codex sessions as threads of one app server.
type Driver struct {
	client ClientFunc

	mu sync.Mutex
	// efforts are the models' default efforts, by model, and listedDefault
	// the model Codex marks as its default, as last listed.
	efforts        map[string]string
	listedDefault  string
	skillsByCwd    map[string][]agent.Skill
	skillsCwdOrder []string
}

var (
	_ agent.Driver      = (*Driver)(nil)
	_ agent.Forker      = (*Driver)(nil)
	_ agent.ModelLister = (*Driver)(nil)
	_ agent.SkillLister = (*Driver)(nil)
)

// NewDriver returns a driver that reaches the app server through client.
func NewDriver(client ClientFunc) *Driver {
	return &Driver{client: client}
}

// Start begins a new thread.
func (d *Driver) Start(ctx context.Context, opts agent.StartOptions) (agent.Session, error) {
	return d.open(ctx, "thread/start", threadParams(opts), opts)
}

// Resume reopens the thread with the given ID. The server keeps the
// thread's history, so its turns are not sent again.
func (d *Driver) Resume(ctx context.Context, threadID string, opts agent.StartOptions) (agent.Session, error) {
	if threadID == "" {
		return nil, errors.New("codex: resume needs a thread ID")
	}
	params := threadParams(opts)
	params["threadId"] = threadID
	params["excludeTurns"] = true
	return d.open(ctx, "thread/resume", params, opts)
}

// Fork branches a new thread from an existing thread ID.
func (d *Driver) Fork(ctx context.Context, threadID string, opts agent.StartOptions) (agent.Session, error) {
	if threadID == "" {
		return nil, errors.New("codex: fork needs a thread ID")
	}
	params := threadParams(opts)
	params["threadId"] = threadID
	return d.open(ctx, "thread/fork", params, opts)
}

func threadParams(opts agent.StartOptions) map[string]any {
	params := map[string]any{
		"approvalPolicy": approvalPolicy, "sandbox": sandboxMode, "approvalsReviewer": approvalsReviewer,
	}
	if asksForEverything(opts.Permission) {
		params["approvalPolicy"], params["sandbox"] = restrictedPolicy, restrictedSandbox
	}
	if opts.PlanMode || opts.Permission == agent.PermissionPlan {
		params["sandbox"] = planSandbox
	}
	params["approvalsReviewer"] = reviewer(opts.Permission)
	if opts.Cwd != "" {
		params["cwd"] = opts.Cwd
	}
	if opts.Model != "" {
		params["model"] = opts.Model
	}
	if opts.ServiceTier != "" {
		params["serviceTier"] = opts.ServiceTier
	}
	if m := opts.MCP; m != nil {
		// The thread alone gets this server, with the session's own token.
		params["config"] = map[string]any{"mcp_servers": map[string]any{
			m.Name: map[string]any{"url": m.URL, "http_headers": map[string]string{"Authorization": "Bearer " + m.Token}},
		}}
	}
	return params
}

func (d *Driver) open(ctx context.Context, method string, params map[string]any, opts agent.StartOptions) (agent.Session, error) {
	c, err := d.client(ctx)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errNoServer
	}
	var res struct {
		Thread struct {
			ID  string `json:"id"`
			Cwd string `json:"cwd"`
		} `json:"thread"`
		Model       string `json:"model"`
		Effort      string `json:"reasoningEffort"`
		ServiceTier string `json:"serviceTier"`
		Cwd         string `json:"cwd"`
	}
	if err := c.call(ctx, method, params, &res); err != nil {
		return nil, heldElsewhere(err)
	}
	if res.Thread.ID == "" {
		return nil, fmt.Errorf("codex: %s: no thread in the answer", method)
	}
	cwd := firstNonEmpty(res.Cwd, res.Thread.Cwd, opts.Cwd)
	t := newThread(c, res.Thread.ID, cwd, opts.OnEvent)
	// thread/start took the model; only the effort goes with each turn.
	t.activeModel = firstNonEmpty(opts.Model, res.Model)
	t.activePermission = opts.Permission
	t.effort = opts.Effort
	t.serviceTier = firstNonEmpty(opts.ServiceTier, res.ServiceTier)
	t.overridden = opts.Model != "" || opts.Effort != ""
	if opts.PlanMode || opts.Permission == agent.PermissionPlan {
		t.planMode = true
		t.planModeTouched = true
	}
	if opts.Model == "" {
		// Started on the default: the default is what it started with.
		t.defModel, t.defEffort = res.Model, res.Effort
	}
	t.effortOf, t.defaults, t.skills = d.defaultEffort, d.configuredDefault, d.cachedSkills
	if err := c.register(t); err != nil {
		return nil, err
	}
	t.emit(agent.SessionStarted{ProviderID: t.id, Model: res.Model, ServiceTier: t.serviceTier})
	return t, nil
}

// thread is one session: a Codex thread on the shared app server.
type thread struct {
	client  *Client
	id      string
	cwd     string
	onEvent func(agent.Event)

	mu     sync.Mutex
	closed bool
	turnID string // the running turn, if any
	// compacting is set from asking to compact until the turn that does it
	// starts; stopCompact is set when the user stopped it before then, so
	// that turn is interrupted as soon as its ID is known.
	compacting, stopCompact bool
	model                   string // asked for on each turn; the default when empty
	activeModel             string // effective model of the thread, for collaborationMode
	effort                  string
	serviceTier             string
	// defModel and defEffort are what the thread started with; overridden
	// is set once a turn asked for something else, which holds for the
	// turns after it, so going back to the default must ask for it.
	defModel, defEffort string
	overridden          bool
	effortOf            func(ctx context.Context, model string) string
	defaults            func(ctx context.Context, cwd string) (model, effort string)
	skills              func(cwd string) []agent.Skill
	endedTurn           string // the last turn that ended
	started             map[string]agent.Item
	// reasoning tracks streaming reasoning items and their accumulated text
	// so an empty final item/completed still closes the streamed thinking block.
	reasoning   map[string]string
	subagents   map[string]codexSubagent
	subagentSeq int
	pending     map[string]*waiting
	// settled are requests the server resolved before they were handled:
	// requests run on their own goroutines, so one can lag behind the
	// notifications that follow it.
	settled map[string]bool
	// permission is asked for on each turn once the user changed it.
	permission agent.Permission
	// activePermission is the effective permission of the current turn
	// (initialized from StartOptions.Permission and updated when a change
	// takes effect).
	activePermission agent.Permission
	// allowedTools remembers MCP tools ("server.tool") approved with
	// AllowForSession during this thread.
	allowedTools map[string]bool
	// planMode toggles Codex's native Plan collaboration mode + readOnly
	// sandbox independently of permission; planModeSent tracks whether an
	// earlier turn entered plan mode so exiting sends collaborationMode=default.
	planMode, planModeTouched, planModeSent bool
}

// pendingReply is the user's decision or question answers for a waiting
// server request.
type pendingReply struct {
	decision agent.Decision
	answers  map[string][]string
}

// waiting is an approval or question request blocked on the user.
type waiting struct {
	kind      agent.ApprovalKind
	params    approvalParams
	approval  agent.Approval
	requestID string
	answer    chan pendingReply
}

var (
	_ agent.Session             = (*thread)(nil)
	_ agent.ModelSwitcher       = (*thread)(nil)
	_ agent.ServiceTierSwitcher = (*thread)(nil)
	_ agent.AnswerResponder     = (*thread)(nil)
	_ agent.Compacter           = (*thread)(nil)
)

func newThread(c *Client, id, cwd string, onEvent func(agent.Event)) *thread {
	if onEvent == nil {
		onEvent = func(agent.Event) {}
	}
	return &thread{
		client: c, id: id, cwd: cwd, onEvent: onEvent,
		started: map[string]agent.Item{}, reasoning: map[string]string{}, subagents: map[string]codexSubagent{}, pending: map[string]*waiting{}, settled: map[string]bool{}, allowedTools: map[string]bool{},
	}
}

// turnParams starts a turn with the chosen model and effort, which hold for
// the turns after it as well.
func (t *thread) turnParams(input []map[string]any) map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()
	params := map[string]any{"threadId": t.id, "input": input}
	if t.model != "" {
		params["model"] = t.model
	}
	if t.effort != "" {
		params["effort"] = t.effort
	}
	if t.serviceTier != "" {
		params["serviceTier"] = t.serviceTier
	}
	if t.permission != "" {
		t.activePermission = t.permission
		params["approvalPolicy"], params["sandboxPolicy"] = turnPolicy(t.permission)
		params["approvalsReviewer"] = reviewer(t.permission)
	}
	if t.planMode || t.permission == agent.PermissionPlan {
		params["sandboxPolicy"] = map[string]any{"type": "readOnly"}
		if modeModel := firstNonEmpty(t.model, t.activeModel, t.defModel); modeModel != "" {
			params["collaborationMode"] = collaborationModeParam("plan", modeModel, firstNonEmpty(t.effort, t.defEffort))
		}
		t.planModeSent = true
	} else if t.planModeSent || t.planModeTouched {
		if t.permission == "" {
			params["sandboxPolicy"] = map[string]any{"type": "workspaceWrite"}
		}
		if modeModel := firstNonEmpty(t.model, t.activeModel, t.defModel); modeModel != "" {
			params["collaborationMode"] = collaborationModeParam("default", modeModel, firstNonEmpty(t.effort, t.defEffort))
		}
		t.planModeSent = false
		t.planModeTouched = false
	}
	return params
}

// SetModel chooses the model and effort of the next turn. Codex keeps a
// turn's choice for the turns after it, so going back to "" asks for the
// default explicitly: what the thread started on, or else what the user's
// configuration says; and for the model's own default effort.
func (t *thread) SetModel(ctx context.Context, model, effort string) error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return agent.ErrClosed
	}
	if model == "" && effort == "" && !t.overridden {
		t.mu.Unlock()
		return nil // nothing was changed: the defaults hold as they are
	}
	t.mu.Unlock()
	m, e := t.resolve(ctx, model, effort)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return agent.ErrClosed
	}
	t.model, t.effort, t.overridden = m, e, true
	if m != "" {
		t.activeModel = m
		t.emitLocked(agent.SessionStarted{ProviderID: t.id, Model: m})
	}
	return nil
}

// SetServiceTier switches the thread's speed tier (e.g. "priority"/"fast" for
// Fast Mode or "default" for standard speed) from the next turn onward.
func (t *thread) SetServiceTier(_ context.Context, tier string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return agent.ErrClosed
	}
	t.serviceTier = tier
	return nil
}
func (t *thread) resolve(ctx context.Context, model, effort string) (string, string) {
	t.mu.Lock()
	m, e := model, effort
	defModel, defEffort, cwd := t.defModel, t.defEffort, t.cwd
	effortOf, defaults := t.effortOf, t.defaults
	t.mu.Unlock()
	if m == "" {
		m = defModel
		if e == "" {
			e = defEffort
		}
		if m == "" && defaults != nil {
			cm, ce := defaults(ctx, cwd)
			m = cm
			if e == "" {
				e = ce
			}
		}
	}
	if e == "" && effortOf != nil && m != "" {
		e = effortOf(ctx, m)
	}
	return m, e
}

// Interrupt stops the running turn; it does nothing between turns.
func (t *thread) Interrupt(ctx context.Context) error {
	t.mu.Lock()
	closed, running := t.closed, t.turnID
	t.mu.Unlock()
	if closed {
		return agent.ErrClosed
	}
	if running == "" {
		t.mu.Lock()
		t.stopCompact = t.compacting // its turn has yet to start: stop it then
		t.mu.Unlock()
		return nil
	}
	return t.interruptTurn(ctx, running)
}

func (t *thread) interruptTurn(ctx context.Context, turnID string) error {
	return t.client.call(ctx, "turn/interrupt", map[string]any{"threadId": t.id, "turnId": turnID}, nil)
}

// interruptLate interrupts the compaction turn the user stopped before it
// started. It runs off the connection's reading goroutine, which the
// call's reply needs.
func (t *thread) interruptLate(turnID string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), lateInterruptTimeout)
		defer cancel()
		_ = t.interruptTurn(ctx, turnID) // a turn that ended meanwhile needs none
	}()
}

// lateInterruptTimeout bounds interrupting a compaction stopped early.
const lateInterruptTimeout = 15 * time.Second

// Compact asks Codex to compact the thread's conversation context.
func (t *thread) Compact(ctx context.Context) error {
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return agent.ErrClosed
	}
	t.mu.Lock()
	t.compacting, t.stopCompact = true, false
	t.mu.Unlock()
	err := t.client.call(ctx, "thread/compact/start", map[string]any{"threadId": t.id}, nil)
	if err != nil {
		t.mu.Lock()
		t.compacting, t.stopCompact = false, false // no turn comes to stop
		t.mu.Unlock()
	}
	return err
}

// Respond answers an approval with one of the decisions it offers.
func (t *thread) Respond(approvalID string, d agent.Decision) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	w, ok := t.pending[approvalID]
	if !ok {
		return agent.ErrNoApproval
	}
	if !w.approval.Offers(d) {
		return fmt.Errorf("codex: approval %s does not offer %q", approvalID, d)
	}
	var allowKey string
	if w.kind == agent.ApprovalTool && d == agent.AllowForSession && !w.approval.Partial {
		allowKey = w.params.toolKey()
		if allowKey != "" {
			t.allowedTools[allowKey] = true
		}
	}
	t.resolveLocked(approvalID, pendingReply{decision: d})
	if allowKey != "" {
		t.resolveMatchingToolsLocked(allowKey)
	}
	return nil
}

// resolveMatchingToolsLocked approves any other pending readable MCP tool
// approvals for the same server.tool once the user chose AllowForSession.
func (t *thread) resolveMatchingToolsLocked(key string) {
	var ids []string
	for id, w := range t.pending {
		if w.kind == agent.ApprovalTool && !w.approval.Partial && w.params.toolKey() == key {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		t.resolveLocked(id, pendingReply{decision: agent.AllowForSession})
	}
}

// Answer responds to a request_user_input question with the user's answers.
func (t *thread) Answer(approvalID string, answers map[string][]string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	w, ok := t.pending[approvalID]
	if !ok {
		return agent.ErrNoApproval
	}
	if w.approval.Kind != agent.ApprovalQuestion {
		return fmt.Errorf("codex: approval %s is not a question", approvalID)
	}
	t.resolveLocked(approvalID, pendingReply{answers: answers})
	return nil
}

// Close detaches the session from its thread and refuses what still waits.
// The thread stays on the server, to resume later.
func (t *thread) Close() error {
	if t.shut(nil) {
		t.client.unregister(t)
	}
	return nil
}

// shut marks the session closed and refuses its approvals; with a cause it
// also reports the disconnection. It reports whether it closed the session.
func (t *thread) shut(cause error) bool {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return false
	}
	activeTurn := t.turnID
	t.closed = true
	t.turnID = ""
	t.compacting, t.stopCompact = false, false
	t.refuseAllLocked()
	if cause != nil {
		t.emitLocked(agent.Disconnected{Err: cause})
	}
	t.mu.Unlock()
	if activeTurn != "" {
		t.client.notifyTurnEnded(t.id, activeTurn, agent.StatusInterrupted)
	}
	return true
}

// refuseAllLocked stops and refuses every waiting approval, in a stable order.
func (t *thread) refuseAllLocked() {
	ids := make([]string, 0, len(t.pending))
	for id := range t.pending {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		t.resolveLocked(id, pendingReply{decision: agent.DenyAndStop})
	}
}

// resolveLocked hands the decision or answers to the waiting request and tells
// the session that the approval no longer waits.
func (t *thread) resolveLocked(id string, r pendingReply) {
	w, ok := t.pending[id]
	if !ok {
		return
	}
	delete(t.pending, id)
	w.answer <- r
	t.emitLocked(agent.ApprovalResolved{ID: id})
}

func (t *thread) emit(e agent.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.emitLocked(e)
}

// emitLocked reports an event. Holding the lock keeps events in order across
// the reading goroutine and the approval goroutines.
func (t *thread) emitLocked(e agent.Event) { t.onEvent(e) }

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// heldElsewhere marks the error Codex gives for a thread another of its
// clients, such as the Codex app, has open: it lets one write at a time.
func heldElsewhere(err error) error {
	if strings.Contains(err.Error(), "active writer") {
		return fmt.Errorf("%w: %w", agent.ErrHeldElsewhere, err)
	}
	return err
}

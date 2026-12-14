package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"

	"agent-desk/internal/agent"
)

// approvalSeq numbers approvals across sessions, so an answer meant for an
// earlier session's approval never lands on a new one.
var approvalSeq atomic.Int64

type sessionOptions struct {
	// ID is Claude Code's session ID.
	ID           string
	Cwd          string
	OnEvent      func(agent.Event)
	OnRateLimits func(RateLimits)
	// Stop ends the Claude Code process.
	Stop   func()
	Logger *slog.Logger
	// Starting holds back the report of Claude Code going away until the
	// driver hands the session out: a failed start is an error, not an event.
	Starting bool
	// Effort is the effort Claude Code was started with, "" for its own.
	Effort string
	// Permission is the initial permission mode Claude Code was started with.
	Permission agent.Permission
	// ExtraSkills are non-native skills from .agents/skills and .agent/skills
	// injected via --append-system-prompt.
	ExtraSkills []agent.Skill
	// MCPName is the configured Agent Desk MCP server name (e.g. "agent_desk")
	// used to auto-approve built-in UI-only plan checklist tool calls.
	MCPName string
}

// session is one Claude Code process in stream-json mode. Claude Code works
// on one message at a time: a message sent mid-turn would cut the turn
// short, so it waits until the turn ends.
type session struct {
	conn     *Conn
	opts     sessionOptions
	roots    []string // the working directory, as given and resolved
	log      *slog.Logger
	stopOnce sync.Once

	mu sync.Mutex
	// writing is closed once the waiting message being written is out; an
	// interrupt waits for it, so it stops the turn that message starts.
	writing         chan struct{}
	ready           bool
	closed          bool
	busy            bool
	turn            int
	interrupting    bool
	queue           []any // the content of messages waiting for the turn to end
	model           string
	effort          string            // the effort in force, "" for the default
	models          []agent.Model     // offered at start
	skills          []agent.Skill     // offered at start
	streamMsg       string            // the message stream events belong to
	lastContextUsed int64             // input tokens of the latest main-thread API call in the current turn
	blocks          map[string]int    // content blocks seen, by message
	tools           map[string]string // titles of running tools, by tool_use ID
	thinking        map[string]bool   // thinking blocks that emitted ItemStarted
	tasks           claudeTaskList    // TaskCreate/TaskUpdate steps
	perm            agent.Permission
	sessionAllowed  map[string]bool
	pending         map[string]waiting
	// running are Claude Code's tasks, agents and shells, those that ended
	// kept until the user's next turn; background are those in the
	// background, as last reported, and taskSeq numbers them as they start.
	running    map[string]task
	background []agent.BackgroundTask
	taskSeq    int
	sawLiveSet bool // Claude Code sends its set of live background tasks
}

type claudeTaskList struct {
	items  []claudeTask
	nextID int
}

type claudeTask struct {
	id     string
	title  string
	status agent.StepStatus
}

type waiting struct {
	requestID string
	input     json.RawMessage
	approval  agent.Approval
	scope     string
}

var (
	_ agent.Session         = (*session)(nil)
	_ agent.ModelSwitcher   = (*session)(nil)
	_ agent.AnswerResponder = (*session)(nil)
)

func newSession(rwc io.ReadWriteCloser, o sessionOptions) *session {
	if o.OnEvent == nil {
		o.OnEvent = func(agent.Event) {}
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	s := &session{opts: o, log: o.Logger, roots: rootsOf(o.Cwd), ready: !o.Starting, effort: o.Effort, perm: o.Permission,
		blocks: map[string]int{}, tools: map[string]string{}, thinking: map[string]bool{},
		sessionAllowed: map[string]bool{}, pending: map[string]waiting{}, running: map[string]task{}}
	ready := make(chan struct{})
	s.conn = NewConn(rwc, ConnOptions{Logger: o.Logger, OnMessage: func(m Message) { <-ready; s.onMessage(m) }})
	close(ready)
	go s.watch()
	return s
}

// initialize opens the control protocol, as Claude Code expects first.
func (s *session) initialize(ctx context.Context) error {
	var res struct {
		Models   []wireModel   `json:"models"`
		Commands []wireCommand `json:"commands"`
	}
	if err := s.conn.Control(ctx, map[string]any{"subtype": "initialize", "hooks": nil}, &res); err != nil {
		return fmt.Errorf("claude: initialize: %w", err)
	}
	models := listModels(res.Models)
	skills := listSkills(res.Commands)
	s.mu.Lock()
	s.models = models
	s.skills = skills
	s.mu.Unlock()
	return nil
}

// listedModels are the models Claude Code offered when it started.
func (s *session) listedModels() []agent.Model {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.models)
}

// listedSkills are the skills/commands Claude Code offered when it started.
func (s *session) listedSkills() []agent.Skill {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.skills)
}

// SetModel switches the model from the next turn on; an empty model is
// Claude Code's default. A new effort follows; one Claude Code takes only
// at its start returns agent.ErrNeedsRestart.
func (s *session) SetModel(ctx context.Context, model, effort string) error {
	if err := s.setModel(ctx, model); err != nil {
		return err
	}
	return s.setEffort(ctx, effortOf(effort))
}

func (s *session) setModel(ctx context.Context, model string) error {
	if model != "" && !modelRE.MatchString(model) {
		return fmt.Errorf("claude: %q is not a model name", model)
	}
	name := model
	if name == "" {
		name = "default"
	}
	var res struct {
		Model string `json:"model"`
	}
	if err := s.conn.Control(ctx, map[string]any{"subtype": "set_model", "model": name}, &res); err != nil {
		if errors.Is(err, ErrClosed) {
			return fmt.Errorf("claude: set model: %w", agent.ErrClosed)
		}
		return fmt.Errorf("claude: set model: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if res.Model != "" && res.Model != s.model {
		s.model = res.Model
		s.emitLocked(agent.SessionStarted{ProviderID: s.opts.ID, Model: res.Model})
	}
	return nil
}

// markReady hands the session out; it fails when Claude Code already went
// away.
func (s *session) markReady() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return agent.ErrClosed
	}
	s.ready = true
	return nil
}

// Send starts a turn with text, or queues it behind the running turn.
func (s *session) Send(ctx context.Context, text string) error {
	return s.SendFiles(ctx, text, nil)
}

// SendFiles sends text with attached files: Claude sees the images and
// reads the other files itself.
func (s *session) SendFiles(_ context.Context, text string, files []string) error {
	s.mu.Lock()
	nativeSkills := s.skills
	s.mu.Unlock()
	text = rewriteExtraSkillInvocation(text, s.opts.ExtraSkills, nativeSkills)
	content, err := userContent(text, files)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return agent.ErrClosed
	}
	if s.busy {
		s.queue = append(s.queue, content)
		s.mu.Unlock()
		return nil
	}
	s.startTurnLocked()
	s.forgetEndedTasksLocked()
	s.mu.Unlock()
	return s.writeUser(content)
}

func (s *session) startTurnLocked() {
	s.busy, s.interrupting = true, false
	s.turn++
	s.emitLocked(agent.TurnStarted{TurnID: fmt.Sprintf("turn-%d", s.turn)})
}

// writeUser sends a user message, text or content blocks; a failure ends
// the turn it started.
func (s *session) writeUser(content any) error {
	err := s.conn.Send(map[string]any{
		"type": "user", "message": map[string]any{"role": "user", "content": content},
		"parent_tool_use_id": nil, "session_id": "",
	})
	if err == nil {
		return nil
	}
	s.mu.Lock()
	s.busy = false
	s.emitLocked(agent.TurnEnded{Status: agent.StatusFailed})
	s.mu.Unlock()
	if errors.Is(err, ErrClosed) {
		return fmt.Errorf("claude: send: %w", agent.ErrClosed)
	}
	return fmt.Errorf("claude: send: %w", err)
}

// Interrupt stops the running turn and drops the messages waiting behind
// it; it does nothing between turns.
func (s *session) Interrupt(ctx context.Context) error {
	closed, busy, err := s.prepareInterrupt(ctx)
	if err != nil {
		return err
	}
	if closed {
		return agent.ErrClosed
	}
	if !busy {
		return nil
	}
	err = s.conn.Control(ctx, map[string]any{"subtype": "interrupt"}, nil)
	if errors.Is(err, ErrClosed) {
		return fmt.Errorf("claude: interrupt: %w", agent.ErrClosed)
	}
	return err
}

// prepareInterrupt waits until no waiting message is being written, then,
// while nothing else can start one, marks the turn as being stopped and
// drops the queue.
func (s *session) prepareInterrupt(ctx context.Context) (closed, busy bool, err error) {
	for {
		s.mu.Lock()
		writing := s.writing
		if writing == nil {
			closed, busy = s.closed, s.busy
			if busy {
				s.interrupting = true
				s.dropQueueLocked()
			}
			s.mu.Unlock()
			return closed, busy, nil
		}
		s.mu.Unlock()
		select {
		case <-writing:
		case <-ctx.Done():
			return false, false, ctx.Err()
		}
	}
}

// Respond answers a permission request with one of its decisions.
func (s *session) Respond(approvalID string, d agent.Decision) error {
	if !d.Valid() {
		return fmt.Errorf("claude: unknown decision %q", d)
	}
	s.mu.Lock()
	w, ok := s.pending[approvalID]
	if !ok {
		s.mu.Unlock()
		return agent.ErrNoApproval
	}
	if !w.approval.Offers(d) {
		s.mu.Unlock()
		return fmt.Errorf("claude: approval %s does not offer %q", approvalID, d)
	}
	delete(s.pending, approvalID)
	var extraReplies []waiting
	if d == agent.AllowForSession && w.scope != "" && !w.approval.Partial {
		s.sessionAllowed[w.scope] = true
		for id, other := range s.pending {
			if other.scope == w.scope && !other.approval.Partial {
				delete(s.pending, id)
				s.emitLocked(agent.ApprovalResolved{ID: id})
				extraReplies = append(extraReplies, other)
			}
		}
	}
	if d == agent.DenyAndStop {
		s.interrupting = true
		s.dropQueueLocked()
	}
	s.emitLocked(agent.ApprovalResolved{ID: approvalID})
	s.mu.Unlock()
	for _, other := range extraReplies {
		_ = s.conn.Reply(other.requestID, permissionReply(agent.Allow, other.input))
	}
	return s.conn.Reply(w.requestID, permissionReply(d, w.input))
}

// Answer responds to an AskUserQuestion request with the user's answers.
func (s *session) Answer(approvalID string, answers map[string][]string) error {
	s.mu.Lock()
	w, ok := s.pending[approvalID]
	if !ok {
		s.mu.Unlock()
		return agent.ErrNoApproval
	}
	if w.approval.Kind != agent.ApprovalQuestion {
		s.mu.Unlock()
		return fmt.Errorf("claude: approval %s is not a question", approvalID)
	}
	delete(s.pending, approvalID)
	s.emitLocked(agent.ApprovalResolved{ID: approvalID})
	s.mu.Unlock()
	return s.conn.Reply(w.requestID, questionReply(w.input, answers))
}

func permissionReply(d agent.Decision, input json.RawMessage) map[string]any {
	if d == agent.Allow || d == agent.AllowForSession {
		if len(input) == 0 {
			input = json.RawMessage(`{}`)
		}
		return map[string]any{"behavior": "allow", "updatedInput": input}
	}
	return map[string]any{"behavior": "deny", "message": "The user declined this action.", "interrupt": d == agent.DenyAndStop}
}

// Close ends Claude Code; waiting approvals go with it. The process is
// stopped even when it already went away, so nothing it started lingers.
func (s *session) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed, s.busy = true, false
		s.resolveAllLocked()
	}
	s.mu.Unlock()
	_ = s.conn.Close()
	s.stopProcess()
	return nil
}

func (s *session) stopProcess() {
	s.stopOnce.Do(func() {
		if s.opts.Stop != nil {
			s.opts.Stop()
		}
	})
}

// watch reports Claude Code going away on its own, and makes sure the
// process and its children are gone.
func (s *session) watch() {
	<-s.conn.Done()
	s.mu.Lock()
	if !s.closed {
		s.closed, s.busy = true, false
		s.resolveAllLocked()
		if s.ready {
			s.emitLocked(agent.Disconnected{Err: s.conn.Err()})
		}
	}
	s.mu.Unlock()
	s.stopProcess()
}

// dropQueueLocked drops the messages waiting for the turn to end.
func (s *session) dropQueueLocked() {
	if n := len(s.queue); n > 0 {
		s.queue = nil
		s.emitLocked(agent.Dropped{Count: n})
	}
}

// ensureTurnLocked notes a turn Claude Code started on its own, as when a
// background task finishes.
func (s *session) ensureTurnLocked() {
	if !s.busy && !s.closed {
		s.startTurnLocked()
	}
}

// takePendingLocked removes the waiting approvals and returns them, so the
// caller can refuse them: Claude Code would wait on them forever.
func (s *session) takePendingLocked() []waiting {
	ids := make([]string, 0, len(s.pending))
	for id := range s.pending {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]waiting, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.pending[id])
		delete(s.pending, id)
		s.emitLocked(agent.ApprovalResolved{ID: id})
	}
	return out
}

// resolveAllLocked drops the waiting approvals when Claude Code is going
// away, so there is no one left to answer.
func (s *session) resolveAllLocked() { s.takePendingLocked() }

// emitLocked reports an event; the lock keeps events in order.
func (s *session) emitLocked(e agent.Event) { s.opts.OnEvent(e) }

package view

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/internal/quota"
)

// fakeCore is an app.Core that records what is sent and can be told to fail.
type fakeCore struct {
	mu        sync.Mutex
	sessions  []agent.Snapshot
	quotas    []quota.Snapshot
	sent      []sentMessage
	redeemed  []string
	refreshes int
	err       error
	next      int
	subs      []func()
	providers []agent.Provider
	models    map[agent.Provider][]agent.Model
	skills    map[agent.Provider][]agent.Skill
	notRepo   bool
	// changes are the sessions' changes, by session.
	changes          map[string]changes.Result
	refreshedChanges []string
	ctl              controls
	// requests are the new sessions asked for; worktrees what Worktrees
	// lists, cleaned how often unused ones were removed.
	requests  []app.NewSessionRequest
	worktrees []app.WorktreeInfo
	cleaned   int
	wtErr     error
	// archived are the archived sessions; unarchiveErr what Unarchive says.
	archived     []agent.Snapshot
	unarchiveErr error
	external     []agent.ExternalSession
	imported     []agent.ExternalSession
	synced       []string
	deletedArch  []string
	bgDetails    map[string]agent.BackgroundTaskDetail
	// handed are the tasks handed on; delegateErr what Delegate says.
	handed      []handOff
	delegateErr error
	// mergedIDs are the agents merged; mergeErr what MergeChild says.
	mergedIDs      []string
	mergeErr       error
	mergeConflicts []string
	reverted    []string
	checkpoints []string
	commits     []string
	prs         []gitx.CreatePRRequest
	gitTree     gitx.GitTree
	pushPreview gitx.PushPreview
	remoteName  string
	remoteTags  map[string]string
	pushedPlans []gitx.PushPlan
	tagRefs     []gitx.TagRef
	commitInfo  map[string]gitx.CommitDetail
	switched     []string
	smartSw      []string
	createdBr    []string
	deletedBr    []string
	mergedBr     []string
	abortedMerge []string
	gitOps       []string
	ghIssues     []gitx.GitHubIssue
	ghPR         gitx.PRContext
	ghCIRuns     []gitx.CIRun
	ghCILogs     string
	prDraftTitle string
	prDraftBody  string
	switchErr    error
	smartRes     gitx.SmartSwitchResult
	gitErr       error
}

func (f *fakeCore) Worktrees(context.Context) ([]app.WorktreeInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]app.WorktreeInfo(nil), f.worktrees...), f.wtErr
}

func (f *fakeCore) RemoveUnusedWorktrees(context.Context) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	kept := f.worktrees[:0:0]
	for _, w := range f.worktrees {
		if w.Unused() {
			n++
			continue
		}
		kept = append(kept, w)
	}
	f.worktrees, f.cleaned = kept, f.cleaned+1
	return n, f.wtErr
}

func (f *fakeCore) Quotas() []quota.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]quota.Snapshot(nil), f.quotas...)
}

func (f *fakeCore) RefreshQuotas() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshes++
}

func (f *fakeCore) RedeemResetCard(creditID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.redeemed = append(f.redeemed, creditID)
}

// setQuotas swaps the quota, as the engine does, and notifies.
func (f *fakeCore) setQuotas(q []quota.Snapshot) {
	f.mu.Lock()
	f.quotas = q
	f.mu.Unlock()
	f.changed()
}

func (f *fakeCore) redeemCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.redeemed...)
}

type sentMessage struct {
	sessionID, text string
	files           []string
}

func newFakeCore() *fakeCore {
	live := agent.Item{ID: "5", Kind: agent.ItemAgent, Text: "Looking at the export code"}
	return &fakeCore{sessions: []agent.Snapshot{
		{
			ID: "s-claude", Title: "Claude task", Provider: agent.Claude, Status: agent.StatusDone,
			Items: []agent.Item{
				{ID: "1", Kind: agent.ItemUser, Text: "Refactor the login flow"},
				{ID: "2", Kind: agent.ItemTool, Title: "go test ./...", Text: "ok"},
				{ID: "3", Kind: agent.ItemAgent, Text: "Refactored and tested."},
			},
		},
		{
			ID: "s-codex", Title: "Codex task", Provider: agent.Codex, Status: agent.StatusWorking,
			Items: []agent.Item{{ID: "4", Kind: agent.ItemUser, Text: "Fix the CSV export"}},
			Live:  &live,
		},
	}}
}

func (f *fakeCore) Sessions() []agent.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agent.Snapshot(nil), f.sessions...)
}

func (f *fakeCore) Send(sessionID, text string) error { return f.SendFiles(sessionID, text, nil) }

func (f *fakeCore) SendFiles(sessionID, text string, files []string) error {
	f.mu.Lock()
	if f.err != nil {
		f.mu.Unlock()
		return f.err
	}
	text = strings.TrimSpace(text)
	if text == "" && len(files) == 0 {
		f.mu.Unlock()
		return app.ErrEmptyMessage
	}
	f.sent = append(f.sent, sentMessage{sessionID, text, files})
	f.next++
	for i, s := range f.sessions {
		if s.ID == sessionID {
			f.sessions[i] = s.WithItem(agent.Item{ID: fmt.Sprintf("sent-%d", f.next), Kind: agent.ItemUser, Text: text, Files: files})
		}
	}
	f.mu.Unlock()
	f.changed()
	return nil
}

func (f *fakeCore) Subscribe(fn func()) (cancel func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subs = append(f.subs, fn)
	i := len(f.subs) - 1
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.subs[i] = nil
	}
}

// replace swaps the sessions, as the engine does, and notifies.
func (f *fakeCore) replace(sessions []agent.Snapshot) {
	f.mu.Lock()
	f.sessions = sessions
	f.mu.Unlock()
	f.changed()
}

func (f *fakeCore) changed() {
	f.mu.Lock()
	subs := append([]func(){}, f.subs...)
	f.mu.Unlock()
	for _, fn := range subs {
		if fn != nil {
			fn()
		}
	}
}

func (f *fakeCore) sentMessages() []sentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMessage(nil), f.sent...)
}

type response struct {
	sessionID, approvalID string
	decision              agent.Decision
}

type answerCall struct {
	sessionID, approvalID string
	answers               map[string][]string
}

type created struct {
	provider agent.Provider
	cwd      string
	model    string
}

type modelSet struct{ sessionID, model, effort string }

// controls records what the session controls asked of the core.
type controls struct {
	created    []created
	interrupts []string
	compacts   []string
	canceledQ  []string
	sentNowQ   []string
	forked     []string
	responses  []response
	answers    []answerCall
	modelSets  []modelSet
	failWith   error
}

func (f *fakeCore) Changes(s agent.Snapshot) changes.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.changes[s.ID]
}

func (f *fakeCore) RefreshChanges(s agent.Snapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshedChanges = append(f.refreshedChanges, s.ID)
}

func (f *fakeCore) Models(p agent.Provider) []agent.Model {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agent.Model(nil), f.models[p]...)
}

func (f *fakeCore) Skills(p agent.Provider, _ string) []agent.Skill {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agent.Skill(nil), f.skills[p]...)
}

func (f *fakeCore) SetModel(sessionID, model, effort string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ctl.failWith != nil {
		return f.ctl.failWith
	}
	f.ctl.modelSets = append(f.ctl.modelSets, modelSet{sessionID, model, effort})
	return nil
}

func (f *fakeCore) SetServiceTier(sessionID, tier string) error {
	f.mu.Lock()
	if f.ctl.failWith != nil {
		err := f.ctl.failWith
		f.mu.Unlock()
		return err
	}
	for i := range f.sessions {
		if f.sessions[i].ID == sessionID {
			f.sessions[i].ServiceTier = tier
		}
	}
	f.mu.Unlock()
	return nil
}

func (f *fakeCore) Providers() []agent.Provider {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.providers != nil {
		return append([]agent.Provider(nil), f.providers...)
	}
	return []agent.Provider{agent.Codex, agent.Claude}
}

func (f *fakeCore) NewSession(req app.NewSessionRequest) (string, error) {
	p, cwd, model := req.Provider, req.Cwd, req.Model
	f.mu.Lock()
	f.requests = append(f.requests, req)
	if f.ctl.failWith != nil {
		err := f.ctl.failWith
		f.mu.Unlock()
		return "", err
	}
	f.next++
	id := fmt.Sprintf("new-%d", f.next)
	f.ctl.created = append(f.ctl.created, created{p, cwd, model})
	if req.Worktree && f.notRepo {
		f.ctl.created = f.ctl.created[:len(f.ctl.created)-1]
		f.next--
		f.mu.Unlock()
		return "", app.ErrNotRepo
	}
	f.sessions = append([]agent.Snapshot{{ID: id, Provider: p, Model: model, Cwd: cwd}}, f.sessions...)
	f.mu.Unlock()
	f.changed()
	return id, nil
}

func (f *fakeCore) Interrupt(sessionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ctl.failWith != nil {
		return f.ctl.failWith
	}
	f.ctl.interrupts = append(f.ctl.interrupts, sessionID)
	return nil
}

func (f *fakeCore) Compact(sessionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ctl.failWith != nil {
		return f.ctl.failWith
	}
	f.ctl.compacts = append(f.ctl.compacts, sessionID)
	return nil
}

func (f *fakeCore) CancelQueued(sessionID, queueID string) error {
	f.mu.Lock()
	if f.ctl.failWith != nil {
		err := f.ctl.failWith
		f.mu.Unlock()
		return err
	}
	f.ctl.canceledQ = append(f.ctl.canceledQ, queueID)
	next := append([]agent.Snapshot(nil), f.sessions...)
	for i := range next {
		if next[i].ID == sessionID {
			kept := make([]agent.QueuedMessage, 0, len(next[i].Queued))
			for _, q := range next[i].Queued {
				if q.ID != queueID {
					kept = append(kept, q)
				}
			}
			next[i].Queued = kept
		}
	}
	f.sessions = next
	f.mu.Unlock()
	f.changed()
	return nil
}

func (f *fakeCore) SendQueuedNow(sessionID, queueID string) error {
	f.mu.Lock()
	if f.ctl.failWith != nil {
		err := f.ctl.failWith
		f.mu.Unlock()
		return err
	}
	f.ctl.sentNowQ = append(f.ctl.sentNowQ, queueID)
	next := append([]agent.Snapshot(nil), f.sessions...)
	for i := range next {
		if next[i].ID == sessionID {
			kept := make([]agent.QueuedMessage, 0, len(next[i].Queued))
			for _, q := range next[i].Queued {
				if q.ID != queueID {
					kept = append(kept, q)
				}
			}
			next[i].Queued = kept
		}
	}
	f.sessions = next
	f.mu.Unlock()
	f.changed()
	return nil
}

func (f *fakeCore) InterruptAndSend(sessionID, text string, files []string) error {
	if err := f.Interrupt(sessionID); err != nil {
		return err
	}
	return f.SendFiles(sessionID, text, files)
}

func (f *fakeCore) Fork(sessionID string) (string, error) {
	f.mu.Lock()
	if f.ctl.failWith != nil {
		err := f.ctl.failWith
		f.mu.Unlock()
		return "", err
	}
	f.ctl.forked = append(f.ctl.forked, sessionID)
	f.next++
	id := fmt.Sprintf("fork-%d", f.next)
	for _, s := range f.sessions {
		if s.ID == sessionID {
			fork := s
			fork.ID = id
			fork.ParentID = ""
			fork.Title = s.Title + " (fork)"
			fork.Status = agent.StatusIdle
			fork.Queued = nil
			f.sessions = append(append([]agent.Snapshot(nil), f.sessions...), fork)
			break
		}
	}
	f.mu.Unlock()
	f.changed()
	return id, nil
}

func (f *fakeCore) Respond(sessionID, approvalID string, d agent.Decision) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ctl.failWith != nil {
		return f.ctl.failWith
	}
	f.ctl.responses = append(f.ctl.responses, response{sessionID, approvalID, d})
	return nil
}

func (f *fakeCore) Answer(sessionID, approvalID string, answers map[string][]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ctl.failWith != nil {
		return f.ctl.failWith
	}
	cp := make(map[string][]string, len(answers))
	for k, v := range answers {
		cp[k] = append([]string(nil), v...)
	}
	f.ctl.answers = append(f.ctl.answers, answerCall{sessionID, approvalID, cp})
	return nil
}

func (f *fakeCore) control() controls {
	f.mu.Lock()
	defer f.mu.Unlock()
	return controls{
		created:    append([]created(nil), f.ctl.created...),
		modelSets:  append([]modelSet(nil), f.ctl.modelSets...),
		interrupts: append([]string(nil), f.ctl.interrupts...),
		compacts:   append([]string(nil), f.ctl.compacts...),
		canceledQ:  append([]string(nil), f.ctl.canceledQ...),
		sentNowQ:   append([]string(nil), f.ctl.sentNowQ...),
		forked:     append([]string(nil), f.ctl.forked...),
		responses:  append([]response(nil), f.ctl.responses...),
		answers:    append([]answerCall(nil), f.ctl.answers...),
	}
}

func (f *fakeCore) failControls(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ctl.failWith = err
}

// followNow follows the core with every change drawn at once, on the
// goroutine that made it.
func followNow(m *Model) {
	m.after = func(_ time.Duration, f func()) { f() }
	m.Follow(func(fn func()) { fn() })
}

package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/internal/notify"
	"agent-desk/internal/session"
	"agent-desk/internal/textfold"
)

// Demo is a Core with canned sessions and replies, for building the
// interface before the real engine exists and for tests.
type Demo struct {
	mu       sync.Mutex
	now      func() time.Time
	sessions []agent.Snapshot
	archived []agent.Snapshot
	next     int
	changes  notify.Notifier
}

// NewDemo returns a Demo whose clock is now.
func NewDemo(now func() time.Time) *Demo {
	at := now()
	return &Demo{
		now: now,
		sessions: []agent.Snapshot{
			{
				ID: "demo-claude", Title: "重构登录流程", Provider: agent.Claude, Model: "opus",
				Status: agent.StatusDone, UpdatedAt: at,
				Items: []agent.Item{
					{ID: "c1", Kind: agent.ItemUser, Text: "把登录流程里的 token 刷新逻辑抽成一个函数"},
					{ID: "c2", Kind: agent.ItemTool, Title: "go test ./auth/...", Text: "ok  \tauth\t0.412s"},
					{ID: "c3", Kind: agent.ItemAgent, Text: "已经抽成 `refreshToken(ctx)`，测试全部通过：\n\n```go\nfunc refreshToken(ctx context.Context) error {\n\treturn nil\n}\n```"},
				},
			},
			{
				ID: "demo-codex", Title: "修复订单导出 bug", Provider: agent.Codex, Model: "gpt-5.6",
				Status: agent.StatusIdle, UpdatedAt: at.Add(-time.Hour),
				Items: []agent.Item{
					{ID: "x1", Kind: agent.ItemUser, Text: "订单导出的 CSV 少了最后一行，帮我查一下"},
					{ID: "x2", Kind: agent.ItemAgent, Text: "原因是循环条件写成了 `i < len(rows)-1`，我改成 `i < len(rows)` 了。"},
				},
			},
		},
	}
}

// Sessions returns the sessions, newest activity first. The slice is a copy;
// the snapshots in it never change.
func (d *Demo) Sessions() []agent.Snapshot {
	d.mu.Lock()
	out := slices.Clone(d.sessions)
	d.mu.Unlock()
	slices.SortStableFunc(out, func(a, b agent.Snapshot) int {
		return cmp.Compare(b.UpdatedAt.UnixNano(), a.UpdatedAt.UnixNano())
	})
	return out
}

func (d *Demo) SearchSessions(query string, includeArchived bool, limit int) []agent.SessionSearchHit {
	q := textfold.NewQuery(strings.TrimSpace(query))
	if q.Empty() {
		return nil
	}
	if limit == 0 {
		limit = 50
	}
	d.mu.Lock()
	active := slices.Clone(d.sessions)
	arch := slices.Clone(d.archived)
	d.mu.Unlock()
	var hits []agent.SessionSearchHit
	scan := func(list []agent.Snapshot, archived bool) {
		for _, s := range list {
			matched := q.Contains(s.Title)
			snippet := s.Title
			var itemID string
			var kind agent.ItemKind
			count := 0
			if matched {
				count++
			}
			for i := len(s.Items) - 1; i >= 0; i-- {
				if q.Contains(s.Items[i].Text) {
					count++
					if itemID == "" {
						itemID = s.Items[i].ID
						kind = s.Items[i].Kind
						snippet = s.Items[i].Text
					}
				}
			}
			if count > 0 {
				hit := agent.SessionSearchHit{
					SessionID: s.ID, Title: s.Title, Provider: s.Provider, Cwd: s.Cwd,
					Archived: archived, UpdatedAt: s.UpdatedAt, ItemID: itemID, ItemKind: kind,
					Snippet: snippet, MatchCount: count,
				}
				if archived {
					hit.ArchiveRoot = demoArchiveRoot(arch, s)
				}
				hits = append(hits, hit)
			}
		}
	}
	scan(active, false)
	if includeArchived {
		scan(arch, true)
	}
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

// demoArchiveRoot is the top of s's archived tree.
func demoArchiveRoot(archived []agent.Snapshot, s agent.Snapshot) string {
	id, parent := s.ID, s.ParentID
	for range len(archived) {
		i := slices.IndexFunc(archived, func(a agent.Snapshot) bool { return a.ID == parent })
		if parent == "" || i < 0 {
			break
		}
		id, parent = archived[i].ID, archived[i].ParentID
	}
	return id
}

// Send records the user's text and a canned reply, then notifies.
func (d *Demo) Send(sessionID, text string) error {
	return d.SendFiles(sessionID, text, nil)
}

// SendFiles records the user's text and files and a canned reply, then
// notifies.
func (d *Demo) SendFiles(sessionID, text string, files []string) error {
	text = strings.TrimSpace(text)
	if text == "" && len(files) == 0 {
		return ErrEmptyMessage
	}
	if err := d.record(sessionID, text, files); err != nil {
		return err
	}
	d.changes.Notify()
	return nil
}

// Subscribe calls fn after every successful Send.
func (d *Demo) Subscribe(fn func()) (cancel func()) {
	return d.changes.Subscribe(fn)
}

func (d *Demo) record(sessionID, text string, files []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	i := slices.IndexFunc(d.sessions, func(s agent.Snapshot) bool { return s.ID == sessionID })
	if i < 0 {
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	d.next++
	user := agent.Item{ID: fmt.Sprintf("demo-%d-user", d.next), Kind: agent.ItemUser, Text: text, Files: slices.Clone(files)}
	reply := agent.Item{
		ID:   fmt.Sprintf("demo-%d-reply", d.next),
		Kind: agent.ItemAgent,
		Text: fmt.Sprintf("（演示）收到：%s\n\n真正的 agent 接入后，这里会流式显示回复。", text),
	}
	d.sessions[i] = d.sessions[i].WithItem(user).WithItem(reply).WithStatus(agent.StatusDone, d.now())
	return nil
}

// Providers returns both agents.
func (d *Demo) Providers() []agent.Provider { return []agent.Provider{agent.Codex, agent.Claude} }

// Models returns a few made-up models.
func (d *Demo) Models(p agent.Provider) []agent.Model {
	if p == agent.Codex {
		return []agent.Model{{ID: "demo-fast", Name: "Demo Fast", Efforts: []string{"low", "high"}, DefaultEffort: "low"}}
	}
	return []agent.Model{{ID: "demo-smart", Name: "Demo Smart"}}
}

// Skills returns a couple of example skills for demo sessions.
func (d *Demo) Skills(agent.Provider, string) []agent.Skill {
	return []agent.Skill{
		{Name: "code-review", Description: "Review changes for correctness and regressions", Source: "project"},
		{Name: "compact", Description: "Compact conversation history", Source: "builtin"},
	}
}

// SetModel keeps the choice on the session.
func (d *Demo) SetModel(sessionID, model, effort string) error {
	d.mu.Lock()
	i := slices.IndexFunc(d.sessions, func(s agent.Snapshot) bool { return s.ID == sessionID })
	if i < 0 {
		d.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	s := d.sessions[i]
	s.ModelChoice, s.Effort = model, effort
	d.sessions[i] = s
	d.mu.Unlock()
	d.changes.Notify()
	return nil
}

func (d *Demo) SetServiceTier(sessionID, tier string) error {
	d.mu.Lock()
	i := slices.IndexFunc(d.sessions, func(s agent.Snapshot) bool { return s.ID == sessionID })
	if i < 0 {
		d.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	s := d.sessions[i]
	s.ServiceTier = tier
	d.sessions[i] = s
	d.mu.Unlock()
	d.changes.Notify()
	return nil
}

// Create adds an idle session.
func (d *Demo) Create(spec session.Spec) (string, error) {
	p, cwd, model := spec.Provider, spec.Cwd, spec.Model
	if !slices.Contains(d.Providers(), p) {
		return "", fmt.Errorf("demo: unknown provider %q", p)
	}
	d.mu.Lock()
	d.next++
	id := fmt.Sprintf("demo-new-%d", d.next)
	d.sessions = append(d.sessions, agent.Snapshot{
		ID: id, Provider: p, Model: model, ModelChoice: model, Cwd: cwd, Status: agent.StatusIdle, UpdatedAt: d.now(),
		Permission: agent.FitPermission(p, spec.Permission), Worktree: spec.Worktree, Branch: spec.Branch, Base: spec.Base, Title: spec.Title,
		ParentID: spec.ParentID, Repo: spec.Repo, Reporting: spec.Reporting,
	})
	d.mu.Unlock()
	d.changes.Notify()
	return id, nil
}

// Interrupt does nothing: demo turns finish at once.
func (d *Demo) Interrupt(sessionID string) error { return d.known(sessionID) }

// Compact does nothing for demo sessions.
func (d *Demo) Compact(sessionID string) error { return d.known(sessionID) }

// CancelQueued does nothing for demo sessions.
func (d *Demo) CancelQueued(sessionID, _ string) error { return d.known(sessionID) }

// SendQueuedNow does nothing for demo sessions.
func (d *Demo) SendQueuedNow(sessionID, _ string) error { return d.known(sessionID) }

// InterruptAndSend sends text to a demo session.
func (d *Demo) InterruptAndSend(sessionID, text string, files []string) error {
	return d.SendFiles(sessionID, text, files)
}

// LoadBackgroundTask returns an empty detail for demo sessions.
func (d *Demo) LoadBackgroundTask(_ context.Context, sessionID, taskID string) (agent.BackgroundTaskDetail, error) {
	if err := d.known(sessionID); err != nil {
		return agent.BackgroundTaskDetail{}, err
	}
	return agent.BackgroundTaskDetail{TaskID: taskID}, nil
}

// Fork clones a demo session and its items.
func (d *Demo) Fork(sessionID string) (string, error) {
	d.mu.Lock()
	i := slices.IndexFunc(d.sessions, func(s agent.Snapshot) bool { return s.ID == sessionID })
	if i < 0 {
		d.mu.Unlock()
		return "", fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	src := d.sessions[i]
	d.next++
	id := fmt.Sprintf("demo-%d", d.next)
	fork := src
	fork.ID = id
	fork.ParentID = ""
	fork.Title = src.Title + " (fork)"
	fork.Status = agent.StatusIdle
	fork.Items = slices.Clone(src.Items)
	fork.Live = nil
	fork.Approvals = nil
	fork.Queued = nil
	fork.UpdatedAt = d.now()
	d.sessions = append(d.sessions, fork)
	d.mu.Unlock()
	d.changes.Notify()
	return id, nil
}

// Respond fails: demo sessions never wait for approval.
func (d *Demo) Respond(sessionID, _ string, _ agent.Decision) error {
	if err := d.known(sessionID); err != nil {
		return err
	}
	return agent.ErrNoApproval
}

// Answer fails: demo sessions never ask interactive questions.
func (d *Demo) Answer(sessionID, _ string, _ map[string][]string) error {
	if err := d.known(sessionID); err != nil {
		return err
	}
	return agent.ErrNoApproval
}

func (d *Demo) known(sessionID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !slices.ContainsFunc(d.sessions, func(s agent.Snapshot) bool { return s.ID == sessionID }) {
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	return nil
}

// Archive moves an idle session, with those under it, to the archived ones.
func (d *Demo) Archive(sessionID string) error {
	d.mu.Lock()
	tree := archivedTree(d.sessions, sessionID)
	switch {
	case len(tree) == 0:
		d.mu.Unlock()
		return fmt.Errorf("%w: %q", agent.ErrUnknownSession, sessionID)
	case slices.ContainsFunc(tree, func(s agent.Snapshot) bool { return s.Status.Busy() }):
		d.mu.Unlock()
		return session.ErrBusy
	}
	d.sessions = slices.DeleteFunc(slices.Clone(d.sessions), func(s agent.Snapshot) bool { return inTree(tree, s.ID) })
	d.archived = append(slices.Clone(d.archived), tree...)
	d.mu.Unlock()
	d.changes.Notify()
	return nil
}

// Unarchive moves an archived tree back.
func (d *Demo) Unarchive(sessionID string) ([]agent.Snapshot, error) {
	d.mu.Lock()
	tree := archivedTree(d.archived, sessionID)
	if len(tree) == 0 || (tree[0].ParentID != "" && inTree(d.archived, tree[0].ParentID)) {
		d.mu.Unlock()
		return nil, session.ErrNotArchived
	}
	d.archived = slices.DeleteFunc(slices.Clone(d.archived), func(s agent.Snapshot) bool { return inTree(tree, s.ID) })
	d.sessions = append(slices.Clone(d.sessions), tree...)
	d.mu.Unlock()
	d.changes.Notify()
	return tree, nil
}

// Archived returns the archived sessions.
func (d *Demo) Archived() []agent.Snapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.archived)
}

func inTree(tree []agent.Snapshot, id string) bool {
	return slices.ContainsFunc(tree, func(s agent.Snapshot) bool { return s.ID == id })
}

// Rename retitles a session.
func (d *Demo) Rename(sessionID, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return session.ErrBlankTitle
	}
	d.mu.Lock()
	i := slices.IndexFunc(d.sessions, func(s agent.Snapshot) bool { return s.ID == sessionID })
	if i < 0 {
		d.mu.Unlock()
		return fmt.Errorf("%w: %q", agent.ErrUnknownSession, sessionID)
	}
	next := slices.Clone(d.sessions)
	next[i].Title = title
	d.sessions = next
	d.mu.Unlock()
	d.changes.Notify()
	return nil
}

// SetPermission changes a session's permission.
func (d *Demo) SetPermission(sessionID string, p agent.Permission) error {
	d.mu.Lock()
	i := slices.IndexFunc(d.sessions, func(s agent.Snapshot) bool { return s.ID == sessionID })
	if i < 0 {
		d.mu.Unlock()
		return fmt.Errorf("%w: %q", agent.ErrUnknownSession, sessionID)
	}
	if !slices.Contains(agent.Permissions(d.sessions[i].Provider), p) {
		d.mu.Unlock()
		return session.ErrNoSuchPermission
	}
	next := slices.Clone(d.sessions)
	next[i].Permission = p
	d.sessions = next
	d.mu.Unlock()
	d.changes.Notify()
	return nil
}

// SetPlanMode toggles a demo session's orthogonal PlanMode.
func (d *Demo) SetPlanMode(sessionID string, on bool) error {
	d.mu.Lock()
	i := slices.IndexFunc(d.sessions, func(s agent.Snapshot) bool { return s.ID == sessionID })
	if i < 0 {
		d.mu.Unlock()
		return fmt.Errorf("%w: %q", agent.ErrUnknownSession, sessionID)
	}
	next := slices.Clone(d.sessions)
	next[i].PlanMode = on
	if !on && next[i].Permission == agent.PermissionPlan {
		next[i].Permission = agent.DefaultPermission(next[i].Provider)
	}
	d.sessions = next
	d.mu.Unlock()
	d.changes.Notify()
	return nil
}

// Record adds notes to a session.
func (d *Demo) Record(sessionID string, notes []agent.Item) error {
	d.mu.Lock()
	i := slices.IndexFunc(d.sessions, func(s agent.Snapshot) bool { return s.ID == sessionID })
	if i < 0 {
		d.mu.Unlock()
		return fmt.Errorf("%w: %q", agent.ErrUnknownSession, sessionID)
	}
	next := slices.Clone(d.sessions)
	for _, n := range notes {
		d.next++
		n.ID = fmt.Sprintf("demo-note-%d", d.next)
		next[i] = next[i].WithItem(n)
	}
	d.sessions = next
	d.mu.Unlock()
	d.changes.Notify()
	return nil
}

// DeleteArchived removes an archived demo session permanently.
func (d *Demo) DeleteArchived(sessionID string) error {
	d.mu.Lock()
	kept := d.archived[:0:0]
	found := false
	for _, s := range d.archived {
		if s.ID == sessionID || s.ParentID == sessionID {
			found = true
			continue
		}
		kept = append(kept, s)
	}
	d.archived = kept
	d.mu.Unlock()
	if !found {
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	d.changes.Notify()
	return nil
}

// ListExternal returns no external sessions for the demo core.
func (d *Demo) ListExternal(context.Context) ([]agent.ExternalSession, error) { return nil, nil }

// Import creates a demo session from ext.
func (d *Demo) Import(ext agent.ExternalSession) (string, error) {
	return d.Create(session.Spec{Provider: ext.Provider, Cwd: ext.Cwd, Title: ext.Title})
}

// ImportSession creates a demo session from ext.
func (d *Demo) ImportSession(ext agent.ExternalSession) (string, error) { return d.Import(ext) }

// SyncSession is a no-op for demo sessions.
func (d *Demo) SyncSession(_ context.Context, sessionID string) error { return d.known(sessionID) }

// RevertFile is a no-op for demo sessions.
func (d *Demo) RevertFile(sessionID, _ string) error { return d.known(sessionID) }

// RevertPatch is a no-op for demo sessions.
func (d *Demo) RevertPatch(sessionID, _ string) error { return d.known(sessionID) }

// RestoreCheckpoint is a no-op for demo sessions.
func (d *Demo) RestoreCheckpoint(sessionID, _ string) error { return d.known(sessionID) }

func (d *Demo) DiffCheckpoint(sessionID, _ string) ([]gitx.FileChange, error) {
	return nil, d.known(sessionID)
}

// CommitChanges returns a demo commit SHA.
func (d *Demo) CommitChanges(sessionID, message string) (string, error) {
	if err := d.known(sessionID); err != nil {
		return "", err
	}
	if strings.TrimSpace(message) == "" {
		return "", gitx.ErrEmptyCommitMessage
	}
	return "demo123", nil
}

// CreatePR returns a demo pull request URL.
func (d *Demo) CreatePR(sessionID string, req gitx.CreatePRRequest) (string, error) {
	if err := d.known(sessionID); err != nil {
		return "", err
	}
	if strings.TrimSpace(req.Title) == "" {
		return "", gitx.ErrEmptyPRTitle
	}
	return "https://github.com/example/repo/pull/1", nil
}

// LoadGitTree returns a sample git tree for demo sessions.
func (d *Demo) LoadGitTree(sessionID string) (gitx.GitTree, error) {
	if err := d.known(sessionID); err != nil {
		return gitx.GitTree{}, err
	}
	return gitx.GitTree{
		Branch: "main",
		Branches: []gitx.BranchInfo{
			{Name: "main", Current: true, Commit: "a1b2c3d", Subject: "Initial commit", RelDate: "10m ago"},
		},
		Graph: []gitx.GraphRow{
			{Graph: "* ", Hash: "a1b2c3d", Refs: []string{"HEAD -> main"}, Subject: "Initial commit", Author: "Demo", RelDate: "10m ago"},
		},
	}, nil
}

// CommitDetail returns a sample commit detail for demo sessions.
func (d *Demo) CommitDetail(sessionID, hash string) (gitx.CommitDetail, error) {
	if err := d.known(sessionID); err != nil {
		return gitx.CommitDetail{}, err
	}
	return gitx.CommitDetail{Hash: hash, Subject: "Demo commit", Author: "Demo", Patch: "+hello\n"}, nil
}

// SwitchBranch is a no-op for demo sessions.
func (d *Demo) SwitchBranch(sessionID, _ string) error { return d.known(sessionID) }

// SmartSwitchBranch is a no-op for demo sessions.
func (d *Demo) SmartSwitchBranch(sessionID, _ string, _ bool) (gitx.SmartSwitchResult, error) {
	return gitx.SmartSwitchResult{}, d.known(sessionID)
}

// CreateBranch is a no-op for demo sessions.
func (d *Demo) CreateBranch(sessionID, _ string) error { return d.known(sessionID) }

// DeleteBranch is a no-op for demo sessions.
func (d *Demo) DeleteBranch(sessionID, _ string) error { return d.known(sessionID) }

// MergeBranch is a no-op for demo sessions.
func (d *Demo) MergeBranch(sessionID, _ string) error { return d.known(sessionID) }

// AbortMerge is a no-op for demo sessions.
func (d *Demo) AbortMerge(sessionID string) error { return d.known(sessionID) }

func (d *Demo) FetchGit(sessionID string) error                 { return d.known(sessionID) }
func (d *Demo) PullGit(sessionID string) error                  { return d.known(sessionID) }
func (d *Demo) PushGit(sessionID string, _ gitx.PushPlan) error { return d.known(sessionID) }
func (d *Demo) FetchTag(sessionID string, _ gitx.TagRef) error  { return d.known(sessionID) }
func (d *Demo) PushPreview(sessionID string) (gitx.PushPreview, error) {
	if err := d.known(sessionID); err != nil {
		return gitx.PushPreview{}, err
	}
	return gitx.PushPreview{Branch: "main", Target: "origin/main"}, nil
}
func (d *Demo) RemoteTags(sessionID string) (gitx.RemoteTagList, error) {
	if err := d.known(sessionID); err != nil {
		return gitx.RemoteTagList{}, err
	}
	return gitx.RemoteTagList{Remote: "origin", Tags: map[string]gitx.RemoteTag{}}, nil
}
func (d *Demo) CreateTag(sessionID, _, _, _ string) error                 { return d.known(sessionID) }
func (d *Demo) PushTag(sessionID string, _ gitx.TagRef) error             { return d.known(sessionID) }
func (d *Demo) PushTags(sessionID string, _ []gitx.TagRef) error          { return d.known(sessionID) }
func (d *Demo) DeleteTag(sessionID string, _ gitx.TagRef, _ bool) error   { return d.known(sessionID) }
func (d *Demo) CreateBranchAt(sessionID, _, _ string) error               { return d.known(sessionID) }
func (d *Demo) ForceDeleteBranch(sessionID, _ string) error               { return d.known(sessionID) }
func (d *Demo) RebaseBranch(sessionID, _ string) error                    { return d.known(sessionID) }
func (d *Demo) CherryPick(sessionID, _ string) error                      { return d.known(sessionID) }
func (d *Demo) RevertCommit(sessionID, _ string) error                    { return d.known(sessionID) }
func (d *Demo) ResetToCommit(sessionID, _ string, _ gitx.ResetMode) error { return d.known(sessionID) }
func (d *Demo) StashApply(sessionID, _ string) error                      { return d.known(sessionID) }
func (d *Demo) StashPop(sessionID, _ string) error                        { return d.known(sessionID) }
func (d *Demo) StashDrop(sessionID, _ string) error                       { return d.known(sessionID) }
func (d *Demo) ListGitHubIssues(sessionID string) ([]gitx.GitHubIssue, error) {
	return nil, d.known(sessionID)
}
func (d *Demo) CurrentPRReview(sessionID string) (gitx.PRContext, error) {
	return gitx.PRContext{}, d.known(sessionID)
}
func (d *Demo) ListCIRuns(sessionID string) ([]gitx.CIRun, error) {
	return nil, d.known(sessionID)
}
func (d *Demo) FailedCILogs(sessionID string, _ int64) (string, error) {
	return "", d.known(sessionID)
}
func (d *Demo) AutoDraftPR(sessionID string) (string, string, error) {
	return "", "", d.known(sessionID)
}

// SetBranch records the branch a demo session's worktree is on.
func (d *Demo) SetBranch(sessionID, branch string) error {
	d.mu.Lock()
	i := slices.IndexFunc(d.sessions, func(s agent.Snapshot) bool { return s.ID == sessionID })
	if i < 0 {
		d.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	next := slices.Clone(d.sessions)
	next[i].Branch = branch
	d.sessions = next
	d.mu.Unlock()
	d.changes.Notify()
	return nil
}

// SetPinned pins or unpins a demo session.
func (d *Demo) SetPinned(sessionID string, pinned bool) error {
	d.mu.Lock()
	i := slices.IndexFunc(d.sessions, func(s agent.Snapshot) bool { return s.ID == sessionID })
	if i < 0 {
		d.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrUnknownSession, sessionID)
	}
	next := slices.Clone(d.sessions)
	next[i].Pinned = pinned
	d.sessions = next
	d.mu.Unlock()
	d.changes.Notify()
	return nil
}

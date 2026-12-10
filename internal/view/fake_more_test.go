package view

import (
	"context"
	"fmt"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/gitx"
)

// The fake core's archiving, renaming, permissions and hand-offs.

func (f *fakeCore) Archive(id string) error {
	f.mu.Lock()
	if f.ctl.failWith != nil {
		err := f.ctl.failWith
		f.mu.Unlock()
		return err
	}
	tree := subtree(f.sessions, id)
	if len(tree) == 0 {
		f.mu.Unlock()
		return app.ErrUnknownSession
	}
	if treeBusy(f.sessions, id) {
		f.mu.Unlock()
		return app.ErrBusy
	}
	kept := f.sessions[:0:0]
	for _, s := range f.sessions {
		if !inSnapshotList(tree, s.ID) {
			kept = append(kept, s)
		}
	}
	f.sessions, f.archived = kept, append(f.archived, tree...)
	f.mu.Unlock()
	f.changed()
	return nil
}

func (f *fakeCore) Unarchive(id string) error {
	f.mu.Lock()
	tree := subtree(f.archived, id)
	kept := f.archived[:0:0]
	for _, s := range f.archived {
		if !inSnapshotList(tree, s.ID) {
			kept = append(kept, s)
		}
	}
	f.archived, f.sessions = kept, append(f.sessions, tree...)
	err := f.unarchiveErr
	f.mu.Unlock()
	f.changed()
	return err
}

func (f *fakeCore) Delegate(id string, providers []agent.Provider, task string) ([]agent.Provider, error) {
	f.mu.Lock()
	if f.delegateErr != nil {
		err := f.delegateErr
		f.mu.Unlock()
		return nil, err
	}
	for _, p := range providers {
		f.next++
		kid := fmt.Sprintf("handed-%d", f.next)
		f.sessions = append(append([]agent.Snapshot(nil), f.sessions...),
			agent.Snapshot{ID: kid, ParentID: id, Title: task, Provider: p, Status: agent.StatusWorking})
	}
	f.handed = append(f.handed, handOff{id, providers, task})
	f.mu.Unlock()
	f.changed()
	return providers, nil
}

// DelegateReview hands on a review of the session's changes, its task
// naming the files the fake's changes list.
func (f *fakeCore) DelegateReview(id string, reviewer agent.Provider) error {
	f.mu.Lock()
	var names []string
	for _, fc := range f.changes[id].Changes.Files {
		names = append(names, fc.Path)
	}
	f.mu.Unlock()
	_, err := f.Delegate(id, []agent.Provider{reviewer}, "review: "+strings.Join(names, ", "))
	return err
}

// ChildPatchFile says where the child's changes were written: a fixed fake
// path, and the files the fake's changes for it list.
func (f *fakeCore) ChildPatchFile(id string) (string, []string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var names []string
	for _, fc := range f.changes[id].Changes.Files {
		names = append(names, fc.Path)
	}
	return "/fake/" + id + "/changes.patch", names, nil
}

type handOff struct {
	parent    string
	providers []agent.Provider
	task      string
}

func (f *fakeCore) SetPermission(id string, perm agent.Permission) error {
	f.mu.Lock()
	if f.ctl.failWith != nil {
		err := f.ctl.failWith
		f.mu.Unlock()
		return err
	}
	next := append([]agent.Snapshot(nil), f.sessions...)
	for i := range next {
		if next[i].ID == id {
			next[i].Permission = perm
		}
	}
	f.sessions = next
	f.mu.Unlock()
	f.changed()
	return nil
}

func (f *fakeCore) SetPlanMode(id string, on bool) error {
	f.mu.Lock()
	if f.ctl.failWith != nil {
		err := f.ctl.failWith
		f.mu.Unlock()
		return err
	}
	next := append([]agent.Snapshot(nil), f.sessions...)
	for i := range next {
		if next[i].ID == id {
			next[i].PlanMode = on
			if !on && next[i].Permission == agent.PermissionPlan {
				next[i].Permission = agent.DefaultPermission(next[i].Provider)
			}
		}
	}
	f.sessions = next
	f.mu.Unlock()
	f.changed()
	return nil
}

func (f *fakeCore) Rename(id, title string) error {
	f.mu.Lock()
	if f.ctl.failWith != nil {
		err := f.ctl.failWith
		f.mu.Unlock()
		return err
	}
	next := append([]agent.Snapshot(nil), f.sessions...)
	for i := range next {
		if next[i].ID == id {
			next[i].Title = title
		}
	}
	f.sessions = next
	f.mu.Unlock()
	f.changed()
	return nil
}

func (f *fakeCore) SetPinned(id string, pinned bool) error {
	f.mu.Lock()
	next := append([]agent.Snapshot(nil), f.sessions...)
	for i := range next {
		if next[i].ID == id {
			next[i].Pinned = pinned
		}
	}
	f.sessions = next
	f.mu.Unlock()
	f.changed()
	return nil
}

func (f *fakeCore) ArchivedSessions() []agent.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agent.Snapshot(nil), f.archived...)
}

func (f *fakeCore) ArchivedSnapshot(id string) (agent.Snapshot, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.archived {
		if s.ID == id {
			return s, true
		}
	}
	return agent.Snapshot{}, false
}

func (f *fakeCore) DeleteArchived(id string) error {
	f.mu.Lock()
	if f.ctl.failWith != nil {
		err := f.ctl.failWith
		f.mu.Unlock()
		return err
	}
	f.deletedArch = append(f.deletedArch, id)
	kept := f.archived[:0:0]
	for _, s := range f.archived {
		if s.ID != id && s.ParentID != id {
			kept = append(kept, s)
		}
	}
	f.archived = kept
	f.mu.Unlock()
	f.changed()
	return nil
}

func (f *fakeCore) ListExternal(context.Context) ([]agent.ExternalSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agent.ExternalSession(nil), f.external...), nil
}

func (f *fakeCore) ImportSession(ext agent.ExternalSession) (string, error) {
	f.mu.Lock()
	if f.ctl.failWith != nil {
		err := f.ctl.failWith
		f.mu.Unlock()
		return "", err
	}
	f.imported = append(f.imported, ext)
	f.next++
	id := fmt.Sprintf("imp-%d", f.next)
	f.sessions = append(append([]agent.Snapshot(nil), f.sessions...), agent.Snapshot{
		ID: id, Title: ext.Title, Provider: ext.Provider, Cwd: ext.Cwd, Status: agent.StatusIdle,
	})
	f.mu.Unlock()
	f.changed()
	return id, nil
}

func (f *fakeCore) SyncSession(_ context.Context, sessionID string) error {
	f.mu.Lock()
	f.synced = append(f.synced, sessionID)
	f.mu.Unlock()
	f.changed()
	return nil
}

func (f *fakeCore) LoadBackgroundTask(_ context.Context, _, taskID string) (agent.BackgroundTaskDetail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d, ok := f.bgDetails[taskID]; ok {
		return d, nil
	}
	return agent.BackgroundTaskDetail{TaskID: taskID}, nil
}

func (f *fakeCore) MergeChild(id string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mergedIDs = append(f.mergedIDs, id)
	return 2, f.mergeErr
}

func (f *fakeCore) CheckMergeChild(_ string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.mergeConflicts...), nil
}

func (f *fakeCore) SearchSessions(query string, includeArchived bool, limit int) []agent.SessionSearchHit {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	if limit == 0 {
		limit = 50
	}
	f.mu.Lock()
	active := append([]agent.Snapshot(nil), f.sessions...)
	arch := append([]agent.Snapshot(nil), f.archived...)
	f.mu.Unlock()
	var hits []agent.SessionSearchHit
	scan := func(list []agent.Snapshot, archived bool) {
		for _, s := range list {
			count := 0
			snippet := s.Title
			var itemID string
			var kind agent.ItemKind
			if strings.Contains(strings.ToLower(s.Title), q) || strings.Contains(strings.ToLower(s.Cwd), q) {
				count++
			}
			for i := len(s.Items) - 1; i >= 0; i-- {
				if strings.Contains(strings.ToLower(s.Items[i].Text), q) {
					count++
					if itemID == "" {
						itemID = s.Items[i].ID
						kind = s.Items[i].Kind
						snippet = s.Items[i].Text
					}
				}
			}
			if count > 0 {
				hits = append(hits, agent.SessionSearchHit{
					SessionID: s.ID, Title: s.Title, Provider: s.Provider, Cwd: s.Cwd,
					Archived: archived, UpdatedAt: s.UpdatedAt, ItemID: itemID, ItemKind: kind,
					Snippet: snippet, MatchCount: count,
				})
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

func (f *fakeCore) RevertFile(sessionID, relPath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return f.gitErr
	}
	f.reverted = append(f.reverted, sessionID+":"+relPath)
	return nil
}

func (f *fakeCore) RevertPatch(sessionID, patch string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return f.gitErr
	}
	f.reverted = append(f.reverted, sessionID+":hunk")
	return nil
}

func (f *fakeCore) RestoreCheckpoint(sessionID, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return f.gitErr
	}
	f.checkpoints = append(f.checkpoints, sessionID+":"+ref)
	return nil
}

func (f *fakeCore) DiffCheckpoint(sessionID, ref string) ([]gitx.FileChange, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return nil, f.gitErr
	}
	return nil, nil
}

func (f *fakeCore) CommitChanges(sessionID, message string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return "", f.gitErr
	}
	f.commits = append(f.commits, sessionID+":"+message)
	return "a1b2c3d", nil
}

func (f *fakeCore) CreatePR(_ string, req gitx.CreatePRRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return "", f.gitErr
	}
	f.prs = append(f.prs, req)
	return "https://github.com/example/repo/pull/42", nil
}

func (f *fakeCore) LoadGitTree(_ string) (gitx.GitTree, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return gitx.GitTree{}, f.gitErr
	}
	return f.gitTree, nil
}

func (f *fakeCore) CommitDetail(_, hash string) (gitx.CommitDetail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return gitx.CommitDetail{}, f.gitErr
	}
	if d, ok := f.commitInfo[hash]; ok {
		return d, nil
	}
	return gitx.CommitDetail{Hash: hash, Subject: "Commit " + hash}, nil
}

func (f *fakeCore) SwitchBranch(sessionID, branch string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.switchErr != nil {
		return f.switchErr
	}
	if f.gitErr != nil {
		return f.gitErr
	}
	f.switched = append(f.switched, sessionID+":"+branch)
	f.gitTree.Branch = branch
	for i := range f.gitTree.Branches {
		f.gitTree.Branches[i].Current = f.gitTree.Branches[i].Name == branch
	}
	return nil
}

func (f *fakeCore) SmartSwitchBranch(sessionID, branch string, restoreStash bool) (gitx.SmartSwitchResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return gitx.SmartSwitchResult{}, f.gitErr
	}
	mode := "stash"
	if restoreStash {
		mode = "smart"
	}
	f.smartSw = append(f.smartSw, sessionID+":"+branch+":"+mode)
	f.gitTree.Branch = branch
	for i := range f.gitTree.Branches {
		f.gitTree.Branches[i].Current = f.gitTree.Branches[i].Name == branch
	}
	return f.smartRes, nil
}

func (f *fakeCore) CreateBranch(sessionID, branch string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return f.gitErr
	}
	f.createdBr = append(f.createdBr, sessionID+":"+branch)
	f.gitTree.Branch = branch
	for i := range f.gitTree.Branches {
		f.gitTree.Branches[i].Current = false
	}
	f.gitTree.Branches = append([]gitx.BranchInfo{{Name: branch, Current: true}}, f.gitTree.Branches...)
	return nil
}

func (f *fakeCore) DeleteBranch(sessionID, branch string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return f.gitErr
	}
	f.deletedBr = append(f.deletedBr, sessionID+":"+branch)
	return nil
}

func (f *fakeCore) MergeBranch(sessionID, branch string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return f.gitErr
	}
	f.mergedBr = append(f.mergedBr, sessionID+":"+branch)
	return nil
}

func (f *fakeCore) AbortMerge(sessionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return f.gitErr
	}
	f.abortedMerge = append(f.abortedMerge, sessionID)
	return nil
}

func (f *fakeCore) recordGitOp(op string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return f.gitErr
	}
	f.gitOps = append(f.gitOps, op)
	return nil
}

func (f *fakeCore) FetchGit(id string) error { return f.recordGitOp("fetch:" + id) }
func (f *fakeCore) PullGit(id string) error  { return f.recordGitOp("pull:" + id) }
func (f *fakeCore) PushGit(id string, plan gitx.PushPlan) error {
	f.mu.Lock()
	f.pushedPlans = append(f.pushedPlans, plan)
	f.mu.Unlock()
	return f.recordGitOp("push:" + id)
}
func (f *fakeCore) FetchTag(id string, tag gitx.TagRef) error {
	return f.recordGitOp("tag-fetch:" + id + ":" + tag.Remote + ":" + tag.Name)
}

// PushPreview returns f.pushPreview, giving one with outgoing work and no
// plan of its own the plan of a push of its branch to origin, as a real
// preview carries.
func (f *fakeCore) PushPreview(id string) (gitx.PushPreview, error) {
	if f.gitErr != nil {
		return gitx.PushPreview{}, f.gitErr
	}
	p := f.pushPreview
	if p.Plan.Root == "" && (p.NewBranch || len(p.Commits) > 0 || len(p.Files) > 0) {
		ref := "refs/heads/" + p.Branch
		p.Plan = gitx.PushPlan{
			Root: "/fake/" + id, Branch: p.Branch, Head: "fake-head", Remote: "origin",
			Refs: []gitx.PushRef{{Src: ref, Dst: ref, Object: "fake-head", New: p.NewBranch}},
		}
	}
	return p, nil
}
func (f *fakeCore) RemoteTags(_ string) (gitx.RemoteTagList, error) {
	if f.gitErr != nil {
		return gitx.RemoteTagList{}, f.gitErr
	}
	name := f.remoteName
	if name == "" {
		name = "origin"
	}
	out := make(map[string]gitx.RemoteTag, len(f.remoteTags))
	for k, v := range f.remoteTags {
		out[k] = gitx.RemoteTag{Object: v, Commit: v}
	}
	return gitx.RemoteTagList{Remote: name, Tags: out}, nil
}
func (f *fakeCore) CreateTag(id, name, target, msg string) error {
	return f.recordGitOp("tag-create:" + id + ":" + name + ":" + target + ":" + msg)
}
func (f *fakeCore) PushTag(id string, tag gitx.TagRef) error {
	f.mu.Lock()
	f.tagRefs = append(f.tagRefs, tag)
	f.mu.Unlock()
	return f.recordGitOp("tag-push:" + id + ":" + tag.Name)
}
func (f *fakeCore) PushTags(id string, tags []gitx.TagRef) error {
	names := make([]string, 0, len(tags))
	for _, t := range tags {
		names = append(names, t.Name)
	}
	f.mu.Lock()
	f.tagRefs = append(f.tagRefs, tags...)
	f.mu.Unlock()
	return f.recordGitOp("tag-push-tags:" + id + ":" + strings.Join(names, ","))
}
func (f *fakeCore) DeleteTag(id string, tag gitx.TagRef, deleteRemote bool) error {
	f.mu.Lock()
	f.tagRefs = append(f.tagRefs, tag)
	f.mu.Unlock()
	if deleteRemote {
		return f.recordGitOp("tag-delete-remote:" + id + ":" + tag.Name)
	}
	return f.recordGitOp("tag-delete:" + id + ":" + tag.Name)
}
func (f *fakeCore) CreateBranchAt(id, br, from string) error {
	return f.recordGitOp("branch-at:" + id + ":" + br + ":" + from)
}
func (f *fakeCore) ForceDeleteBranch(id, br string) error {
	return f.recordGitOp("force-del:" + id + ":" + br)
}
func (f *fakeCore) RebaseBranch(id, onto string) error {
	return f.recordGitOp("rebase:" + id + ":" + onto)
}
func (f *fakeCore) CherryPick(id, hash string) error {
	return f.recordGitOp("cherry-pick:" + id + ":" + hash)
}
func (f *fakeCore) RevertCommit(id, hash string) error {
	return f.recordGitOp("revert-commit:" + id + ":" + hash)
}
func (f *fakeCore) ResetToCommit(id, hash string, mode gitx.ResetMode) error {
	return f.recordGitOp("reset:" + string(mode) + ":" + id + ":" + hash)
}
func (f *fakeCore) StashApply(id, ref string) error {
	return f.recordGitOp("stash-apply:" + id + ":" + ref)
}
func (f *fakeCore) StashPop(id, ref string) error {
	return f.recordGitOp("stash-pop:" + id + ":" + ref)
}
func (f *fakeCore) StashDrop(id, ref string) error {
	return f.recordGitOp("stash-drop:" + id + ":" + ref)
}

func (f *fakeCore) ListGitHubIssues(_ string) ([]gitx.GitHubIssue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return nil, f.gitErr
	}
	return f.ghIssues, nil
}

func (f *fakeCore) CurrentPRReview(_ string) (gitx.PRContext, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return gitx.PRContext{}, f.gitErr
	}
	return f.ghPR, nil
}

func (f *fakeCore) ListCIRuns(_ string) ([]gitx.CIRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return nil, f.gitErr
	}
	return f.ghCIRuns, nil
}

func (f *fakeCore) FailedCILogs(_ string, _ int64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return "", f.gitErr
	}
	return f.ghCILogs, nil
}

func (f *fakeCore) AutoDraftPR(_ string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gitErr != nil {
		return "", "", f.gitErr
	}
	return f.prDraftTitle, f.prDraftBody, nil
}

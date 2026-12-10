package view

import (
	"path/filepath"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

// Sidebar filters.
const (
	filterAll = iota
	filterAttention
	filterRunning
	filterRecent
)

// attentionTier splits the "For me / 待处理" view into two actionable buckets:
// immediate items that clear once handled/read, and unfinished/follow-up items
// that stay surfaced even after the user switches away.
type attentionTier int

const (
	attentionNone attentionTier = iota
	attentionUrgent
	attentionFollowUp
)

// attentionKind explains why a session is surfaced in "For me / 待处理".
type attentionKind int

const (
	attnNone attentionKind = iota
	attnApproval
	attnFailed
	attnUnreadReply
	attnFollowUp
	attnDraft
	attnSteps
	attnPlan
	attnWorktree
)

type attentionInfo struct {
	tier  attentionTier
	kind  attentionKind
	label string
}

// unread reports whether a session changed since the user last looked at it
// and settled into a meaningful terminal state (excluding manual stops and
// never-run empty sessions).
func (m *Model) unread(s agent.Snapshot) bool {
	if s.Status.Busy() {
		return false
	}
	if s.ID == m.selected && !m.pageOpen() {
		return false
	}
	if s.Status == agent.StatusInterrupted {
		return false
	}
	if s.Status == agent.StatusIdle && !hasSessionRun(s) {
		return false
	}
	if s.UpdatedAt.IsZero() {
		return false
	}
	return s.UpdatedAt.After(m.seen[s.ID])
}

// markSeen records that the user looked at session id up through at and
// persists the timestamp when settings are attached.
func (m *Model) markSeen(id string, at time.Time) {
	if id == "" || isDraftSession(id) {
		return
	}
	if m.seen == nil {
		m.seen = map[string]time.Time{}
	}
	if prev, ok := m.seen[id]; ok && !at.After(prev) {
		return
	}
	m.seen[id] = at
	m.saveSidebarAttention()
}

// look marks the sessions the user sees as read: on first launch (before
// persisted timestamps exist) all current sessions count as seen, then the
// currently viewed session whenever no full-page view covers it.
func (m *Model) look() {
	if !m.seeded {
		for _, s := range m.sessions {
			m.seen[s.ID] = s.UpdatedAt
		}
		m.seeded = true
	}
	if s, ok := m.Selected(); ok && !m.pageOpen() && !s.Status.Busy() {
		m.markSeen(s.ID, s.UpdatedAt)
	}
}

func (m *Model) hasUnsentDraft(id string) bool {
	if d, ok := m.drafts[id]; ok && d != nil && strings.TrimSpace(*d) != "" {
		return true
	}
	if len(m.attached[id]) > 0 || len(m.pastedBlocks[id]) > 0 {
		return true
	}
	return false
}

func incompleteStepsCount(steps []agent.Step) (done, total int) {
	total = len(steps)
	for _, st := range steps {
		if st.Status == agent.StepDone {
			done++
		}
	}
	return done, total
}

func (m *Model) worktreeHasChanges(s agent.Snapshot) bool {
	if s.Worktree == "" || !hasSessionRun(s) || m.core == nil {
		return false
	}
	res := m.core.Changes(s)
	return res.State == changes.Ready && len(res.Changes.Files) > 0
}

func (m *Model) isAttentionDismissed(s agent.Snapshot) bool {
	at, ok := m.attentionDismissed[s.ID]
	if !ok || at.IsZero() {
		return false
	}
	if s.UpdatedAt.IsZero() {
		return true
	}
	return !s.UpdatedAt.After(at)
}

// sessionAttention classifies why session s needs the user's attention right
// now (tier 1: urgent) or remains unfinished for follow-up (tier 2: follow-up).
func (m *Model) sessionAttention(s agent.Snapshot) attentionInfo {
	if isDraftSession(s.ID) {
		return attentionInfo{}
	}
	// Tier 1: Urgent — approvals, unread failures, unread finished replies.
	if len(s.Approvals) > 0 || s.Status == agent.StatusWaiting {
		return attentionInfo{
			tier:  attentionUrgent,
			kind:  attnApproval,
			label: locales.AttentionReasonApproval(),
		}
	}
	if s.Status == agent.StatusFailed && m.unread(s) {
		return attentionInfo{
			tier:  attentionUrgent,
			kind:  attnFailed,
			label: locales.AttentionReasonFailed(),
		}
	}
	if s.Status == agent.StatusDone && m.unread(s) && !(s.ParentID != "" && s.Reporting) {
		return attentionInfo{
			tier:  attentionUrgent,
			kind:  attnUnreadReply,
			label: locales.AttentionReasonNewReply(),
		}
	}

	// Tier 2: Unfinished / Follow-up — only for settled top-level sessions so
	// internal sub-agents do not clutter the follow-up queue.
	if s.Status.Busy() || s.ParentID != "" {
		return attentionInfo{}
	}
	if m.followUp[s.ID] {
		return attentionInfo{
			tier:  attentionFollowUp,
			kind:  attnFollowUp,
			label: locales.AttentionReasonFollowUp(),
		}
	}
	if m.isAttentionDismissed(s) {
		return attentionInfo{}
	}
	if m.hasUnsentDraft(s.ID) {
		return attentionInfo{
			tier:  attentionFollowUp,
			kind:  attnDraft,
			label: locales.AttentionReasonDraft(),
		}
	}
	if done, total := incompleteStepsCount(s.Steps); total > 0 && done < total {
		return attentionInfo{
			tier:  attentionFollowUp,
			kind:  attnSteps,
			label: locales.AttentionReasonSteps(intStr(done), intStr(total)),
		}
	}
	if s.PlanMode && hasAgentReply(s) {
		return attentionInfo{
			tier:  attentionFollowUp,
			kind:  attnPlan,
			label: locales.AttentionReasonPlan(),
		}
	}
	if m.worktreeHasChanges(s) {
		return attentionInfo{
			tier:  attentionFollowUp,
			kind:  attnWorktree,
			label: locales.AttentionReasonWorktree(),
		}
	}
	return attentionInfo{}
}

func intStr(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// needsUser reports whether a session requires the user's immediate response
// or has an active unfinished follow-up signal.
func (m *Model) needsUser(s agent.Snapshot) bool {
	return m.sessionAttention(s).tier != attentionNone
}

// toggleFollowUp flips the explicit "Follow up / 待继续" flag on session id.
func (m *Model) toggleFollowUp(id string) {
	if id == "" || isDraftSession(id) {
		return
	}
	if m.followUp == nil {
		m.followUp = map[string]bool{}
	}
	if m.followUp[id] {
		delete(m.followUp, id)
	} else {
		m.followUp[id] = true
		delete(m.attentionDismissed, id)
	}
	m.saveSidebarAttention()
}

// markUnread rewinds a session's seen marker so it resurfaces as unread.
func (m *Model) markUnread(s agent.Snapshot) {
	if s.ID == "" || isDraftSession(s.ID) {
		return
	}
	if m.seen == nil {
		m.seen = map[string]time.Time{}
	}
	if !s.UpdatedAt.IsZero() {
		m.seen[s.ID] = s.UpdatedAt.Add(-time.Nanosecond)
	} else {
		delete(m.seen, s.ID)
	}
	delete(m.attentionDismissed, s.ID)
	m.saveSidebarAttention()
}

// dismissAttention clears a session from "For me / 待处理" without archiving it:
// marks it seen, clears manual follow-up, and suppresses current automatic
// follow-up signals until the session updates again.
func (m *Model) dismissAttention(s agent.Snapshot) {
	if s.ID == "" || isDraftSession(s.ID) {
		return
	}
	if m.seen == nil {
		m.seen = map[string]time.Time{}
	}
	if m.attentionDismissed == nil {
		m.attentionDismissed = map[string]time.Time{}
	}
	at := s.UpdatedAt
	if at.IsZero() {
		at = m.now()
	}
	m.seen[s.ID] = at
	delete(m.followUp, s.ID)
	m.attentionDismissed[s.ID] = at
	if m.filterKept.id == s.ID && m.filterKept.filter == filterAttention {
		m.filterKept = keptRow{}
	}
	m.saveSidebarAttention()
}

// markAllAttentionRead marks every unread reply or unread failure in the
// current project scope as seen without touching approvals or manual follow-ups.
func (m *Model) markAllAttentionRead() {
	if m.seen == nil {
		m.seen = map[string]time.Time{}
	}
	changed := false
	for _, s := range m.visibleSidebarSessions() {
		if m.sidebarProject != "" && projectOf(s) != m.sidebarProject {
			continue
		}
		info := m.sessionAttention(s)
		if info.kind == attnUnreadReply || info.kind == attnFailed {
			at := s.UpdatedAt
			if at.IsZero() {
				at = m.now()
			}
			m.seen[s.ID] = at
			changed = true
		}
	}
	if changed {
		if m.filterKept.filter == filterAttention {
			m.filterKept = keptRow{}
		}
		m.saveSidebarAttention()
	}
}

// attentionWorkflowRuns returns workflow runs currently waiting on a human
// gate or tool approval, scoped to m.sidebarProject when set.
func (m *Model) attentionWorkflowRuns() []wfengine.RunRecord {
	var out []wfengine.RunRecord
	for _, r := range m.wfCanvas.runs {
		if r.Status != wfengine.RunWaitingGate && len(m.workflowRunApprovals(r)) == 0 {
			continue
		}
		if m.sidebarProject != "" && r.Cwd != "" && filepath.Clean(r.Cwd) != m.sidebarProject {
			continue
		}
		out = append(out, r)
	}
	return out
}

// isWorkflowWorkerSession reports whether s is an internal execution session
// owned by a workflow run (hidden from the main sidebar so runs stay clean).
func isWorkflowWorkerSession(s agent.Snapshot) bool {
	return s.WorkflowRunID != ""
}

// isWorkflowSession reports whether s belongs to a workflow run, including
// legacy pre-tag runs whose node records still reference s.ID.
func (m *Model) isWorkflowSession(s agent.Snapshot) bool {
	if isWorkflowWorkerSession(s) {
		return true
	}
	for _, r := range m.wfCanvas.runs {
		for _, st := range r.Nodes {
			if st != nil && st.SessionID == s.ID {
				return true
			}
		}
	}
	return false
}

func (m *Model) visibleSidebarSessions() []agent.Snapshot {
	wfSessions := m.workflowRunSessionSet()
	out := make([]agent.Snapshot, 0, len(m.sessions))
	for _, s := range m.sessions {
		if isWorkflowWorkerSession(s) || wfSessions[s.ID] {
			continue
		}
		out = append(out, s)
	}
	return out
}

func (m *Model) workflowRunSessionSet() map[string]bool {
	if len(m.wfCanvas.runs) == 0 {
		return nil
	}
	set := make(map[string]bool)
	for _, r := range m.wfCanvas.runs {
		for _, st := range r.Nodes {
			if st != nil && st.SessionID != "" {
				set[st.SessionID] = true
			}
		}
	}
	return set
}

// sidebarRows are the sidebar's rows under the filter and search, each
// with the sessions above it, so a match keeps its place in its tree.
func (m *Model) sidebarRows() []sessionRow {
	visible := m.visibleSidebarSessions()
	rows := treeRows(visible)
	query := strings.ToLower(strings.TrimSpace(m.sidebarQuery))
	if (m.sidebarFilter == filterAll || m.sidebarFilter == filterRecent) && query == "" {
		return rows
	}
	parent := make(map[string]string, len(visible))
	for _, s := range visible {
		parent[s.ID] = s.ParentID
	}
	keep := map[string]bool{}
	for _, r := range rows {
		if !m.matches(r.Snapshot, query) {
			continue
		}
		for id, n := r.ID, 0; id != "" && !keep[id] && n <= len(rows); id, n = parent[id], n+1 {
			keep[id] = true
		}
	}
	out := rows[:0:0]
	for _, r := range rows {
		if keep[r.ID] {
			out = append(out, r)
		}
	}
	return out
}

// keptRow is the session shown that the filter matched while the user
// looked at it: it stays listed under that filter as it stops matching,
// so it does not leave as the user deals with it.
type keptRow struct {
	id     string
	filter int
}

func (m *Model) matches(s agent.Snapshot, query string) bool {
	if m.filterKept.filter != m.sidebarFilter {
		m.filterKept = keptRow{} // another filter forgets it
	}
	match := m.filterMatches(s)
	if s.ID == m.selected && query == "" {
		if match {
			m.filterKept = keptRow{s.ID, m.sidebarFilter}
		}
		return match || m.filterKept == keptRow{s.ID, m.sidebarFilter}
	}
	if !match {
		return false
	}
	if query == "" {
		return true
	}
	return strings.Contains(strings.ToLower(sessionTitle(s)), query) || strings.Contains(strings.ToLower(s.Cwd), query) ||
		m.searchTranscript(s, query)
}

// filterMatches reports whether the sidebar's filter takes s.
func (m *Model) filterMatches(s agent.Snapshot) bool {
	switch m.sidebarFilter {
	case filterAttention:
		return m.needsUser(s)
	case filterRunning:
		return atWork(s)
	}
	return true
}

// keepShown keeps id listed when the filter takes it as the user opens
// it: opening a session reads it, which can take it out of the filter.
func (m *Model) keepShown(id string) {
	for _, s := range m.sessions {
		if s.ID == id && s.ID != m.selected && m.filterMatches(s) {
			m.filterKept = keptRow{id, m.sidebarFilter}
		}
	}
}

// searchHit is what a search of a transcript found, for the query and the
// count of items it read: items only grow, so it holds until either moves.
type searchHit struct {
	query string
	items int
	hit   bool
}

// searchTranscript is transcriptHolds, read again only when the query or
// the transcript changed, not on every frame.
func (m *Model) searchTranscript(s agent.Snapshot, query string) bool {
	if h, ok := m.searched[s.ID]; ok && h.query == query && h.items == len(s.Items) {
		return h.hit
	}
	if m.searched == nil {
		m.searched = map[string]searchHit{}
	}
	hit := transcriptHolds(s, query)
	m.searched[s.ID] = searchHit{query, len(s.Items), hit}
	return hit
}

// searchedItems bounds how far back a search reads a transcript.
const searchedItems = 400

// transcriptHolds reports whether a session's latest messages hold query.
func transcriptHolds(s agent.Snapshot, query string) bool {
	items := s.Items
	if len(items) > searchedItems {
		items = items[len(items)-searchedItems:]
	}
	for _, it := range items {
		if it.Kind != agent.ItemNote && strings.Contains(strings.ToLower(it.Text), query) {
			return true
		}
	}
	return false
}

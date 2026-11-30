package view

import (
	"strings"

	"agent-desk/internal/agent"
)

// Sidebar filters.
const (
	filterAll = iota
	filterAttention
	filterRunning
)

// unread reports whether a session changed since the user last looked at
// it, and has settled: its turn is over.
func (m *Model) unread(s agent.Snapshot) bool {
	if s.ID == m.selected || s.Status.Busy() {
		return false
	}
	return s.UpdatedAt.After(m.seen[s.ID])
}

// look marks the sessions the user sees as read: at first all of them,
// then the one shown.
func (m *Model) look() {
	if !m.seeded {
		for _, s := range m.sessions {
			m.seen[s.ID] = s.UpdatedAt
		}
		m.seeded = true
	}
	if s, ok := m.Selected(); ok && !m.pageOpen() {
		m.seen[s.ID] = s.UpdatedAt
	}
}

// needsUser reports whether a session waits for the user: an action to
// approve, a failure, or news the user has not seen.
func (m *Model) needsUser(s agent.Snapshot) bool {
	return len(s.Approvals) > 0 || s.Status == agent.StatusFailed || m.unread(s)
}

// sidebarRows are the sidebar's rows under the filter and search, each
// with the sessions above it, so a match keeps its place in its tree.
func (m *Model) sidebarRows() []sessionRow {
	rows := treeRows(m.sessions)
	query := strings.ToLower(strings.TrimSpace(m.sidebarQuery))
	if m.sidebarFilter == filterAll && query == "" {
		return rows
	}
	parent := make(map[string]string, len(m.sessions))
	for _, s := range m.sessions {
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

func (m *Model) matches(s agent.Snapshot, query string) bool {
	if s.ID == m.selected && query == "" {
		return true // under a filter, the session shown stays in the list
	}
	switch m.sidebarFilter {
	case filterAttention:
		if !m.needsUser(s) {
			return false
		}
	case filterRunning:
		if !s.Status.Busy() {
			return false
		}
	}
	if query == "" {
		return true
	}
	return strings.Contains(strings.ToLower(sessionTitle(s)), query) || strings.Contains(strings.ToLower(s.Cwd), query) ||
		m.searchTranscript(s, query)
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

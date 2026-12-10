package session

import (
	"cmp"
	"slices"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
	"agent-desk/internal/textfold"
)

// snippetRunes is how many runes of an item a result previews, and
// snippetLead how many of them come before the match.
const (
	snippetRunes = 140
	snippetLead  = 45
)

// SearchSessions searches active sessions (and optionally archived sessions on
// disk) for query, ignoring case as Unicode folds it, across session titles
// and transcript items. It returns matches ordered by most recently updated
// first: up to limit of them, 50 for a limit of 0 and all of them for a
// negative limit, so a caller filtering them further can cut them after.
func (m *Manager) SearchSessions(query string, includeArchived bool, limit int) []agent.SessionSearchHit {
	q := textfold.NewQuery(strings.TrimSpace(query))
	if q.Empty() {
		return nil
	}
	if limit == 0 {
		limit = 50
	}
	var hits []agent.SessionSearchHit
	seen := map[string]bool{}

	for _, s := range m.Sessions() {
		seen[s.ID] = true
		if len(s.Items) == 0 {
			if items, _, err := m.opts.Store.Items(s.ID); err == nil && len(items) > 0 {
				s.Items = items
			}
		}
		if hit, ok := matchSessionTranscript(s, q, false); ok {
			hits = append(hits, hit)
		}
	}

	if includeArchived {
		metas := m.opts.Store.List()
		roots := archiveRoots(metas)
		for _, meta := range metas {
			if !meta.Archived || seen[meta.ID] {
				continue
			}
			snap := metaSnapshot(meta)
			items, _, err := m.opts.Store.Items(meta.ID)
			if err == nil {
				snap.Items = items
			}
			if hit, ok := matchSessionTranscript(snap, q, true); ok {
				hit.ArchiveRoot = roots[meta.ID]
				hits = append(hits, hit)
			}
		}
	}

	slices.SortStableFunc(hits, func(a, b agent.SessionSearchHit) int {
		if a.Archived != b.Archived {
			if !a.Archived {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.UpdatedAt.UnixNano(), a.UpdatedAt.UnixNano())
	})
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

// archiveRoots maps each archived session to the top of its archived tree:
// the nearest archived ancestor whose parent is not archived, the session
// Unarchive brings the tree back by.
func archiveRoots(metas []store.SessionMeta) map[string]string {
	parent := map[string]string{}
	archived := map[string]bool{}
	for _, meta := range metas {
		parent[meta.ID] = meta.ParentID
		archived[meta.ID] = meta.Archived
	}
	roots := map[string]string{}
	for _, meta := range metas {
		if !meta.Archived {
			continue
		}
		id := meta.ID
		// Bounded by the number of sessions, against a broken cycle.
		for range len(metas) {
			p := parent[id]
			if p == "" || !archived[p] {
				break
			}
			id = p
		}
		roots[meta.ID] = id
	}
	return roots
}

// matchSessionTranscript checks title and transcript items against q. The
// item being streamed is the newest, then the finished items newest first:
// the newest match gives the result its item and preview.
func matchSessionTranscript(s agent.Snapshot, q textfold.Query, archived bool) (agent.SessionSearchHit, bool) {
	count := 0
	var firstItemID string
	var firstKind agent.ItemKind
	var snippet string
	take := func(it agent.Item) {
		matched, snip := matchItemText(it, q)
		if !matched {
			return
		}
		count++
		if snippet == "" {
			firstItemID, firstKind, snippet = it.ID, it.Kind, snip
		}
	}

	if q.Contains(s.Title) || q.Contains(s.Cwd) {
		count++
	}
	if s.Live != nil {
		take(*s.Live)
	}
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Live != nil && s.Items[i].ID == s.Live.ID {
			continue
		}
		take(s.Items[i])
	}
	if count == 0 {
		return agent.SessionSearchHit{}, false
	}
	if snippet == "" {
		snippet = s.Title
	}
	return agent.SessionSearchHit{
		SessionID:  s.ID,
		Title:      s.Title,
		Provider:   s.Provider,
		Cwd:        s.Cwd,
		Archived:   archived,
		UpdatedAt:  s.UpdatedAt,
		ItemID:     firstItemID,
		ItemKind:   firstKind,
		Snippet:    snippet,
		MatchCount: count,
	}, true
}

func matchItemText(it agent.Item, q textfold.Query) (bool, string) {
	if idx := q.Index(it.Text); idx >= 0 {
		return true, focusedSnippet(it.Text, idx, q.Len())
	}
	if idx := q.Index(it.Title); idx >= 0 {
		return true, focusedSnippet(it.Title, idx, q.Len())
	}
	return false, ""
}

// focusedSnippet previews text around the match at rune offset at, of
// length runes, on one line.
func focusedSnippet(text string, at, length int) string {
	runes := []rune(text)
	start, end := 0, len(runes)
	if len(runes) > snippetRunes {
		start = max(0, at-snippetLead)
		// A match longer than the preview still shows its start.
		end = min(len(runes), start+max(snippetRunes, min(length, snippetRunes)))
		if end-start < snippetRunes {
			start = max(0, end-snippetRunes)
		}
	}
	out := flatten(string(runes[start:end]))
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}

// flatten puts text on one line: each line break, CRLF or not, is a space.
func flatten(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

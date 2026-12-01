package session

import (
	"cmp"
	"slices"
	"strings"

	"agent-desk/internal/agent"
)

// SearchSessions searches active sessions (and optionally archived sessions on
// disk) for query (case-insensitive) across session titles and transcript items,
// returning up to limit matches ordered by most recently updated first.
func (m *Manager) SearchSessions(query string, includeArchived bool, limit int) []agent.SessionSearchHit {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	if limit <= 0 {
		limit = 50
	}
	var hits []agent.SessionSearchHit
	seen := map[string]bool{}

	for _, s := range m.Sessions() {
		seen[s.ID] = true
		if hit, ok := matchSessionTranscript(s, q, false); ok {
			hits = append(hits, hit)
		}
	}

	if includeArchived {
		for _, meta := range m.opts.Store.List() {
			if !meta.Archived || seen[meta.ID] {
				continue
			}
			snap := metaSnapshot(meta)
			items, _, err := m.opts.Store.Items(meta.ID)
			if err == nil {
				snap.Items = items
			}
			if hit, ok := matchSessionTranscript(snap, q, true); ok {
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
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

// matchSessionTranscript checks title and transcript items (newest item first
// for the displayed snippet) against the lowercased query q.
func matchSessionTranscript(s agent.Snapshot, q string, archived bool) (agent.SessionSearchHit, bool) {
	count := 0
	var firstItemID string
	var firstKind agent.ItemKind
	var snippet string

	if strings.Contains(strings.ToLower(s.Title), q) || strings.Contains(strings.ToLower(s.Cwd), q) {
		count++
	}
	for i := len(s.Items) - 1; i >= 0; i-- {
		it := s.Items[i]
		if matched, snip := matchItemText(it, q); matched {
			count++
			if snippet == "" {
				firstItemID = it.ID
				firstKind = it.Kind
				snippet = snip
			}
		}
	}
	if s.Live != nil {
		if matched, snip := matchItemText(*s.Live, q); matched {
			count++
			if snippet == "" {
				firstItemID = s.Live.ID
				firstKind = s.Live.Kind
				snippet = snip
			}
		}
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

func matchItemText(it agent.Item, q string) (bool, string) {
	if idx := strings.Index(strings.ToLower(it.Text), q); idx >= 0 {
		return true, focusedSnippet(it.Text, idx, len(q))
	}
	if idx := strings.Index(strings.ToLower(it.Title), q); idx >= 0 {
		return true, focusedSnippet(it.Title, idx, len(q))
	}
	return false, ""
}

func focusedSnippet(text string, matchByteIdx, matchLen int) string {
	// Collapse newlines to spaces for clean single/two-line display.
	flat := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", " "), "\n", " ")
	runes := []rune(flat)
	if len(runes) <= 140 {
		return strings.TrimSpace(flat)
	}
	// Convert byte index in original text approximately to rune offset.
	prefixRunes := len([]rune(text[:min(matchByteIdx, len(text))]))
	start := max(0, prefixRunes-45)
	end := min(len(runes), start+140)
	if end-start < 140 && start > 0 {
		start = max(0, end-140)
	}
	out := strings.TrimSpace(string(runes[start:end]))
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	_ = matchLen
	return out
}

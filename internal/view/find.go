package view

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/textfold"
)

// OpenFind shows the find bar over the session's transcript.
func (m *Model) OpenFind() {
	if !m.pageOpen() {
		m.findOpen = true
	}
}

// findBar finds text in the session's transcript, scrolling to each match
// as the user steps through them.
func (m *Model) findBar(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if !m.findOpen {
		return
	}
	entries := buildTranscriptEntries(s)
	query := m.findQuery
	matches := findEntryMatches(entries, query)
	if m.findMatch >= len(matches) {
		m.findMatch = 0
	}
	var bar ui.Element
	ui.Box(c).Padding(0, 16, 8, 16).Children(func() {
		bar = ui.FindBar(c, &m.findOpen, &m.findQuery, len(matches), &m.findMatch)
	})
	if m.findQuery != query {
		// The bar took the text typed as it was built: the matches are of
		// the query before it. Find the new one's, and scroll to them.
		matches = findEntryMatches(entries, m.findQuery)
		m.findMatch = 0
	}
	moved := bar.Changed() || m.findQuery != m.foundQuery
	m.foundQuery = m.findQuery
	if moved && len(matches) > 0 {
		m.transcript(s.ID).ScrollTo(matches[min(m.findMatch, len(matches)-1)], ui.Center)
	}
}

// transcriptRows are the rows a transcript shows: its items, then the one
// being written.
func transcriptRows(s agent.Snapshot) []agent.Item {
	rows := s.Items
	if s.Live != nil {
		rows = append(rows[:len(rows):len(rows)], *s.Live)
	}
	return rows
}

// findItems are the rows whose text or title holds query, ignoring case.
func findItems(rows []agent.Item, query string) []int {
	q := textfold.NewQuery(strings.TrimSpace(query))
	if q.Empty() {
		return nil
	}
	var out []int
	for i, it := range rows {
		if q.Contains(it.Text) || q.Contains(it.Title) {
			out = append(out, i)
		}
	}
	return out
}

package view

import "agent-desk/internal/agent"

// sessionRow is a session as the sidebar lists it.
type sessionRow struct {
	agent.Snapshot
	// depth is how far it is from the session the user started.
	depth int
}

// treeRows lists sessions with each one's children right below it. Siblings
// keep the order they came in; a session whose parent is gone is listed as
// one of the user's own.
func treeRows(sessions []agent.Snapshot) []sessionRow {
	known := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		known[s.ID] = true
	}
	kids := map[string][]agent.Snapshot{}
	var roots []agent.Snapshot
	for _, s := range sessions {
		if s.ParentID != "" && known[s.ParentID] && s.ParentID != s.ID {
			kids[s.ParentID] = append(kids[s.ParentID], s)
		} else {
			roots = append(roots, s)
		}
	}
	out := make([]sessionRow, 0, len(sessions))
	seen := make(map[string]bool, len(sessions))
	var walk func(s agent.Snapshot, depth int)
	walk = func(s agent.Snapshot, depth int) {
		if seen[s.ID] {
			return
		}
		seen[s.ID] = true
		out = append(out, sessionRow{Snapshot: s, depth: depth})
		for _, k := range kids[s.ID] {
			walk(k, depth+1)
		}
	}
	for _, r := range roots {
		walk(r, 0)
	}
	// Sessions in a cycle of parents, which only a damaged index can hold,
	// have no root: list them anyway.
	for _, s := range sessions {
		walk(s, 0)
	}
	return out
}

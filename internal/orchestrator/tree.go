package orchestrator

import (
	"slices"

	"agent-desk/internal/agent"
)

func index(snaps []agent.Snapshot) map[string]agent.Snapshot {
	out := make(map[string]agent.Snapshot, len(snaps))
	for _, s := range snaps {
		out[s.ID] = s
	}
	return out
}

// depth is how far a session is from the session the user started.
func depth(tree map[string]agent.Snapshot, id string) int {
	d := 0
	for s, ok := tree[id]; ok && s.ParentID != "" && d <= MaxDepth; s, ok = tree[s.ParentID] {
		d++
	}
	return d
}

func root(tree map[string]agent.Snapshot, id string) string {
	for i := 0; i <= MaxDepth; i++ {
		s, ok := tree[id]
		if !ok || s.ParentID == "" {
			return id
		}
		id = s.ParentID
	}
	return id
}

// children counts the sessions agents created under a root.
func children(tree map[string]agent.Snapshot, rootID string) int {
	n := 0
	for id, s := range tree {
		if s.ParentID != "" && root(tree, id) == rootID {
			n++
		}
	}
	return n
}

// descendants are the sessions under id, nearest first.
func descendants(tree map[string]agent.Snapshot, id string) []string {
	var out []string
	level := []string{id}
	for d := 0; d < MaxDepth && len(level) > 0; d++ {
		var next []string
		for _, parent := range level {
			for cid, s := range tree {
				if s.ParentID == parent && cid != id {
					next = append(next, cid)
				}
			}
		}
		slices.Sort(next)
		out = append(out, next...)
		level = next
	}
	return out
}

// isDescendant reports whether id is a session under ancestor.
func isDescendant(tree map[string]agent.Snapshot, ancestor, id string) bool {
	s, ok := tree[id]
	for i := 0; ok && i <= MaxDepth && s.ParentID != ""; i++ {
		if s.ParentID == ancestor {
			return true
		}
		s, ok = tree[s.ParentID]
	}
	return false
}

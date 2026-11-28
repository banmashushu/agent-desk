package orchestrator

import "agent-desk/internal/agent"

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

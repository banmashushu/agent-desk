package session

import (
	"testing"

	"agent-desk/internal/agent"
)

func TestSnapshotNeedsStepsBackfill(t *testing.T) {
	cases := []struct {
		title string
		want  bool
	}{
		{title: "update_steps", want: true},
		{title: "Run update_steps", want: true},
		{title: "Run update_plan (3 items)", want: true},
		{title: "mcp__tools__todowrite", want: true},
		{title: "agent.taskupdate", want: true},
		{title: "taskcreate add tests", want: true},
		{title: "Run read_file", want: false},
		{title: "edit_file main.go", want: false},
	}
	for _, tc := range cases {
		snap := agent.Snapshot{
			Items: []agent.Item{{ID: "1", Kind: agent.ItemTool, Title: tc.title}},
		}
		if got := snapshotNeedsStepsBackfill(snap); got != tc.want {
			t.Errorf("snapshotNeedsStepsBackfill(%q) = %v, want %v", tc.title, got, tc.want)
		}
	}
}

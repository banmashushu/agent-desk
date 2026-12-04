package desktop

import (
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

func TestDetectSessionPitfallsFailFixClosedLoop(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "agent-desk")
	snap := agent.Snapshot{
		ID:    "sess-1",
		Title: "Fix sidebar toggle",
		Repo:  proj,
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "Fix the failing sidebar unit test"},
			{
				Kind:   agent.ItemTool,
				Title:  "CGO_ENABLED=0 go test ./internal/view/...",
				Failed: true,
				Text:   "--- FAIL: TestSidebarToggle (0.01s)\ninternal/view/sidebar_test.go:42: expected pill pinned right\nFAIL",
			},
			{
				Kind:  agent.ItemTool,
				Title: "edit_file internal/view/sidebar.go",
				Text:  "Updated internal/view/sidebar.go",
			},
			{
				Kind:   agent.ItemTool,
				Title:  "CGO_ENABLED=0 go test ./internal/view/...",
				Failed: false,
				Text:   "ok  agent-desk/internal/view 0.42s",
			},
			{
				Kind: agent.ItemAgent,
				Text: "Placed kidToggle after hovered actions so hover buttons no longer shift it left.",
			},
		},
	}

	drafts := detectSessionPitfalls(snap)
	if len(drafts) != 1 {
		t.Fatalf("got %d drafts, want 1: %+v", len(drafts), drafts)
	}
	d := drafts[0]
	if !d.IsDraft() {
		t.Fatalf("expected draft status, got %q", d.Status)
	}
	if d.Category != config.MemoryCategoryBuildTest {
		t.Fatalf("category = %q, want %q", d.Category, config.MemoryCategoryBuildTest)
	}
	if !strings.Contains(d.Content, "TestSidebarToggle") || !strings.Contains(d.Content, "kidToggle") {
		t.Fatalf("unexpected draft content:\n%s", d.Content)
	}
	if len(d.Paths) == 0 || d.Paths[0] != "internal/view/**" {
		t.Fatalf("paths = %v, want [internal/view/**]", d.Paths)
	}
}

func TestDetectSessionPitfallsIgnoresNoisyExploreFailure(t *testing.T) {
	snap := agent.Snapshot{
		ID:   "sess-2",
		Repo: "/tmp/repo",
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "Check where userSend lives"},
			{Kind: agent.ItemTool, Title: "rg -n userSend internal/", Failed: true, Text: "zsh:1: command not found: rg"},
			{Kind: agent.ItemTool, Title: "grep -rn userSend internal/", Failed: false, Text: "internal/session/queue.go:20"},
			{Kind: agent.ItemAgent, Text: "Found userSend in queue.go."},
		},
	}
	if drafts := detectSessionPitfalls(snap); len(drafts) != 0 {
		t.Fatalf("expected 0 drafts for noisy exploration failure, got %+v", drafts)
	}
}

func TestDetectSessionPitfallsUserCorrection(t *testing.T) {
	snap := agent.Snapshot{
		ID:    "sess-3",
		Title: "Local build",
		Repo:  "/tmp/repo",
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "不要用 pkill 重启 agent-desk，以后统一用 go tool mygo build -skip-dmg。"},
			{Kind: agent.ItemAgent, Text: "好的，已记住。"},
		},
	}
	drafts := detectSessionPitfalls(snap)
	if len(drafts) != 1 {
		t.Fatalf("got %d drafts, want 1: %+v", len(drafts), drafts)
	}
	if drafts[0].Category != config.MemoryCategoryPitfall {
		t.Fatalf("category = %q, want pitfall", drafts[0].Category)
	}
	if !strings.Contains(drafts[0].Title, "不要用 pkill") {
		t.Fatalf("unexpected title: %q", drafts[0].Title)
	}

	// Questions should NOT trigger false positive user-correction drafts.
	qSnap := agent.Snapshot{
		ID:   "sess-4",
		Repo: "/tmp/repo",
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "为什么不要用 pkill 重启？"},
		},
	}
	if got := detectSessionPitfalls(qSnap); len(got) != 0 {
		t.Fatalf("question triggered false draft: %+v", got)
	}
}

// failFixSnap is a text fixture of one turn: the user's ask, then the tools
// given, in order. Nothing is run.
func failFixSnap(proj string, tools ...agent.Item) agent.Snapshot {
	items := []agent.Item{{Kind: agent.ItemUser, Text: "Make the tests pass"}}
	items = append(items, tools...)
	items = append(items, agent.Item{Kind: agent.ItemAgent, Text: "Done: the parser handles empty input now."})
	return agent.Snapshot{ID: "sess-ff", Title: "Fix parser", Repo: proj, Items: items}
}

var goTestFailed = agent.Item{
	Kind: agent.ItemTool, Title: "go test ./internal/parser/...", Failed: true,
	Text: "--- FAIL: TestEmpty (0.00s)\ninternal/parser/parse_test.go:12: unexpected EOF\nFAIL",
}

// A later success of another, unrelated command of the same program, with
// nothing changed between, is no fix: no draft claims one.
func TestFailFixNeedsARelatedVerificationAndAFix(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "repo")
	cases := map[string][]agent.Item{
		"unrelated success (go version)": {
			goTestFailed,
			{Kind: agent.ItemTool, Title: "go version", Text: "go version go1.27.4 darwin/arm64"},
		},
		"edit, then only an unrelated success": {
			goTestFailed,
			{Kind: agent.ItemTool, Title: "edit_file internal/parser/parse.go", Text: "Updated internal/parser/parse.go"},
			{Kind: agent.ItemTool, Title: "go version", Text: "go version go1.27.4 darwin/arm64"},
		},
		"same command passing again with nothing changed": {
			goTestFailed,
			{Kind: agent.ItemTool, Title: "go test ./internal/parser/...", Text: "ok  repo/internal/parser 0.02s"},
		},
		"a failed edit does not count": {
			goTestFailed,
			{Kind: agent.ItemTool, Title: "edit_file internal/parser/parse.go", Failed: true, Text: "no match"},
			{Kind: agent.ItemTool, Title: "go test ./internal/parser/...", Text: "ok  repo/internal/parser 0.02s"},
		},
	}
	for name, tools := range cases {
		t.Run(name, func(t *testing.T) {
			if got := detectSessionPitfalls(failFixSnap(proj, tools...)); len(got) != 0 {
				t.Fatalf("drafts = %+v", got)
			}
		})
	}
}

// Closed loops with grounds still give a draft: an edit, then the same test
// passing; an edit, then a related build/test command passing; or the
// command itself corrected.
func TestFailFixKeepsGroundedClosedLoops(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "repo")
	edit := agent.Item{Kind: agent.ItemTool, Title: "edit_file internal/parser/parse.go", Text: "Updated internal/parser/parse.go"}
	cases := map[string][]agent.Item{
		"edit then the same test": {
			goTestFailed, edit,
			{Kind: agent.ItemTool, Title: "go test ./internal/parser/...", Text: "ok  repo/internal/parser 0.02s"},
		},
		"edit then a related build": {
			goTestFailed, edit,
			{Kind: agent.ItemTool, Title: "go build ./...", Text: ""},
		},
		"corrected invocation": {
			{Kind: agent.ItemTool, Title: "go build ./...", Failed: true, Text: "cgo: C compiler \"cc\" not found: exit status 1"},
			{Kind: agent.ItemTool, Title: "CGO_ENABLED=0 go build ./...", Text: ""},
		},
	}
	for name, tools := range cases {
		t.Run(name, func(t *testing.T) {
			got := detectSessionPitfalls(failFixSnap(proj, tools...))
			if len(got) != 1 || !strings.HasPrefix(got[0].Source, "auto:fail-fix") {
				t.Fatalf("drafts = %+v", got)
			}
		})
	}
}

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
// passing; or the command itself corrected.
func TestFailFixKeepsGroundedClosedLoops(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "repo")
	edit := agent.Item{Kind: agent.ItemTool, Title: "edit_file internal/parser/parse.go", Text: "Updated internal/parser/parse.go"}
	cases := map[string][]agent.Item{
		"edit then the same test": {
			goTestFailed, edit,
			{Kind: agent.ItemTool, Title: "go test ./internal/parser/...", Text: "ok  repo/internal/parser 0.02s"},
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

// A success that checks something else than what failed (another package, a
// narrowed test run) does not close the loop; one that does may come after.
func TestFailFixVerifiesWhatFailed(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "repo")
	parserFail := agent.Item{Kind: agent.ItemTool, Title: "go test ./parser", Failed: true,
		Text: "--- FAIL: TestBroken (0.00s)\nparser/parse_test.go:9: want 1, got 0"}
	editParser := agent.Item{Kind: agent.ItemTool, Title: "edit_file parser/parse.go", Text: "Updated parser/parse.go"}
	none := map[string][]agent.Item{
		"edit, then only another package passing": {
			parserFail, editParser,
			{Kind: agent.ItemTool, Title: "go test ./formatter", Text: "ok  repo/formatter 0.01s"},
		},
		"only a narrowed run passing": {
			parserFail,
			{Kind: agent.ItemTool, Title: "go test ./parser -run TestHealthy", Text: "ok  repo/parser 0.01s"},
		},
		"edit, then only a narrowed run passing": {
			parserFail, editParser,
			{Kind: agent.ItemTool, Title: "go test -run=TestHealthy ./parser", Text: "ok  repo/parser 0.01s"},
		},
		"a tool call that changed no file": {
			parserFail,
			{Kind: agent.ItemTool, Title: "github.get_issue", Text: `{"title":"parser bug"}`},
			{Kind: agent.ItemTool, Title: "go test ./parser", Text: "ok  repo/parser 0.01s"},
		},
	}
	for name, tools := range none {
		t.Run(name, func(t *testing.T) {
			if got := detectSessionPitfalls(failFixSnap(proj, tools...)); len(got) != 0 {
				t.Fatalf("drafts = %+v", got)
			}
		})
	}

	// A check that does not close the loop does not hide the one after it.
	got := detectSessionPitfalls(failFixSnap(proj,
		parserFail, editParser,
		agent.Item{Kind: agent.ItemTool, Title: "go test ./formatter", Text: "ok  repo/formatter 0.01s"},
		agent.Item{Kind: agent.ItemTool, Title: "go test ./parser -run TestHealthy", Text: "ok  repo/parser 0.01s"},
		agent.Item{Kind: agent.ItemTool, Title: "go test ./...", Text: "ok  repo/parser 0.01s\nok  repo/formatter 0.01s"},
	))
	if len(got) != 1 || !strings.Contains(got[0].Content, "go test ./...") && !strings.Contains(got[0].Content, "Fix:") {
		t.Fatalf("drafts = %+v", got)
	}
}

// Codex reports a file change with the changed paths as its title and their
// diff as its text, without any edit word: it is a fix all the same.
func TestFailFixTakesACodexFileChange(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "repo")
	for name, change := range map[string]agent.Item{
		"one file": {Kind: agent.ItemTool, Title: "internal/parser/parse.go",
			Text: "@@ -10,6 +10,9 @@ func Parse(s string) (*Node, error) {\n+\tif s == \"\" {\n+\t\treturn nil, nil\n+\t}\n"},
		"several files": {Kind: agent.ItemTool, Title: "internal/parser/parse.go, internal/parser/lex.go",
			Text: "--- internal/parser/parse.go\n@@ -1 +1 @@\n-a\n+b\n--- internal/parser/lex.go\n@@ -1 +1 @@\n-c\n+d\n"},
		"a new file": {Kind: agent.ItemTool, Title: "internal/parser/empty.go",
			Text: "+package parser\n+\n+func empty(s string) bool { return s == \"\" }\n"},
	} {
		t.Run(name, func(t *testing.T) {
			got := detectSessionPitfalls(failFixSnap(proj, goTestFailed, change,
				agent.Item{Kind: agent.ItemTool, Title: "go test ./internal/parser/...", Text: "ok  repo/internal/parser 0.02s"}))
			if len(got) != 1 || !strings.HasPrefix(got[0].Source, "auto:fail-fix") || !strings.Contains(got[0].Content, "Touched: internal/parser/") {
				t.Fatalf("drafts = %+v", got)
			}
		})
	}
	// A failed file change is no fix.
	failed := agent.Item{Kind: agent.ItemTool, Title: "internal/parser/parse.go", Failed: true, Text: "@@ -1 +1 @@\n-a\n+b\n"}
	if got := detectSessionPitfalls(failFixSnap(proj, goTestFailed, failed,
		agent.Item{Kind: agent.ItemTool, Title: "go test ./internal/parser/...", Text: "ok"})); len(got) != 0 {
		t.Fatalf("drafts = %+v", got)
	}
}

// goTestFailed is a test whose assertion failed (TestEmpty ran): only
// running that test again checks a fix. A build, a test binary compiled
// but not run, tests listed, or a run selecting no test do not, and no
// "fixed" draft is made from them.
func TestAFailedTestIsCheckedOnlyByRunningIt(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "repo")
	edit := agent.Item{Kind: agent.ItemTool, Title: "edit_file internal/parser/parse.go", Text: "Updated internal/parser/parse.go"}
	none := map[string]agent.Item{
		"a build":                   {Kind: agent.ItemTool, Title: "go build ./...", Text: ""},
		"a test binary compiled":    {Kind: agent.ItemTool, Title: "go test -c ./internal/parser/...", Text: ""},
		"tests listed":              {Kind: agent.ItemTool, Title: "go test -list . ./internal/parser/...", Text: "TestEmpty\nok  repo/internal/parser 0.01s"},
		"no test selected":          {Kind: agent.ItemTool, Title: "go test -run ^$ ./internal/parser/...", Text: "ok  repo/internal/parser 0.01s [no tests to run]"},
		"output says no tests ran":  {Kind: agent.ItemTool, Title: "go test ./internal/parser/...", Text: "?   repo/internal/parser [no test files]"},
		"vet, of the same packages": {Kind: agent.ItemTool, Title: "go vet ./internal/parser/...", Text: ""},
	}
	for name, pass := range none {
		t.Run(name, func(t *testing.T) {
			if got := detectSessionPitfalls(failFixSnap(proj, goTestFailed, edit, pass)); len(got) != 0 {
				t.Fatalf("drafts = %+v", got)
			}
		})
	}

	// Those pass by; the run of the failed test after them closes the loop,
	// once.
	got := detectSessionPitfalls(failFixSnap(proj, goTestFailed, edit,
		none["a build"], none["a test binary compiled"], none["tests listed"],
		agent.Item{Kind: agent.ItemTool, Title: "go test ./internal/parser/...", Text: "ok  repo/internal/parser 0.02s"},
	))
	if len(got) != 1 || !strings.HasPrefix(got[0].Source, "auto:fail-fix") || !strings.Contains(got[0].Content, "TestEmpty") {
		t.Fatalf("drafts = %+v", got)
	}
}

// A test command that failed to build (no test ran) is checked by a test
// command over its targets that builds and passes.
func TestATestBuildFailureIsCheckedByTheTestCommand(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "repo")
	buildFailed := agent.Item{Kind: agent.ItemTool, Title: "go test ./internal/parser/...", Failed: true,
		Text: "internal/parser/parse.go:3:2: undefined: lexer\nFAIL\trepo/internal/parser [build failed]"}
	edit := agent.Item{Kind: agent.ItemTool, Title: "edit_file internal/parser/parse.go", Text: "Updated internal/parser/parse.go"}
	got := detectSessionPitfalls(failFixSnap(proj, buildFailed, edit,
		agent.Item{Kind: agent.ItemTool, Title: "go test ./internal/parser/...", Text: "ok  repo/internal/parser 0.02s"}))
	if len(got) != 1 || !strings.Contains(got[0].Content, "undefined: lexer") {
		t.Fatalf("drafts = %+v", got)
	}
}

// The output of the run that would close the loop is read for what it
// says of the failed test: its own package's result, counts as numbers,
// and any failure it shows, whatever the process's exit.
func TestAFailedTestIsCheckedByWhatTheRunReports(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "repo")
	edit := agent.Item{Kind: agent.ItemTool, Title: "edit_file internal/parser/parse.go", Text: "Updated internal/parser/parse.go"}
	run := func(title, out string) agent.Item {
		return agent.Item{Kind: agent.ItemTool, Title: title, Text: out}
	}
	pyFailed := agent.Item{Kind: agent.ItemTool, Title: "pytest tests/test_parser.py", Failed: true,
		Text: "FAILED tests/test_parser.py::test_empty - AssertionError: assert 0 == 1\n1 failed in 0.12s"}
	pyEdit := agent.Item{Kind: agent.ItemTool, Title: "edit_file src/parser.py", Text: "Updated src/parser.py"}

	closes := map[string][]agent.Item{
		"the failed package ok, another without test files": {goTestFailed, edit,
			run("go test ./...", "ok   fixture/internal/parser 0.04s\n?    fixture/internal/tools [no test files]")},
		"a count of ten passed": {pyFailed, pyEdit,
			run("pytest tests/test_parser.py", "10 tests passed in 0.30s")},
	}
	for name, tools := range closes {
		t.Run("closes: "+name, func(t *testing.T) {
			if got := detectSessionPitfalls(failFixSnap(proj, tools...)); len(got) != 1 {
				t.Fatalf("drafts = %+v", got)
			}
		})
	}

	open := map[string][]agent.Item{
		"another package ok, the failed one ran no test": {goTestFailed, edit,
			run("go test ./...", "ok   fixture/internal/formatter 0.02s\nok   fixture/internal/parser 0.01s [no tests to run]")},
		"only another package ok": {goTestFailed, edit,
			run("go test ./...", "ok   fixture/internal/formatter 0.02s")},
		"the process succeeded, the output shows the test failing": {goTestFailed, edit,
			run("go test ./internal/parser/... | tee test.log", "--- FAIL: TestEmpty (0.00s)\nFAIL\nFAIL fixture/internal/parser 0.04s")},
		"no ok line at all": {goTestFailed, edit,
			run("go test ./internal/parser/...", `{"Action":"pass","Package":"fixture/internal/parser"}`)},
		"a count of zero passed": {pyFailed, pyEdit,
			run("pytest tests/test_parser.py", "0 passed, 1 skipped in 0.05s")},
		"passed and failed counted": {pyFailed, pyEdit,
			run("pytest tests/test_parser.py", "9 passed, 1 failed in 0.30s")},
		"no summary understood": {pyFailed, pyEdit,
			run("pytest tests/test_parser.py", "all good")},
	}
	for name, tools := range open {
		t.Run("open: "+name, func(t *testing.T) {
			if got := detectSessionPitfalls(failFixSnap(proj, tools...)); len(got) != 0 {
				t.Fatalf("drafts = %+v", got)
			}
		})
	}

	// After a run that still shows the failure, a real one closes the loop,
	// once.
	got := detectSessionPitfalls(failFixSnap(proj, goTestFailed, edit,
		run("go test ./internal/parser/... | tee test.log", "--- FAIL: TestEmpty (0.00s)\nFAIL\nFAIL fixture/internal/parser 0.04s"),
		run("go test ./internal/parser/...", "ok   fixture/internal/parser 0.03s"),
	))
	if len(got) != 1 || !strings.Contains(got[0].Content, "TestEmpty") {
		t.Fatalf("drafts = %+v", got)
	}
}

func TestFailFixFiltersFileEditsAndReadOnlyShellNoise(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "agent-desk")
	edit := agent.Item{Kind: agent.ItemTool, Title: "edit_file internal/config/workflows.go", Text: "Updated"}

	cases := map[string][]agent.Item{
		"File edit tool mismatch": {
			{Kind: agent.ItemTool, Title: "File GolandProjects/agent-desk/internal/config/workflows.go", Failed: true,
				Text: "no edits were applied; fix these and send all the edits again:"},
			edit,
			{Kind: agent.ItemTool, Title: "File GolandProjects/agent-desk/internal/config/workflows.go", Failed: false, Text: "ok"},
		},
		"git diff chained with rg": {
			{Kind: agent.ItemTool, Title: "git diff --name-status 6edd519 9cddbbf -- internal/gitx; rg -n 'revRE' internal/gitx/git.go", Failed: true,
				Text: "rg: internal/gitx/git.go: No such file or directory (os error 2)"},
			edit,
			{Kind: agent.ItemTool, Title: "git diff --name-status 6edd519 9cddbbf -- internal/gitx", Failed: false, Text: "M internal/gitx/gitx.go"},
		},
		"sed text extraction": {
			{Kind: agent.ItemTool, Title: "sed -n 71,86p internal/app/merge.go > /tmp/ad-integ/a1", Failed: true,
				Text: "return 0, &ConflictPatch{ChildID: childID, Path: path, Files: gitx.PatchFiles(clash.Patch)}, err"},
			edit,
			{Kind: agent.ItemTool, Title: "sed -n 71,86p internal/app/merge.go > /tmp/ad-integ/a1", Failed: false, Text: ""},
		},
		"git status/log/show read-only": {
			{Kind: agent.ItemTool, Title: "git show HEAD:missing.go", Failed: true, Text: "fatal: path 'missing.go' does not exist in 'HEAD'"},
			edit,
			{Kind: agent.ItemTool, Title: "git show HEAD:missing.go", Failed: false, Text: "package main"},
		},
		"awk/jq/grep/cat utilities": {
			{Kind: agent.ItemTool, Title: "jq '.version' mygo.json", Failed: true, Text: "jq: error: syntax error"},
			edit,
			{Kind: agent.ItemTool, Title: "jq '.version' mygo.json", Failed: false, Text: "\"0.7.5\""},
		},
	}

	for name, tools := range cases {
		t.Run(name, func(t *testing.T) {
			if got := detectSessionPitfalls(failFixSnap(proj, tools...)); len(got) != 0 {
				t.Fatalf("expected 0 drafts for %s, got %+v", name, got)
			}
		})
	}
}

func TestFailFixCombinesTestFailureReasonAndSmartTruncates(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "agent-desk")
	snap := agent.Snapshot{
		ID:    "sess-smart",
		Title: "Fix build flags",
		Repo:  proj,
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "Fix the failing parser test"},
			goTestFailed,
			{Kind: agent.ItemTool, Title: "edit_file internal/parser/parse.go", Text: "Updated internal/parser/parse.go"},
			{Kind: agent.ItemTool, Title: "CGO_ENABLED=0 go test ./internal/parser/...", Text: "ok  repo/internal/parser 0.02s"},
			{Kind: agent.ItemAgent, Text: "**Fixed** the parser empty-input panic. Now `Parse(\"\")` returns nil cleanly without EOF errors."},
		},
	}

	got := detectSessionPitfalls(snap)
	if len(got) != 1 {
		t.Fatalf("got %d drafts, want 1: %+v", len(got), got)
	}
	content := got[0].Content
	// Both test name AND immediate assertion line are preserved.
	if !strings.Contains(content, "TestEmpty") || !strings.Contains(content, "unexpected EOF") {
		t.Fatalf("expected combined failure detail line in:\n%s", content)
	}
	// Passing invocation differs from failing invocation, so Succeeded with is kept alongside Fix.
	if !strings.Contains(content, "Succeeded with: `CGO_ENABLED=0 go test ./internal/parser/...`") {
		t.Fatalf("expected Succeeded with command in:\n%s", content)
	}
	// Bold markdown markers stripped cleanly from Fix summary.
	if strings.Contains(content, "**") {
		t.Fatalf("expected markdown bold markers stripped from Fix summary:\n%s", content)
	}

	// Smart truncation prefers sentence boundaries and never leaves unclosed backticks.
	if s := smartTruncate("已完成清理，彻底移除了旧版模板。后续无需再维护旧文件并可以安全删除。", 24); s != "已完成清理，彻底移除了旧版模板。" {
		t.Fatalf("smartTruncate sentence boundary = %q", s)
	}
	if s := smartTruncate("Run command with `very_long_identifier_name_here` now", 26); strings.Count(s, "`")%2 != 0 {
		t.Fatalf("smartTruncate left unclosed backtick: %q", s)
	}
}

func TestFailFixUnwrapsShellAndEnvAndCompactsDisplay(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "agent-desk")
	// 1. Wrapped noisy commands (`/bin/zsh -lc "rg ..."`, `/bin/zsh -lc "git status && git log ..."`) are dropped.
	edit := agent.Item{Kind: agent.ItemTool, Title: "edit_file internal/view/chat.go", Text: "Updated"}
	for _, cmd := range []string{
		`/bin/zsh -lc "rg -n 'foo' internal/"`,
		`/bin/zsh -lc "git status --short --branch && git log -4 --oneline"`,
	} {
		if got := detectSessionPitfalls(failFixSnap(proj,
			agent.Item{Kind: agent.ItemTool, Title: cmd, Failed: true, Text: "exit status 1"},
			edit,
			agent.Item{Kind: agent.ItemTool, Title: cmd, Failed: false, Text: "ok"},
		)); len(got) != 0 {
			t.Fatalf("expected 0 drafts for wrapped noise %q, got %+v", cmd, got)
		}
	}

	// 2. Wrapped real `go test` with boilerplate env vars is kept, unwrapped, and compacted.
	got := detectSessionPitfalls(failFixSnap(proj,
		agent.Item{
			Kind:   agent.ItemTool,
			Title:  `/bin/zsh -lc "env PATH=/opt/homebrew/bin:/usr/bin GOPATH=/tmp/gp GOCACHE=/tmp/gc CGO_ENABLED=0 go test ./internal/parser/..."`,
			Failed: true,
			Text:   "ok  repo/internal/other (cached)\n--- FAIL: TestEmpty (0.00s)\ninternal/parser/parse_test.go:12: unexpected EOF\nFAIL",
		},
		agent.Item{Kind: agent.ItemTool, Title: "edit_file internal/parser/parse.go,internal/parser/lex.go", Text: "Updated"},
		agent.Item{
			Kind:   agent.ItemTool,
			Title:  `/bin/zsh -lc "env PATH=/opt/homebrew/bin:/usr/bin GOPATH=/tmp/gp GOCACHE=/tmp/gc CGO_ENABLED=0 go test ./internal/parser/..."`,
			Failed: false,
			Text:   "ok  repo/internal/parser 0.02s",
		},
	))
	if len(got) != 1 {
		t.Fatalf("got %d drafts, want 1: %+v", len(got), got)
	}
	d := got[0]
	if strings.Contains(d.Content, "/bin/zsh") || strings.Contains(d.Content, "GOCACHE=") {
		t.Fatalf("expected shell wrapper and boilerplate env stripped from display:\n%s", d.Content)
	}
	if !strings.Contains(d.Content, "CGO_ENABLED=0 go test ./internal/parser/...") {
		t.Fatalf("expected meaningful CGO_ENABLED=0 flag preserved:\n%s", d.Content)
	}
	// Tags must be deduplicated (`[go parser]`, not `[go parser parser]`).
	if len(d.Tags) != 2 || d.Tags[0] != "go" || d.Tags[1] != "parser" {
		t.Fatalf("tags = %v, want [go parser]", d.Tags)
	}
	// Fallback error line skips passing `ok` lines.
	if errLine := extractKeyErrorLine("ok  repo/internal/other (cached)\nPASS\nreal failure detail here"); errLine != "real failure detail here" {
		t.Fatalf("extractKeyErrorLine = %q, want real failure detail here", errLine)
	}
}

func TestFailFixFiltersMCPPollingTransientAndCleansResolution(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "gode")
	edit := agent.Item{Kind: agent.ItemTool, Title: "edit_file internal/keymap/keymap.go", Text: "Updated"}

	// 1. MCP CI polling, gh CLI, git push, and transient infra/sandbox/lock errors must produce 0 drafts.
	noiseCases := map[string][]agent.Item{
		"mcp ci logs still in progress": {
			{Kind: agent.ItemTool, Title: "Run mcp_agent_desk_a94bea64_github_ci_logs", Failed: true, Text: "gitx: gh run: run 47793040968 is still in progress; logs will be available when it is complete"},
			edit,
			{Kind: agent.ItemTool, Title: "Run mcp_agent_desk_a94bea64_github_ci_logs", Failed: false, Text: "ok"},
		},
		"git push transient network error": {
			{Kind: agent.ItemTool, Title: "git push origin main", Failed: true, Text: "fatal: dial tcp 140.82.114.4:22: i/o timeout"},
			edit,
			{Kind: agent.ItemTool, Title: "git push origin main", Failed: false, Text: "Everything up-to-date"},
		},
		"git index.lock contention": {
			{Kind: agent.ItemTool, Title: "git commit -m fix", Failed: true, Text: "fatal: Unable to create '.git/index.lock': File exists"},
			edit,
			{Kind: agent.ItemTool, Title: "git commit -m fix", Failed: false, Text: "[main abc123] fix"},
		},
		"sandbox operation not permitted": {
			{Kind: agent.ItemTool, Title: "go tool mygo build -skip-dmg", Failed: true, Text: "unable to open output file '/var/folders/.../ModuleCache/...': Operation not permitted"},
			edit,
			{Kind: agent.ItemTool, Title: "go tool mygo build -skip-dmg", Failed: false, Text: "Built ok"},
		},
	}
	for name, tools := range noiseCases {
		t.Run(name, func(t *testing.T) {
			if got := detectSessionPitfalls(failFixSnap(proj, tools...)); len(got) != 0 {
				t.Fatalf("expected 0 drafts for %s, got %+v", name, got)
			}
		})
	}

	// 2. Real test failure extracts specific test name in title, skips status noise,
	// strips markdown emphasis cleanly without dangling **, and prefers causal explanation.
	snap := agent.Snapshot{
		ID:   "sess-clean",
		Repo: proj,
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "Fix keymap binding"},
			{Kind: agent.ItemTool, Title: "go test ./internal/keymap/...", Failed: true, Text: "--- FAIL: TestKeymapConflict (0.01s)\ninternal/keymap/keymap_test.go:22: duplicate binding"},
			edit,
			{Kind: agent.ItemTool, Title: "go test ./internal/keymap/...", Failed: false, Text: "ok  gode/internal/keymap 0.05s"},
			{Kind: agent.ItemAgent, Text: "- **CI (`main @ a1e1f93`)**: Run `#47795180627` — **completed/success**\n- **根因**：`keymap.go` 未对平台修饰键做归一化，改为统一通过 `NormalizeMod` 映射后修复。"},
		},
	}
	got := detectSessionPitfalls(snap)
	if len(got) != 1 {
		t.Fatalf("got %d drafts, want 1: %+v", len(got), got)
	}
	if got[0].Title != "go test: TestKeymapConflict (internal/keymap)" {
		t.Fatalf("Title = %q", got[0].Title)
	}
	if strings.Contains(got[0].Content, "**") || strings.Contains(got[0].Content, "completed/success") {
		t.Fatalf("expected clean causal Fix line without status noise or **:\n%s", got[0].Content)
	}
	if !strings.Contains(got[0].Content, "NormalizeMod") {
		t.Fatalf("expected causal explanation in Fix line:\n%s", got[0].Content)
	}
}

func TestUserCorrectionFiltersEphemeralAndOneOffEdits(t *testing.T) {
	proj := "/tmp/repo"
	ignored := []string{
		"这次先不要跑测试，直接帮我改代码",
		"暂时别用新组件，先保留原样",
		"Use slice instead of map in this helper",
		"这个弹窗别用太宽的边距",
		"不要用 https://example.com/old 这个链接",
		"不要用这种写法：\n```go\nfmt.Println(1)\n```",
	}
	for _, msg := range ignored {
		snap := agent.Snapshot{
			ID:    "sess-ignore",
			Repo:  proj,
			Items: []agent.Item{{Kind: agent.ItemUser, Text: msg}},
		}
		if got := detectSessionPitfalls(snap); len(got) != 0 {
			t.Fatalf("expected 0 drafts for ephemeral/one-off message %q, got %+v", msg, got)
		}
	}

	// Durable preference with weak cue + durable scope cue is still captured.
	kept := agent.Snapshot{
		ID:    "sess-keep",
		Repo:  proj,
		Items: []agent.Item{{Kind: agent.ItemUser, Text: "In this project always use slices.Clone instead of manual loops."}},
	}
	if got := detectSessionPitfalls(kept); len(got) != 1 || got[0].Category != config.MemoryCategoryConvention {
		t.Fatalf("expected 1 convention draft for durable rule, got %+v", got)
	}
}

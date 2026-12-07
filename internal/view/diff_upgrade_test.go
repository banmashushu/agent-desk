package view

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

type hunkStagingCore struct {
	*fakeCore
	staged   []string
	unstaged []string
	stageErr error
}

func (c *hunkStagingCore) StagePatch(sessionID, patch string) error {
	c.staged = append(c.staged, sessionID+":"+patch)
	return c.stageErr
}

func (c *hunkStagingCore) UnstagePatch(sessionID, patch string) error {
	c.unstaged = append(c.unstaged, sessionID+":"+patch)
	return c.stageErr
}

var _ app.HunkStaging = (*hunkStagingCore)(nil)

func TestDiffSyntaxTokenizationLanguages(t *testing.T) {
	cases := []struct {
		name     string
		file     string
		line     string
		wantText map[string]diffTokenKind
	}{
		{
			name: "go",
			file: "service.go",
			line: `func fetch(id int) string { return "ok" } // note 42`,
			wantText: map[string]diffTokenKind{
				"func":       tokKeyword,
				"fetch":      tokFunc,
				"int":        tokType,
				"string":     tokType,
				"return":     tokKeyword,
				`"ok"`:       tokString,
				"// note 42": tokComment,
			},
		},
		{
			name: "typescript",
			file: "panel.tsx",
			line: `export const count: number = computeTotal(42) // sum`,
			wantText: map[string]diffTokenKind{
				"export":       tokKeyword,
				"const":        tokKeyword,
				"number":       tokType,
				"computeTotal": tokFunc,
				"42":           tokNumber,
				"// sum":       tokComment,
			},
		},
		{
			name: "json",
			file: "package.json",
			line: `  "version": "1.2.3", "private": true, "port": 8080`,
			wantText: map[string]diffTokenKind{
				`"version"`: tokType,
				`"1.2.3"`:   tokString,
				`"private"`: tokType,
				"true":      tokKeyword,
				"8080":      tokNumber,
			},
		},
		{
			name: "python",
			file: "worker.py",
			line: `def run(limit: int = 10) -> str: return f"hi {limit}" # comment`,
			wantText: map[string]diffTokenKind{
				"def":           tokKeyword,
				"run":           tokFunc,
				"int":           tokType,
				"10":            tokNumber,
				"str":           tokType,
				"return":        tokKeyword,
				`f"hi {limit}"`: tokString,
				"# comment":     tokComment,
			},
		},
		{
			name: "utf8 lossless",
			file: "i18n.go",
			line: `msg := "你好世界" // 注释`,
			wantText: map[string]diffTokenKind{
				`"你好世界"`: tokString,
				"// 注释":  tokComment,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lang := diffLangForFile(tc.file)
			if lang == langNone {
				t.Fatalf("expected detected language for %s", tc.file)
			}
			toks := tokenizeDiffLine(lang, tc.line)
			var rebuilt strings.Builder
			prevEnd := 0
			found := map[string]diffTokenKind{}
			for _, tok := range toks {
				if tok.start != prevEnd || tok.end <= tok.start || tok.end > len(tc.line) {
					t.Fatalf("invalid token bounds %+v after %d in %q", tok, prevEnd, tc.line)
				}
				seg := tc.line[tok.start:tok.end]
				rebuilt.WriteString(seg)
				found[seg] = tok.kind
				prevEnd = tok.end
			}
			if rebuilt.String() != tc.line {
				t.Fatalf("rebuilt %q != original %q", rebuilt.String(), tc.line)
			}
			for text, wantKind := range tc.wantText {
				if got, ok := found[text]; !ok || got != wantKind {
					t.Errorf("token %q: got kind=%v (present=%v), want %v", text, got, ok, wantKind)
				}
			}
		})
	}
}

func TestDiffBuildSpansPreservesTextSyntaxAndIntraline(t *testing.T) {
	for _, tc := range []struct {
		name string
		tk   *theme.Tokens
	}{
		{"dark", theme.Dark()},
		{"light", theme.Light()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code := `return fetchUser("alice", 42)`
			hlFrom := strings.Index(code, "fetchUser")
			hlTo := hlFrom + len("fetchUser")
			spans := buildDiffSpans(tc.tk, langGo, "+", tc.tk.SuccessText, code, hlFrom, hlTo, tc.tk.SuccessBorder)

			var combined strings.Builder
			sawHL := false
			sawKeywordColor := false
			sawStringColor := false
			for _, sp := range spans {
				combined.WriteString(sp.Text)
				if sp.Text == "fetchUser" && sp.Background == tc.tk.SuccessBorder {
					sawHL = true
				}
				if sp.Text == "return" && sp.Color == diffTokenColor(tc.tk, tokKeyword) {
					sawKeywordColor = true
				}
				if sp.Text == `"alice"` && sp.Color == diffTokenColor(tc.tk, tokString) {
					sawStringColor = true
				}
			}
			if combined.String() != "+"+code {
				t.Fatalf("combined spans = %q, want %q", combined.String(), "+"+code)
			}
			if !sawHL || !sawKeywordColor || !sawStringColor {
				t.Fatalf("spans missing highlights/colors: hl=%v kw=%v str=%v spans=%+v", sawHL, sawKeywordColor, sawStringColor, spans)
			}
		})
	}
}

func TestDiffUnifiedDualGutterAndIntraline(t *testing.T) {
	lines := []string{
		"@@ -10,3 +20,3 @@ func demo()",
		" contextLine()",
		"-return oldValue(x)",
		"+return newValue(x)",
		" tailLine()",
	}
	numbered := numberDiffLines(lines)
	if numbered[1].oldNum != 10 || numbered[1].newNum != 20 {
		t.Fatalf("context dual numbers = (%d,%d), want (10,20)", numbered[1].oldNum, numbered[1].newNum)
	}
	if numbered[2].oldNum != 11 || numbered[2].newNum != 0 || !numbered[2].oldLine {
		t.Fatalf("deleted dual numbers = %+v", numbered[2])
	}
	if numbered[3].oldNum != 0 || numbered[3].newNum != 21 || numbered[3].oldLine {
		t.Fatalf("added dual numbers = %+v", numbered[3])
	}
	if numbered[4].oldNum != 12 || numbered[4].newNum != 22 {
		t.Fatalf("tail dual numbers = (%d,%d), want (12,22)", numbered[4].oldNum, numbered[4].newNum)
	}

	intra := computeUnifiedIntraline(lines)
	if delSeg := lines[2][1:][intra[2][0]:intra[2][1]]; delSeg != "old" {
		t.Fatalf("deleted intraline = %q, want %q", delSeg, "old")
	}
	if addSeg := lines[3][1:][intra[3][0]:intra[3][1]]; addSeg != "new" {
		t.Fatalf("added intraline = %q, want %q", addSeg, "new")
	}
	if intra[1] != ([2]int{}) || intra[4] != ([2]int{}) {
		t.Fatalf("context lines should have no intraline highlight: %v", intra)
	}

	// Render Unified view in UI tester and verify both old/new numbers and lines appear.
	core := newFakeCore()
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{{Path: "demo.go", Status: "modified", Added: 1, Deleted: 1}},
				Patch: "diff --git a/demo.go b/demo.go\n--- a/demo.go\n+++ b/demo.go\n" + strings.Join(lines, "\n") + "\n",
			},
		},
	}
	m := NewModel(core)
	m.diffUnified = true
	tt := newTester(t, m)
	if err := tt.Click(locales.ChangesExpand()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"10", "20", "11", "21", "-return oldValue(x)", "+return newValue(x)"} {
		if !tt.HasText(want) {
			t.Fatalf("unified view missing %q in %q", want, tt.Texts())
		}
	}
}

func TestDiffModalHunkStageAndUnstageButtons(t *testing.T) {
	hunk1 := "@@ -1,3 +1,3 @@\n-alpha()\n+ALPHA()\n keep1()\n keep2()\n"
	hunk2 := "@@ -20,3 +20,3 @@\n keep3()\n-omega()\n+OMEGA()\n keep4()\n"
	hdr := "diff --git a/multi.go b/multi.go\n--- a/multi.go\n+++ b/multi.go\n"

	core := &hunkStagingCore{fakeCore: newFakeCore()}
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Split:         true,
				Files:         []gitx.FileChange{{Path: "multi.go", Status: "modified", Added: 2, Deleted: 2}},
				Staged:        []gitx.FileChange{{Path: "multi.go", Status: "modified", Added: 1, Deleted: 1}},
				Unstaged:      []gitx.FileChange{{Path: "multi.go", Status: "modified", Added: 1, Deleted: 1}},
				Patch:         hdr + hunk1 + hunk2,
				StagedPatch:   hdr + hunk1,
				UnstagedPatch: hdr + hunk2,
			},
		},
	}
	m := NewModel(core)
	tt := newTester(t, m)
	if err := tt.Click(locales.ChangesExpand()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Split mode should expose Unstage Hunk (for staged hunk 1) and Stage Hunk (for unstaged hunk 2).
	if !tt.HasText("Unstage Hunk") || !tt.HasText("Stage Hunk") {
		t.Fatalf("split mode missing stage/unstage buttons: %q", tt.Texts())
	}
	if err := tt.Click("Stage Hunk"); err != nil {
		t.Fatalf("click Stage Hunk (split): %v", err)
	}
	tt.Frame()
	if len(core.staged) != 1 || !strings.Contains(core.staged[0], "+OMEGA()") || strings.Contains(core.staged[0], "+ALPHA()") {
		t.Fatalf("staged calls = %q", core.staged)
	}

	// Switch to Unified mode and click Unstage Hunk.
	if err := tt.Click(locales.DiffUnified()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Unstage Hunk") || !tt.HasText("Stage Hunk") {
		t.Fatalf("unified mode missing stage/unstage buttons: %q", tt.Texts())
	}
	if err := tt.Click("Unstage Hunk"); err != nil {
		t.Fatalf("click Unstage Hunk (unified): %v", err)
	}
	tt.Frame()
	if len(core.unstaged) != 1 || !strings.Contains(core.unstaged[0], "+ALPHA()") || strings.Contains(core.unstaged[0], "+OMEGA()") {
		t.Fatalf("unstaged calls = %q", core.unstaged)
	}

	// Error path surfaces a clear error toast.
	core.stageErr = errors.New("patch does not apply")
	if err := tt.Click("Stage Hunk"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Failed to stage hunk") {
		t.Fatalf("expected failure toast text, got %q", tt.Texts())
	}
}

func TestDiffModalPerFileReviewedToggleAndCounter(t *testing.T) {
	core := newFakeCore()
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{
					{Path: "a.go", Status: "modified", Added: 1},
					{Path: "b.go", Status: "modified", Added: 1},
				},
				Patch: "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,0 +1,1 @@\n+lineA\n" +
					"diff --git a/b.go b/b.go\n--- a/b.go\n+++ b/b.go\n@@ -1,0 +1,1 @@\n+lineB\n",
			},
		},
	}
	m := NewModel(core)
	tt := newTester(t, m)
	if err := tt.Click(locales.ChangesExpand()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !tt.HasText("0/2 reviewed") || !tt.HasText("Mark Reviewed") {
		t.Fatalf("initial reviewed state missing: %q", tt.Texts())
	}

	// Mark first file reviewed.
	if err := tt.Click("Mark Reviewed"); err != nil {
		t.Fatalf("click Mark Reviewed: %v", err)
	}
	tt.Frame()
	if !m.diffReviewed["s-claude"]["a.go"] {
		t.Fatalf("expected a.go marked reviewed, got %+v", m.diffReviewed)
	}
	if !tt.HasText("1/2 reviewed") || !tt.HasText("Reviewed ✓") {
		t.Fatalf("after marking a.go reviewed: %q", tt.Texts())
	}

	// Move to second file and mark it reviewed too.
	clickLastNamed(t, tt, locales.DiffNextFile())
	tt.Frame()
	if m.diffFile != "b.go" || !tt.HasText("Mark Reviewed") {
		t.Fatalf("expected b.go unreviewed, diffFile=%q texts=%q", m.diffFile, tt.Texts())
	}
	if err := tt.Click("Mark Reviewed"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("2/2 reviewed") || !m.diffReviewed["s-claude"]["b.go"] {
		t.Fatalf("expected 2/2 reviewed, texts=%q reviewed=%+v", tt.Texts(), m.diffReviewed)
	}

	// Toggle off.
	if err := tt.Click("Reviewed ✓"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("1/2 reviewed") || m.diffReviewed["s-claude"]["b.go"] {
		t.Fatalf("expected b.go unreviewed after toggle off, texts=%q reviewed=%+v", tt.Texts(), m.diffReviewed)
	}
}

func TestDiffInlineCommentSubmitsOnEnterAndCmdEnter(t *testing.T) {
	core := newFakeCore()
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{{Path: "cache.go", Status: "modified", Added: 2}},
				Patch: "diff --git a/cache.go b/cache.go\n--- a/cache.go\n+++ b/cache.go\n@@ -1,0 +1,2 @@\n+first()\n+second()\n",
			},
		},
	}
	m := NewModel(core)
	tt := newTester(t, m)
	if err := tt.Click(locales.ChangesExpand()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Comment on line 1 using Enter.
	if err := tt.Click(locales.DiffAddComment("1")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.DiffCommentPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Type("check nil")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if cs := m.diffComments["s-claude"]; len(cs) != 1 || cs[0].Line != 1 || cs[0].Body != "check nil" {
		t.Fatalf("Enter did not save comment: %+v", cs)
	}

	// Comment on line 2 using Cmd+Enter.
	if err := tt.Click(locales.DiffAddComment("2")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.DiffCommentPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Type("add retry")
	tt.Key(ui.Super, ui.KeyEnter)
	tt.Frame()
	if cs := m.diffComments["s-claude"]; len(cs) != 2 || cs[1].Line != 2 || cs[1].Body != "add retry" {
		t.Fatalf("Cmd+Enter did not save comment: %+v", cs)
	}
}

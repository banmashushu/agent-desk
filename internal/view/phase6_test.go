package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestCommandPalettePRModalAndMarkdownExport(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Items = append(sessions[0].Items,
		agent.Item{ID: "th-1", Kind: agent.ItemThinking, Text: "checking redis ttl"},
		agent.Item{ID: "tl-1", Kind: agent.ItemTool, Title: "go test ./...", Text: "PASS"},
	)
	sessions[1].Items = []agent.Item{
		{ID: "u-9", Kind: agent.ItemUser, Text: "investigate quantum-flux-cache panic"},
	}
	core.replace(sessions)
	core.changes = map[string]changes.Result{
		sessions[0].ID: {
			State:   changes.Ready,
			Changes: gitx.Changes{Files: []gitx.FileChange{{Path: "api.go", Status: "modified", Added: 2}}},
		},
	}

	m := NewModel(core)
	exportPath := filepath.Join(t.TempDir(), "chat.md")
	m.saveExport = func(string) (string, error) { return exportPath, nil }
	tt := ui.NewTester(m.Root, 1280, 900)

	// Cmd+K palette searches across transcript content and jumps to matching session.
	m.OpenPalette()
	m.palette.query = "quantum-flux-cache"
	tt.Frame()
	items := m.paletteItems()
	if len(items) != 1 || !strings.Contains(items[0].subtitle, "quantum-flux-cache") {
		t.Fatalf("palette transcript search = %+v", items)
	}
	if err := tt.Click(sessionTitle(sessions[1])); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.palette.open || m.selected != sessions[1].ID {
		t.Fatalf("after palette jump: open=%v selected=%q", m.palette.open, m.selected)
	}

	// Switch back and export transcript to Markdown.
	m.Select(sessions[0].ID)
	tt.Frame()
	if err := tt.Click(locales.ExportMarkdown()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	raw, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	md := string(raw)
	if !strings.Contains(md, "<summary>Thinking</summary>") || !strings.Contains(md, "checking redis ttl") || !strings.Contains(md, "go test ./...") {
		t.Fatalf("exported markdown missing sections:\n%s", md)
	}

	// Open Create Pull Request modal from Changes panel and submit.
	if err := tt.Click(locales.PrCreateTitle()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	m.prDlg.title = "Add Redis cache"
	m.prDlg.body = "Improves latency"
	m.prDlg.draft = true
	tt.Frame()
	if err := tt.Click(locales.PrCreateSubmit()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(core.prs) != 1 || core.prs[0].Title != "Add Redis cache" || !core.prs[0].Draft {
		t.Fatalf("created PRs = %+v", core.prs)
	}
	if !tt.HasText("https://github.com/example/repo/pull/42") {
		t.Fatalf("PR URL not displayed; texts = %q", tt.Texts())
	}
}

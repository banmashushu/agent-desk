package view

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAnOlderCodeSearchLeavesTheNewResultsAlone keeps the keyword and
// changes the file filter from *.md to *.go while the first search runs:
// whenever the cancelled first search comes back, the second one's results
// stay, and the second one is still shown as running until it lands.
func TestAnOlderCodeSearchLeavesTheNewResultsAlone(t *testing.T) {
	for _, oldFirst := range []bool{false, true} {
		name := "old lands last"
		if oldFirst {
			name = "old lands first"
		}
		t.Run(name, func(t *testing.T) {
			m, _, pending := codeSearchRig(t)
			tt := newTester(t, m) // starts the *.md search
			m.codeSearch.glob = "*.go"
			tt.Frame() // replaces it with the *.go search
			if len(*pending) != 2 {
				t.Fatalf("searches = %d", len(*pending))
			}
			older, newer := (*pending)[0], (*pending)[1]
			if oldFirst {
				older()
				if !m.codeSearch.running || m.codeSearch.cancel == nil {
					t.Fatalf("the older search ended the newer one: running=%v", m.codeSearch.running)
				}
				newer()
			} else {
				newer()
				older()
			}
			tt.Frame()
			g := m.codeSearch.groups
			if m.codeSearch.running || m.codeSearch.totalHits != 1 || len(g) != 1 || g[0].RelPath != "main.go" {
				t.Fatalf("running=%v hits=%d groups=%+v", m.codeSearch.running, m.codeSearch.totalHits, g)
			}
		})
	}
}

// TestAnOlderCodeSearchDoesNotFollowToAnotherFolder drops a search still
// running when code search is opened on another session's folder.
func TestAnOlderCodeSearchDoesNotFollowToAnotherFolder(t *testing.T) {
	m, core, pending := codeSearchRig(t)
	m.runCodeSearch()
	sessions := core.Sessions()
	other := t.TempDir()
	sessions[1].Cwd = other
	core.replace(sessions)
	m.Refresh()
	m.Select(sessions[1].ID)
	m.OpenCodeSearch()
	(*pending)[0]()
	if m.codeSearch.cwd != other || m.codeSearch.totalHits != 0 || len(m.codeSearch.groups) != 0 {
		t.Fatalf("cwd=%q hits=%d groups=%+v", m.codeSearch.cwd, m.codeSearch.totalHits, m.codeSearch.groups)
	}
}

// codeSearchRig opens code search on a folder with a needle in a Markdown
// and a Go file, filtered to *.md; searches wait in pending until run.
func codeSearchRig(t *testing.T) (*Model, *fakeCore, *[]func()) {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"notes.md": "a needle in the notes\n",
		"main.go":  "package main\n\n// a needle in the code\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = dir
	core.replace(sessions)
	m := NewModel(core)
	pending := &[]func(){}
	m.background = func(f func()) { *pending = append(*pending, f) }
	m.post = func(f func()) { f() }
	m.OpenCodeSearch()
	m.codeSearch.query, m.codeSearch.glob = "needle", "*.md"
	return m, core, pending
}

package view

import (
	"strconv"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// countToolURLScans counts the scans of tool outputs for links.
func countToolURLScans(t *testing.T) *int {
	t.Helper()
	n := new(int)
	prev := scanToolURLs
	scanToolURLs = func(text string) []string {
		*n++
		return prev(text)
	}
	t.Cleanup(func() { scanToolURLs = prev })
	return n
}

// A folded burst of more tool calls than the cache holds is not scanned
// again, call by call, in frames that change nothing (v0.3.0: 601 calls,
// four frames, 2,404 scans).
func TestFoldedToolBurstScansOnce(t *testing.T) {
	for _, count := range []int{600, 601, 1200} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			scans := countToolURLScans(t)
			output := strings.Repeat("compilation finished checking the tree\n", 256)
			items := make([]agent.Item, count)
			for i := range items {
				items[i] = agent.Item{ID: strconv.Itoa(i), Kind: agent.ItemTool, Title: "check", Text: output}
			}
			s := agent.Snapshot{ID: "batch", Status: agent.StatusDone, Items: items}
			m := NewModel(newFakeCore())
			tt := ui.NewTester(func(c *ui.Context) { m.transcriptView(c, theme.TokensOf(c), s) }, 960, 600)
			tt.Frame()
			first := *scans
			*scans = 0
			for range 4 {
				tt.Frame()
			}
			t.Logf("%d calls: first frame %d scans, four warm frames %d scans", count, first, *scans)
			if first > count {
				t.Fatalf("first frame scanned %d outputs for %d calls", first, count)
			}
			if *scans != 0 {
				t.Fatalf("warm frames scanned %d outputs", *scans)
			}
		})
	}
}

// Links in a folded burst still show, and a burst gaining a call is looked
// at again.
func TestFoldedToolBurstLinksFollowNewCalls(t *testing.T) {
	m := NewModel(newFakeCore())
	tools := []agent.Item{
		{ID: "a", Kind: agent.ItemTool, Text: "no link"},
		{ID: "b", Kind: agent.ItemTool, Text: "plain"},
	}
	if got := m.groupToolURLs("s", "s/tg:a", tools); len(got) != 0 {
		t.Fatalf("urls=%v", got)
	}
	tools = append(tools, agent.Item{ID: "c", Kind: agent.ItemTool, Text: "served at http://localhost:5173/"})
	got := m.groupToolURLs("s", "s/tg:a", tools)
	if len(got) != 1 || !strings.Contains(got[0], "localhost:5173") {
		t.Fatalf("urls=%v", got)
	}
}

func TestGenCacheKeepsWorkingSetPastLimit(t *testing.T) {
	g := newGenCache[int](3)
	for round := range 3 {
		misses := 0
		for i := range 4 {
			k := "s/" + strconv.Itoa(i)
			if _, ok := g.get(k); !ok {
				misses++
				g.put(k, i)
			}
		}
		if round > 0 && misses != 0 {
			t.Fatalf("round %d: %d misses", round, misses)
		}
	}
	if g.len() > 6 {
		t.Fatalf("len=%d", g.len())
	}
	g.prune(map[string]bool{})
	if g.len() != 0 {
		t.Fatalf("prune left %d", g.len())
	}
}

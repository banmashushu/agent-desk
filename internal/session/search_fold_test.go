package session

import (
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
	"agent-desk/internal/textfold"
)

func TestFocusedSnippetKeepsTheMatch(t *testing.T) {
	for name, prefix := range map[string]string{
		"CRLF":   strings.Repeat("x\r\n", 180),
		"Kelvin": strings.Repeat("K", 180),
		"CJK":    strings.Repeat("中", 180),
	} {
		text := prefix + "NEEDLE" + strings.Repeat("z", 300)
		q := textfold.NewQuery("needle")
		ok, snip := matchItemText(agent.Item{ID: "m", Kind: agent.ItemTool, Text: text}, q)
		if !ok || !strings.Contains(snip, "NEEDLE") || strings.ContainsAny(snip, "\r\n") {
			t.Errorf("%s: ok=%v snippet=%q", name, ok, snip)
		}
	}
}

func TestArchiveRoots(t *testing.T) {
	roots := archiveRoots([]store.SessionMeta{
		{ID: "live"},
		{ID: "top", ParentID: "live", Archived: true},
		{ID: "kid", ParentID: "top", Archived: true},
		{ID: "grandkid", ParentID: "kid", Archived: true},
		{ID: "alone", Archived: true},
	})
	want := map[string]string{"top": "top", "kid": "top", "grandkid": "top", "alone": "alone"}
	for id, root := range want {
		if roots[id] != root {
			t.Errorf("root of %s = %q, want %q", id, roots[id], root)
		}
	}
	if _, ok := roots["live"]; ok {
		t.Error("an active session has an archive root")
	}
}

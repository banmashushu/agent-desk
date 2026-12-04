package codex

import (
	"reflect"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func TestThreadReadDecodesHistoricalItemsWithoutShiftingLegacyIDs(t *testing.T) {
	c, server := newClientPair(t, Options{})
	d := driverFor(c)
	type result struct {
		history agent.SessionHistory
		err     error
	}
	done := make(chan result, 1)
	go func() {
		h, err := d.LoadExternalHistory(testCtx(t), agent.ExternalSession{ProviderID: "sample", Cwd: "/repo"})
		done <- result{h, err}
	}()
	response := `{"thread":{"turns":[{"items":[
		{"type":"userMessage","id":"u","content":[{"type":"text","text":" review "}]},
		{"type":"reasoning","id":"r","summary":[],"content":["First check","Then compare"]},
		{"type":"fileChange","id":"f","status":"declined","changes":[{"path":"readme.md","diff":"+hello"}]},
		{"type":"mcpToolCall","id":"m","server":"docs","tool":"find","status":"failed","error":{"message":"index unavailable"}},
		{"type":"reasoning","id":"old","summary":["Summary"],"content":[]},
		{"type":"commandExecution","id":"c","command":"list","status":"declined"},
		{"type":"plan","id":"p","text":"- [x] Verify"},
		{"type":"agentMessage","id":"a","text":" done "}
	]}]}}`
	server.reply(server.expect("thread/read"), strings.ReplaceAll(response, "\n", ""))
	res := <-done
	if res.err != nil {
		t.Fatal(res.err)
	}
	items := res.history.Items
	if len(items) != 8 {
		t.Fatalf("got %d historical items, want 8: %+v", len(items), items)
	}
	if items[0].ID != "cx-u-1" || items[0].Text != "review" || items[1].Kind != agent.ItemThinking || items[1].Text != "First check\n\nThen compare" {
		t.Fatalf("user and reasoning = %+v", items[:2])
	}
	if items[2].Title != "readme.md" || items[2].Text != "+hello" || !items[2].Failed ||
		items[3].ID != "cx-mcp-2" || items[3].Title != "docs.find" || items[3].Text != "index unavailable" || !items[3].Failed {
		t.Fatalf("file and tool results = %+v", items[2:4])
	}
	if items[4].ID != "cx-t-3" || items[5].ID != "cx-cmd-4" || !items[5].Failed ||
		items[6].ID != "cx-a-5" || items[7].ID != "cx-a-6" || items[7].Text != "done" {
		t.Fatalf("legacy item IDs and command status = %+v", items[4:])
	}
	if !reflect.DeepEqual(res.history.Steps, []agent.Step{{Title: "Verify", Status: agent.StepDone}}) {
		t.Fatalf("plan = %+v", res.history.Steps)
	}
}

func TestListExternalAndMCPStatusNotification(t *testing.T) {
	th, s, rec := openThread(t)
	defer th.Close()

	// MCP server startup status notification.
	s.notify("mcpServer/startupStatus/updated", `{"name":"github","status":"failed","error":"bad token"}`)
	ev := rec.next(t, is[agent.MCPStatusUpdated]).(agent.MCPStatusUpdated)
	if ev.Replace || len(ev.Servers) != 1 || ev.Servers[0].Name != "github" || ev.Servers[0].Status != "failed" || ev.Servers[0].Error != "bad token" {
		t.Fatalf("mcp event = %+v", ev)
	}

	// thread/list via Driver.ListExternal.
	d := driverFor(th.client)
	gotCh := make(chan []agent.ExternalSession, 1)
	errCh := make(chan error, 1)
	go func() {
		list, err := d.ListExternal(testCtx(t))
		if err != nil {
			errCh <- err
			return
		}
		gotCh <- list
	}()
	req := s.expect("thread/list")
	s.reply(req, `{"data":[{"id":"th-named","name":"Named thread","preview":"ignored","cwd":"/repo/a","updatedAt":1700000200},{"id":"th-preview","name":null,"preview":"First line\nSecond line","cwd":"/repo/b","updatedAt":1700000100},{"id":"th-rel","name":"Relative","preview":"skip","cwd":"relative/path","updatedAt":1700000300}]}`)

	select {
	case err := <-errCh:
		t.Fatal(err)
	case got := <-gotCh:
		if len(got) != 2 {
			t.Fatalf("got %d external sessions: %+v", len(got), got)
		}
		if got[0].Provider != agent.Codex || got[0].ProviderID != "th-named" || got[0].Title != "Named thread" || got[0].Cwd != "/repo/a" {
			t.Fatalf("got[0] = %+v", got[0])
		}
		if got[1].ProviderID != "th-preview" || got[1].Title != "First line" || got[1].Cwd != "/repo/b" {
			t.Fatalf("got[1] = %+v", got[1])
		}
	}
}

func TestListExternalPaginatesAcrossNextCursor(t *testing.T) {
	th, s, _ := openThread(t)
	defer th.Close()

	d := driverFor(th.client)
	gotCh := make(chan []agent.ExternalSession, 1)
	errCh := make(chan error, 1)
	go func() {
		list, err := d.ListExternal(testCtx(t))
		if err != nil {
			errCh <- err
			return
		}
		gotCh <- list
	}()

	req1 := s.expect("thread/list")
	s.reply(req1, `{"data":[{"id":"th-1","name":"One","preview":"","cwd":"/repo/a","updatedAt":1700000300},{"id":"th-2","name":"Two","preview":"","cwd":"/repo/a","updatedAt":1700000200}],"nextCursor":"page-2"}`)

	req2 := s.expect("thread/list")
	params2, _ := req2["params"].(map[string]any)
	if gotCursor, _ := params2["cursor"].(string); gotCursor != "page-2" {
		t.Fatalf("second page cursor = %q, want page-2", gotCursor)
	}
	s.reply(req2, `{"data":[{"id":"th-2","name":"Two dup","preview":"","cwd":"/repo/a","updatedAt":1700000200},{"id":"th-3","name":"Three","preview":"","cwd":"/repo/b","updatedAt":1700000100}],"nextCursor":null}`)

	select {
	case err := <-errCh:
		t.Fatal(err)
	case got := <-gotCh:
		if len(got) != 3 || got[0].ProviderID != "th-1" || got[1].ProviderID != "th-2" || got[2].ProviderID != "th-3" {
			t.Fatalf("paginated external sessions = %+v", got)
		}
	}
}

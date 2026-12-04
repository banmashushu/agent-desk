package codex

import (
	"testing"

	"agent-desk/internal/agent"
)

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

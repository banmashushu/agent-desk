package codex

import (
	"testing"
)

func TestClientConnectorsPaginatesAppList(t *testing.T) {
	c, s := newClientPair(t, Options{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		req1 := s.expect("app/list")
		s.reply(req1, `{"data":[{"id":"github","name":"GitHub","description":"Code & PRs","isAccessible":true,"isEnabled":true}],"nextCursor":"p2"}`)
		req2 := s.expect("app/list")
		s.reply(req2, `{"data":[{"id":"linear","name":"Linear","description":"Issues","installUrl":"https://chatgpt.com/apps/linear","isAccessible":false,"isEnabled":false}]}`)
	}()

	list, err := c.Connectors(testCtx(t))
	<-done
	if err != nil {
		t.Fatalf("Connectors: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d connectors, want 2: %+v", len(list), list)
	}
	if list[0].ID != "github" || !list[0].Connected || !list[0].Enabled {
		t.Fatalf("connector[0] = %+v", list[0])
	}
	if list[1].ID != "linear" || list[1].Connected || list[1].Enabled || list[1].InstallURL != "https://chatgpt.com/apps/linear" {
		t.Fatalf("connector[1] = %+v", list[1])
	}
}

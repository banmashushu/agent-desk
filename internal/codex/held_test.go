package codex

import (
	"encoding/json"
	"errors"
	"testing"

	"agent-desk/internal/agent"
)

// TestResumingAThreadOpenElsewhereSaysSo tells a thread another Codex
// client holds from any other failure: closing it there is the way out.
func TestResumingAThreadOpenElsewhereSaysSo(t *testing.T) {
	c, s := newClientPair(t, Options{})
	done := make(chan error, 1)
	go func() {
		_, err := driverFor(c).Resume(testCtx(t), "th-9", agent.StartOptions{Cwd: "/repo"})
		done <- err
	}()
	req := s.expect("thread/resume")
	id, _ := json.Marshal(req["id"])
	s.send(`{"id":` + string(id) + `,"error":{"code":-32600,"message":"thread th-9 already has an active writer"}}`)
	if err := <-done; !errors.Is(err, agent.ErrHeldElsewhere) {
		t.Fatalf("resume error = %v, want ErrHeldElsewhere", err)
	}
}

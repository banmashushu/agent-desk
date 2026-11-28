package codex

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// recorder collects a session's events.
type recorder struct {
	mu     sync.Mutex
	events []agent.Event
	ch     chan agent.Event
}

func newRecorder() *recorder { return &recorder{ch: make(chan agent.Event, 256)} }

func (r *recorder) on(e agent.Event) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
	r.ch <- e
}

// next waits for the next event that pred accepts.
func (r *recorder) next(t *testing.T, pred func(agent.Event) bool) agent.Event {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case e := <-r.ch:
			if pred(e) {
				return e
			}
		case <-timeout:
			t.Fatal("timed out waiting for an event")
			return nil
		}
	}
}

func (r *recorder) all() []agent.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]agent.Event(nil), r.events...)
}

func is[T agent.Event](e agent.Event) bool { _, ok := e.(T); return ok }

func driverFor(c *Client) *Driver {
	return NewDriver(func(context.Context) (*Client, error) { return c, nil })
}

func TestStartRunsATurnWithACommandApproval(t *testing.T) {
	c, rp := newReplay(t, "command_approval_accept.jsonl", nil)
	rec := newRecorder()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	sess, err := driverFor(c).Start(ctx, agent.StartOptions{Cwd: "/tmp/agent-desk-probe/work", OnEvent: rec.on})
	if err != nil {
		t.Fatal(err)
	}
	start := (<-rp.got)["params"].(map[string]any)
	if start["approvalPolicy"] != "on-request" || start["sandbox"] != "workspace-write" || start["cwd"] != "/tmp/agent-desk-probe/work" ||
		start["approvalsReviewer"] != "user" {
		t.Fatalf("thread/start params = %v", start)
	}
	started := rec.next(t, is[agent.SessionStarted]).(agent.SessionStarted)
	if started.ProviderID == "" || started.Model != "gpt-6.2-astra" {
		t.Fatalf("session started = %+v", started)
	}

	if err := sess.Send(ctx, "Run the shell command `echo agent-desk-probe`"); err != nil {
		t.Fatal(err)
	}
	req := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if req.Kind != agent.ApprovalCommand || req.Title != "/bin/zsh -lc 'echo agent-desk-probe'" || !req.Offers(agent.Allow) ||
		!req.Offers(agent.DenyAndStop) || req.Offers(agent.Deny) {
		t.Fatalf("approval = %+v", req)
	}
	if err := sess.Respond(req.ID, agent.Allow); err != nil {
		t.Fatal(err)
	}
	ended := rec.next(t, is[agent.TurnEnded]).(agent.TurnEnded)
	if ended.Status != agent.StatusDone {
		t.Fatalf("turn ended = %+v", ended)
	}

	var tool, last agent.Item
	for _, e := range rec.all() {
		if done, ok := e.(agent.ItemCompleted); ok {
			if done.Item.Kind == agent.ItemTool {
				tool = done.Item
			}
			last = done.Item
		}
	}
	if tool.Title != "echo agent-desk-probe" || tool.Text != "agent-desk-probe\n" || tool.Failed {
		t.Fatalf("tool item = %+v", tool)
	}
	if last.Kind != agent.ItemAgent || last.Text != "done" {
		t.Fatalf("last item = %+v", last)
	}
	if err := sess.Respond(req.ID, agent.Allow); err == nil {
		t.Fatal("answering a resolved approval twice should fail")
	}
}

func TestDecisionsReachTheServer(t *testing.T) {
	cases := []struct {
		options  []string
		decision agent.Decision
		want     string
	}{
		{nil, agent.Allow, "accept"},
		{nil, agent.AllowForSession, "acceptForSession"},
		{nil, agent.Deny, "decline"},
		{nil, agent.DenyAndStop, "cancel"},
		{[]string{"accept", "cancel"}, agent.Deny, "cancel"},
		{[]string{"accept", "cancel"}, agent.AllowForSession, "accept"},
	}
	for _, tc := range cases {
		if got := commandDecision(tc.decision, tc.options); got != tc.want {
			t.Errorf("commandDecision(%s, %v) = %q, want %q", tc.decision, tc.options, got, tc.want)
		}
	}
}

func TestFileChangeApprovalDecline(t *testing.T) {
	c, rp := newReplay(t, "file_change_approval_decline.jsonl", nil)
	rec := newRecorder()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := driverFor(c).Start(ctx, agent.StartOptions{Cwd: "/w", OnEvent: rec.on})
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Send(ctx, "create probe.txt"); err != nil {
		t.Fatal(err)
	}
	req := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if req.Kind != agent.ApprovalFileChange || req.Title != "probe.txt" {
		t.Fatalf("approval = %+v", req)
	}
	if err := sess.Respond(req.ID, agent.Deny); err != nil {
		t.Fatal(err)
	}
	for m := range rp.got {
		if result, ok := m["result"].(map[string]any); ok {
			if result["decision"] != "decline" {
				t.Fatalf("decision sent = %v", result)
			}
			break
		}
	}
	rec.next(t, is[agent.TurnEnded])
	var change agent.Item
	for _, e := range rec.all() {
		if done, ok := e.(agent.ItemCompleted); ok && done.Item.Kind == agent.ItemTool {
			change = done.Item
		}
	}
	if !change.Failed || change.Title != "probe.txt" {
		t.Fatalf("file change item = %+v", change)
	}
}

func TestInterruptEndsTheTurn(t *testing.T) {
	c, _ := newReplay(t, "interrupt.jsonl", map[string]string{"thread/resume": resumeAnswer(t, "interrupt.jsonl")})
	rec := newRecorder()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := driverFor(c).Resume(ctx, threadIDIn(t, "interrupt.jsonl"), agent.StartOptions{Cwd: "/w", OnEvent: rec.on})
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Send(ctx, "count to 300"); err != nil {
		t.Fatal(err)
	}
	rec.next(t, is[agent.ItemDelta])
	if err := sess.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	ended := rec.next(t, is[agent.TurnEnded]).(agent.TurnEnded)
	if ended.Status != agent.StatusInterrupted {
		t.Fatalf("turn ended = %+v", ended)
	}
}

func TestSendWhileATurnRunsSteersIt(t *testing.T) {
	c, rp := newReplay(t, "steer.jsonl", map[string]string{"thread/resume": resumeAnswer(t, "steer.jsonl")})
	rec := newRecorder()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := driverFor(c).Resume(ctx, threadIDIn(t, "steer.jsonl"), agent.StartOptions{Cwd: "/w", OnEvent: rec.on})
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Send(ctx, "count to 60"); err != nil {
		t.Fatal(err)
	}
	rec.next(t, is[agent.ItemDelta])
	if err := sess.Send(ctx, "stop and say steered"); err != nil {
		t.Fatal(err)
	}
	rec.next(t, is[agent.TurnEnded])
	var steer map[string]any
	for len(rp.got) > 0 {
		if m := <-rp.got; m["method"] == "turn/steer" {
			steer = m
		}
	}
	if steer == nil || steer["params"].(map[string]any)["expectedTurnId"] == "" {
		t.Fatalf("no steer with the running turn's ID: %v", steer)
	}
}

func TestStartFailsWithoutAClient(t *testing.T) {
	d := NewDriver(func(context.Context) (*Client, error) { return nil, errNoServer })
	if _, err := d.Start(context.Background(), agent.StartOptions{}); err == nil {
		t.Fatal("want an error")
	}
}

// threadIDIn returns the thread a recording talks about.
func threadIDIn(t *testing.T, name string) string {
	t.Helper()
	for _, e := range loadRecording(t, name) {
		var m struct {
			Params struct {
				ThreadID string `json:"threadId"`
			} `json:"params"`
		}
		if json.Unmarshal(e.Msg, &m) == nil && m.Params.ThreadID != "" {
			return m.Params.ThreadID
		}
	}
	t.Fatal("no thread in the recording")
	return ""
}

func resumeAnswer(t *testing.T, name string) string {
	return `{"thread":{"id":"` + threadIDIn(t, name) + `"},"model":"gpt-6.2-astra"}`
}

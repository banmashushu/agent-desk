package claude

import (
	"errors"
	"testing"

	"agent-desk/internal/agent"
)

const probeCwd = "/tmp/agent-desk-probe/work"

func replaySession(t *testing.T, name string) (*session, *replayer, *recorder, chan RateLimits) {
	t.Helper()
	rwc, rp := newReplay(t, name)
	rec := newRecorder()
	limits := make(chan RateLimits, 8)
	s := newSession(rwc, sessionOptions{
		ID: "4db9dfea-e023-432c-b039-dcb5edaf8432", Cwd: probeCwd,
		OnEvent: rec.on, OnRateLimits: func(r RateLimits) { limits <- r },
	})
	t.Cleanup(func() { s.Close() })
	return s, rp, rec, limits
}

func TestABashTurnStreamsToolsAndQuota(t *testing.T) {
	s, _, rec, limits := replaySession(t, "tool_approval_allow.jsonl")
	if err := s.Send(ctxT(t), "Run the shell command `echo agent-desk-probe` with the Bash tool, then reply with exactly: done"); err != nil {
		t.Fatal(err)
	}
	started := rec.next(t, is[agent.SessionStarted]).(agent.SessionStarted)
	if started.ProviderID != "4db9dfea-e023-432c-b039-dcb5edaf8432" || started.Model != "claude-opus-5-5" {
		t.Fatalf("session started = %+v", started)
	}
	if end := rec.next(t, is[agent.TurnEnded]).(agent.TurnEnded); end.Status != agent.StatusDone {
		t.Fatalf("turn ended = %+v", end)
	}
	items := rec.completed()
	if len(items) != 2 {
		t.Fatalf("items = %+v", items)
	}
	if tool := items[0]; tool.Kind != agent.ItemTool || tool.Title != "echo agent-desk-probe" || tool.Text != "agent-desk-probe" || tool.Failed {
		t.Fatalf("tool = %+v", tool)
	}
	if reply := items[1]; reply.Kind != agent.ItemAgent || reply.Text != "done" {
		t.Fatalf("reply = %+v", reply)
	}
	rl := <-limits
	if rl.FiveHour == nil || rl.FiveHour.Utilization != 0.52 || rl.SevenDay == nil || rl.SevenDay.Utilization != 0.3 || rl.FiveHour.ResetsAt.Unix() != 1795781400 {
		t.Fatalf("rate limits = %+v %+v", rl.FiveHour, rl.SevenDay)
	}
}

func TestDenyingAWriteSendsTheRefusal(t *testing.T) {
	s, rp, rec, _ := replaySession(t, "tool_approval_deny.jsonl")
	if err := s.Send(ctxT(t), "Create a file named probe2.txt"); err != nil {
		t.Fatal(err)
	}
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if a.Kind != agent.ApprovalFileChange || a.Title != "probe2.txt" || !a.Offers(agent.Deny) || !a.Offers(agent.Allow) {
		t.Fatalf("approval = %+v", a)
	}
	if err := s.Respond(a.ID, agent.Deny); err != nil {
		t.Fatal(err)
	}
	rec.next(t, is[agent.ApprovalResolved])
	if end := rec.next(t, is[agent.TurnEnded]).(agent.TurnEnded); end.Status != agent.StatusDone {
		t.Fatalf("turn ended = %+v", end)
	}
	replies := rp.replies()
	if len(replies) != 1 {
		t.Fatalf("replies = %v", replies)
	}
	body := replies[0]["response"].(map[string]any)
	if replies[0]["request_id"] != "902e91db-78a9-48ae-bf6a-9a02c2264d20" || body["behavior"] != "deny" || body["interrupt"] != false {
		t.Fatalf("reply = %v", replies[0])
	}
	if tool := rec.completed()[0]; tool.Kind != agent.ItemTool || !tool.Failed || tool.Title != "Write probe2.txt" {
		t.Fatalf("tool = %+v", tool)
	}
	if err := s.Respond(a.ID, agent.Allow); !errors.Is(err, agent.ErrNoApproval) {
		t.Fatalf("second answer = %v", err)
	}
}

func TestInterruptEndsTheTurnAsInterrupted(t *testing.T) {
	s, _, rec, _ := replaySession(t, "interrupt.jsonl")
	if err := s.Send(ctxT(t), "count to 300"); err != nil {
		t.Fatal(err)
	}
	d := rec.next(t, is[agent.ItemDelta]).(agent.ItemDelta)
	if d.Delta != "1\n2\n3" {
		t.Fatalf("delta = %+v", d)
	}
	if err := s.Interrupt(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	if end := rec.next(t, is[agent.TurnEnded]).(agent.TurnEnded); end.Status != agent.StatusInterrupted {
		t.Fatalf("turn ended = %+v", end)
	}
	items := rec.completed()
	if len(items) != 1 || items[0].ID != d.ID || items[0].Text != "1\n2\n3" {
		t.Fatalf("items = %+v", items)
	}
	if err := s.Interrupt(ctxT(t)); err != nil {
		t.Fatalf("interrupt between turns = %v", err)
	}
}

func TestInitializeThenResumedTurn(t *testing.T) {
	s, _, rec, _ := replaySession(t, "resume.jsonl")
	if err := s.initialize(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	if err := s.Send(ctxT(t), "what was the first command?"); err != nil {
		t.Fatal(err)
	}
	rec.next(t, is[agent.TurnEnded])
	if items := rec.completed(); len(items) != 1 || items[0].Kind != agent.ItemAgent || items[0].Text == "" {
		t.Fatalf("items = %+v", items)
	}
}

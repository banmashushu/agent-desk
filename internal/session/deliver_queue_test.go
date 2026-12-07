package session

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// singleTurnDriver wraps fakeDriver so started sessions mimic Antigravity and
// Claude drivers that reject a concurrent Send while a turn is already running.
type singleTurnDriver struct {
	*fakeDriver
	started chan *singleTurnSession
}

func newSingleTurnDriver() *singleTurnDriver {
	return &singleTurnDriver{
		fakeDriver: newFakeDriver(),
		started:    make(chan *singleTurnSession, 8),
	}
}

func (d *singleTurnDriver) Start(ctx context.Context, opts agent.StartOptions) (agent.Session, error) {
	base, err := d.fakeDriver.Start(ctx, opts)
	if err != nil {
		return nil, err
	}
	s := &singleTurnSession{fakeSession: base.(*fakeSession)}
	d.started <- s
	return s, nil
}

func (d *singleTurnDriver) Resume(ctx context.Context, id string, opts agent.StartOptions) (agent.Session, error) {
	base, err := d.fakeDriver.Resume(ctx, id, opts)
	if err != nil {
		return nil, err
	}
	s := &singleTurnSession{fakeSession: base.(*fakeSession)}
	d.started <- s
	return s, nil
}

type singleTurnSession struct {
	*fakeSession
	turnMu sync.Mutex
	active bool
}

func (s *singleTurnSession) Send(ctx context.Context, text string) error {
	s.turnMu.Lock()
	if s.active {
		s.turnMu.Unlock()
		return errors.New("antigravity: a turn is already running")
	}
	s.active = true
	s.turnMu.Unlock()
	return s.fakeSession.Send(ctx, text)
}

func (s *singleTurnSession) Interrupt(ctx context.Context) error {
	err := s.fakeSession.Interrupt(ctx)
	s.finish(agent.StatusInterrupted)
	return err
}

func (s *singleTurnSession) finish(status agent.Status) {
	s.turnMu.Lock()
	s.active = false
	s.turnMu.Unlock()
	s.emit(agent.TurnEnded{Status: status})
}

func TestDeliverNotesQueuesWhileSingleTurnAgentIsBusy(t *testing.T) {
	for _, prov := range []agent.Provider{agent.Antigravity, agent.Claude} {
		t.Run(string(prov), func(t *testing.T) {
			drv := newSingleTurnDriver()
			h := newHarnessWith(t, func(o *Options) {
				o.Drivers[prov] = drv
			})

			id, err := h.m.Create(Spec{Provider: prov, Cwd: "/repo"})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			if err := h.m.Send(id, "run release checks"); err != nil {
				t.Fatalf("Send: %v", err)
			}
			sess := <-drv.started
			if first := <-sess.sent; first != "run release checks" {
				t.Fatalf("first sent = %q", first)
			}

			// A note-only RecordWithAck (e.g. NoteDelegated) must still record immediately while busy.
			recAck := make(chan struct{}, 1)
			delegated := agent.Item{Kind: agent.ItemNote, Code: agent.NoteDelegated, Title: string(agent.Claude), Text: "review repo", Ref: "kid-1"}
			if err := h.m.RecordWithAck(id, []agent.Item{delegated}, func() { recAck <- struct{}{} }); err != nil {
				t.Fatalf("RecordWithAck: %v", err)
			}
			select {
			case <-recAck:
			case <-time.After(2 * time.Second):
				t.Fatal("note-only RecordWithAck should persist immediately while busy")
			}

			// DeliverWithAck of a child report while the parent turn is running must queue, NOT fail with NoteSendFailed.
			acked := make(chan struct{}, 1)
			childNote := agent.Item{Kind: agent.ItemNote, Code: agent.NoteChildResult, Title: "review repo", Text: "Found 2 issues", Ref: "kid-1"}
			if err := h.m.DeliverWithAck(id, []agent.Item{childNote}, "[agent-desk] Child result: Found 2 issues", func() { acked <- struct{}{} }); err != nil {
				t.Fatalf("DeliverWithAck: %v", err)
			}

			h.session(id, func(s agent.Snapshot) bool {
				return len(s.Queued) == 1
			})

			select {
			case <-acked:
				t.Fatal("onPersisted fired before queued delivery was persisted")
			default:
			}

			// Finish the first turn; the queued child report should automatically dispatch next.
			sess.finish(agent.StatusDone)

			select {
			case second := <-sess.sent:
				if second != "[agent-desk] Child result: Found 2 issues" {
					t.Fatalf("second sent = %q", second)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for queued child delivery after turn end")
			}

			select {
			case <-acked:
			case <-time.After(2 * time.Second):
				t.Fatal("onPersisted did not fire once queued delivery dispatched")
			}

			sess.finish(agent.StatusDone)
			final := h.session(id, func(s agent.Snapshot) bool {
				return s.Status == agent.StatusDone && len(s.Queued) == 0
			})
			for _, it := range final.Items {
				if it.Code == agent.NoteSendFailed {
					t.Fatalf("unexpected NoteSendFailed in transcript: %+v", final.Items)
				}
			}
		})
	}
}

func TestDeliverNotesPersistsChildReportWhenBusyParentIsInterrupted(t *testing.T) {
	drv := newSingleTurnDriver()
	h := newHarnessWith(t, func(o *Options) {
		o.Drivers[agent.Antigravity] = drv
	})

	id, err := h.m.Create(Spec{Provider: agent.Antigravity, Cwd: "/repo"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := h.m.Send(id, "long turn"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	sess := <-drv.started
	<-sess.sent

	acked := make(chan struct{}, 1)
	childNote := agent.Item{Kind: agent.ItemNote, Code: agent.NoteChildResult, Title: "review repo", Text: "Critical finding", Ref: "kid-2"}
	if err := h.m.DeliverWithAck(id, []agent.Item{childNote}, "[agent-desk] Critical finding", func() { acked <- struct{}{} }); err != nil {
		t.Fatalf("DeliverWithAck: %v", err)
	}
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })

	// User stops the busy parent: queued child note must still be recorded and acked.
	if err := h.m.Interrupt(id); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	select {
	case <-acked:
	case <-time.After(2 * time.Second):
		t.Fatal("expected queued child report to be persisted and acked on interrupt")
	}

	snap := h.session(id, func(s agent.Snapshot) bool { return s.Status == agent.StatusInterrupted })
	found := false
	for _, it := range snap.Items {
		if it.Code == agent.NoteChildResult && it.Ref == "kid-2" {
			found = true
		}
		if it.Code == agent.NoteSendFailed {
			t.Fatalf("unexpected NoteSendFailed: %+v", snap.Items)
		}
	}
	if !found {
		t.Fatalf("queued child result note was lost on interrupt: %+v", snap.Items)
	}
}

func TestDeliverNotesStillSteersMidTurnForCodex(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "first codex turn")

	childNote := agent.Item{Kind: agent.ItemNote, Code: agent.NoteChildResult, Title: "kid", Text: "done", Ref: "kid-3"}
	if err := h.m.Deliver(id, []agent.Item{childNote}, "mid-turn child report"); err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	select {
	case second := <-agentSide.sent:
		if second != "mid-turn child report" {
			t.Fatalf("second = %q", second)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected Codex mid-turn steering delivery without waiting for TurnEnded")
	}
}

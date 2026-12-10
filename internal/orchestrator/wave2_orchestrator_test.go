package orchestrator

import (
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"

	"agent-desk/internal/agent"
)

func TestCreateAgentClearsReportingWhenInitialDeliverFails(t *testing.T) {
	o, f, tm := newOrch(t)
	f.mu.Lock()
	f.refuse = map[string]error{"child-1": errBoom}
	f.mu.Unlock()

	if _, err := o.CreateAgent("root", CreateRequest{Agent: "codex", Prompt: "do work", Title: "worker"}); !errors.Is(err, errBoom) {
		t.Fatalf("CreateAgent err = %v, want errBoom", err)
	}

	f.mu.Lock()
	snap, ok := f.snaps["child-1"]
	reported := append([]string(nil), f.reported...)
	f.mu.Unlock()
	if !ok {
		t.Fatal("expected child-1 snapshot to exist")
	}
	if snap.Reporting {
		t.Fatal("child-1 still has Reporting=true after failed initial Deliver")
	}
	if len(reported) != 1 || reported[0] != "child-1" {
		t.Fatalf("reported = %v, want [child-1]", reported)
	}

	// Simulate restart: adopt() must NOT emit a spurious "(no reply)" report.
	f.mu.Lock()
	f.refuse = nil
	f.mu.Unlock()
	New(Options{Sessions: f, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), After: tm.after})
	tm.fire()
	if got := f.deliveries(); len(got) != 0 {
		t.Fatalf("restart adopt() emitted spurious deliveries: %+v", got)
	}
}

type durableFakeSessions struct {
	*fakeSessions
	dmu            sync.Mutex
	deliverAckErrs []error
	recordAckErrs  []error
	queuedReports  []agent.PendingReport
	ackedReports   []string
	deliverCalls   int
	recordCalls    int
}

func newDurableFake() *durableFakeSessions {
	return &durableFakeSessions{fakeSessions: newFake()}
}

func (d *durableFakeSessions) DeliverWithAck(id string, notes []agent.Item, text string, onPersisted func()) error {
	d.dmu.Lock()
	d.deliverCalls++
	var err error
	if len(d.deliverAckErrs) > 0 {
		err = d.deliverAckErrs[0]
		d.deliverAckErrs = d.deliverAckErrs[1:]
	}
	d.dmu.Unlock()
	if err != nil {
		return err
	}
	if err := d.Deliver(id, notes, text); err != nil {
		return err
	}
	if onPersisted != nil {
		onPersisted()
	}
	return nil
}

func (d *durableFakeSessions) RecordWithAck(id string, notes []agent.Item, onPersisted func()) error {
	d.dmu.Lock()
	d.recordCalls++
	var err error
	if len(d.recordAckErrs) > 0 {
		err = d.recordAckErrs[0]
		d.recordAckErrs = d.recordAckErrs[1:]
	}
	d.dmu.Unlock()
	if err != nil {
		return err
	}
	if err := d.Record(id, notes); err != nil {
		return err
	}
	if onPersisted != nil {
		onPersisted()
	}
	return nil
}

func (d *durableFakeSessions) QueuePendingReport(sessionID string, rep agent.PendingReport) error {
	d.dmu.Lock()
	d.queuedReports = append(d.queuedReports, rep)
	d.dmu.Unlock()
	return nil
}

func (d *durableFakeSessions) AckPendingReport(sessionID, reportID string, clearReporting bool) error {
	d.dmu.Lock()
	d.ackedReports = append(d.ackedReports, sessionID+":"+reportID)
	d.dmu.Unlock()
	if clearReporting {
		return d.Reported(sessionID)
	}
	return nil
}

func (d *durableFakeSessions) CancelPendingDelivery(parentID string, childIDs []string) error {
	return nil
}

func TestAdoptedFlushesPersistedPendingReports(t *testing.T) {
	df := newDurableFake()
	tm := &timers{}
	o := New(Options{Sessions: df, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), After: tm.after})

	// Simulate unarchiving a child that already has one pending report to deliver
	// and one report already present on the parent.
	df.mu.Lock()
	parent := df.snaps["root"]
	parent.Items = append(parent.Items, agent.Item{ID: "cr-rep-already", Kind: agent.ItemNote, Code: agent.NoteChildResult})
	df.snaps["root"] = parent
	kid := agent.Snapshot{
		ID:        "kid-1",
		Title:     "restored worker",
		ParentID:  "root",
		Provider:  agent.Codex,
		Status:    agent.StatusDone,
		Reporting: true,
		PendingReports: []agent.PendingReport{
			{ID: "rep-already", Title: "restored worker", Status: agent.StatusDone, Result: "old"},
			{ID: "rep-new", Title: "restored worker", Status: agent.StatusDone, Result: "fresh answer"},
		},
	}
	df.snaps["kid-1"] = kid
	df.mu.Unlock()

	o.Adopted([]agent.Snapshot{kid})
	tm.fire()

	got := df.deliveries()
	if len(got) != 1 || got[0].id != "root" {
		t.Fatalf("deliveries = %+v, want 1 delivery to root", got)
	}
	if len(got[0].notes) != 1 || got[0].notes[0].ID != "cr-rep-new" || got[0].notes[0].Text != "fresh answer" {
		t.Fatalf("delivered notes = %+v, want single cr-rep-new", got[0].notes)
	}

	df.dmu.Lock()
	acked := append([]string(nil), df.ackedReports...)
	df.dmu.Unlock()
	if len(acked) != 2 {
		t.Fatalf("ackedReports = %v, want both rep-already and rep-new acked", acked)
	}
}

func TestFlushRetriesTransientDurableDeliveryFailure(t *testing.T) {
	df := newDurableFake()
	tm := &timers{}
	o := New(Options{Sessions: df, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), After: tm.after})

	id, err := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "run tests"})
	if err != nil {
		t.Fatal(err)
	}

	df.dmu.Lock()
	df.deliverAckErrs = []error{errors.New("transient store hiccup"), nil}
	df.dmu.Unlock()

	df.finish(o, id, "all green", agent.StatusDone)
	// Step 1: settle schedules mergeDelay flush.
	tm.step()
	// Step 2: first flush fails transiently and schedules retry.
	tm.step()

	rootDeliveries := func() []delivery {
		var out []delivery
		for _, d := range df.deliveries() {
			if d.id == "root" {
				out = append(out, d)
			}
		}
		return out
	}

	if got := rootDeliveries(); len(got) != 0 {
		t.Fatalf("expected 0 root deliveries after transient failure, got %+v", got)
	}
	o.mu.Lock()
	if got := o.delivered["root"]; got != 0 {
		o.mu.Unlock()
		t.Fatalf("o.delivered[root] = %d after failed flush, want 0 (budget refunded)", got)
	}
	pendingCount := len(o.pending["root"])
	o.mu.Unlock()
	if pendingCount != 1 {
		t.Fatalf("pending[root] = %d, want 1 re-queued report", pendingCount)
	}

	// Step 3: retry timer fires and succeeds.
	tm.step()
	got := rootDeliveries()
	if len(got) != 1 || got[0].id != "root" {
		t.Fatalf("root deliveries after retry = %+v, want 1 delivery to root", got)
	}
	df.mu.Lock()
	stillReporting := df.snaps[id].Reporting
	df.mu.Unlock()
	if stillReporting {
		t.Fatal("child still marked Reporting after retry succeeded")
	}
}

func TestFlushDoesNotRetryClosedParent(t *testing.T) {
	df := newDurableFake()
	tm := &timers{}
	o := New(Options{Sessions: df, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), After: tm.after})

	id, err := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "run tests"})
	if err != nil {
		t.Fatal(err)
	}
	df.dmu.Lock()
	df.deliverAckErrs = []error{agent.ErrClosed}
	df.dmu.Unlock()

	df.finish(o, id, "done", agent.StatusDone)
	tm.fire()

	df.dmu.Lock()
	calls := df.deliverCalls
	df.dmu.Unlock()
	if calls != 1 {
		t.Fatalf("DeliverWithAck calls = %d, want 1 (no retry on ErrClosed)", calls)
	}
}

func TestFlushRetriesTransientRecordWithAckFailureWhenMuted(t *testing.T) {
	df := newDurableFake()
	tm := &timers{}
	o := New(Options{Sessions: df, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), After: tm.after})

	id, err := createID(o, "root", CreateRequest{Agent: "codex", Prompt: "run tests"})
	if err != nil {
		t.Fatal(err)
	}
	o.Interrupted("root")

	df.dmu.Lock()
	df.recordAckErrs = []error{errors.New("transient record error"), nil}
	df.dmu.Unlock()

	df.finish(o, id, "muted result", agent.StatusDone)
	tm.fire()

	df.dmu.Lock()
	recCalls := df.recordCalls
	df.dmu.Unlock()
	if recCalls != 2 {
		t.Fatalf("RecordWithAck calls = %d, want 2 (1 transient failure + 1 retry)", recCalls)
	}
	df.mu.Lock()
	notes := append([]delivery(nil), df.notes...)
	stillReporting := df.snaps[id].Reporting
	df.mu.Unlock()
	if len(notes) != 1 || notes[0].id != "root" {
		t.Fatalf("recorded notes = %+v, want 1 note on root", notes)
	}
	if stillReporting {
		t.Fatal("child still marked Reporting after muted retry succeeded")
	}
}

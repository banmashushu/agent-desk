package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/session"
	"agent-desk/internal/store"
)

type regDriver struct {
	seq     atomic.Int32
	started chan *regSession
}

type regSession struct {
	send       chan string
	emit       func(agent.Event)
	permission agent.Permission
	closed     atomic.Bool
}

func (d *regDriver) Start(ctx context.Context, o agent.StartOptions) (agent.Session, error) {
	return d.Resume(ctx, fmt.Sprintf("reg-%d", d.seq.Add(1)), o)
}

func (d *regDriver) Resume(_ context.Context, id string, o agent.StartOptions) (agent.Session, error) {
	s := &regSession{send: make(chan string, 16), emit: o.OnEvent, permission: o.Permission}
	o.OnEvent(agent.SessionStarted{ProviderID: id})
	d.started <- s
	return s, nil
}

func (s *regSession) Send(_ context.Context, msg string) error { s.send <- msg; return nil }
func (s *regSession) Close() error                             { s.closed.Store(true); return nil }
func (s *regSession) SetModel(_ context.Context, _, effort string) error {
	if effort == "max" {
		return agent.ErrNeedsRestart
	}
	return nil
}
func (s *regSession) Respond(string, agent.Decision) error { return nil }
func (s *regSession) Interrupt(context.Context) error {
	s.emit(agent.TurnEnded{Status: agent.StatusInterrupted})
	return nil
}

func (s *regSession) finish(answer string) {
	s.emit(agent.ItemCompleted{Item: agent.Item{ID: answer, Text: answer, Kind: agent.ItemAgent}})
	s.emit(agent.TurnEnded{Status: agent.StatusDone})
}

type regHarness struct {
	m    *session.Manager
	o    *Orchestrator
	d    *regDriver
	tm   *timers
	root string
}

func openRegHarness(t *testing.T, dir, parent string) *regHarness {
	t.Helper()
	st, err := store.OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	d := &regDriver{started: make(chan *regSession, 16)}
	var orch atomic.Pointer[Orchestrator]
	m := session.NewManager(session.Options{
		BackgroundGrace: 150 * time.Millisecond,
		Store:           st,
		Drivers:         map[agent.Provider]agent.Driver{agent.Codex: d, agent.Claude: d},
		OnTurnEnded:     func(s agent.Snapshot) { orch.Load().TurnEnded(s) },
		OnSend:          func(id string) { orch.Load().UserSent(id) },
		OnInterrupt:     func(id string) { orch.Load().Interrupted(id) },
		OnArchive:       func(ids []string) { orch.Load().Forget(ids) },
		OnUnarchive:     func(snaps []agent.Snapshot) { orch.Load().Adopted(snaps) },
	})
	tm := &timers{}
	o := New(Options{Sessions: m, After: tm.after})
	orch.Store(o)
	t.Cleanup(m.Close)
	if parent == "" {
		parent, err = m.NewSession(agent.Codex, dir, "")
		if err != nil {
			t.Fatal(err)
		}
	}
	return &regHarness{m: m, o: o, d: d, tm: tm, root: parent}
}

func waitCond(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for condition")
		}
		time.Sleep(time.Millisecond)
	}
}

func (h *regHarness) snap(id string) agent.Snapshot {
	for _, s := range h.m.Sessions() {
		if s.ID == id {
			return s
		}
	}
	return agent.Snapshot{}
}

func (h *regHarness) waitStatus(t *testing.T, id string, st agent.Status) {
	t.Helper()
	waitCond(t, func() bool { s := h.snap(id); return s.ID == id && s.Status == st })
}

func (h *regHarness) waitStart(t *testing.T, want string) *regSession {
	t.Helper()
	var s *regSession
	select {
	case s = <-h.d.started:
	case <-time.After(2 * time.Second):
		t.Fatal("driver did not start")
	}
	waitMsg(t, s, want)
	return s
}

func waitMsg(t *testing.T, s *regSession, want string) {
	t.Helper()
	select {
	case msg := <-s.send:
		if !strings.Contains(msg, want) {
			t.Fatalf("driver received %q, want substring %q", msg, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("driver received no message")
	}
}

func (h *regHarness) createChild(t *testing.T, parent string) (string, *regSession) {
	t.Helper()
	r, err := h.o.CreateAgent(parent, CreateRequest{Agent: "claude", Prompt: "delegated task"})
	if err != nil {
		t.Fatal(err)
	}
	return r.ID, h.waitStart(t, "delegated task")
}

func (h *regHarness) results(id string) []string {
	var out []string
	for _, it := range h.snap(id).Items {
		if it.Code == agent.NoteChildResult {
			out = append(out, it.Text)
		}
	}
	return out
}

func (h *regHarness) archiveAndWait(t *testing.T, id string) {
	t.Helper()
	if err := h.m.Archive(id); err != nil {
		t.Fatal(err)
	}
	waitCond(t, func() bool {
		for _, s := range h.m.Archived() {
			if s.ID == id {
				return true
			}
		}
		return false
	})
}

func TestRestoredChildClampedToCurrentParentPermission(t *testing.T) {
	h := openRegHarness(t, t.TempDir(), "")
	if err := h.m.SetPermission(h.root, agent.PermissionAuto); err != nil {
		t.Fatal(err)
	}
	waitCond(t, func() bool { return h.snap(h.root).Permission == agent.PermissionAuto })
	kid, c := h.createChild(t, h.root)
	if c.permission != agent.PermissionAuto {
		t.Fatalf("initial child permission = %v", c.permission)
	}
	c.finish("done")
	h.waitStatus(t, kid, agent.StatusDone)
	h.tm.fire()
	h.waitStart(t, "done")
	waitCond(t, func() bool { return !h.snap(kid).Reporting })

	h.archiveAndWait(t, kid)
	if err := h.m.SetPermission(h.root, agent.PermissionAsk); err != nil {
		t.Fatal(err)
	}
	waitCond(t, func() bool { return h.snap(h.root).Permission == agent.PermissionAsk })

	if _, err := h.m.Unarchive(kid); err != nil {
		t.Fatal(err)
	}
	if got := h.snap(kid).Permission; got != agent.PermissionAsk {
		t.Fatalf("restored child snapshot permission = %v, want ask", got)
	}
	if err := h.o.SendPrompt(h.root, kid, "follow-up"); err != nil {
		t.Fatal(err)
	}
	resumed := h.waitStart(t, "follow-up")
	if resumed.permission != agent.PermissionAsk {
		t.Fatalf("resumed child driver permission = %v, want ask", resumed.permission)
	}
}

func TestArchiveBlockedWhileChildReportUndelivered(t *testing.T) {
	h := openRegHarness(t, t.TempDir(), "")
	kid, c := h.createChild(t, h.root)
	c.finish("important answer")
	h.waitStatus(t, kid, agent.StatusDone)
	if !h.snap(kid).Reporting {
		t.Fatal("child should still owe a report")
	}
	if err := h.m.Archive(kid); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("Archive(kid) during pending report = %v, want ErrBusy", err)
	}
	h.tm.fire()
	h.waitStart(t, "important answer")
	waitCond(t, func() bool { return !h.snap(kid).Reporting && len(h.results(h.root)) == 1 })
	h.archiveAndWait(t, kid)
}

func TestQueuedReportSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	h := openRegHarness(t, dir, "")
	parent, err := h.m.NewSession(agent.Claude, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	h.root = parent
	if err := h.m.Send(parent, "long parent task"); err != nil {
		t.Fatal(err)
	}
	h.waitStart(t, "long parent task")
	h.waitStatus(t, parent, agent.StatusWorking)

	kid, c := h.createChild(t, parent)
	if err := h.m.SetModel(parent, "", "max"); err != nil {
		t.Fatal(err)
	}
	waitCond(t, func() bool { return h.snap(parent).Effort == "max" })
	time.Sleep(20 * time.Millisecond)

	c.finish("valuable durable result")
	h.waitStatus(t, kid, agent.StatusDone)
	h.tm.fire()

	waitCond(t, func() bool { return len(h.snap(parent).Queued) == 1 })
	if !h.snap(kid).Reporting {
		t.Fatal("child debt cleared before parent durably persisted queued report")
	}
	h.m.Close()

	reopened := openRegHarness(t, dir, parent)
	reopened.tm.fire()
	waitCond(t, func() bool { return len(reopened.results(parent)) == 1 && !reopened.snap(kid).Reporting })
	if got := reopened.results(parent); got[0] != "valuable durable result" {
		t.Fatalf("results after restart = %v", got)
	}
}

func TestRestoredStoppedChildRemainsHeldAfterRestart(t *testing.T) {
	dir := t.TempDir()
	h := openRegHarness(t, dir, "")
	kid, _ := h.createChild(t, h.root)
	h.waitStatus(t, kid, agent.StatusWorking)
	if err := h.m.Interrupt(kid); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(t, kid, agent.StatusInterrupted)
	if err := h.o.SendPrompt(h.root, kid, "blocked before archive"); !errors.Is(err, ErrHeld) {
		t.Fatalf("before archive = %v, want ErrHeld", err)
	}
	// Let the interrupted child's report settle and finish parent's turn so the
	// parent is idle (not muted) after restart while the child remains stopped.
	h.tm.fire()
	parentSess := h.waitStart(t, "")
	waitCond(t, func() bool { return !h.snap(kid).Reporting })
	parentSess.finish("acknowledged")
	h.waitStatus(t, h.root, agent.StatusDone)
	h.archiveAndWait(t, kid)
	h.m.Close()

	reopened := openRegHarness(t, dir, h.root)
	if _, err := reopened.m.Unarchive(kid); err != nil {
		t.Fatal(err)
	}
	reopened.waitStatus(t, kid, agent.StatusInterrupted)
	if err := reopened.o.SendPrompt(reopened.root, kid, "blocked after restore"); !errors.Is(err, ErrHeld) {
		t.Fatalf("after restart+restore = %v, want ErrHeld", err)
	}
	select {
	case <-reopened.d.started:
		t.Fatal("driver unexpectedly started for held child")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestCancelSuppressesBufferedReportBeforeFlush(t *testing.T) {
	h := openRegHarness(t, t.TempDir(), "")
	kid, c := h.createChild(t, h.root)
	c.finish("cancelled before delivery")
	h.waitStatus(t, kid, agent.StatusDone)
	h.tm.step() // move report from settling to pending[parent]

	if _, err := h.o.CancelAgent(h.root, kid); err != nil {
		t.Fatal(err)
	}
	waitCond(t, func() bool { return !h.snap(kid).Reporting })
	h.tm.fire()
	select {
	case <-h.d.started:
		t.Fatal("parent was woken by a cancelled child's buffered report")
	case <-time.After(80 * time.Millisecond):
	}
	if got := h.results(h.root); len(got) != 0 {
		t.Fatalf("parent received cancelled results: %v", got)
	}
}

func TestDirectUserFollowUpPreservesDelegatedAnswer(t *testing.T) {
	h := openRegHarness(t, t.TempDir(), "")
	kid, c := h.createChild(t, h.root)
	c.finish("the delegated answer")
	h.waitStatus(t, kid, agent.StatusDone)

	if err := h.m.Send(kid, "unrelated direct question"); err != nil {
		t.Fatal(err)
	}
	waitMsg(t, c, "unrelated direct question")
	h.waitStatus(t, kid, agent.StatusWorking)
	c.finish("answer to the private follow-up")
	waitCond(t, func() bool { return h.snap(kid).Status == agent.StatusDone && turnResult(h.snap(kid)) == "answer to the private follow-up" })

	h.tm.fire()
	h.waitStart(t, "the delegated answer")
	waitCond(t, func() bool { return !h.snap(kid).Reporting && len(h.results(h.root)) == 1 })
	if got := h.results(h.root); len(got) != 1 || got[0] != "the delegated answer" {
		t.Fatalf("parent received %v, want [the delegated answer]", got)
	}
}

func TestModelRestartDuringBackgroundGraceDoesNotOrphanReport(t *testing.T) {
	h := openRegHarness(t, t.TempDir(), "")
	kid, c := h.createChild(t, h.root)
	c.emit(agent.TurnStarted{})
	c.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "job", Status: "running"}}})
	c.finish("ready after background job")
	waitCond(t, func() bool { s := h.snap(kid); return s.Status == agent.StatusDone && s.BackgroundRunning() == 1 })

	c.emit(agent.BackgroundTasks{Tasks: []agent.BackgroundTask{{ID: "job", Status: "completed"}}})
	waitCond(t, func() bool { return h.snap(kid).ReportDue })

	if err := h.m.SetModel(kid, "", "max"); err != nil {
		t.Fatal(err)
	}
	// After grace expires, report is delivered to parent and stale subprocess closes.
	waitCond(t, func() bool { return !h.snap(kid).ReportDue && c.closed.Load() })
	h.tm.fire()
	h.waitStart(t, "ready after background job")
	waitCond(t, func() bool { return !h.snap(kid).Reporting && len(h.results(h.root)) == 1 })
}

func TestDiskWriteFailureDoesNotClearChildDebt(t *testing.T) {
	dir := t.TempDir()
	h := openRegHarness(t, dir, "")
	badLog := filepath.Join(dir, "sessions", h.root+".jsonl")
	if err := os.Mkdir(badLog, 0o700); err != nil {
		t.Fatal(err)
	}
	kid, c := h.createChild(t, h.root)
	c.finish("durable result")
	h.waitStatus(t, kid, agent.StatusDone)
	h.tm.fire()
	h.waitStart(t, "durable result")
	waitCond(t, func() bool { return len(h.results(h.root)) == 1 })
	h.m.Close()
	if err := os.Remove(badLog); err != nil {
		t.Fatal(err)
	}
	re := openRegHarness(t, dir, h.root)
	if !re.snap(kid).Reporting {
		t.Fatal("child debt was cleared despite parent transcript write failure")
	}
	re.tm.fire()
	waitCond(t, func() bool { return len(re.results(h.root)) == 1 && !re.snap(kid).Reporting })
}

func TestAgentCancelledChildAssignableAfterArchiveAndBudgetPreserved(t *testing.T) {
	h := openRegHarness(t, t.TempDir(), "")
	kid, _ := h.createChild(t, h.root)
	if _, err := h.o.CancelAgent(h.root, kid); err != nil {
		t.Fatal(err)
	}
	waitCond(t, func() bool { return h.snap(kid).Status == agent.StatusInterrupted && !h.snap(kid).Reporting })
	h.archiveAndWait(t, kid)
	if _, err := h.m.Unarchive(kid); err != nil {
		t.Fatal(err)
	}
	if err := h.o.SendPrompt(h.root, kid, "reassign after cancel"); err != nil {
		t.Fatalf("agent-cancelled child should remain assignable after archive: %v", err)
	}
	h.waitStart(t, "reassign after cancel")
}

func TestCancelledEmptyBatchesDoNotConsumeDeliveryBudget(t *testing.T) {
	o, f, tm := newOrch(t)
	cid, err := createID(o, "root", CreateRequest{Agent: "claude", Prompt: "initial"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range MaxDeliveries {
		if i > 0 {
			if err := o.SendPrompt("root", cid, "next"); err != nil {
				t.Fatal(err)
			}
		}
		f.finish(o, cid, "cancelled", agent.StatusDone)
		tm.step()
		if _, err := o.CancelAgent("root", cid); err != nil {
			t.Fatal(err)
		}
		tm.fire()
	}
	if err := o.SendPrompt("root", cid, "real task"); err != nil {
		t.Fatal(err)
	}
	f.finish(o, cid, "deliver this", agent.StatusDone)
	tm.fire()
	for _, d := range f.deliveries() {
		if d.id == "root" && strings.Contains(d.text, "deliver this") {
			return
		}
	}
	t.Fatal("cancelled empty batches exhausted delivery budget")
}

func TestStartupClampsChildPermissionWhenParentWasDowngraded(t *testing.T) {
	dir := t.TempDir()
	st, err := store.OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutAll([]store.SessionMeta{
		{ID: "p", Provider: agent.Claude, Cwd: dir, Status: agent.StatusDone, Permission: agent.PermissionAsk},
		{ID: "k", ParentID: "p", Provider: agent.Claude, Cwd: dir, Status: agent.StatusDone, Permission: agent.PermissionAuto},
	}); err != nil {
		t.Fatal(err)
	}
	h := openRegHarness(t, dir, "p")
	if got := h.snap("k").Permission; got != agent.PermissionAsk {
		t.Fatalf("startup child permission = %v, want ask", got)
	}
}

package session

import (
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// child makes a session of parent's, as an agent's create_agent does.
func (h *harness) child(parent string) string {
	h.t.Helper()
	id, err := h.m.Create(Spec{Provider: agent.Codex, Cwd: "/repo", ParentID: parent, Reporting: true,
		Worktree: "/wt/x", Branch: "agent-desk/x", Base: "abc1234", Repo: "/repo"})
	if err != nil {
		h.t.Fatal(err)
	}
	return id
}

func listed(m *Manager, id string) bool {
	for _, s := range m.Sessions() {
		if s.ID == id {
			return true
		}
	}
	return false
}

// archivedIDs waits until the archived sessions are exactly ids.
func (h *harness) archivedIDs(ids ...string) []agent.Snapshot {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := h.m.Archived()
		if len(got) == len(ids) {
			seen := map[string]bool{}
			for _, s := range got {
				seen[s.ID] = true
			}
			all := true
			for _, id := range ids {
				all = all && seen[id]
			}
			if all {
				return got
			}
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("archived = %+v, want %v", got, ids)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestArchivingPutsAwayTheWholeTree(t *testing.T) {
	h := newHarness(t)
	root := h.newSession()
	agentSide := h.sendAndStart(root, "hello")
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(root, status(agent.StatusDone))
	kid := h.child(root)
	other := h.newSession()

	if err := h.m.Archive(root); err != nil {
		t.Fatal(err)
	}
	if listed(h.m, root) || listed(h.m, kid) || !listed(h.m, other) {
		t.Fatal("the archived tree is still listed, or another session went")
	}
	got := h.archivedIDs(root, kid)
	for _, s := range got {
		if s.ID == kid && (s.Reporting || s.Repo != "/repo" || s.Worktree != "/wt/x") {
			t.Fatalf("archived child = %+v", s)
		}
	}
	if _, _, closed := agentSide.state(); !closed {
		t.Fatal("the archived session's agent still runs")
	}
	if err := h.m.Send(root, "more"); !errors.Is(err, agent.ErrUnknownSession) {
		t.Fatalf("sending to an archived session = %v", err)
	}
	if err := h.m.Archive("nobody"); !errors.Is(err, agent.ErrUnknownSession) {
		t.Fatalf("archiving nothing = %v", err)
	}
}

func TestAnIdleChildCanBeArchivedAndRestoredAlone(t *testing.T) {
	h := newHarness(t)
	root := h.newSession()
	kid := h.child(root)
	if err := h.m.Archive(kid); err != nil {
		t.Fatalf("archiving an idle child alone = %v", err)
	}
	if !listed(h.m, root) || listed(h.m, kid) {
		t.Fatalf("listed root=%v kid=%v", listed(h.m, root), listed(h.m, kid))
	}
	h.archivedIDs(kid)
	back, err := h.m.Unarchive(kid)
	if err != nil || len(back) != 1 || back[0].ID != kid {
		t.Fatalf("Unarchive(kid) = %+v, %v", back, err)
	}
	if !listed(h.m, kid) || len(h.m.Archived()) != 0 {
		t.Fatalf("kid did not return: listed=%v archived=%+v", listed(h.m, kid), h.m.Archived())
	}
	if err := h.m.Archive(kid); err != nil {
		t.Fatal(err)
	}
	h.archivedIDs(kid)
	if err := h.m.DeleteArchived(kid); err != nil {
		t.Fatalf("DeleteArchived(kid) = %v", err)
	}
	if len(h.m.Archived()) != 0 || !listed(h.m, root) {
		t.Fatalf("after DeleteArchived(kid): archived=%+v rootListed=%v", h.m.Archived(), listed(h.m, root))
	}
}

func TestATreeAtWorkIsNotArchived(t *testing.T) {
	h := newHarness(t)
	root := h.newSession()
	kid := h.child(root)
	h.sendAndStart(kid, "work")
	h.session(kid, status(agent.StatusWorking))
	if err := h.m.Archive(root); !errors.Is(err, ErrBusy) {
		t.Fatalf("archiving a tree at work = %v", err)
	}
	if !listed(h.m, root) || !listed(h.m, kid) {
		t.Fatal("a refused archive put sessions away")
	}
}

func TestArchivedSessionsComeBackAsTheyWere(t *testing.T) {
	h := newHarness(t)
	root := h.newSession()
	agentSide := h.sendAndStart(root, "hello")
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(root, status(agent.StatusDone))
	kid := h.child(root)
	if err := h.m.Archive(root); err != nil {
		t.Fatal(err)
	}
	h.archivedIDs(root, kid)

	// A restart keeps them archived.
	h.m.Close()
	h.open()
	if listed(h.m, root) || len(h.m.Archived()) != 2 {
		t.Fatalf("after a restart: listed %v, archived %+v", listed(h.m, root), h.m.Archived())
	}
	for _, s := range h.m.Archived() {
		if s.ID == kid && (s.Repo != "/repo" || s.Branch != "agent-desk/x" || s.Reporting) {
			t.Fatalf("the child as kept on disk = %+v", s)
		}
	}
	if _, err := h.m.Unarchive(kid); !errors.Is(err, ErrNotArchived) {
		t.Fatalf("bringing back an agent's session alone = %v", err)
	}
	back, err := h.m.Unarchive(root)
	if err != nil || len(back) != 2 {
		t.Fatalf("Unarchive = %+v, %v", back, err)
	}
	s := h.session(root, status(agent.StatusDone))
	if len(s.Items) == 0 || s.Items[0].Text != "hello" {
		t.Fatalf("the transcript did not come back: %+v", s.Items)
	}
	if !listed(h.m, kid) || len(h.m.Archived()) != 0 {
		t.Fatal("the child did not come back with it")
	}
	if _, err := h.m.Unarchive(root); !errors.Is(err, ErrNotArchived) {
		t.Fatalf("bringing back twice = %v", err)
	}
	h.sendAndStart(root, "again") // it runs again
}

func TestArchivingRightBeforeQuittingStillSticks(t *testing.T) {
	h := newHarness(t)
	root := h.newSession()
	if err := h.m.Archive(root); err != nil {
		t.Fatal(err)
	}
	h.m.Close()
	h.open()
	if listed(h.m, root) || len(h.m.Archived()) != 1 {
		t.Fatal("an archive cut short by quitting was lost")
	}
}

func TestUnarchiveWaitsForTheSessionToStop(t *testing.T) {
	h := newHarness(t)
	root := h.newSession()
	agentSide := h.sendAndStart(root, "hello")
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(root, status(agent.StatusDone))
	gate := make(chan struct{})
	agentSide.mu.Lock()
	agentSide.closeGate = gate
	agentSide.mu.Unlock()
	if err := h.m.Archive(root); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := h.m.Unarchive(root)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("Unarchive did not wait for the session to stop: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(gate) // the agent stops; the session is written down as archived
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !listed(h.m, root) || len(h.m.Archived()) != 0 {
		t.Fatalf("listed %v, archived %+v", listed(h.m, root), h.m.Archived())
	}
	h.m.Close()
	h.open()
	if !listed(h.m, root) {
		t.Fatal("the late write of the stopping session put it away again")
	}
}

func TestQueuedWorkKeepsATreeFromBeingArchived(t *testing.T) {
	h := newHarness(t)
	root := h.newSession()
	h.m.mu.Lock()
	a := h.m.actors[root]
	h.m.mu.Unlock()
	// A message waits, not yet taken: the session shows idle.
	a.inbox.mu.Lock()
	a.inbox.msgs = append(a.inbox.msgs, cmdSend{text: "go"})
	a.inbox.mu.Unlock()
	if err := h.m.Archive(root); !errors.Is(err, ErrBusy) {
		t.Fatalf("Archive with a message waiting = %v", err)
	}
	if startsWork(cmdDeliver{notes: []agent.Item{{Kind: agent.ItemNote}}}) || !startsWork(cmdDeliver{text: "result"}) || startsWork(cmdReported{}) {
		t.Fatal("startsWork misreads a message")
	}
}

func TestAnOrphanStandsForItself(t *testing.T) {
	h := newHarness(t)
	root := h.newSession()
	kid := h.child(root)
	var told [][]string
	h.m.opts.OnArchive = func(ids []string) { told = append(told, ids) }
	if err := h.m.Archive(root); err != nil {
		t.Fatal(err)
	}
	h.archivedIDs(root, kid)
	if len(told) != 1 || len(told[0]) != 2 {
		t.Fatalf("OnArchive heard %v", told)
	}
	// Bring the root back alone, as if its child's write had failed: the
	// child, archived under a live parent, comes back on its own.
	meta := h.store.List()
	for _, m := range meta {
		if m.ID == root {
			m.Archived = false
			h.store.Put(m)
		}
	}
	h.m.Close()
	h.open()
	if !listed(h.m, root) || listed(h.m, kid) {
		t.Fatal("setup: only the root is live")
	}
	if _, err := h.m.Unarchive(kid); err != nil {
		t.Fatalf("an archived child under a live parent = %v", err)
	}
	if !listed(h.m, kid) {
		t.Fatal("the child did not come back")
	}
}

func TestASessionCanBeRenamed(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	if err := h.m.Rename(id, "  Parser work\nsecond line"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return s.Title == "Parser work" })
	if err := h.m.Rename(id, " \n "); !errors.Is(err, ErrBlankTitle) {
		t.Fatalf("blank = %v", err)
	}
	if err := h.m.Rename("nobody", "x"); !errors.Is(err, agent.ErrUnknownSession) {
		t.Fatalf("nobody = %v", err)
	}
	h.m.Close()
	h.open()
	h.session(id, func(s agent.Snapshot) bool { return s.Title == "Parser work" })
}

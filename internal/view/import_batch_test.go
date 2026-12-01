package view

import (
	"errors"
	"testing"

	"agent-desk/internal/agent"
)

// flakyImportCore fails to import the sessions named in fail.
type flakyImportCore struct {
	*fakeCore
	fail map[string]bool
}

func (f *flakyImportCore) ImportSession(ext agent.ExternalSession) (string, error) {
	if f.fail[ext.ProviderID] {
		return "", errors.New("unreadable history")
	}
	return f.fakeCore.ImportSession(ext)
}

func threeExternal() []agent.ExternalSession {
	return []agent.ExternalSession{
		{Provider: agent.Claude, ProviderID: "a", Title: "A"},
		{Provider: agent.Claude, ProviderID: "b", Title: "B"},
		{Provider: agent.Codex, ProviderID: "c", Title: "C"},
	}
}

// After "Import all" with nothing ticked, what failed is ticked to try
// again: "Import selected" has something to take.
func TestAFailedBatchImportTicksWhatFailed(t *testing.T) {
	core := &flakyImportCore{fakeCore: newFakeCore(), fail: map[string]bool{"b": true}}
	m := NewModel(core)
	m.importDlg.items = threeExternal()
	m.importBatch(m.importDlg.items)
	if m.importDlg.batch.running {
		t.Fatal("the run did not end")
	}
	picked := m.pickedItems()
	if len(m.importDlg.items) != 1 || len(picked) != 1 || picked[0].ProviderID != "b" {
		t.Fatalf("items %+v, picked %+v", m.importDlg.items, picked)
	}
}

// A run that goes on while the window is closed and opened again reports
// to the window open now, not to the closed one.
func TestABatchImportReportsToTheWindowOpenNow(t *testing.T) {
	core := &flakyImportCore{fakeCore: newFakeCore()}
	m := NewModel(core)
	var jobs []func()
	m.background = func(f func()) { jobs = append(jobs, f) }
	closed := false
	first := m.Follow(func(f func()) {
		if !closed {
			f()
		}
	})
	m.importDlg.items = threeExternal()
	m.importBatch(m.importDlg.items)
	if len(jobs) != 1 || !m.importDlg.batch.running {
		t.Fatal("the run did not start off the main thread")
	}
	// The window closes; a new one opens.
	closed = true
	first()
	drawn := 0
	second := m.Follow(func(f func()) { drawn++; f() })
	defer second()
	jobs[0]()
	if m.importDlg.batch.running || len(m.importDlg.items) != 0 || len(core.imported) != 3 {
		t.Fatalf("running %v, items %d, imported %d", m.importDlg.batch.running, len(m.importDlg.items), len(core.imported))
	}
	if drawn == 0 {
		t.Fatal("the window open now was not drawn")
	}
}

package view

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

// importRig is a model over CLI sessions in two projects, one of them a
// saved environment.
type importRig struct {
	core *fakeCore
	m    *Model
	tt   *ui.Tester
	env  string // the Billing environment's folder
}

func newImportRig(t *testing.T) *importRig {
	t.Helper()
	dir := t.TempDir()
	envs, err := config.OpenEnvironments(filepath.Join(dir, "environments.json"))
	if err != nil {
		t.Fatal(err)
	}
	billing := filepath.Join(dir, "billing")
	if _, err := envs.Save(config.Environment{Name: "Billing", Path: billing}); err != nil {
		t.Fatal(err)
	}
	store, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	core := newFakeCore()
	core.external = []agent.ExternalSession{
		{Provider: agent.Claude, ProviderID: "c-1", Title: "Fix invoice rounding", Cwd: billing, UpdatedAt: now},
		{Provider: agent.Codex, ProviderID: "x-1", Title: "Speed up the cache", Cwd: "/src/other", UpdatedAt: now.Add(-time.Hour)},
		{Provider: agent.Codex, ProviderID: "x-2", Title: "Add the refund API", Cwd: filepath.Join(billing, "api"), UpdatedAt: now.Add(-2 * time.Hour)},
	}
	m := NewModel(core)
	m.UseSettings(Settings{Store: store, Environments: envs, Locale: func() string { return "en" }})
	tt := ui.NewTester(m.Root, 1280, 1000)
	m.openImportDialog()
	tt.Frame()
	return &importRig{core: core, m: m, tt: tt, env: billing}
}

func importedIDs(core *fakeCore) []string {
	core.mu.Lock()
	defer core.mu.Unlock()
	var out []string
	for _, ext := range core.imported {
		out = append(out, ext.ProviderID)
	}
	return out
}

// TestImportGroupsSessionsByEnvironment puts each CLI session under the
// environment whose folder holds it, or else under its own folder, the
// project with the newest session first; a group folds away.
func TestImportGroupsSessionsByEnvironment(t *testing.T) {
	r := newImportRig(t)
	groups := r.m.importGroups(r.core.external)
	if len(groups) != 2 || groups[0].name != "Billing" || groups[0].path != r.env || groups[1].name != "other" {
		t.Fatalf("groups = %+v", groups)
	}
	if ids := []string{groups[0].items[0].ProviderID, groups[0].items[1].ProviderID}; !slices.Equal(ids, []string{"c-1", "x-2"}) {
		t.Fatalf("Billing holds %v", ids)
	}
	if !r.tt.HasText("Billing") || !r.tt.HasText("Add the refund API") {
		t.Fatalf("tree not shown; texts = %q", r.tt.Texts())
	}
	if err := r.tt.Click("Billing (" + r.env + ")"); err != nil {
		t.Fatal(err)
	}
	r.tt.Frame()
	if r.tt.HasText("Add the refund API") || !r.tt.HasText("Speed up the cache") {
		t.Fatalf("folding Billing should hide only its sessions; texts = %q", r.tt.Texts())
	}
}

// TestImportSelectedImportsTheTickedAndStaysOpen imports just the ticked
// sessions, keeps the dialog open for more, and drops them from the list.
func TestImportSelectedImportsTheTickedAndStaysOpen(t *testing.T) {
	r := newImportRig(t)
	for _, title := range []string{"Fix invoice rounding", "Speed up the cache"} {
		if err := r.tt.Click(locales.ImportPick(title)); err != nil {
			t.Fatalf("tick %s: %v", title, err)
		}
		r.tt.Frame()
	}
	if err := r.tt.Click(locales.ImportPicked()); err != nil {
		t.Fatal(err)
	}
	r.tt.Frame()
	if got := importedIDs(r.core); !slices.Equal(got, []string{"c-1", "x-1"}) {
		t.Fatalf("imported %v", got)
	}
	if !r.m.importDlg.open || len(r.m.importDlg.items) != 1 || len(r.m.importDlg.picked) != 0 {
		t.Fatalf("open=%v items=%+v picked=%v", r.m.importDlg.open, r.m.importDlg.items, r.m.importDlg.picked)
	}
	if !r.tt.HasText(locales.ImportBatchDone("2")) {
		t.Fatalf("no summary; texts = %q", r.tt.Texts())
	}
}

// TestImportAllTakesWhatTheSearchShows imports every session the search
// leaves, and no other.
func TestImportAllTakesWhatTheSearchShows(t *testing.T) {
	r := newImportRig(t)
	r.m.importDlg.query = "cache"
	r.tt.Frame()
	if err := r.tt.Click(locales.ImportAll("1")); err != nil {
		t.Fatalf("import all: %v; texts = %q", err, r.tt.Texts())
	}
	r.tt.Frame()
	if got := importedIDs(r.core); !slices.Equal(got, []string{"x-1"}) {
		t.Fatalf("imported %v", got)
	}
}

// TestAGroupBoxTicksItsSessions ticks or clears a whole project at once,
// and shows a group only partly ticked as mixed.
func TestAGroupBoxTicksItsSessions(t *testing.T) {
	r := newImportRig(t)
	if err := r.tt.Click(locales.ImportPick("Billing")); err != nil {
		t.Fatal(err)
	}
	r.tt.Frame()
	billing := r.m.importGroups(r.core.external)[0].items
	if all, _ := r.m.pickedState(billing); !all || r.m.importDlg.picked["codex:x-1"] {
		t.Fatalf("picked = %v", r.m.importDlg.picked)
	}
	if err := r.tt.Click(locales.ImportPick("Add the refund API")); err != nil {
		t.Fatal(err)
	}
	r.tt.Frame()
	if all, some := r.m.pickedState(billing); all || !some {
		t.Fatalf("a partly ticked group: all=%v some=%v", all, some)
	}
}

// TestStoppingABatchImportsNothingMore stops before the next session.
func TestStoppingABatchImportsNothingMore(t *testing.T) {
	r := newImportRig(t)
	var pending []func()
	r.m.background = func(f func()) { pending = append(pending, f) }
	r.m.post = func(f func()) { f() }
	r.m.importBatch(r.core.external)
	r.tt.Frame()
	if !r.tt.HasText(locales.ImportProgress("0", "3")) {
		t.Fatalf("no progress; texts = %q", r.tt.Texts())
	}
	if err := r.tt.Click(locales.ImportStop()); err != nil {
		t.Fatal(err)
	}
	pending[0]()
	if got := importedIDs(r.core); len(got) != 0 || r.m.importDlg.batch.running {
		t.Fatalf("imported %v, running=%v", got, r.m.importDlg.batch.running)
	}
}

// TestFailedImportsStayTicked keeps what failed ticked, to try again, and
// says how many failed.
func TestFailedImportsStayTicked(t *testing.T) {
	r := newImportRig(t)
	r.core.failControls(errors.New("history unreadable"))
	r.m.setPicked(r.core.external[:2], true)
	r.m.importBatch(r.m.pickedItems())
	r.tt.Advance(time.Second)
	if len(r.m.importDlg.picked) != 2 || len(r.m.importDlg.items) != 3 {
		t.Fatalf("picked=%v items=%d", r.m.importDlg.picked, len(r.m.importDlg.items))
	}
	if !r.tt.HasText(locales.ImportBatchPartial("0", "2")) {
		t.Fatalf("no summary of the failures; texts = %q", r.tt.Texts())
	}
}

// TestABatchWaitsForTheListToLoad keeps a batch from starting on a list
// about to be replaced: the fresh list would bring back what it imported.
func TestABatchWaitsForTheListToLoad(t *testing.T) {
	r := newImportRig(t)
	r.m.importDlg.loading = true // the list is being read again
	r.tt.Frame()
	_ = r.tt.Click(locales.ImportAll("3"))
	r.m.importBatch(r.core.external)
	r.tt.Frame()
	if got := importedIDs(r.core); len(got) != 0 {
		t.Fatalf("imported %v while the list loaded", got)
	}
}

// TestARootEnvironmentHoldsEverySession groups by an environment saved at
// the file system's root too.
func TestARootEnvironmentHoldsEverySession(t *testing.T) {
	dir := t.TempDir()
	fsRoot := filepath.VolumeName(dir) + string(filepath.Separator)
	envs, err := config.OpenEnvironments(filepath.Join(dir, "environments.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := envs.Save(config.Environment{Name: "Everything", Path: fsRoot}); err != nil {
		t.Fatal(err)
	}
	store, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := NewModel(newFakeCore())
	m.UseSettings(Settings{Store: store, Environments: envs, Locale: func() string { return "en" }})
	if path, name := m.importProject(filepath.Join(fsRoot, "src", "x")); path != fsRoot || name != "Everything" {
		t.Fatalf("project = %q %q (want %q)", path, name, fsRoot)
	}
}

// TestTickedSessionsCanBeImportedWhileTheSearchShowsNone keeps the footer
// when the search hides everything: what is ticked stays importable.
func TestTickedSessionsCanBeImportedWhileTheSearchShowsNone(t *testing.T) {
	r := newImportRig(t)
	r.m.setPicked(r.core.external[:1], true)
	r.m.importDlg.query = "nothing matches this"
	r.tt.Frame()
	if err := r.tt.Click(locales.ImportPicked()); err != nil {
		t.Fatalf("import selected: %v; texts = %q", err, r.tt.Texts())
	}
	r.tt.Frame()
	if got := importedIDs(r.core); !slices.Equal(got, []string{"c-1"}) {
		t.Fatalf("imported %v", got)
	}
}

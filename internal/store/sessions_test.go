package store

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

var sessT0 = time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)

func meta(id string, at time.Time) SessionMeta {
	return SessionMeta{
		ID: id, Title: "fix " + id, Provider: agent.Codex, Model: "m", ProviderID: "th-" + id,
		Cwd: "/repo", ParentID: "p-" + id, ModelChoice: "sonnet", Effort: "high", Worktree: "/wt/" + id, Branch: "agent-desk/x", Base: "abc1234",
		Status: agent.StatusDone, CreatedAt: sessT0, UpdatedAt: at,
	}
}

func TestSessionIndexSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.List()) != 0 {
		t.Fatal("a new store has no sessions")
	}
	if err := s.Put(meta("a", sessT0)); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(meta("b", sessT0.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	updated := meta("a", sessT0.Add(2*time.Hour))
	updated.Status = agent.StatusWorking
	if err := s.Put(updated); err != nil {
		t.Fatal(err)
	}

	again, err := OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := again.List()
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("list = %+v", got)
	}
	if got[0].Status != agent.StatusWorking || got[0].ProviderID != "th-a" || got[0].ParentID != "p-a" || got[0].ModelChoice != "sonnet" || got[0].Effort != "high" || got[0].Worktree != "/wt/a" || got[0].Base != "abc1234" || !got[0].UpdatedAt.Equal(sessT0.Add(2*time.Hour)) {
		t.Fatalf("reloaded meta = %+v", got[0])
	}
	assertPrivate(t, filepath.Join(dir, "sessions.json"))
}

func TestPutRejectsUnsafeIDs(t *testing.T) {
	s, err := OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "../x", "a/b", strings.Repeat("x", 65), "a b"} {
		if err := s.Put(meta(id, sessT0)); err == nil {
			t.Errorf("Put(%q) should fail", id)
		}
		if _, err := s.OpenLog(id); err == nil {
			t.Errorf("OpenLog(%q) should fail", id)
		}
	}
}

func TestCorruptIndexIsSetAside(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sessions.json"), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.List()) != 0 {
		t.Fatal("a corrupt index starts empty")
	}
	kept, _ := filepath.Glob(filepath.Join(dir, "sessions.json.corrupt-*"))
	if len(kept) != 1 {
		t.Fatalf("the corrupt index should be kept aside, found %v", kept)
	}
}

func TestNewerIndexIsRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sessions.json"), []byte(`{"version":99,"sessions":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenSessions(dir); err == nil {
		t.Fatal("an index from a newer agent-desk must not be overwritten")
	}
}

func TestLogKeepsFinishedItems(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	log, err := s.OpenLog("a")
	if err != nil {
		t.Fatal(err)
	}
	items := []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "hello\nworld", Files: []string{"/tmp/a.png", "/tmp/b.go"}},
		{ID: "c1", Kind: agent.ItemTool, Title: "go test", Text: "FAIL", Failed: true},
		{ID: "n1", Kind: agent.ItemNote, Text: "child done"},
		{ID: "n2", Kind: agent.ItemNote, Code: agent.NoteDisconnected},
	}
	for _, it := range items {
		if err := log.Append(it); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	assertPrivate(t, filepath.Join(dir, "sessions", "a.jsonl"))

	// Reopening appends after what is there.
	log, err = s.OpenLog("a")
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(agent.Item{ID: "m1", Kind: agent.ItemAgent, Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	log.Close()
	got, skipped, err := s.Items("a")
	if err != nil || skipped != 0 {
		t.Fatalf("items: %v, skipped %d", err, skipped)
	}
	want := append(items, agent.Item{ID: "m1", Kind: agent.ItemAgent, Text: "hi"})
	if len(got) != len(want) {
		t.Fatalf("got %d items, want %d", len(got), len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("item %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestTornAndUnknownLinesAreSkipped(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sessions", "a.jsonl")
	content := `{"v":1,"item":{"id":"u1","kind":"user","text":"one"}}` + "\n" +
		`{"v":7,"item":{"id":"x","kind":"user"}}` + "\n" +
		`{"v":1,"item":{"id":"z","kind":"robot"}}` + "\n" +
		`{"v":1,"item":{"id":"u2","kind":"user","te`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	// A crash left a torn last line: appending starts on a new line.
	log, err := s.OpenLog("a")
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(agent.Item{ID: "u3", Kind: agent.ItemUser, Text: "three"}); err != nil {
		t.Fatal(err)
	}
	log.Close()
	got, skipped, err := s.Items("a")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "u1" || got[1].ID != "u3" || skipped != 3 {
		t.Fatalf("items = %+v, skipped %d", got, skipped)
	}
}

func TestItemsOfAnUnknownSessionAreEmpty(t *testing.T) {
	s, err := OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got, skipped, err := s.Items("nobody")
	if err != nil || len(got) != 0 || skipped != 0 {
		t.Fatalf("items = %v, %d, %v", got, skipped, err)
	}
	if _, _, err := s.Items("../x"); err == nil {
		t.Fatal("unsafe IDs are refused")
	}
}

func TestClosedLogRefusesWrites(t *testing.T) {
	s, err := OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log, err := s.OpenLog("a")
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if err := log.Append(agent.Item{ID: "x"}); err == nil {
		t.Fatal("append after close should fail")
	}
	if err := log.Sync(); err == nil {
		t.Fatal("sync after close should fail")
	}
	if err := log.Close(); err != nil {
		t.Fatal("closing twice is fine")
	}
}

func assertPrivate(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("%s mode = %v", path, info.Mode().Perm())
	}
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if dir.Mode().Perm() != 0o700 {
		t.Fatalf("%s mode = %v", filepath.Dir(path), dir.Mode().Perm())
	}
}

func TestStatusNamesRoundTrip(t *testing.T) {
	for s := range statusNames {
		if parseStatus(statusName(s)) != s {
			t.Errorf("status %d does not round-trip", s)
		}
	}
	if statusName(agent.Status(99)) != "idle" || parseStatus("bogus") != agent.StatusIdle {
		t.Fatal("unknown statuses read as idle")
	}
}

func TestBlankLinesAreIgnored(t *testing.T) {
	items, skipped, err := readItems(strings.NewReader("\n\n" + `{"v":1,"item":{"id":"a","kind":"note"}}` + "\n\n"))
	if err != nil || skipped != 0 || len(items) != 1 || items[0].Kind != agent.ItemNote {
		t.Fatalf("items = %+v, skipped %d, err %v", items, skipped, err)
	}
}

func TestSessionsStoredBeforePermissionsKeepAsking(t *testing.T) {
	dir := t.TempDir()
	index := `{"version":1,"sessions":[
		{"id":"old","title":"Old","provider":"codex","cwd":"/r","restricted":true,"status":"done"},
		{"id":"free","title":"Free","provider":"codex","cwd":"/r","status":"done"},
		{"id":"new","title":"New","provider":"claude","cwd":"/r","permission":"plan","status":"done"}]}`
	if err := os.WriteFile(filepath.Join(dir, "sessions.json"), []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]agent.Permission{}
	for _, m := range s.List() {
		got[m.ID] = m.Permission
	}
	if got["old"] != agent.PermissionAsk || got["free"] != "" || got["new"] != agent.PermissionPlan {
		t.Fatalf("permissions = %v", got)
	}
}

func TestStreamSpeedSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := meta("speed", sessT0)
	m.Usage = agent.Usage{
		Input:          2000,
		Cached:         500,
		Output:         300,
		Work:           5 * time.Second,
		StreamOutput:   240,
		StreamDuration: 2 * time.Second,
	}
	if err := s.Put(m); err != nil {
		t.Fatal(err)
	}
	log, err := s.OpenLog("speed")
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(agent.Item{
		ID: "a1", Kind: agent.ItemAgent, Text: "streamed reply",
		GenTokens: 120, GenDurationMs: 1250,
		Questions: []agent.Question{{
			ID:         "a1-q1",
			Text:       "Which option?",
			Options:    []agent.QuestionOption{{Label: "A"}, {Label: "B"}},
			AllowOther: true,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	again, err := OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	gotMeta := again.List()
	if len(gotMeta) != 1 {
		t.Fatalf("list = %+v", gotMeta)
	}
	if gotMeta[0].Usage.StreamOutput != 240 || gotMeta[0].Usage.StreamDuration != 2*time.Second {
		t.Fatalf("reloaded stream usage = %+v", gotMeta[0].Usage)
	}
	items, skipped, err := again.Items("speed")
	if err != nil || skipped != 0 || len(items) != 1 {
		t.Fatalf("items=%+v skipped=%d err=%v", items, skipped, err)
	}
	if items[0].GenTokens != 120 || items[0].GenDurationMs != 1250 {
		t.Fatalf("reloaded item speed = %+v", items[0])
	}
	if len(items[0].Questions) != 1 || items[0].Questions[0].Text != "Which option?" || len(items[0].Questions[0].Options) != 2 {
		t.Fatalf("reloaded item questions = %+v", items[0].Questions)
	}
}

func TestWorkflowFieldsSurviveReopen(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	wf := meta("wf1", sessT0.Add(time.Minute))
	wf.WorkflowRunID = "run-42"
	wf.WorkflowNodeID = "node-lint"
	plain := meta("plain1", sessT0)

	if err := s.Put(wf); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(plain); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"workflowRunId": "run-42"`) || !strings.Contains(string(raw), `"workflowNodeId": "node-lint"`) {
		t.Fatalf("sessions.json missing persisted workflow fields:\n%s", string(raw))
	}

	again, err := OpenSessions(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := again.List()
	if len(got) != 2 {
		t.Fatalf("list = %+v", got)
	}
	if got[0].ID != "wf1" || got[0].WorkflowRunID != "run-42" || got[0].WorkflowNodeID != "node-lint" {
		t.Fatalf("reloaded workflow session = %+v", got[0])
	}
	if got[1].ID != "plain1" || got[1].WorkflowRunID != "" || got[1].WorkflowNodeID != "" {
		t.Fatalf("reloaded plain session = %+v", got[1])
	}
}

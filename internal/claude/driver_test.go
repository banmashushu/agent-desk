package claude

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/proc"
)

// fakeSpawn hands the driver a replayer instead of a process.
type fakeSpawn struct {
	specs   []proc.Spec
	stops   int
	fixture string
	t       *testing.T
	err     error
}

func (f *fakeSpawn) spawn(spec proc.Spec) (process, error) {
	f.specs = append(f.specs, spec)
	if f.err != nil {
		return process{}, f.err
	}
	rwc, _ := newReplay(f.t, f.fixture)
	return process{stdio: rwc, stop: func() { f.stops++ }, stderr: func() string { return "Not logged in · Please run /login" }}, nil
}

func testDriver(t *testing.T, fixture string) (*Driver, *fakeSpawn) {
	f := &fakeSpawn{t: t, fixture: fixture}
	d := &Driver{Path: "/bin/claude", Env: []string{"PATH=/bin"}, spawn: f.spawn}
	return d, f
}

var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestStartRunsClaudeCodeHeadlessWithManualApprovals(t *testing.T) {
	d, f := testDriver(t, "initialize.jsonl")
	rec := newRecorder()
	sess, err := d.Start(ctxT(t), agent.StartOptions{Cwd: "/repo", Model: "claude-opus-5-5[1m]", OnEvent: rec.on})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	spec := f.specs[0]
	if spec.Path != "/bin/claude" || spec.Dir != "/repo" || !slices.Equal(spec.Env, []string{"PATH=/bin"}) {
		t.Fatalf("spec = %+v", spec)
	}
	for _, want := range []string{"-p", "--input-format", "stream-json", "--output-format", "--verbose",
		"--include-partial-messages", "--permission-prompt-tool", "stdio", "--permission-mode", "manual", "--model"} {
		if !slices.Contains(spec.Args, want) {
			t.Errorf("args %v lack %s", spec.Args, want)
		}
	}
	if slices.Contains(spec.Args, "--bare") || slices.Contains(spec.Args, "--dangerously-skip-permissions") {
		t.Fatalf("args = %v", spec.Args)
	}
	i := slices.Index(spec.Args, "--session-id")
	if i < 0 || !uuidRE.MatchString(spec.Args[i+1]) {
		t.Fatalf("no session ID in %v", spec.Args)
	}
	started := rec.next(t, is[agent.SessionStarted]).(agent.SessionStarted)
	if started.ProviderID != spec.Args[i+1] {
		t.Fatalf("started = %+v", started)
	}
	if err := sess.Close(); err != nil || f.stops != 1 {
		t.Fatalf("close: %v, stops %d", err, f.stops)
	}
}

func TestResumeUsesTheSessionID(t *testing.T) {
	d, f := testDriver(t, "initialize.jsonl")
	id := "4db9dfea-e023-432c-b039-dcb5edaf8432"
	sess, err := d.Resume(ctxT(t), id, agent.StartOptions{Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	i := slices.Index(f.specs[0].Args, "--resume")
	if i < 0 || f.specs[0].Args[i+1] != id || slices.Contains(f.specs[0].Args, "--session-id") {
		t.Fatalf("args = %v", f.specs[0].Args)
	}
}

func TestArgumentsCannotBeInjected(t *testing.T) {
	d, f := testDriver(t, "initialize.jsonl")
	if _, err := d.Resume(ctxT(t), "--dangerously-skip-permissions", agent.StartOptions{}); err == nil {
		t.Fatal("a resume ID must be a session ID")
	}
	if _, err := d.Start(ctxT(t), agent.StartOptions{Model: "--bare"}); err == nil {
		t.Fatal("a model must not look like a flag")
	}
	if len(f.specs) != 0 {
		t.Fatalf("nothing should start: %+v", f.specs)
	}
}

func TestStartFailures(t *testing.T) {
	d, f := testDriver(t, "initialize.jsonl")
	f.err = errors.New("no such file")
	if _, err := d.Start(ctxT(t), agent.StartOptions{}); err == nil {
		t.Fatal("a process that does not start is an error")
	}
	// Claude Code exits before it answers initialize: the start fails with
	// its reason, and no event says it went away.
	d2, f2 := testDriver(t, "interrupt.jsonl")
	f2.fixture = "exits_early.jsonl"
	rec := newRecorder()
	_, err := d2.Start(ctxT(t), agent.StartOptions{OnEvent: rec.on})
	if err == nil || f2.stops != 1 || !strings.Contains(err.Error(), "Please run /login") {
		t.Fatalf("err = %v, stops = %d", err, f2.stops)
	}
	time.Sleep(50 * time.Millisecond)
	for _, e := range rec.all() {
		if is[agent.Disconnected](e) {
			t.Fatal("a failed start is an error, not an event")
		}
	}
}

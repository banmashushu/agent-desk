package claude

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
	onSpawn func(proc.Spec)
}

func (f *fakeSpawn) spawn(spec proc.Spec) (process, error) {
	f.specs = append(f.specs, spec)
	if f.onSpawn != nil {
		f.onSpawn(spec)
	}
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

func TestTheMCPServerComesThroughAPrivateFile(t *testing.T) {
	d, f := testDriver(t, "initialize.jsonl")
	mcp := &agent.MCPServer{Name: "agent_desk", URL: "http://127.0.0.1:5/mcp", Token: "secret-token"}
	var data []byte
	f.onSpawn = func(spec proc.Spec) {
		for _, a := range spec.Args {
			if strings.Contains(a, "secret-token") {
				t.Error("the token must not be on the command line")
			}
		}
		i := slices.Index(spec.Args, "--mcp-config")
		if i < 0 {
			t.Errorf("args = %v", spec.Args)
			return
		}
		path := spec.Args[i+1]
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("config file: %v %v", info, err)
		}
		if dir, err := os.Stat(filepath.Dir(path)); err != nil || dir.Mode().Perm() != 0o700 {
			t.Errorf("config dir: %v", err)
		}
		data, _ = os.ReadFile(path)
	}
	sess, err := d.Start(ctxT(t), agent.StartOptions{Cwd: "/repo", MCP: mcp})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	var cfg struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	srv := cfg.MCPServers["agent_desk"]
	if srv.Type != "http" || srv.URL != mcp.URL || srv.Headers["Authorization"] != "Bearer secret-token" {
		t.Fatalf("config = %s", data)
	}
}

func TestTheMCPConfigFileIsGoneOnceClaudeStarted(t *testing.T) {
	d, f := testDriver(t, "initialize.jsonl")
	mcp := &agent.MCPServer{Name: "agent_desk", URL: "http://127.0.0.1:5/mcp", Token: "secret-token"}
	var seen string
	f.onSpawn = func(spec proc.Spec) {
		seen = spec.Args[slices.Index(spec.Args, "--mcp-config")+1]
		if _, err := os.Stat(seen); err != nil {
			t.Errorf("the file must exist while Claude Code starts: %v", err)
		}
	}
	sess, err := d.Start(ctxT(t), agent.StartOptions{Cwd: "/repo", MCP: mcp})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, err := os.Stat(filepath.Dir(seen)); !os.IsNotExist(err) {
		t.Fatalf("other agents could read the token while the session runs: %v", err)
	}
}

func TestModelsComeFromInitialize(t *testing.T) {
	d, f := testDriver(t, "initialize.jsonl")
	models, err := d.Models(ctxT(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) < 4 || models[0].ID == "default" {
		t.Fatalf("models = %+v", models)
	}
	if models[0].ID != "opus" || models[0].Name != "Opus 5.5" {
		t.Fatalf("first model = %+v", models[0])
	}
	if f.stops != 1 {
		t.Fatalf("listing ends its process: stops = %d", f.stops)
	}
	if spec := f.specs[0]; spec.Dir == "" || !slices.Contains(spec.Args, "--strict-mcp-config") {
		t.Fatalf("the listing process runs apart, without the user's MCP servers: %+v", spec)
	}
	// The list is kept: no second process.
	if _, err := d.Models(ctxT(t)); err != nil || len(f.specs) != 1 {
		t.Fatalf("second listing started %d processes: %v", len(f.specs), err)
	}
}

func TestSetModelSwitchesTheRunningSession(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	errs := make(chan error, 1)
	go func() { errs <- s.SetModel(ctxT(t), "sonnet", "ignored") }()
	req := p.read()
	if req["request"].(map[string]any)["subtype"] != "set_model" || req["request"].(map[string]any)["model"] != "sonnet" {
		t.Fatalf("request = %v", req)
	}
	p.send(`{"type":"control_response","response":{"subtype":"success","request_id":"` + req["request_id"].(string) + `","response":{"model":"claude-sonnet-5-5"}}}`)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	if got := rec.next(t, is[agent.SessionStarted]).(agent.SessionStarted); got.Model != "claude-sonnet-5-5" {
		t.Fatalf("started = %+v", got)
	}
	go func() { errs <- s.SetModel(ctxT(t), "", "") }()
	if req := p.read(); req["request"].(map[string]any)["model"] != "default" {
		t.Fatalf("the default is asked for by name: %v", req)
	}
	if err := s.SetModel(ctxT(t), "--bare", ""); err == nil {
		t.Fatal("a model must not look like a flag")
	}
}

func TestChromeFlagFollowsDriverSetting(t *testing.T) {
	enabled := true
	d, f := testDriver(t, "initialize.jsonl")
	d.Chrome = func() bool { return enabled }

	sess, err := d.Start(ctxT(t), agent.StartOptions{Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	_ = sess.Close()
	if args := f.specs[0].Args; !slices.Contains(args, "--chrome") || slices.Contains(args, "--no-chrome") {
		t.Fatalf("enabled Start args = %v, want --chrome without --no-chrome", args)
	}

	// Resume and Fork also pass --chrome via open().
	id := "4db9dfea-e023-432c-b039-dcb5edaf8432"
	resumed, err := d.Resume(ctxT(t), id, agent.StartOptions{Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	_ = resumed.Close()
	if args := f.specs[1].Args; !slices.Contains(args, "--chrome") || slices.Contains(args, "--no-chrome") {
		t.Fatalf("enabled Resume args = %v, want --chrome without --no-chrome", args)
	}

	forked, err := d.Fork(ctxT(t), id, agent.StartOptions{Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	_ = forked.Close()
	if args := f.specs[2].Args; !slices.Contains(args, "--chrome") || slices.Contains(args, "--no-chrome") {
		t.Fatalf("enabled Fork args = %v, want --chrome without --no-chrome", args)
	}

	// Plan mode stays read-only and never passes --chrome.
	sessPlan, err := d.Start(ctxT(t), agent.StartOptions{Cwd: "/repo", Permission: agent.PermissionPlan})
	if err != nil {
		t.Fatal(err)
	}
	_ = sessPlan.Close()
	if args := f.specs[3].Args; slices.Contains(args, "--chrome") || slices.Contains(args, "--no-chrome") {
		t.Fatalf("Plan mode Start args = %v, must not include chrome flags", args)
	}

	// Disabling omits Chrome flags so older claude CLIs remain compatible.
	enabled = false
	sessOff, err := d.Start(ctxT(t), agent.StartOptions{Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	_ = sessOff.Close()
	if args := f.specs[4].Args; slices.Contains(args, "--chrome") || slices.Contains(args, "--no-chrome") {
		t.Fatalf("disabled Start args = %v, must not include chrome flags", args)
	}

	// Models() uses baseArgs only and never passes --chrome or --no-chrome.
	dm, fm := testDriver(t, "initialize.jsonl")
	dm.Chrome = func() bool { return true }
	if _, err := dm.Models(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	if args := fm.specs[0].Args; slices.Contains(args, "--chrome") || slices.Contains(args, "--no-chrome") {
		t.Fatalf("Models args = %v, must not include chrome flags", args)
	}

	// A nil Chrome callback (e.g. custom ProtocolClaude CLIs) omits both flags.
	dn, fn := testDriver(t, "initialize.jsonl")
	sessNil, err := dn.Start(ctxT(t), agent.StartOptions{Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	_ = sessNil.Close()
	if args := fn.specs[0].Args; slices.Contains(args, "--chrome") || slices.Contains(args, "--no-chrome") {
		t.Fatalf("nil Chrome callback Start args = %v, must not include chrome flags", args)
	}
}

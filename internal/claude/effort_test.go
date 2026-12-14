package claude

import (
	"errors"
	"slices"
	"testing"

	"agent-desk/internal/agent"
)

func TestModelsCarryTheirEfforts(t *testing.T) {
	got := listModels([]wireModel{
		{Value: "default", ResolvedModel: "claude-opus-5-5", SupportsEffort: true, EffortLevels: []string{"low", "high"}},
		{Value: "opus", DisplayName: "Opus 5.5", ResolvedModel: "claude-opus-5-5", SupportsEffort: true, EffortLevels: []string{"low", "medium", "high", "xhigh", "max", "--weird"}},
		{Value: "haiku", DisplayName: "Haiku 5.5", ResolvedModel: "claude-haiku-5-5"},
	})
	if len(got) != 2 {
		t.Fatalf("models = %+v", got)
	}
	if o := got[0]; o.ID != "opus" || !o.IsDefault || o.Runs != "claude-opus-5-5" || !slices.Equal(o.Efforts, []string{"low", "medium", "high", "xhigh", "max"}) {
		t.Fatalf("opus = %+v", o)
	}
	if h := got[1]; h.IsDefault || len(h.Efforts) != 0 {
		t.Fatalf("haiku = %+v", h)
	}
}

func TestStartTakesTheEffort(t *testing.T) {
	d, f := testDriver(t, "initialize.jsonl")
	sess, err := d.Start(ctxT(t), agent.StartOptions{Cwd: "/repo", Effort: "xhigh"})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	args := f.specs[0].Args
	if i := slices.Index(args, "--effort"); i < 0 || args[i+1] != "xhigh" {
		t.Fatalf("args = %v", args)
	}
	d2, f2 := testDriver(t, "initialize.jsonl")
	sess2, err := d2.Start(ctxT(t), agent.StartOptions{Cwd: "/repo", Effort: "--bare"})
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()
	if slices.Contains(f2.specs[0].Args, "--effort") || slices.Contains(f2.specs[0].Args, "--bare") {
		t.Fatalf("an effort Claude Code does not know went on the command line: %v", f2.specs[0].Args)
	}
}

func TestEffortSwitchesWhileClaudeRuns(t *testing.T) {
	s, p, _, _ := openPeerSession(t)
	errs := make(chan error, 1)
	answer := func(want string) {
		t.Helper()
		req := p.read()
		body := req["request"].(map[string]any)
		if body["subtype"] == "set_model" {
			p.send(`{"type":"control_response","response":{"subtype":"success","request_id":"` + req["request_id"].(string) + `","response":{}}}`)
			req = p.read()
			body = req["request"].(map[string]any)
		}
		settings, _ := body["settings"].(map[string]any)
		if body["subtype"] != "apply_flag_settings" || settings["effortLevel"] != want {
			t.Fatalf("request = %v", req)
		}
		p.send(`{"type":"control_response","response":{"subtype":"success","request_id":"` + req["request_id"].(string) + `","response":{}}}`)
	}
	go func() { errs <- s.SetModel(ctxT(t), "", "low") }()
	answer("low")
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	// max switches live when the CLI accepts it via apply_flag_settings.
	go func() { errs <- s.SetModel(ctxT(t), "", "max") }()
	answer("max")
	if err := <-errs; err != nil {
		t.Fatalf("max live = %v", err)
	}
	// When an older CLI rejects an effort level via apply_flag_settings,
	// SetModel falls back to agent.ErrNeedsRestart.
	go func() { errs <- s.SetModel(ctxT(t), "", "xhigh") }()
	req := p.read() // set_model
	p.send(`{"type":"control_response","response":{"subtype":"success","request_id":"` + req["request_id"].(string) + `","response":{}}}`)
	req = p.read() // apply_flag_settings
	p.send(`{"type":"control_response","response":{"subtype":"error","request_id":"` + req["request_id"].(string) + `","error":"unsupported effort level"}}`)
	if err := <-errs; !errors.Is(err, agent.ErrNeedsRestart) {
		t.Fatalf("rejected effort = %v, want ErrNeedsRestart", err)
	}
}

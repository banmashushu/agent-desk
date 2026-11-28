package codex

import (
	"testing"

	"agent-desk/internal/agent"
)

func TestModelsAreListedAcrossPages(t *testing.T) {
	c, s := newClientPair(t, Options{})
	got := make(chan []agent.Model, 1)
	errs := make(chan error, 1)
	go func() {
		models, err := driverFor(c).Models(testCtx(t))
		errs <- err
		got <- models
	}()
	req := s.expect("model/list")
	s.reply(req, `{"data":[`+
		`{"id":"gpt-6.2-sol","model":"gpt-6.2-sol","displayName":"GPT-6.2-Sol","isDefault":true,"hidden":false,`+
		`"supportedReasoningEfforts":[{"reasoningEffort":"low","description":""},{"reasoningEffort":"high","description":""}],"defaultReasoningEffort":"low"},`+
		`{"id":"secret","model":"secret","displayName":"Hidden","hidden":true}],"nextCursor":"p2"}`)
	req = s.expect("model/list")
	if req["params"].(map[string]any)["cursor"] != "p2" {
		t.Fatalf("second page params = %v", req["params"])
	}
	s.reply(req, `{"data":[{"id":"gpt-5.6-luna","model":"gpt-5.6-luna","displayName":"GPT-5.6-Luna"}],"nextCursor":null}`)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	models := <-got
	if len(models) != 2 || models[0].ID != "gpt-6.2-sol" || models[0].Name != "GPT-6.2-Sol" || len(models[0].Efforts) != 2 ||
		models[0].DefaultEffort != "low" || models[1].ID != "gpt-5.6-luna" {
		t.Fatalf("models = %+v", models)
	}
}

func TestAChosenModelGoesWithTheNextTurn(t *testing.T) {
	th, s, _ := openThread(t)
	if err := th.SetModel(testCtx(t), "gpt-6.2-sol", "high"); err != nil {
		t.Fatal(err)
	}
	go func() { _ = th.Send(testCtx(t), "hi") }()
	p := s.expect("turn/start")["params"].(map[string]any)
	if p["model"] != "gpt-6.2-sol" || p["effort"] != "high" {
		t.Fatalf("turn/start params = %v", p)
	}
	th.Close()
	if err := th.SetModel(testCtx(t), "x", ""); err == nil {
		t.Fatal("a closed session takes no model")
	}
}

func TestChoosingTheDefaultAgainRestoresIt(t *testing.T) {
	th, s, rec := openThread(t) // started on "m1"
	if err := th.SetModel(testCtx(t), "gpt-luna", "high"); err != nil {
		t.Fatal(err)
	}
	if got := rec.next(t, is[agent.SessionStarted]).(agent.SessionStarted); got.Model != "gpt-luna" {
		t.Fatalf("the switch is reported: %+v", got)
	}
	errs := make(chan error, 1)
	go func() { errs <- th.SetModel(testCtx(t), "", "") }()
	// The thread started on a chosen model, so the default is what the
	// user's Codex configuration says, for the session's folder.
	req := s.expect("config/read")
	if req["params"].(map[string]any)["cwd"] != "/repo" {
		t.Fatalf("config/read params = %v", req["params"])
	}
	s.reply(req, `{"config":{"model":"cfg-model","model_reasoning_effort":"high"},"origins":{}}`)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	go func() { _ = th.Send(testCtx(t), "hi") }()
	p := s.expect("turn/start")["params"].(map[string]any)
	if p["model"] != "cfg-model" || p["effort"] != "high" {
		t.Fatalf("the default is asked for again explicitly: %v", p)
	}
}

func TestWithoutAConfiguredModelCodexsOwnDefaultStandsIn(t *testing.T) {
	th, s, _ := openThread(t)
	if err := th.SetModel(testCtx(t), "gpt-luna", "high"); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 1)
	go func() { errs <- th.SetModel(testCtx(t), "", "") }()
	s.reply(s.expect("config/read"), `{"config":{},"origins":{}}`)
	s.reply(s.expect("model/list"), `{"data":[{"id":"m9","model":"m9","isDefault":true,"defaultReasoningEffort":"low"}]}`)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	go func() { _ = th.Send(testCtx(t), "hi") }()
	if p := s.expect("turn/start")["params"].(map[string]any); p["model"] != "m9" || p["effort"] != "low" {
		t.Fatalf("params = %v", p)
	}
}

func TestTheDefaultNeedsNothingWhileNothingWasChanged(t *testing.T) {
	c, s := newClientPair(t, Options{})
	done := make(chan agent.Session, 1)
	go func() {
		sess, _ := driverFor(c).Start(testCtx(t), agent.StartOptions{Cwd: "/repo"})
		done <- sess
	}()
	s.reply(s.expect("thread/start"), `{"thread":{"id":"th-2"},"model":"cfg-default","reasoningEffort":"medium"}`)
	th := (<-done).(*thread)
	if err := th.SetModel(testCtx(t), "", ""); err != nil {
		t.Fatal(err)
	}
	go func() { _ = th.Send(testCtx(t), "hi") }()
	p := s.expect("turn/start")["params"].(map[string]any)
	if _, ok := p["model"]; ok {
		t.Fatalf("params = %v", p)
	}
}

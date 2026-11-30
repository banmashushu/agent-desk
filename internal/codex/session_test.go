package codex

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"agent-desk/internal/agent"
)

const tid = "th-1"

// openThread starts a session on a scripted server.
func openThread(t *testing.T) (*thread, *fakeServer, *recorder) {
	t.Helper()
	c, s := newClientPair(t, Options{})
	rec := newRecorder()
	type result struct {
		sess agent.Session
		err  error
	}
	done := make(chan result, 1)
	go func() {
		sess, err := driverFor(c).Start(testCtx(t), agent.StartOptions{Cwd: "/repo", Model: "m1", OnEvent: rec.on})
		done <- result{sess, err}
	}()
	req := s.expect("thread/start")
	if p := req["params"].(map[string]any); p["model"] != "m1" {
		t.Fatalf("thread/start params = %v", p)
	}
	s.reply(req, `{"thread":{"id":"`+tid+`"},"model":"m1","cwd":"/repo"}`)
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	rec.next(t, is[agent.SessionStarted])
	return r.sess.(*thread), s, rec
}

func (s *fakeServer) notify(method, params string) {
	s.send(`{"method":"` + method + `","params":` + params + `}`)
}

// answer reads the client's reply to the server request with the given ID.
// anyAnswer is the next message the client sends.
func (s *fakeServer) anyAnswer(t *testing.T) map[string]any {
	t.Helper()
	if !s.in.Scan() {
		t.Fatal(s.in.Err())
	}
	var m map[string]any
	if err := json.Unmarshal(s.in.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (s *fakeServer) answer(t *testing.T, id string) map[string]any {
	t.Helper()
	m := s.anyAnswer(t)
	if got, _ := json.Marshal(m["id"]); string(got) != id {
		t.Fatalf("answer to %s, want %s: %s", got, id, s.in.Bytes())
	}
	return m
}

func askPermissions(s *fakeServer, id string) {
	s.send(`{"id":` + id + `,"method":"item/permissions/requestApproval","params":{"threadId":"` + tid +
		`","turnId":"t1","itemId":"i1","cwd":"/repo","reason":"needs the network","startedAtMs":1,` +
		`"permissions":{"network":{"enabled":true},"fileSystem":{"write":["/opt/x"]}}}}`)
}

func TestPermissionsApprovalGrantsWhatWasAsked(t *testing.T) {
	th, s, rec := openThread(t)
	askPermissions(s, `"p-1"`)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	wantAccess := []agent.Access{{Kind: agent.AccessNetwork}, {Kind: agent.AccessWrite, Path: "/opt/x"}}
	if a.Kind != agent.ApprovalPermissions || !reflect.DeepEqual(a.Access, wantAccess) || a.Detail != "needs the network" || a.Offers(agent.DenyAndStop) {
		t.Fatalf("approval = %+v", a)
	}
	if err := th.Respond(a.ID, agent.DenyAndStop); err == nil {
		t.Fatal("a decision the request does not offer should fail")
	}
	if err := th.Respond(a.ID, agent.AllowForSession); err != nil {
		t.Fatal(err)
	}
	res := s.answer(t, `"p-1"`)["result"].(map[string]any)
	if res["scope"] != "session" || res["permissions"].(map[string]any)["network"] == nil {
		t.Fatalf("answer = %v", res)
	}
	rec.next(t, is[agent.ApprovalResolved])

	askPermissions(s, "8")
	a = rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if err := th.Respond(a.ID, agent.Deny); err != nil {
		t.Fatal(err)
	}
	res = s.answer(t, "8")["result"].(map[string]any)
	if len(res["permissions"].(map[string]any)) != 0 {
		t.Fatalf("a denial must grant nothing: %v", res)
	}
}

func TestCloseRefusesWaitingApprovals(t *testing.T) {
	th, s, rec := openThread(t)
	s.send(`{"id":3,"method":"item/fileChange/requestApproval","params":{"threadId":"` + tid + `","turnId":"t1","itemId":"x","startedAtMs":1}}`)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if err := th.Close(); err != nil {
		t.Fatal(err)
	}
	if got := rec.next(t, is[agent.ApprovalResolved]).(agent.ApprovalResolved); got.ID != a.ID {
		t.Fatalf("resolved %v", got)
	}
	if res := s.answer(t, "3")["result"].(map[string]any); res["decision"] != "cancel" {
		t.Fatalf("answer = %v", res)
	}
	if err := th.Send(testCtx(t), "hi"); !errors.Is(err, agent.ErrClosed) {
		t.Fatalf("send after close = %v", err)
	}
	if err := th.Interrupt(testCtx(t)); !errors.Is(err, agent.ErrClosed) {
		t.Fatalf("interrupt after close = %v", err)
	}
	if err := th.Close(); err != nil {
		t.Fatal("closing twice is fine")
	}
	// The thread no longer takes requests.
	s.send(`{"id":4,"method":"item/fileChange/requestApproval","params":{"threadId":"` + tid + `","turnId":"t1","itemId":"x","startedAtMs":1}}`)
	if s.answer(t, "4")["error"] == nil {
		t.Fatal("a closed session's approvals should be refused")
	}
}

func TestServerResolvedApprovalIsDropped(t *testing.T) {
	th, s, rec := openThread(t)
	s.send(`{"id":5,"method":"item/commandExecution/requestApproval","params":{"threadId":"` + tid + `","turnId":"t1","itemId":"c","command":"ls","startedAtMs":1}}`)
	a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval
	if !a.Offers(agent.Deny) || a.Detail != "" {
		t.Fatalf("without offered decisions every decision is offered: %+v", a)
	}
	s.notify("serverRequest/resolved", `{"threadId":"`+tid+`","requestId":5}`)
	rec.next(t, is[agent.ApprovalResolved])
	s.answer(t, "5")
	if err := th.Respond(a.ID, agent.Allow); !errors.Is(err, agent.ErrNoApproval) {
		t.Fatalf("respond to a settled approval = %v", err)
	}
}

func TestTurnLifecycleEvents(t *testing.T) {
	th, s, rec := openThread(t)
	s.notify("turn/started", `{"threadId":"`+tid+`","turn":{"id":"t9"}}`)
	if got := rec.next(t, is[agent.TurnStarted]).(agent.TurnStarted); got.TurnID != "t9" {
		t.Fatalf("turn started = %+v", got)
	}
	s.notify("error", `{"threadId":"`+tid+`","turnId":"t9","willRetry":true,"error":{"message":"overloaded"}}`)
	if n := rec.next(t, is[agent.Notice]).(agent.Notice); n.Message != "overloaded" || !n.Retrying {
		t.Fatalf("notice = %+v", n)
	}
	s.notify("item/started", `{"threadId":"`+tid+`","item":{"type":"commandExecution","id":"c1","command":"go test","status":"inProgress"}}`)
	s.notify("item/commandExecution/outputDelta", `{"threadId":"`+tid+`","itemId":"c1","delta":"ok"}`)
	if d := rec.next(t, is[agent.ItemDelta]).(agent.ItemDelta); d.ID != "c1" || d.Delta != "ok" {
		t.Fatalf("delta = %+v", d)
	}
	s.notify("item/completed", `{"threadId":"`+tid+`","item":{"type":"commandExecution","id":"c1","command":"go test","status":"completed","exitCode":1,"aggregatedOutput":"FAIL"}}`)
	if it := rec.next(t, is[agent.ItemCompleted]).(agent.ItemCompleted).Item; !it.Failed || it.Text != "FAIL" {
		t.Fatalf("a non-zero exit fails the item: %+v", it)
	}
	s.notify("turn/completed", `{"threadId":"`+tid+`","turn":{"id":"t9","status":"failed","error":{"message":"usage limit"}}}`)
	end := rec.next(t, is[agent.TurnEnded]).(agent.TurnEnded)
	if end.Status != agent.StatusFailed || end.Message != "usage limit" {
		t.Fatalf("turn ended = %+v", end)
	}
	if err := th.Interrupt(testCtx(t)); err != nil {
		t.Fatalf("interrupt between turns = %v", err)
	}
	s.notify("other/thread", `{"threadId":"elsewhere"}`)
	s.notify("turn/started", `not json`)
}

func TestSteerFallsBackToANewTurn(t *testing.T) {
	th, s, rec := openThread(t)
	s.notify("turn/started", `{"threadId":"`+tid+`","turn":{"id":"t1"}}`)
	rec.next(t, is[agent.TurnStarted])
	done := make(chan error, 1)
	go func() { done <- th.Send(testCtx(t), "more") }()
	steer := s.expect("turn/steer")
	id, _ := json.Marshal(steer["id"])
	s.send(`{"id":` + string(id) + `,"error":{"code":-32600,"message":"no active turn"}}`)
	s.reply(s.expect("turn/start"), `{"turn":{"id":"t2"}}`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	go func() { done <- th.Interrupt(testCtx(t)) }()
	if p := s.expect("turn/interrupt")["params"].(map[string]any); p["turnId"] != "t2" {
		t.Fatalf("interrupt params = %v", p)
	}
}

func TestLostConnectionDisconnectsSessions(t *testing.T) {
	th, s, rec := openThread(t)
	s.send(`{"id":6,"method":"item/fileChange/requestApproval","params":{"threadId":"` + tid + `","turnId":"t1","itemId":"x","grantRoot":"/repo/out","startedAtMs":1}}`)
	if a := rec.next(t, is[agent.ApprovalRequested]).(agent.ApprovalRequested).Approval; a.Title != "/repo/out" {
		t.Fatalf("approval = %+v", a)
	}
	s.out.Close()
	rec.next(t, is[agent.ApprovalResolved])
	if d := rec.next(t, is[agent.Disconnected]).(agent.Disconnected); d.Err == nil {
		t.Fatal("disconnected without a cause")
	}
	if err := th.Send(testCtx(t), "hi"); !errors.Is(err, agent.ErrClosed) {
		t.Fatalf("send after the connection ended = %v", err)
	}
	if _, err := driverFor(th.client).Start(testCtx(t), agent.StartOptions{}); !errors.Is(err, agent.ErrClosed) {
		t.Fatalf("start after the connection ended = %v", err)
	}
}

func TestOpeningAThreadTwiceFails(t *testing.T) {
	th, s, _ := openThread(t)
	done := make(chan error, 1)
	go func() {
		_, err := driverFor(th.client).Resume(testCtx(t), tid, agent.StartOptions{})
		done <- err
	}()
	req := s.expect("thread/resume")
	if p := req["params"].(map[string]any); p["excludeTurns"] != true || p["threadId"] != tid || p["approvalsReviewer"] != "user" {
		t.Fatalf("resume params = %v", p)
	}
	s.reply(req, `{"thread":{"id":"`+tid+`"}}`)
	if err := <-done; err == nil {
		t.Fatal("a thread open in one session cannot open in another")
	}
	if _, err := driverFor(th.client).Resume(testCtx(t), "", agent.StartOptions{}); err == nil {
		t.Fatal("resume needs a thread ID")
	}
	go func() {
		_, err := driverFor(th.client).Start(testCtx(t), agent.StartOptions{})
		done <- err
	}()
	s.reply(s.expect("thread/start"), `{}`)
	if err := <-done; err == nil {
		t.Fatal("an answer without a thread should fail")
	}
}

func TestNilClientIsNotRunning(t *testing.T) {
	d := NewDriver(func(context.Context) (*Client, error) { return nil, nil })
	if _, err := d.Start(testCtx(t), agent.StartOptions{}); !errors.Is(err, errNoServer) {
		t.Fatalf("err = %v", err)
	}
}

func TestApprovalsOfAnEndedTurnAreRefused(t *testing.T) {
	_, s, rec := openThread(t)
	s.notify("turn/started", `{"threadId":"`+tid+`","turn":{"id":"t1"}}`)
	s.notify("turn/completed", `{"threadId":"`+tid+`","turn":{"id":"t1","status":"interrupted"}}`)
	rec.next(t, is[agent.TurnEnded])
	// The request was sent before the turn ended but is handled after it.
	s.send(`{"id":11,"method":"item/commandExecution/requestApproval","params":{"threadId":"` + tid + `","turnId":"t1","itemId":"c","command":"ls","startedAtMs":1}}`)
	if res := s.answer(t, "11")["result"].(map[string]any); res["decision"] != "cancel" {
		t.Fatalf("answer = %v", res)
	}
	// The server settled this request before it was handled.
	s.notify("serverRequest/resolved", `{"threadId":"`+tid+`","requestId":12}`)
	s.notify("turn/started", `{"threadId":"`+tid+`","turn":{"id":"t2"}}`)
	rec.next(t, is[agent.TurnStarted])
	s.send(`{"id":12,"method":"item/commandExecution/requestApproval","params":{"threadId":"` + tid + `","turnId":"t2","itemId":"c","command":"ls","startedAtMs":1}}`)
	if res := s.answer(t, "12")["result"].(map[string]any); res["decision"] != "cancel" {
		t.Fatalf("answer = %v", res)
	}
	for _, e := range rec.all() {
		if _, ok := e.(agent.ApprovalRequested); ok {
			t.Fatalf("a settled request reached the user: %+v", e)
		}
	}
}

func TestTheMCPServerGoesIntoTheThreadConfig(t *testing.T) {
	c, s := newClientPair(t, Options{})
	mcp := &agent.MCPServer{Name: "agent_desk", URL: "http://127.0.0.1:5/mcp", Token: "secret-token"}
	done := make(chan error, 1)
	go func() {
		_, err := driverFor(c).Start(testCtx(t), agent.StartOptions{Cwd: "/repo", MCP: mcp})
		done <- err
	}()
	req := s.expect("thread/start")
	cfg := req["params"].(map[string]any)["config"].(map[string]any)["mcp_servers"].(map[string]any)["agent_desk"].(map[string]any)
	if cfg["url"] != mcp.URL || cfg["http_headers"].(map[string]any)["Authorization"] != "Bearer secret-token" {
		t.Fatalf("mcp config = %v", cfg)
	}
	s.reply(req, `{"thread":{"id":"th-9"}}`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestARestrictedThreadAsksBeforeEveryChange(t *testing.T) {
	c, s := newClientPair(t, Options{})
	done := make(chan error, 1)
	go func() {
		_, err := driverFor(c).Start(testCtx(t), agent.StartOptions{Cwd: "/repo", Permission: agent.PermissionAsk})
		done <- err
	}()
	req := s.expect("thread/start")
	p := req["params"].(map[string]any)
	if p["approvalPolicy"] != "untrusted" || p["sandbox"] != "workspace-write" || p["approvalsReviewer"] != "user" {
		t.Fatalf("restricted thread/start = %v", p)
	}
	s.reply(req, `{"thread":{"id":"th-r"}}`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if params := threadParams(agent.StartOptions{}); params["approvalPolicy"] != "on-request" || params["sandbox"] != "workspace-write" {
		t.Fatalf("an ordinary thread = %v", params)
	}
}

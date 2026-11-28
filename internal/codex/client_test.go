package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/jsonrpc"
)

// fakeServer is the app-server end of a Client's stream.
type fakeServer struct {
	t   *testing.T
	in  *bufio.Scanner
	out io.WriteCloser
}

type duplex struct {
	io.Reader
	io.WriteCloser
}

func newClientPair(t *testing.T, opts Options) (*Client, *fakeServer) {
	t.Helper()
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	c := NewClient(duplex{cr, cw}, opts)
	t.Cleanup(func() { c.Close(); sw.Close() })
	sc := bufio.NewScanner(sr)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	return c, &fakeServer{t: t, in: sc, out: sw}
}

func (s *fakeServer) expect(method string) map[string]any {
	s.t.Helper()
	if !s.in.Scan() {
		s.t.Fatalf("server read: %v", s.in.Err())
	}
	var m map[string]any
	if err := json.Unmarshal(s.in.Bytes(), &m); err != nil {
		s.t.Fatal(err)
	}
	if m["method"] != method {
		s.t.Fatalf("got method %v, want %s (%s)", m["method"], method, s.in.Bytes())
	}
	return m
}

func (s *fakeServer) reply(req map[string]any, result string) {
	s.t.Helper()
	id, _ := json.Marshal(req["id"])
	s.send(`{"id":` + string(id) + `,"result":` + result + `}`)
}

func (s *fakeServer) send(line string) {
	s.t.Helper()
	if _, err := io.WriteString(s.out, line+"\n"); err != nil {
		s.t.Fatal(err)
	}
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestInitializeSendsClientInfoThenInitialized(t *testing.T) {
	c, s := newClientPair(t, Options{})
	done := make(chan error, 1)
	go func() { done <- c.Initialize(testCtx(t), "1.2.3") }()

	req := s.expect("initialize")
	params := req["params"].(map[string]any)
	info := params["clientInfo"].(map[string]any)
	if info["name"] != clientName || info["version"] != "1.2.3" {
		t.Fatalf("clientInfo = %v", info)
	}
	if params["capabilities"].(map[string]any)["experimentalApi"] != true {
		t.Fatalf("capabilities = %v", params["capabilities"])
	}
	s.reply(req, `{"userAgent":"x","codexHome":"/h","platformOs":"macos"}`)
	s.expect("initialized")

	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRateLimitsDecodesTheRecordedResponse(t *testing.T) {
	raw, err := os.ReadFile("testdata/account/ratelimits_read.json")
	if err != nil {
		t.Fatal(err)
	}
	c, s := newClientPair(t, Options{})
	type res struct {
		rl  RateLimits
		err error
	}
	done := make(chan res, 1)
	go func() { rl, err := c.RateLimits(testCtx(t)); done <- res{rl, err} }()

	s.reply(s.expect("account/rateLimits/read"), strings.TrimSpace(string(raw)))

	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	rl := r.rl
	if rl.Snapshot.PlanType != "self_serve_business_prolite" || rl.Snapshot.Primary == nil {
		t.Fatalf("snapshot = %+v", rl.Snapshot)
	}
	if p := rl.Snapshot.Primary; p.UsedPercent != 55 || p.WindowDurationMins != 10080 || p.ResetsAt != 1795963971 {
		t.Fatalf("primary = %+v", p)
	}
	if rl.Snapshot.Secondary != nil {
		t.Fatalf("secondary = %+v, want nil", rl.Snapshot.Secondary)
	}
	if rl.ResetCredits.AvailableCount != 2 || len(rl.ResetCredits.Credits) != 2 {
		t.Fatalf("credits = %+v", rl.ResetCredits)
	}
	first := rl.ResetCredits.Credits[0]
	if first.ID != "RateLimitResetCredit_a1" || first.Status != CreditAvailable || first.ExpiresAt == nil || *first.ExpiresAt != 1796164066 {
		t.Fatalf("first credit = %+v", first)
	}
	if first.Title != "Full reset" || rl.ResetCredits.Credits[1].Description != "" {
		t.Fatalf("titles = %+v", rl.ResetCredits.Credits)
	}
}

func TestConsumeResetCreditSendsKeyAndCredit(t *testing.T) {
	c, s := newClientPair(t, Options{})
	type res struct {
		out Outcome
		err error
	}
	done := make(chan res, 1)
	go func() {
		out, err := c.ConsumeResetCredit(testCtx(t), "RateLimitResetCredit_a1", "key-1")
		done <- res{out, err}
	}()

	req := s.expect("account/rateLimitResetCredit/consume")
	params := req["params"].(map[string]any)
	if params["creditId"] != "RateLimitResetCredit_a1" || params["idempotencyKey"] != "key-1" {
		t.Fatalf("params = %v", params)
	}
	s.reply(req, `{"outcome":"reset"}`)

	if r := <-done; r.err != nil || r.out != OutcomeReset {
		t.Fatalf("outcome = %q, err = %v", r.out, r.err)
	}
}

func TestConsumeResetCreditNeedsAKey(t *testing.T) {
	c, _ := newClientPair(t, Options{})
	if _, err := c.ConsumeResetCredit(testCtx(t), "c", ""); err == nil {
		t.Fatal("want an error without an idempotency key")
	}
}

func TestConsumeResetCreditRejectsUnknownOutcome(t *testing.T) {
	c, s := newClientPair(t, Options{})
	done := make(chan error, 1)
	go func() { _, err := c.ConsumeResetCredit(testCtx(t), "c", "k"); done <- err }()
	s.reply(s.expect("account/rateLimitResetCredit/consume"), `{"outcome":"somethingNew"}`)
	if err := <-done; err == nil || !strings.Contains(err.Error(), "somethingNew") {
		t.Fatalf("err = %v", err)
	}
}

func TestRateLimitsUpdatedNotification(t *testing.T) {
	got := make(chan Snapshot, 1)
	_, s := newClientPair(t, Options{OnRateLimitsUpdated: func(snap Snapshot) { got <- snap }})

	s.send(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"codex","primary":{"usedPercent":61,"windowDurationMins":10080,"resetsAt":1795963971},"secondary":null,"planType":"plus"}}}`)
	s.send(`{"method":"thread/status/changed","params":{}}`)

	select {
	case snap := <-got:
		if snap.Primary == nil || snap.Primary.UsedPercent != 61 || snap.PlanType != "plus" {
			t.Fatalf("snapshot = %+v", snap)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no update delivered")
	}
}

func TestLoginMethodsCanNeverBeSent(t *testing.T) {
	for _, m := range []string{
		"account/login/start", "account/login/cancel", "account/logout",
		"account/chatgptAuthTokens/refresh", "accountSession/switch", "account/gatewayOAuth/login",
		"account/bedrock/setup", "account/gcp/setup", "mcpServer/oauth/login",
	} {
		if allowed(m) {
			t.Errorf("%s is allowed", m)
		}
	}
	for m := range allowedMethods {
		if strings.HasPrefix(m, "account/login") || strings.Contains(strings.ToLower(m), "logout") {
			t.Errorf("allowlist contains %s", m)
		}
	}
	c, _ := newClientPair(t, Options{})
	if err := c.conn.Call(testCtx(t), "account/login/start", nil, nil); !errors.Is(err, jsonrpc.ErrMethodNotAllowed) {
		t.Fatalf("err = %v", err)
	}
}

func TestApprovalsForUnknownThreadsAreRefused(t *testing.T) {
	_, s := newClientPair(t, Options{})
	s.send(`{"id":0,"method":"item/commandExecution/requestApproval","params":{}}`)
	if !s.in.Scan() {
		t.Fatal(s.in.Err())
	}
	var resp map[string]any
	if err := json.Unmarshal(s.in.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["id"] != float64(0) || resp["error"] == nil {
		t.Fatalf("resp = %v", resp)
	}
}

func TestResetCreditsListedOnlyWhenTheServerSendsDetails(t *testing.T) {
	cases := map[string]struct {
		body             string
		listed, complete bool
	}{
		"details":   {`{"rateLimits":{},"rateLimitResetCredits":{"availableCount":1,"credits":[{"id":"a","resetType":"codexRateLimits","status":"available","grantedAt":1}]}}`, true, true},
		"empty":     {`{"rateLimits":{},"rateLimitResetCredits":{"availableCount":0,"credits":[]}}`, true, true},
		"capped":    {`{"rateLimits":{},"rateLimitResetCredits":{"availableCount":3,"credits":[{"id":"a","resetType":"codexRateLimits","status":"available","grantedAt":1}]}}`, true, false},
		"countOnly": {`{"rateLimits":{},"rateLimitResetCredits":{"availableCount":2,"credits":null}}`, false, false},
		"absent":    {`{"rateLimits":{}}`, false, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c, s := newClientPair(t, Options{})
			type res struct {
				rl  RateLimits
				err error
			}
			done := make(chan res, 1)
			go func() { rl, err := c.RateLimits(testCtx(t)); done <- res{rl, err} }()
			s.reply(s.expect("account/rateLimits/read"), tc.body)
			r := <-done
			if r.err != nil {
				t.Fatal(r.err)
			}
			if r.rl.ResetCredits.Listed != tc.listed || r.rl.ResetCredits.Complete() != tc.complete {
				t.Fatalf("listed = %v, complete = %v", r.rl.ResetCredits.Listed, r.rl.ResetCredits.Complete())
			}
		})
	}
}

func TestConsumeResetCreditNeedsACreditID(t *testing.T) {
	c, _ := newClientPair(t, Options{})
	if _, err := c.ConsumeResetCredit(testCtx(t), "", "key"); err == nil {
		t.Fatal("an empty credit ID would let the server pick any credit")
	}
}

// The allowlist is checked against the methods the installed Codex declares.
func TestAllowlistIsASubsetOfTheSchemaWithoutAuthMethods(t *testing.T) {
	raw, err := os.ReadFile("testdata/schema/ClientRequest.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		OneOf []struct {
			Properties struct {
				Method struct {
					Enum []string `json:"enum"`
				} `json:"method"`
			} `json:"properties"`
		} `json:"oneOf"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{"initialized": true} // a notification, not a request
	for _, o := range schema.OneOf {
		for _, m := range o.Properties.Method.Enum {
			declared[m] = true
		}
	}
	if len(declared) < 50 {
		t.Fatalf("schema parsing found only %d methods", len(declared))
	}
	authLike := []string{"login", "logout", "accountsession", "bedrock", "gcp", "oauth", "chatgptauthtokens", "securitysetup"}
	for m := range allowedMethods {
		if !declared[m] {
			t.Errorf("%s is allowed but the schema does not declare it", m)
		}
		lower := strings.ToLower(m)
		for _, bad := range authLike {
			if strings.Contains(lower, bad) {
				t.Errorf("%s touches sign-in (%s)", m, bad)
			}
		}
	}
	for m := range declared {
		lower := strings.ToLower(m)
		for _, bad := range authLike {
			if strings.Contains(lower, bad) && allowed(m) {
				t.Errorf("auth method %s is allowed", m)
			}
		}
	}
}

func TestUnsupportedServerRequestsAreRefused(t *testing.T) {
	_, s := newClientPair(t, Options{})
	s.send(`{"id":1,"method":"item/tool/requestUserInput","params":{}}`)
	s.send(`{"id":2,"method":"item/fileChange/requestApproval","params":[]}`)
	for i := 0; i < 2; i++ {
		if !s.in.Scan() {
			t.Fatal(s.in.Err())
		}
		var resp map[string]any
		if err := json.Unmarshal(s.in.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp["error"] == nil {
			t.Fatalf("resp = %v", resp)
		}
	}
}

package jsonrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

// peer is the other end of a Conn: it reads what the Conn writes and writes
// what the Conn reads, one JSON object per line.
type peer struct {
	t   *testing.T
	in  *bufio.Scanner
	out io.WriteCloser
}

type pipePair struct {
	io.Reader
	io.WriteCloser
}

func newPair(t *testing.T, opts Options) (*Conn, *peer) {
	t.Helper()
	connR, peerW := io.Pipe()
	peerR, connW := io.Pipe()
	c := New(pipePair{connR, connW}, opts)
	t.Cleanup(func() { c.Close() })
	sc := bufio.NewScanner(peerR)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	return c, &peer{t: t, in: sc, out: peerW}
}

func (p *peer) read() map[string]any {
	p.t.Helper()
	if !p.in.Scan() {
		p.t.Fatalf("peer read: %v", p.in.Err())
	}
	var m map[string]any
	if err := json.Unmarshal(p.in.Bytes(), &m); err != nil {
		p.t.Fatalf("peer got bad JSON %q: %v", p.in.Bytes(), err)
	}
	return m
}

func (p *peer) write(line string) {
	p.t.Helper()
	if _, err := io.WriteString(p.out, line+"\n"); err != nil {
		p.t.Fatalf("peer write: %v", err)
	}
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c
}

func TestCallReturnsResult(t *testing.T) {
	c, p := newPair(t, Options{})
	type result struct{ N int }
	done := make(chan error, 1)
	var got result
	go func() { done <- c.Call(ctx(t), "sum", map[string]int{"a": 1}, &got) }()

	req := p.read()
	if req["method"] != "sum" || req["jsonrpc"] != nil {
		t.Fatalf("request = %v", req)
	}
	p.write(`{"id":` + jsonNumber(req["id"]) + `,"result":{"N":3}}`)

	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got.N != 3 {
		t.Fatalf("got %+v", got)
	}
}

func TestCallReturnsRPCError(t *testing.T) {
	c, p := newPair(t, Options{})
	done := make(chan error, 1)
	go func() { done <- c.Call(ctx(t), "boom", nil, nil) }()

	req := p.read()
	p.write(`{"id":` + jsonNumber(req["id"]) + `,"error":{"code":-32601,"message":"nope"}}`)

	var rerr *Error
	if err := <-done; !errors.As(err, &rerr) || rerr.Code != -32601 || rerr.Message != "nope" {
		t.Fatalf("err = %v", err)
	}
}

func TestCallHonorsContext(t *testing.T) {
	c, p := newPair(t, Options{})
	cctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Call(cctx, "slow", nil, nil) }()
	p.read()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestAllowBlocksMethods(t *testing.T) {
	c, _ := newPair(t, Options{Allow: func(m string) bool { return m == "ok" }})
	if err := c.Call(ctx(t), "account/login/start", nil, nil); !errors.Is(err, ErrMethodNotAllowed) {
		t.Fatalf("Call err = %v", err)
	}
	if err := c.Notify("account/logout", nil); !errors.Is(err, ErrMethodNotAllowed) {
		t.Fatalf("Notify err = %v", err)
	}
}

func TestNotificationsArriveInOrder(t *testing.T) {
	var mu sync.Mutex
	var got []string
	all := make(chan struct{})
	c, p := newPair(t, Options{OnNotification: func(method string, params json.RawMessage) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, method+string(params))
		if len(got) == 3 {
			close(all)
		}
	}})
	_ = c
	p.write(`{"method":"a","params":{"n":1}}`)
	p.write(``)
	p.write(`not json`)
	p.write(`{"method":"b","params":{"n":2}}`)
	p.write(`{"method":"c"}`)

	select {
	case <-all:
	case <-time.After(5 * time.Second):
		t.Fatal("notifications did not arrive")
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{`a{"n":1}`, `b{"n":2}`, `c`}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestServerRequestsGetAnsweredWithTheirID(t *testing.T) {
	_, p := newPair(t, Options{OnRequest: func(_ context.Context, method string, params json.RawMessage) (any, error) {
		if method == "fail" {
			return nil, &Error{Code: 7, Message: "declined"}
		}
		if method == "plain" {
			return nil, errors.New("internal detail")
		}
		return map[string]string{"decision": "accept"}, nil
	}})

	p.write(`{"id":0,"method":"approve","params":{}}`)
	resp := p.read()
	if jsonNumber(resp["id"]) != "0" || resp["result"].(map[string]any)["decision"] != "accept" {
		t.Fatalf("resp = %v", resp)
	}

	p.write(`{"id":"s-1","method":"fail"}`)
	resp = p.read()
	errObj := resp["error"].(map[string]any)
	if resp["id"] != "s-1" || errObj["message"] != "declined" {
		t.Fatalf("resp = %v", resp)
	}

	p.write(`{"id":2,"method":"plain"}`)
	resp = p.read()
	if msg := resp["error"].(map[string]any)["message"]; msg != "internal error" {
		t.Fatalf("leaked handler error %q", msg)
	}
}

func TestServerRequestWithoutHandlerIsMethodNotFound(t *testing.T) {
	_, p := newPair(t, Options{})
	p.write(`{"id":5,"method":"item/tool/call"}`)
	resp := p.read()
	if code := resp["error"].(map[string]any)["code"]; code != float64(CodeMethodNotFound) {
		t.Fatalf("resp = %v", resp)
	}
}

func TestPeerEOFFailsPendingCalls(t *testing.T) {
	c, p := newPair(t, Options{})
	done := make(chan error, 1)
	go func() { done <- c.Call(ctx(t), "wait", nil, nil) }()
	p.read()
	p.out.Close()

	if err := <-done; !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v", err)
	}
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done not closed after EOF")
	}
	if err := c.Call(ctx(t), "after", nil, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("call after close err = %v", err)
	}
}

func TestConcurrentCalls(t *testing.T) {
	c, p := newPair(t, Options{})
	const n = 20
	go func() {
		for i := 0; i < n; i++ {
			req := p.read()
			p.write(`{"id":` + jsonNumber(req["id"]) + `,"result":` + jsonNumber(req["params"].(map[string]any)["i"]) + `}`)
		}
	}()
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var got int
			if err := c.Call(ctx(t), "echo", map[string]int{"i": i}, &got); err != nil {
				errs <- err
				return
			}
			if got != i {
				errs <- errors.New("mismatched response")
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func jsonNumber(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestDuplicateResponseDoesNotStallTheReader(t *testing.T) {
	got := make(chan string, 1)
	c, p := newPair(t, Options{OnNotification: func(method string, _ json.RawMessage) { got <- method }})
	done := make(chan error, 1)
	go func() { done <- c.Call(ctx(t), "once", nil, nil) }()
	req := p.read()
	id := jsonNumber(req["id"])
	p.write(`{"id":` + id + `,"result":1}`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	p.write(`{"id":` + id + `,"result":2}`)
	p.write(`{"id":` + id + `,"result":3}`)
	p.write(`{"method":"still-reading"}`)
	select {
	case m := <-got:
		if m != "still-reading" {
			t.Fatalf("got %q", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the reader stalled on a duplicate response")
	}
}

func TestNoNotificationsAfterClose(t *testing.T) {
	got := make(chan string, 4)
	c, p := newPair(t, Options{OnNotification: func(method string, _ json.RawMessage) { got <- method }})
	c.Close()
	go p.write(`{"method":"late"}`)
	select {
	case m := <-got:
		t.Fatalf("notification %q delivered after Close", m)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestHandlersSeeTheRequestID(t *testing.T) {
	got := make(chan string, 2)
	_, p := newPair(t, Options{OnRequest: func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		id, ok := RequestID(ctx)
		if !ok {
			got <- "none"
		} else {
			got <- id
		}
		return struct{}{}, nil
	}})
	p.write(`{"id":7,"method":"ask"}`)
	p.write(`{"id":"s-1","method":"ask"}`)
	seen := map[string]bool{<-got: true, <-got: true}
	if !seen["7"] || !seen[`"s-1"`] {
		t.Fatalf("request IDs seen = %v", seen)
	}
	if _, ok := RequestID(context.Background()); ok {
		t.Fatal("a context outside a handler has no request ID")
	}
}

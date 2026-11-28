package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type duplex struct {
	io.Reader
	io.WriteCloser
}

// peer is Claude Code's end of a Conn.
type peer struct {
	t   *testing.T
	in  *bufio.Scanner
	out io.WriteCloser
}

func newConnPair(t *testing.T, onMessage func(Message)) (*Conn, *peer) {
	t.Helper()
	cr, pw := io.Pipe()
	pr, cw := io.Pipe()
	c := NewConn(duplex{cr, cw}, ConnOptions{OnMessage: onMessage})
	t.Cleanup(func() { c.Close(); pw.Close() })
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	return c, &peer{t: t, in: sc, out: pw}
}

func (p *peer) read() map[string]any {
	p.t.Helper()
	if !p.in.Scan() {
		p.t.Fatalf("peer read: %v", p.in.Err())
	}
	var m map[string]any
	if err := json.Unmarshal(p.in.Bytes(), &m); err != nil {
		p.t.Fatal(err)
	}
	return m
}

func (p *peer) send(line string) {
	p.t.Helper()
	if _, err := io.WriteString(p.out, line+"\n"); err != nil {
		p.t.Fatal(err)
	}
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestControlRequestsGetTheirResponse(t *testing.T) {
	c, p := newConnPair(t, nil)
	type result struct {
		res map[string]any
		err error
	}
	got := make(chan result, 2)
	go func() {
		var res map[string]any
		err := c.Control(ctxT(t), map[string]any{"subtype": "initialize"}, &res)
		got <- result{res, err}
	}()
	req := p.read()
	if req["type"] != "control_request" || req["request"].(map[string]any)["subtype"] != "initialize" {
		t.Fatalf("request = %v", req)
	}
	id := req["request_id"].(string)
	p.send(`{"type":"system","subtype":"status"}`)
	p.send(`{"type":"control_response","response":{"subtype":"success","request_id":"` + id + `","response":{"pid":42}}}`)
	if r := <-got; r.err != nil || r.res["pid"] != float64(42) {
		t.Fatalf("result = %+v", r)
	}

	go func() { got <- result{err: c.Control(ctxT(t), map[string]any{"subtype": "interrupt"}, nil)} }()
	id = p.read()["request_id"].(string)
	p.send(`{"type":"control_response","response":{"subtype":"error","request_id":"` + id + `","error":"no turn"}}`)
	if r := <-got; r.err == nil || !strings.Contains(r.err.Error(), "no turn") {
		t.Fatalf("error response = %v", r.err)
	}
}

func TestMessagesArriveInOrderWithTheirRequestIDs(t *testing.T) {
	got := make(chan Message, 8)
	c, p := newConnPair(t, func(m Message) { got <- m })
	p.send(`{"type":"system","subtype":"init","session_id":"s1"}`)
	p.send(`not json`)
	p.send(`{"type":"control_request","request_id":"r9","request":{"subtype":"can_use_tool","tool_name":"Write"}}`)
	first, second := <-got, <-got
	if first.Type != "system" || first.Subtype != "init" {
		t.Fatalf("first = %+v", first)
	}
	if second.Type != "control_request" || second.Subtype != "can_use_tool" || second.RequestID != "r9" {
		t.Fatalf("second = %+v", second)
	}
	errs := make(chan error, 2)
	go func() { errs <- c.Reply("r9", map[string]any{"behavior": "allow"}) }()
	resp := p.read()["response"].(map[string]any)
	if resp["subtype"] != "success" || resp["request_id"] != "r9" || resp["response"].(map[string]any)["behavior"] != "allow" {
		t.Fatalf("reply = %v", resp)
	}
	go func() { errs <- c.ReplyError("r10", "unsupported") }()
	if resp := p.read()["response"].(map[string]any); resp["subtype"] != "error" || resp["error"] != "unsupported" {
		t.Fatalf("error reply = %v", resp)
	}
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

func TestClosedConnFailsCalls(t *testing.T) {
	c, p := newConnPair(t, nil)
	errs := make(chan error, 1)
	go func() { errs <- c.Control(ctxT(t), map[string]any{"subtype": "interrupt"}, nil) }()
	p.read()
	p.out.Close()
	if err := <-errs; !errors.Is(err, ErrClosed) {
		t.Fatalf("pending call after EOF = %v", err)
	}
	<-c.Done()
	if err := c.Send(map[string]any{"type": "user"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("send after close = %v", err)
	}
	if err := c.Control(ctxT(t), map[string]any{}, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("control after close = %v", err)
	}
}

func TestControlHonorsItsContext(t *testing.T) {
	c, p := newConnPair(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() { errs <- c.Control(ctx, map[string]any{"subtype": "interrupt"}, nil) }()
	p.read()
	cancel()
	if err := <-errs; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestAStalledWriteClosesTheConn(t *testing.T) {
	cr, pw := io.Pipe()
	_, cw := io.Pipe() // nobody reads what the client writes
	c := NewConn(duplex{cr, cw}, ConnOptions{WriteTimeout: 50 * time.Millisecond})
	t.Cleanup(func() { c.Close(); pw.Close() })
	if err := c.Send(map[string]any{"type": "user"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("stalled send = %v", err)
	}
	select {
	case <-c.Done():
	case <-time.After(time.Second):
		t.Fatal("a stalled conn should close")
	}
}

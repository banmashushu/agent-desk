package claude

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// replayer plays Claude Code's side of a recorded exchange: it waits for
// each message the client sent in the recording, then sends what Claude
// Code sent, with the client's control request IDs in its answers.
type replayer struct {
	t       *testing.T
	entries []recordedLine
	in      *bufio.Scanner
	out     io.WriteCloser
	ids     map[string]string // recorded request_id -> live one
	got     chan map[string]any
}

type recordedLine struct {
	Dir string          `json:"dir"`
	Msg json.RawMessage `json:"msg"`
}

func loadRecording(t *testing.T, name string) []recordedLine {
	t.Helper()
	data, err := os.ReadFile("testdata/fixtures/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var out []recordedLine
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var r recordedLine
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// newReplay returns the client's stream to a replayer of the recording.
func newReplay(t *testing.T, name string) (io.ReadWriteCloser, *replayer) {
	t.Helper()
	cr, pw := io.Pipe()
	pr, cw := io.Pipe()
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	r := &replayer{t: t, entries: loadRecording(t, name), in: sc, out: pw, ids: map[string]string{}, got: make(chan map[string]any, 64)}
	t.Cleanup(func() { pw.Close(); pr.Close() })
	go r.run()
	return duplex{cr, cw}, r
}

func (r *replayer) run() {
	for _, e := range r.entries {
		var m struct {
			Type      string `json:"type"`
			RequestID string `json:"request_id"`
		}
		_ = json.Unmarshal(e.Msg, &m)
		if e.Dir == "eof" {
			r.out.Close() // Claude Code exits
			return
		}
		if e.Dir == "out" {
			got, ok := r.await(m.Type)
			if !ok {
				return
			}
			if m.Type == "control_request" {
				r.ids[m.RequestID], _ = got["request_id"].(string)
			}
			continue
		}
		r.send(r.rewrite(e.Msg))
	}
}

// await reads what the client sends until a message of the given type.
func (r *replayer) await(kind string) (map[string]any, bool) {
	for r.in.Scan() {
		var m map[string]any
		if json.Unmarshal(r.in.Bytes(), &m) != nil {
			continue
		}
		r.got <- m
		if m["type"] == kind {
			return m, true
		}
	}
	return nil, false
}

// rewrite gives an answer to the client's control request the live ID.
func (r *replayer) rewrite(msg json.RawMessage) []byte {
	var m map[string]any
	if json.Unmarshal(msg, &m) != nil || m["type"] != "control_response" {
		return msg
	}
	resp, _ := m["response"].(map[string]any)
	if live, ok := r.ids[resp["request_id"].(string)]; ok {
		resp["request_id"] = live
	}
	b, _ := json.Marshal(m)
	return b
}

func (r *replayer) send(line []byte) {
	if _, err := r.out.Write(append(append([]byte(nil), line...), '\n')); err != nil && !strings.Contains(err.Error(), "closed") {
		r.t.Errorf("replay write: %v", err)
	}
}

// replies returns the client's answers to control requests seen so far.
func (r *replayer) replies() []map[string]any {
	var out []map[string]any
	for {
		select {
		case m := <-r.got:
			if m["type"] == "control_response" {
				out = append(out, m["response"].(map[string]any))
			}
		default:
			return out
		}
	}
}

// recorder collects a session's events.
type recorder struct {
	mu     sync.Mutex
	events []agent.Event
	ch     chan agent.Event
}

func newRecorder() *recorder { return &recorder{ch: make(chan agent.Event, 1024)} }

func (r *recorder) on(e agent.Event) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
	r.ch <- e
}

func (r *recorder) next(t *testing.T, pred func(agent.Event) bool) agent.Event {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case e := <-r.ch:
			if pred(e) {
				return e
			}
		case <-timeout:
			t.Fatal("timed out waiting for an event")
			return nil
		}
	}
}

func (r *recorder) all() []agent.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]agent.Event(nil), r.events...)
}

func (r *recorder) completed() []agent.Item {
	var out []agent.Item
	for _, e := range r.all() {
		if c, ok := e.(agent.ItemCompleted); ok {
			out = append(out, c.Item)
		}
	}
	return out
}

func is[T agent.Event](e agent.Event) bool { _, ok := e.(T); return ok }

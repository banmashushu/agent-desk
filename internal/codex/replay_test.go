package codex

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
)

// replayer plays the app server's side of a recorded exchange: it waits for
// each request the client sent in the recording, answers with the recorded
// answer under the live ID, and sends the server's notifications and
// requests as they were recorded.
type replayer struct {
	t       *testing.T
	entries []recorded
	in      *bufio.Scanner
	out     io.WriteCloser
	ids     map[string]json.RawMessage // recorded request id -> live id
	// canned answers requests the recording does not hold, by method.
	canned map[string]string
	// got receives what the client sent, for assertions.
	got chan map[string]any
}

type recorded struct {
	Dir string          `json:"dir"`
	Msg json.RawMessage `json:"msg"`
}

type wireMsg struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
}

func loadRecording(t *testing.T, name string) []recorded {
	t.Helper()
	f, err := os.Open("testdata/fixtures/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []recorded
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		var r recorded
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		if r.Dir == "in" || r.Dir == "out" {
			out = append(out, r)
		}
	}
	return out
}

// newReplay connects a Client to a replayer of the named recording.
func newReplay(t *testing.T, name string, canned map[string]string) (*Client, *replayer) {
	t.Helper()
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	c := NewClient(duplex{cr, cw}, Options{})
	sc := bufio.NewScanner(sr)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	r := &replayer{
		t: t, entries: loadRecording(t, name), in: sc, out: sw,
		ids: map[string]json.RawMessage{}, canned: canned, got: make(chan map[string]any, 64),
	}
	t.Cleanup(func() { c.Close(); sw.Close() })
	go r.run()
	return c, r
}

func (r *replayer) run() {
	for _, e := range r.entries {
		var m wireMsg
		_ = json.Unmarshal(e.Msg, &m)
		hasID := len(m.ID) > 0 && string(m.ID) != "null"
		switch {
		case e.Dir == "out" && m.Method != "" && hasID:
			live, ok := r.awaitRequest(m.Method)
			if !ok {
				return
			}
			r.ids[string(m.ID)] = live
		case e.Dir == "out":
			if !r.awaitAny() {
				return
			}
		case e.Dir == "in" && m.Method == "" && hasID:
			live, ok := r.ids[string(m.ID)]
			if !ok {
				continue // an answer to a request outside this recording
			}
			r.send(rewriteID(e.Msg, live))
		default:
			r.send(e.Msg)
		}
	}
}

// awaitRequest reads what the client sends until a request with method
// arrives, answering canned requests on the way.
func (r *replayer) awaitRequest(method string) (json.RawMessage, bool) {
	for r.in.Scan() {
		var m map[string]any
		if json.Unmarshal(r.in.Bytes(), &m) != nil {
			continue
		}
		r.got <- m
		got, _ := m["method"].(string)
		id, _ := json.Marshal(m["id"])
		if got == method {
			return id, true
		}
		if answer, ok := r.canned[got]; ok {
			r.send([]byte(`{"id":` + string(id) + `,"result":` + answer + `}`))
			continue
		}
		r.t.Errorf("replay: client sent %s, recording expects %s", got, method)
		return nil, false
	}
	return nil, false
}

func (r *replayer) awaitAny() bool {
	if !r.in.Scan() {
		return false
	}
	var m map[string]any
	if json.Unmarshal(r.in.Bytes(), &m) == nil {
		r.got <- m
	}
	return true
}

func (r *replayer) send(line []byte) {
	if _, err := r.out.Write(append(append([]byte(nil), line...), '\n')); err != nil && !strings.Contains(err.Error(), "closed") {
		r.t.Errorf("replay write: %v", err)
	}
}

func rewriteID(msg json.RawMessage, id json.RawMessage) []byte {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(msg, &m)
	m["id"] = id
	b, _ := json.Marshal(m)
	return b
}

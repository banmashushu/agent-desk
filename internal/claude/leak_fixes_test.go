package claude

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agent-desk/internal/agent"
)

func TestLoadClaudeSessionHistoryClipsToolResultAndThinkingAndClones(t *testing.T) {
	path := filepath.Join(t.TempDir(), "11111111-2222-3333-4444-555555555555.jsonl")
	hugeThink := strings.Repeat("思", 30_000)  // 90_000 bytes > 64 KiB
	hugeResult := strings.Repeat("果", 30_000) // 90_000 bytes > 64 KiB

	var b strings.Builder
	// Emit > maxClaudeImportedItems leading records first so reslicing triggers.
	for i := 0; i < maxClaudeImportedItems+20; i++ {
		fmt.Fprintf(&b, `{"type":"user","cwd":"/repo","message":{"role":"user","content":"turn %d"}}`+"\n", i)
	}
	thinkJSON, _ := json.Marshal(hugeThink)
	resJSON, _ := json.Marshal(hugeResult)
	fmt.Fprintf(&b, `{"type":"assistant","cwd":"/repo","message":{"id":"m1","model":"claude-sonnet-4-6","content":[{"type":"thinking","thinking":%s},{"type":"tool_use","id":"tu-1","name":"Bash","input":{"command":"cat big"}}]}}`+"\n", thinkJSON)
	fmt.Fprintf(&b, `{"type":"user","cwd":"/repo","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-1","content":%s}]}}`+"\n", resJSON)
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	hist := loadClaudeSessionHistoryWithCwd(path, "/repo")
	if len(hist.Items) != maxClaudeImportedItems {
		t.Fatalf("len(Items) = %d, want %d", len(hist.Items), maxClaudeImportedItems)
	}
	if cap(hist.Items) != maxClaudeImportedItems {
		t.Fatalf("cap(Items) = %d, want %d (resliced history should be cloned)", cap(hist.Items), maxClaudeImportedItems)
	}

	var sawThink, sawTool bool
	for _, it := range hist.Items {
		if it.Kind == agent.ItemThinking {
			sawThink = true
			if !utf8.ValidString(it.Text) || !strings.HasSuffix(it.Text, "\n…") || len(it.Text) > maxToolText+len("\n…") {
				t.Fatalf("thinking not cleanly clipped: len=%d valid=%v", len(it.Text), utf8.ValidString(it.Text))
			}
		}
		if it.Kind == agent.ItemTool {
			sawTool = true
			if !utf8.ValidString(it.Text) || !strings.HasSuffix(it.Text, "\n…") || len(it.Text) > maxToolText+len("\n…") {
				t.Fatalf("tool result not cleanly clipped: len=%d valid=%v", len(it.Text), utf8.ValidString(it.Text))
			}
		}
	}
	if !sawThink || !sawTool {
		t.Fatalf("missing items: sawThink=%v sawTool=%v", sawThink, sawTool)
	}
}

func TestLoadClaudeSubagentTranscriptClonesReslicedItems(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-sub1.jsonl")
	var b strings.Builder
	for i := 0; i < maxSubagentItems+25; i++ {
		fmt.Fprintf(&b, `{"type":"assistant","cwd":"/repo","message":{"id":"m-%d","model":"claude-sonnet-4-6","content":[{"type":"text","text":"step %d"}]}}`+"\n", i, i)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	detail := loadClaudeSubagentTranscript(path, "/repo")
	if len(detail.Items) != maxSubagentItems {
		t.Fatalf("len(Items) = %d, want %d", len(detail.Items), maxSubagentItems)
	}
	if cap(detail.Items) != maxSubagentItems {
		t.Fatalf("cap(Items) = %d, want %d (resliced subagent items should be cloned)", cap(detail.Items), maxSubagentItems)
	}
}

func TestSessionQueueZerosPoppedSlotsAndNilsWhenEmpty(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	// Drain writes from the session so writeUser never blocks.
	go func() { _, _ = io.Copy(io.Discard, c2sR) }()
	t.Cleanup(func() {
		_ = c2sW.Close()
		_ = c2sR.Close()
		_ = s2cW.Close()
		_ = s2cR.Close()
	})

	s := newSession(pipeConn{Reader: s2cR, WriteCloser: c2sW, closeR: s2cR.Close}, sessionOptions{})
	t.Cleanup(func() { _ = s.Close() })

	// Put session into a busy turn with 2 queued payloads.
	s.mu.Lock()
	s.busy = true
	s.queue = []any{"payload-1", "payload-2"}
	backing := s.queue[:cap(s.queue)]
	s.mu.Unlock()

	resultMsg := json.RawMessage(`{"type":"result","subtype":"success","is_error":false}`)

	// First onResult pops index 0 and must nil backing[0].
	s.onResult(resultMsg)
	s.mu.Lock()
	w1 := s.writing
	qLen := len(s.queue)
	s.mu.Unlock()
	if w1 != nil {
		select {
		case <-w1:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for first queued write")
		}
	}
	if backing[0] != nil {
		t.Fatalf("backing[0] = %v, want nil after dequeue", backing[0])
	}
	if qLen != 1 {
		t.Fatalf("queue len = %d, want 1", qLen)
	}

	// Second onResult pops index 1, must nil backing[1], and must set s.queue = nil.
	s.onResult(resultMsg)
	s.mu.Lock()
	w2 := s.writing
	qNil := s.queue == nil
	s.mu.Unlock()
	if w2 != nil {
		select {
		case <-w2:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for second queued write")
		}
	}
	if backing[1] != nil {
		t.Fatalf("backing[1] = %v, want nil after final dequeue", backing[1])
	}
	if !qNil {
		t.Fatal("expected s.queue to be nil when empty")
	}
}

type pipeConn struct {
	io.Reader
	io.WriteCloser
	closeR func() error
}

func (p pipeConn) Close() error {
	_ = p.WriteCloser.Close()
	return p.closeR()
}

package cliagent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agent-desk/internal/agent"
)

func TestBuildCommandArgs(t *testing.T) {
	got := buildCommandArgs([]string{"--prompt"}, "hello world")
	if len(got) != 2 || got[0] != "--prompt" || got[1] != "hello world" {
		t.Fatalf("got %q", got)
	}
	got2 := buildCommandArgs([]string{"run", "--msg={prompt}", "--quiet"}, "fix bug")
	if len(got2) != 3 || got2[1] != "--msg=fix bug" {
		t.Fatalf("got %q", got2)
	}
}

func TestCLIDriverStreamsTurnsAndMaintainsHistory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture uses /bin/sh")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-zcode")
	body := "#!/bin/sh\necho \"line1: $*\"\necho \"line2: ok\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	events := make(chan agent.Event, 64)
	drv := &Driver{Name: "ZCode", Path: script, Args: []string{"--prompt"}}
	sess, err := drv.Start(context.Background(), agent.StartOptions{
		Cwd:     dir,
		OnEvent: func(ev agent.Event) { events <- ev },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if err := sess.Send(context.Background(), "hello zcode"); err != nil {
		t.Fatal(err)
	}

	waitTurn := func() (string, agent.Status) {
		var deltas strings.Builder
		timeout := time.After(5 * time.Second)
		for {
			select {
			case ev := <-events:
				switch e := ev.(type) {
				case agent.ItemDelta:
					deltas.WriteString(e.Delta)
				case agent.TurnEnded:
					return deltas.String(), e.Status
				}
			case <-timeout:
				t.Fatal("timed out waiting for cliagent turn")
			}
		}
	}

	out1, st1 := waitTurn()
	if st1 != agent.StatusDone {
		t.Fatalf("status = %v, want StatusDone", st1)
	}
	if !strings.Contains(out1, "--prompt hello zcode") || !strings.Contains(out1, "line2: ok") {
		t.Fatalf("unexpected streamed output: %q", out1)
	}

	// Second turn should carry prior conversation context automatically.
	if err := sess.Send(context.Background(), "follow up"); err != nil {
		t.Fatal(err)
	}
	out2, st2 := waitTurn()
	if st2 != agent.StatusDone {
		t.Fatalf("second status = %v, want StatusDone", st2)
	}
	if !strings.Contains(out2, "Previous conversation context:") || !strings.Contains(out2, "follow up") {
		t.Fatalf("expected multi-turn context in second turn, got %q", out2)
	}
}

func writeArgsScript(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture uses /bin/sh")
	}
	script := filepath.Join(t.TempDir(), "fake-cli")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"args: $*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

// A CLI with no way to ask or to stay read-only refuses Ask and Plan before
// anything runs, instead of running unattended in them.
func TestCLIDriverRefusesModesItCannotHold(t *testing.T) {
	script := writeArgsScript(t)
	drv := &Driver{Name: "Aider", Path: script, Args: []string{"--message"}}
	for _, opts := range []agent.StartOptions{
		{Permission: agent.PermissionAsk},
		{Permission: agent.PermissionEdit},
		{Permission: agent.PermissionPlan},
		{Permission: agent.PermissionAuto, PlanMode: true},
	} {
		if _, err := drv.Start(context.Background(), opts); !errors.Is(err, agent.ErrPermissionUnsupported) {
			t.Fatalf("start %+v = %v, want ErrPermissionUnsupported", opts, err)
		}
		if _, err := drv.Resume(context.Background(), "cli-x", opts); !errors.Is(err, agent.ErrPermissionUnsupported) {
			t.Fatalf("resume %+v = %v, want ErrPermissionUnsupported", opts, err)
		}
	}
	sess, err := drv.Start(context.Background(), agent.StartOptions{Permission: agent.PermissionAuto})
	if err != nil {
		t.Fatalf("auto start: %v", err)
	}
	_ = sess.Close()
}

// Each permission the CLI can be held to runs with its own arguments, and
// only those.
func TestCLIDriverRunsEachPermissionWithItsArguments(t *testing.T) {
	script := writeArgsScript(t)
	drv := &Driver{Name: "Aider", Path: script, Args: []string{"--message"}, PermissionArgs: map[agent.Permission][]string{
		agent.PermissionAuto: {"--yes-always"},
		agent.PermissionPlan: {"--read-only"},
	}}
	run := func(opts agent.StartOptions) string {
		t.Helper()
		events := make(chan agent.Event, 64)
		opts.Cwd = t.TempDir()
		opts.OnEvent = func(ev agent.Event) { events <- ev }
		sess, err := drv.Start(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		if err := sess.Send(context.Background(), "do it"); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		for {
			select {
			case ev := <-events:
				switch e := ev.(type) {
				case agent.ItemDelta:
					out.WriteString(e.Delta)
				case agent.TurnEnded:
					return out.String()
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no turn end")
			}
		}
	}
	if got := run(agent.StartOptions{Permission: agent.PermissionAuto}); got != "args: --yes-always --message do it" {
		t.Fatalf("auto ran with %q", got)
	}
	if got := run(agent.StartOptions{Permission: agent.PermissionEdit, PlanMode: true}); got != "args: --read-only --message do it" {
		t.Fatalf("plan ran with %q", got)
	}
	if _, err := drv.Start(context.Background(), agent.StartOptions{Permission: agent.PermissionAsk}); !errors.Is(err, agent.ErrPermissionUnsupported) {
		t.Fatalf("ask = %v", err)
	}
}

// A conversation resumed by a new process names its replies apart from
// those of the process before, which the transcript already holds.
func TestCLIDriverRepliesOfAResumedConversationHaveNewIDs(t *testing.T) {
	script := writeArgsScript(t)
	drv := &Driver{Path: script}
	firstID := func(s agent.Session, events chan agent.Event) string {
		t.Helper()
		if err := s.Send(context.Background(), "hi"); err != nil {
			t.Fatal(err)
		}
		for {
			select {
			case ev := <-events:
				if e, ok := ev.(agent.ItemStarted); ok {
					return e.Item.ID
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no reply")
			}
		}
	}
	var ids []string
	for range 2 {
		events := make(chan agent.Event, 64)
		sess, err := drv.Resume(context.Background(), "cli-same", agent.StartOptions{
			Cwd: t.TempDir(), Permission: agent.PermissionAuto, OnEvent: func(ev agent.Event) { events <- ev },
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, firstID(sess, events))
		_ = sess.Close()
	}
	if ids[0] == ids[1] {
		t.Fatalf("both processes' first reply is %q: the second would be dropped as seen", ids[0])
	}
}

func TestBuildPromptKeepsNewestHistoryInChronologicalOrder(t *testing.T) {
	huge := strings.Repeat("x", maxHistoryChars+500)
	s := &cliSession{
		history: []turnRecord{
			{user: "old-huge", reply: huge},
			{user: "recent-1", reply: "ans-1"},
			{user: "recent-2", reply: "ans-2"},
		},
	}
	got := s.buildPrompt("next question")
	if strings.Contains(got, "old-huge") {
		t.Fatalf("oversized oldest turn should be dropped, got len=%d", len(got))
	}
	idx1 := strings.Index(got, "User: recent-1\nAssistant: ans-1")
	idx2 := strings.Index(got, "User: recent-2\nAssistant: ans-2")
	idxCur := strings.Index(got, "Current user request:\nnext question")
	if idx1 < 0 || idx2 < 0 || idxCur < 0 || !(idx1 < idx2 && idx2 < idxCur) {
		t.Fatalf("unexpected chronological order in prompt:\n%s", got)
	}

	// If even the newest turn exceeds maxHistoryChars, omit the empty context header.
	s2 := &cliSession{
		history: []turnRecord{{user: "too-big", reply: huge}},
	}
	if got2 := s2.buildPrompt("just this"); got2 != "just this" {
		t.Fatalf("got %q, want bare request", got2)
	}
}

func TestCLIDriverStreamsLinesOverOneMiBWithoutTruncation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture uses /bin/sh")
	}
	dir := t.TempDir()
	payloadPath := filepath.Join(dir, "big.txt")
	longLine := strings.Repeat("A", (1<<20)+128*1024) // > 1 MiB single line
	wantBody := longLine + "\ntrailer-ok"
	if err := os.WriteFile(payloadPath, []byte(wantBody+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "fake-big")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat "+payloadPath+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	events := make(chan agent.Event, 64)
	drv := &Driver{Name: "BigCLI", Path: script}
	sess, err := drv.Start(context.Background(), agent.StartOptions{
		Cwd:        dir,
		Permission: agent.PermissionAuto,
		OnEvent:    func(ev agent.Event) { events <- ev },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if err := sess.Send(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}

	var deltas strings.Builder
	var completed string
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev := <-events:
			switch e := ev.(type) {
			case agent.ItemDelta:
				deltas.WriteString(e.Delta)
			case agent.ItemCompleted:
				completed = e.Item.Text
			case agent.TurnEnded:
				if e.Status != agent.StatusDone {
					t.Fatalf("status = %v (%s), want StatusDone", e.Status, e.Message)
				}
				if deltas.String() != wantBody {
					t.Fatalf("streamed len=%d, want len=%d (has trailer=%v)", deltas.Len(), len(wantBody), strings.HasSuffix(deltas.String(), "trailer-ok"))
				}
				if completed != wantBody {
					t.Fatalf("completed len=%d, want len=%d", len(completed), len(wantBody))
				}
				return
			}
		case <-timeout:
			t.Fatal("timed out waiting for >1MiB stream turn")
		}
	}
}

func TestCLIDriverCapsHistoryText(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture uses /bin/sh")
	}
	dir := t.TempDir()
	bigUTF8 := strings.Repeat("字", 2500) // 7500 bytes > maxHistoryChars (4000)
	payloadPath := filepath.Join(dir, "reply.txt")
	if err := os.WriteFile(payloadPath, []byte(bigUTF8+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "fake-cap")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat "+payloadPath+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	events := make(chan agent.Event, 64)
	drv := &Driver{Name: "CapCLI", Path: script}
	sess, err := drv.Start(context.Background(), agent.StartOptions{
		Cwd:        dir,
		Permission: agent.PermissionAuto,
		OnEvent:    func(ev agent.Event) { events <- ev },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if err := sess.Send(context.Background(), strings.Repeat("问", 2500)); err != nil {
		t.Fatal(err)
	}

	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-events:
			if te, ok := ev.(agent.TurnEnded); ok {
				if te.Status != agent.StatusDone {
					t.Fatalf("status = %v (%s), want StatusDone", te.Status, te.Message)
				}
				goto check
			}
		case <-timeout:
			t.Fatal("timed out waiting for TurnEnded")
		}
	}

check:
	cs := sess.(*cliSession)
	cs.mu.Lock()
	if len(cs.history) != 1 {
		cs.mu.Unlock()
		t.Fatalf("history len = %d, want 1", len(cs.history))
	}
	rec := cs.history[0]
	cs.mu.Unlock()

	if len(rec.user) > maxHistoryChars || !utf8.ValidString(rec.user) {
		t.Fatalf("history user not capped/valid: len=%d valid=%v", len(rec.user), utf8.ValidString(rec.user))
	}
	if len(rec.reply) > maxHistoryChars || !utf8.ValidString(rec.reply) {
		t.Fatalf("history reply not capped/valid: len=%d valid=%v", len(rec.reply), utf8.ValidString(rec.reply))
	}
}

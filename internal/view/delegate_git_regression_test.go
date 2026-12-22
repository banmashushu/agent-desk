package view

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/internal/orchestrator"
	"agent-desk/internal/session"
	"agent-desk/internal/store"
	"agent-desk/locales"
)

// These tests run the real session manager, orchestrator and git on
// temporary repositories, with fake agent drivers that record what they
// were started with and sent.

type recDriver struct{ opened chan *recSession }

type recSession struct {
	opts agent.StartOptions
	sent chan string
}

func (d *recDriver) Start(_ context.Context, o agent.StartOptions) (agent.Session, error) {
	r := &recSession{opts: o, sent: make(chan string, 8)}
	o.OnEvent(agent.SessionStarted{ProviderID: o.Cwd, Model: "local-fixture"})
	d.opened <- r
	return r, nil
}

func (d *recDriver) Resume(ctx context.Context, _ string, o agent.StartOptions) (agent.Session, error) {
	return d.Start(ctx, o)
}

func (r *recSession) Send(_ context.Context, text string) error { r.sent <- text; return nil }
func (r *recSession) Interrupt(context.Context) error           { return nil }
func (r *recSession) Close() error                              { return nil }
func (r *recSession) Respond(string, agent.Decision) error      { return nil }

// finish ends the session's turn with reply.
func (r *recSession) finish(id, reply string) {
	r.opts.OnEvent(agent.TurnStarted{TurnID: id})
	r.opts.OnEvent(agent.ItemCompleted{Item: agent.Item{ID: id + "-reply", Kind: agent.ItemAgent, Text: reply}})
	r.opts.OnEvent(agent.TurnEnded{Status: agent.StatusDone})
}

type deskHarness struct {
	repo          string
	git           gitx.Git
	manager       *session.Manager
	desk          *app.Desk
	parent        string
	claude, codex *recDriver
	parentAgent   *recSession
}

func (h *deskHarness) gitAt(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := h.tryGit(dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return out
}

func (h *deskHarness) tryGit(dir string, args ...string) (string, error) {
	cmd := exec.Command(h.git.Path, append([]string{"-c", "user.name=tester", "-c", "user.email=tester@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir, cmd.Env = dir, h.git.Env
	data, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(data)), err
}

func (h *deskHarness) wait(t *testing.T, id string, ok func(agent.Snapshot) bool) agent.Snapshot {
	t.Helper()
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(3 * time.Millisecond) {
		for _, s := range h.manager.Sessions() {
			if s.ID == id && ok(s) {
				return s
			}
		}
	}
	t.Fatal("the session never reached the expected state")
	return agent.Snapshot{}
}

func receive[T any](t *testing.T, ch chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("nothing arrived")
		var zero T
		return zero
	}
}

// openDesk starts a Claude parent session with env on a fresh repository
// holding src.txt, and sends it a first message.
func openDesk(t *testing.T, env []string) *deskHarness {
	t.Helper()
	exe, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	h := &deskHarness{
		repo:   t.TempDir(),
		git:    gitx.Git{Path: exe, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}},
		claude: &recDriver{make(chan *recSession, 8)},
		codex:  &recDriver{make(chan *recSession, 8)},
	}
	h.gitAt(t, h.repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(h.repo, "src.txt"), []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.gitAt(t, h.repo, "add", "src.txt")
	h.gitAt(t, h.repo, "commit", "-qm", "base")
	db, err := store.OpenSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.manager = session.NewManager(session.Options{Store: db, Drivers: map[agent.Provider]agent.Driver{agent.Claude: h.claude, agent.Codex: h.codex}, IdleTimeout: -1})
	t.Cleanup(h.manager.Close)
	wt := &gitx.Worktrees{Git: h.git, Root: filepath.Join(t.TempDir(), "children")}
	orch := orchestrator.New(orchestrator.Options{Sessions: h.manager, Worktrees: wt, After: func(time.Duration, func()) {}})
	chSrc := changes.New(h.git, time.Now)
	t.Cleanup(chSrc.Close)
	h.desk = app.NewDesk(h.manager, nil).WithWorktrees(wt).WithDelegator(orch).WithChanges(chSrc)
	if h.parent, err = h.desk.NewSession(app.NewSessionRequest{Provider: agent.Claude, Cwd: h.repo, Env: env}); err != nil {
		t.Fatal(err)
	}
	if err := h.desk.Send(h.parent, "private synthetic unrelated planning marker C-8821"); err != nil {
		t.Fatal(err)
	}
	h.parentAgent = receive(t, h.claude.opened)
	receive(t, h.parentAgent.sent)
	return h
}

func (h *deskHarness) completeParent(t *testing.T) agent.Snapshot {
	t.Helper()
	h.parentAgent.finish("p1", "Noted your planning marker.")
	return h.wait(t, h.parent, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone })
}

func TestDelegationKeepsTheParentsServiceRoute(t *testing.T) {
	env := []string{"ANTHROPIC_BASE_URL=https://fixture.invalid/project-a", "HTTPS_PROXY=http://proxy.invalid"}
	h := openDesk(t, env)
	h.completeParent(t)
	if _, err := h.desk.Delegate(h.parent, []agent.Provider{agent.Claude, agent.Codex}, "help with these items"); err != nil {
		t.Fatal(err)
	}
	same, other := receive(t, h.claude.opened), receive(t, h.codex.opened)
	if text := receive(t, same.sent); !strings.Contains(text, "C-8821") || !strings.Contains(text, "Noted your planning marker.") {
		t.Fatalf("hand-off lost the parent's conversation:\n%s", text)
	}
	if !slices.Equal(same.opts.Env, h.parentAgent.opts.Env) || !slices.Equal(same.opts.Env, env) {
		t.Fatalf("same-engine child env = %v, parent %v", same.opts.Env, h.parentAgent.opts.Env)
	}
	if want := []string{"HTTPS_PROXY=http://proxy.invalid"}; !slices.Equal(other.opts.Env, want) {
		t.Fatalf("cross-engine child env = %v, want %v", other.opts.Env, want)
	}
}

func TestDelegationIncludesTheReplyStillStreaming(t *testing.T) {
	h := openDesk(t, nil)
	h.parentAgent.opts.OnEvent(agent.TurnStarted{TurnID: "still-running"})
	h.parentAgent.opts.OnEvent(agent.ItemStarted{Item: agent.Item{ID: "stream", Kind: agent.ItemAgent}})
	h.parentAgent.opts.OnEvent(agent.ItemDelta{ID: "stream", Delta: "visible review findings LIVE-2846"})
	h.wait(t, h.parent, func(s agent.Snapshot) bool { return s.Live != nil && strings.Contains(s.Live.Text, "LIVE-2846") })
	if _, err := h.desk.Delegate(h.parent, []agent.Provider{agent.Codex}, "handle the findings just shown"); err != nil {
		t.Fatal(err)
	}
	text := receive(t, receive(t, h.codex.opened).sent)
	if !strings.Contains(text, "LIVE-2846") || !strings.Contains(text, "C-8821") {
		t.Fatalf("hand-off lacks the visible reply or the earlier message:\n%s", text)
	}
}

var reviewFileRE = regexp.MustCompile(`read-only file (\S+) \(`)

func TestCrossReviewGetsTheFixedChangesAndNotTheConversation(t *testing.T) {
	h := openDesk(t, nil)
	s := h.completeParent(t)
	base := h.gitAt(t, h.repo, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(h.repo, "src.txt"), []byte("CHANGED_FIXTURE\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.repo, "untracked.txt"), []byte("NEW_FIXTURE\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff, err := h.git.Changes(context.Background(), h.repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	m := NewModel(h.desk)
	m.launchCrossEngineReview(s, agent.Codex, diff.Files)
	review := receive(t, h.codex.opened)
	prompt := receive(t, review.sent)
	if strings.Contains(prompt, "C-8821") || strings.Contains(prompt, "Noted your planning marker.") {
		t.Fatalf("review task carries the parent's conversation:\n%s", prompt)
	}
	reviewed := h.gitAt(t, review.opts.Cwd, "rev-parse", "HEAD")
	if !strings.Contains(prompt, "git diff "+base+" "+reviewed) || !strings.Contains(prompt, "CHANGED_FIXTURE") || !strings.Contains(prompt, "NEW_FIXTURE") {
		t.Fatalf("review task does not name the changes:\n%s", prompt)
	}
	inPlace := h.gitAt(t, review.opts.Cwd, "diff", base, "HEAD")
	if !strings.Contains(inPlace, "CHANGED_FIXTURE") || !strings.Contains(inPlace, "NEW_FIXTURE") {
		t.Fatalf("the range the task names does not hold the changes: %q", inPlace)
	}
	match := reviewFileRE.FindStringSubmatch(prompt)
	if match == nil {
		t.Fatalf("review task names no patch file:\n%s", prompt)
	}
	fixed, err := os.ReadFile(match[1])
	if err != nil || !strings.Contains(string(fixed), "CHANGED_FIXTURE") || !strings.Contains(string(fixed), "NEW_FIXTURE") {
		t.Fatalf("patch file = %q, %v", fixed, err)
	}
	if info, err := os.Stat(match[1]); err != nil || info.Mode().Perm()&0o222 != 0 {
		t.Fatalf("patch file is writable: %v %v", info.Mode(), err)
	}
}

func TestCrossReviewOfLargeChangesStaysWithinTheTaskLimit(t *testing.T) {
	for _, size := range []int{64 << 10, 18 << 20} {
		h := openDesk(t, nil)
		s := h.completeParent(t)
		base := h.gitAt(t, h.repo, "rev-parse", "HEAD")
		line := "generated line of a large change\n"
		if err := os.WriteFile(filepath.Join(h.repo, "big.txt"), []byte(strings.Repeat(line, size/len(line))), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(h.repo, "src.txt"), []byte("SMALL_FIXTURE\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := h.desk.DelegateReview(s.ID, agent.Codex); err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		review := receive(t, h.codex.opened)
		prompt := receive(t, review.sent)
		if len(prompt) > 32<<10 || strings.Contains(prompt, line) {
			t.Fatalf("size %d: the task carries the large patch (%d bytes)", size, len(prompt))
		}
		reviewed := h.gitAt(t, review.opts.Cwd, "rev-parse", "HEAD")
		if !strings.Contains(prompt, "git diff --stat "+base+" "+reviewed) {
			t.Fatalf("size %d: no range to review:\n%s", size, prompt)
		}
		if stat := h.gitAt(t, review.opts.Cwd, "diff", "--stat", base, "HEAD"); !strings.Contains(stat, "big.txt") || !strings.Contains(stat, "src.txt") {
			t.Fatalf("size %d: reviewer's range lacks the changes: %q", size, stat)
		}
	}
}

var patchFileRE = regexp.MustCompile(`git apply --3way (\S+)\x60`)

func TestResolveWithAgentAppliesOnlyThePreviewedChanges(t *testing.T) {
	h := openDesk(t, nil)
	h.completeParent(t)
	if err := os.WriteFile(filepath.Join(h.repo, "scratch-draft.txt"), []byte("parent-only work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.desk.Delegate(h.parent, []agent.Provider{agent.Codex}, "change src"); err != nil {
		t.Fatal(err)
	}
	kidAgent := receive(t, h.codex.opened)
	receive(t, kidAgent.sent)
	var kid agent.Snapshot
	for _, s := range h.manager.Sessions() {
		if s.ParentID == h.parent {
			kid = s
		}
	}
	if err := os.WriteFile(filepath.Join(kid.Worktree, "src.txt"), []byte("child change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.gitAt(t, kid.Worktree, "commit", "-qam", "child task")
	kidAgent.finish("k1", "Changed src.")
	kid = h.wait(t, kid.ID, func(s agent.Snapshot) bool { return s.Status == agent.StatusDone })
	h.wait(t, h.parent, func(s agent.Snapshot) bool { return !s.AtWork() })
	// The user discards the draft and commits a clashing change meanwhile.
	if err := os.Remove(filepath.Join(h.repo, "scratch-draft.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.repo, "src.txt"), []byte("independent parent change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.gitAt(t, h.repo, "commit", "-qam", "parent update")
	// Drain what the parent's agent was sent about the child's result.
	for drained := false; !drained; {
		select {
		case <-h.parentAgent.sent:
		case <-time.After(300 * time.Millisecond):
			drained = true
		}
	}
	h.parentAgent.finish("p2", "Saw the result.")
	h.wait(t, h.parent, func(s agent.Snapshot) bool { return !s.AtWork() })

	m := NewModel(h.desk)
	tt := newTester(t, m)
	m.merge(kid)
	tt.Frame()
	if m.mergeConflict != kid.ID {
		t.Fatalf("merge did not report a conflict (mergeConflict=%q)", m.mergeConflict)
	}
	// A file the child's worktree gets after the conflict was reported is
	// not part of what clashed.
	if err := os.WriteFile(filepath.Join(kid.Worktree, "later-note.txt"), []byte("after the conflict\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(locales.MergeResolveWithAgent()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	prompt := receive(t, h.parentAgent.sent)
	if strings.Contains(prompt, "later-note") {
		t.Fatalf("the task grew past the conflict:\n%s", prompt)
	}
	if strings.Contains(prompt, kid.Branch) || !strings.Contains(prompt, "- src.txt") {
		t.Fatalf("resolve task:\n%s", prompt)
	}
	match := patchFileRE.FindStringSubmatch(prompt)
	if match == nil {
		t.Fatalf("resolve task names no patch:\n%s", prompt)
	}
	patch, err := os.ReadFile(match[1])
	if err != nil || strings.Contains(string(patch), "scratch-draft") || strings.Contains(string(patch), "later-note") || !strings.Contains(string(patch), "child change") {
		t.Fatalf("patch = %q, %v", patch, err)
	}
	// Doing as told brings in the child's src.txt change and nothing else.
	h.tryGit(h.repo, "apply", "--3way", match[1])
	status := h.gitAt(t, h.repo, "status", "--short")
	t.Logf("parent status after the instructed apply = %q", status)
	if strings.Contains(status, "scratch-draft") || strings.Contains(status, "later-note") || !strings.Contains(status, "src.txt") {
		t.Fatalf("parent status after the instructed apply = %q", status)
	}
	if _, err := os.Stat(filepath.Join(h.repo, "scratch-draft.txt")); !os.IsNotExist(err) {
		t.Fatal("the discarded draft came back")
	}
}

type failingCheck struct{ *fakeCore }

func (f failingCheck) CheckMergeChild(string) ([]string, error) { return nil, gitx.ErrPatchTooLarge }

func TestMergePreviewDoesNotCallAnUncheckedMergeClean(t *testing.T) {
	core := newFakeCore()
	child := agent.Snapshot{ID: "kid", ParentID: "s-claude", Title: "Impl", Provider: agent.Codex, Status: agent.StatusDone, Worktree: "/wt/kid", Branch: "agent-desk/impl", Base: "abc1234"}
	core.replace(append(core.Sessions(), child))
	core.changes = map[string]changes.Result{"kid": {State: changes.Ready, Changes: gitx.Changes{Files: []gitx.FileChange{{Path: "large.txt", Status: "added", Added: 1}}}}}
	m := NewModel(failingCheck{core})
	m.Refresh()
	m.selected = "s-claude"
	tt := newTester(t, m)
	if err := tt.Click(locales.MergeChild() + " Impl"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if tt.HasText(locales.MergeCheckClean()) || !tt.HasText(locales.MergeCheckFailed()) {
		t.Fatalf("preview texts = %q", tt.Texts())
	}
}

type dispatchFunc func(string, orchestrator.CreateRequest) (orchestrator.CreateResult, error)

func (f dispatchFunc) Delegate(parent string, req orchestrator.CreateRequest) (orchestrator.CreateResult, error) {
	return f(parent, req)
}

func TestCrossReviewIsFrozenWhenTheReviewIsAskedFor(t *testing.T) {
	for _, large := range []bool{false, true} {
		h := openDesk(t, nil)
		h.completeParent(t)
		src, big := filepath.Join(h.repo, "src.txt"), filepath.Join(h.repo, "large.txt")
		if err := os.WriteFile(src, []byte("SELECTED_TEXT\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if large {
			if err := os.WriteFile(big, []byte(strings.Repeat("generated row\n", 1450000)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		wt := &gitx.Worktrees{Git: h.git, Root: filepath.Join(t.TempDir(), "children")}
		orch := orchestrator.New(orchestrator.Options{Sessions: h.manager, Worktrees: wt, After: func(time.Duration, func()) {}})
		var prompt string
		// An editor saves between the review being asked for and the
		// reviewer's worktree being cut.
		d := h.desk.WithWorktrees(wt).WithDelegator(dispatchFunc(func(parent string, req orchestrator.CreateRequest) (orchestrator.CreateResult, error) {
			prompt = req.Prompt
			if err := os.WriteFile(src, []byte("LATER_SAVE\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if large {
				_ = os.Remove(big)
			}
			return orch.Delegate(parent, req)
		}))
		if err := d.DelegateReview(h.parent, agent.Codex); err != nil {
			t.Fatalf("large=%v: %v", large, err)
		}
		review := receive(t, h.codex.opened)
		receive(t, review.sent)
		if got := h.gitAt(t, review.opts.Cwd, "show", "HEAD:src.txt"); got != "SELECTED_TEXT" {
			t.Fatalf("large=%v: reviewer's worktree holds %q", large, got)
		}
		if _, err := h.tryGit(review.opts.Cwd, "cat-file", "-e", "HEAD:large.txt"); large && err != nil {
			t.Fatal("the large file left the review")
		}
		head := h.gitAt(t, review.opts.Cwd, "rev-parse", "HEAD")
		if !strings.Contains(prompt, head) {
			t.Fatalf("large=%v: the task does not name the reviewed commit %s:\n%s", large, head, prompt)
		}
		if m := reviewFileRE.FindStringSubmatch(prompt); m != nil {
			fixed, err := os.ReadFile(m[1])
			if err != nil || !strings.Contains(string(fixed), "SELECTED_TEXT") || strings.Contains(string(fixed), "LATER_SAVE") {
				t.Fatalf("patch file = %q, %v", fixed, err)
			}
		} else if !large {
			t.Fatal("small review has no patch file")
		}
	}
}

func TestRefusedReviewLeavesNoPatchFile(t *testing.T) {
	h := openDesk(t, nil)
	h.completeParent(t)
	if err := os.WriteFile(filepath.Join(h.repo, "src.txt"), []byte("to review\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	refused := errors.New("refused")
	d := h.desk.WithDelegator(dispatchFunc(func(string, orchestrator.CreateRequest) (orchestrator.CreateResult, error) {
		return orchestrator.CreateResult{}, refused
	}))
	if err := d.DelegateReview(h.parent, agent.Codex); !errors.Is(err, refused) {
		t.Fatalf("DelegateReview = %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(tmp, "agent-desk-review-*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestConflictDialogUsesTheClashingPatchAndCancelRemovesIt(t *testing.T) {
	for _, resolve := range []bool{true, false} {
		core := newFakeCore()
		child := agent.Snapshot{ID: "kid-1", ParentID: "s-claude", Title: "Fix parser", Provider: agent.Codex, Status: agent.StatusDone, Worktree: "/wt/kid-1", Branch: "agent-desk/fix-parser-1"}
		core.replace(append(core.Sessions(), child))
		dir := t.TempDir()
		path := filepath.Join(dir, "held", "changes.patch")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("diff --git a/src.txt b/src.txt\n"), 0o400); err != nil {
			t.Fatal(err)
		}
		core.mergeErr = &app.ConflictPatch{ChildID: "kid-1", Path: path, Files: []string{"src.txt"}}
		m := NewModel(core)
		tt := newTester(t, m)
		m.merge(child)
		tt.Frame()
		label := locales.QuitCancel()
		if resolve {
			label = locales.MergeResolveWithAgent()
		}
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		_, statErr := os.Stat(path)
		sent := core.sentMessages()
		if resolve {
			if len(sent) != 1 || !strings.Contains(sent[0].text, path) || !strings.Contains(sent[0].text, "- src.txt") || statErr != nil {
				t.Fatalf("resolve sent %+v, patch file %v", sent, statErr)
			}
		} else if len(sent) != 0 || !os.IsNotExist(statErr) {
			t.Fatalf("cancel sent %+v, patch file still there: %v", sent, statErr)
		}
	}
}

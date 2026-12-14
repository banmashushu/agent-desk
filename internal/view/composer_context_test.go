package view

import (
	"slices"
	"testing"

	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestComposerContextBarShowsTargetAndSendingBadgeForAttachments(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = "/tmp/agent-desk"
	sessions[0].Repo = "/tmp/agent-desk"
	sessions[0].Title = "Main Desk Chat"
	sessions[1].Cwd = "/tmp/gode"
	sessions[1].Repo = "/tmp/gode"
	sessions[1].Title = "PR Label Fix"
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)

	// Identity bar shows the current project name and session title even when draft is empty.
	if !tt.HasText("agent-desk") || !tt.HasText("· Main Desk Chat") {
		t.Fatalf("expected composer context bar to show project and session title; texts=%v", tt.Texts())
	}
	// Move draft button and attachment destination cue stay hidden when draft is empty.
	if tt.HasText(locales.ComposerMoveDraft()) {
		t.Fatalf("did not expect Move draft button when composer is empty")
	}
	if tt.HasText(locales.ComposerTargetSendingTo("agent-desk")) {
		t.Fatalf("did not expect attachment sending cue when nothing is attached")
	}

	// Attaching a screenshot surfaces both the explicit destination cue and Move draft button.
	m.attached[sessions[0].ID] = []string{"/tmp/pr-screenshot.png"}
	tt.Frame()
	if !tt.HasText(locales.ComposerTargetSendingTo("agent-desk")) {
		t.Fatalf("expected Sending to agent-desk badge when screenshot is attached; texts=%v", tt.Texts())
	}
	if !tt.HasText(locales.ComposerMoveDraft()) {
		t.Fatalf("expected Move draft button when screenshot is attached; texts=%v", tt.Texts())
	}
}

func TestComposerMoveDraftTransfersTextAttachmentsAndPastesToTarget(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = "/tmp/agent-desk"
	sessions[0].Repo = "/tmp/agent-desk"
	sessions[0].Title = "Main Desk Chat"
	sessions[1].Cwd = "/tmp/gode"
	sessions[1].Repo = "/tmp/gode"
	sessions[1].Title = "Gode PR Review"
	core.replace(sessions)

	m := NewModel(core)
	srcID := sessions[0].ID
	dstID := sessions[1].ID

	// Seed destination with an existing short note so merge + paste offset adjustment is tested.
	*m.draft(dstID) = "existing"
	m.attached[dstID] = []string{"/tmp/existing.png"}

	// Seed source with mistyped message, screenshot, and collapsed paste block.
	*m.draft(srcID) = "并且不能改标签"
	m.attached[srcID] = []string{"/tmp/gode-pr.png", "/tmp/existing.png"}
	m.pastedBlocks[srcID] = []pastedBlock{{ID: "pb-1", Text: "long log", At: 2, Lines: 5, Runes: 8}}

	tt := newTester(t, m)
	if err := tt.Click(locales.ComposerMoveDraft()); err != nil {
		t.Fatalf("click Move draft: %v", err)
	}
	tt.Frame()
	if err := tt.Click("gode Gode PR Review"); err != nil {
		t.Fatalf("click destination session row: %v", err)
	}
	tt.Frame()

	// Active selection moved to destination.
	if m.selected != dstID {
		t.Fatalf("selected = %q, want %q", m.selected, dstID)
	}
	// Source composer is cleared completely.
	if got := *m.draft(srcID); got != "" {
		t.Fatalf("source draft = %q, want empty", got)
	}
	if len(m.attached[srcID]) != 0 || len(m.pastedBlocks[srcID]) != 0 {
		t.Fatalf("source attachments/pastes not cleared: files=%v pastes=%v", m.attached[srcID], m.pastedBlocks[srcID])
	}
	// Destination received merged text, deduplicated attachments, and re-offset paste block.
	wantText := "existing\n\n并且不能改标签"
	if got := *m.draft(dstID); got != wantText {
		t.Fatalf("dest draft = %q, want %q", got, wantText)
	}
	wantFiles := []string{"/tmp/existing.png", "/tmp/gode-pr.png"}
	if !slices.Equal(m.attached[dstID], wantFiles) {
		t.Fatalf("dest attached = %v, want %v", m.attached[dstID], wantFiles)
	}
	wantAt := len("existing\n\n") + 2
	if len(m.pastedBlocks[dstID]) != 1 || m.pastedBlocks[dstID][0].At != wantAt {
		t.Fatalf("dest pastedBlocks = %+v, want At=%d", m.pastedBlocks[dstID], wantAt)
	}
}

func TestMoveDraftToSplitPartnerFocusesSplitComposer(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = "/tmp/agent-desk"
	sessions[1].Cwd = "/tmp/gode"
	core.replace(sessions)

	m := NewModel(core)
	m.splitID = sessions[1].ID
	*m.draft(sessions[0].ID) = "move to split"

	if !m.moveDraftToSession(sessions[0].ID, sessions[1].ID) {
		t.Fatal("expected moveDraftToSession to succeed")
	}
	if m.selected != sessions[0].ID {
		t.Fatalf("primary selection changed to %q when targeting open split pane", m.selected)
	}
	if !m.splitFocusRight || !m.focusSplitComposer {
		t.Fatalf("expected split pane to receive focus: splitFocusRight=%v focusSplitComposer=%v", m.splitFocusRight, m.focusSplitComposer)
	}
	if got := *m.draft(sessions[1].ID); got != "move to split" {
		t.Fatalf("split draft = %q, want %q", got, "move to split")
	}
}

func TestProjectAccentDeterministic(t *testing.T) {
	tk := theme.Default().Tokens(false)
	a1 := projectAccent(tk, "/tmp/agent-desk")
	a2 := projectAccent(tk, "/tmp/agent-desk/")
	if a1.dot != a2.dot || a1.bg != a2.bg || a1.border != a2.border {
		t.Fatalf("projectAccent not deterministic across cleaned paths: %+v vs %+v", a1, a2)
	}
	empty := projectAccent(tk, "")
	if empty.dot != tk.TextTertiary {
		t.Fatalf("empty project accent dot = %v, want TextTertiary", empty.dot)
	}
	dark := theme.Default().Tokens(true)
	d := projectAccent(dark, "/tmp/gode")
	if d.dot == dark.BgContainer {
		t.Fatal("unexpected zero accent")
	}
}

func TestUserMessageRetractAndForwardInterruptsBusyTurnAndMovesPayload(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = "/tmp/agent-desk"
	sessions[0].Repo = "/tmp/agent-desk"
	sessions[0].Title = "Main Desk Chat"
	sessions[0].Status = agent.StatusWorking
	sessions[0].Items = []agent.Item{
		{ID: "u-old", Kind: agent.ItemUser, Text: "old prompt"},
		{ID: "a-old", Kind: agent.ItemAgent, Text: "done"},
		{ID: "u-mistake", Kind: agent.ItemUser, Text: "并且不能改标签", Files: []string{"/tmp/pr-shot.png"}},
	}
	sessions[1].Cwd = "/tmp/gode"
	sessions[1].Repo = "/tmp/gode"
	sessions[1].Title = "Gode PR Review"
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)

	// Clicking retract-and-forward on the latest user message while busy interrupts src and moves text + image to dst.
	if err := tt.Click(locales.MsgRetractForward() + " u-mistake"); err != nil {
		t.Fatalf("click retract-and-forward button: %v", err)
	}
	tt.Frame()
	if err := tt.Click("gode Gode PR Review"); err != nil {
		t.Fatalf("click target session row: %v", err)
	}
	tt.Frame()

	if got := core.control().interrupts; !slices.Equal(got, []string{sessions[0].ID}) {
		t.Fatalf("interrupts = %v, want [%s]", got, sessions[0].ID)
	}
	if m.selected != sessions[1].ID {
		t.Fatalf("selected = %q, want %q", m.selected, sessions[1].ID)
	}
	if got := *m.draft(sessions[1].ID); got != "并且不能改标签" {
		t.Fatalf("target draft = %q, want 并且不能改标签", got)
	}
	if got := m.attached[sessions[1].ID]; !slices.Equal(got, []string{"/tmp/pr-shot.png"}) {
		t.Fatalf("target attached = %v, want [/tmp/pr-shot.png]", got)
	}
}

func TestUserMessageForwardOnIdleOrEarlierMessageDoesNotInterrupt(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = "/tmp/agent-desk"
	sessions[0].Repo = "/tmp/agent-desk"
	sessions[0].Status = agent.StatusDone
	sessions[0].Items = []agent.Item{
		{ID: "u-img-only", Kind: agent.ItemUser, Text: "", Files: []string{"/tmp/only-shot.png"}},
	}
	sessions[1].Cwd = "/tmp/gode"
	sessions[1].Repo = "/tmp/gode"
	sessions[1].Title = "Gode PR Review"
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)

	// Even an image-only user message offers Forward and moves the image without interrupting.
	if err := tt.Click(locales.MsgForward() + " u-img-only"); err != nil {
		t.Fatalf("click forward on image-only message: %v", err)
	}
	tt.Frame()
	if err := tt.Click("gode Gode PR Review"); err != nil {
		t.Fatalf("click target session row: %v", err)
	}
	tt.Frame()

	if got := core.control().interrupts; len(got) != 0 {
		t.Fatalf("unexpected interrupts on idle session: %v", got)
	}
	if got := m.attached[sessions[1].ID]; !slices.Equal(got, []string{"/tmp/only-shot.png"}) {
		t.Fatalf("target attached = %v, want [/tmp/only-shot.png]", got)
	}
}

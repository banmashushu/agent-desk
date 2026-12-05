package view

import (
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestM2GroupDiscussionMultiRoundSummaryAndCreateTask(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)

	// Open Group Discussion from sidebar nav.
	if err := tt.Click(locales.DiscussionNavTitle()); err != nil {
		t.Fatalf("click Group Discussion nav: %v", err)
	}
	if !m.discussion.open || len(m.discussion.members) < 2 {
		t.Fatalf("discussion not opened with >=2 members: open=%v members=%d", m.discussion.open, len(m.discussion.members))
	}

	// Set topic and start read-only discussion.
	m.discussion.topic = "Should we split the agent host into a daemon?"
	m.discussion.cwd = "/tmp"
	tt.Frame()
	if err := tt.Click(locales.DiscussionStart()); err != nil {
		t.Fatalf("click Start Discussion: %v", err)
	}
	tt.Frame()

	if !m.discussion.started || m.discussion.round != 1 {
		t.Fatalf("discussion did not start: started=%v round=%d problem=%q", m.discussion.started, m.discussion.round, m.discussion.problem)
	}
	// Verify every participant was requested in read-only Plan mode.
	if len(core.requests) != len(m.discussion.members) {
		t.Fatalf("created requests = %d, want %d", len(core.requests), len(m.discussion.members))
	}
	for i, req := range core.requests {
		if req.Permission != agent.PermissionPlan {
			t.Fatalf("request %d permission = %q, want %q", i, req.Permission, agent.PermissionPlan)
		}
	}

	// Simulate Round 1 replies from both participants.
	sessions := core.Sessions()
	for i := range sessions {
		for _, mem := range m.discussion.members {
			if sessions[i].ID == mem.sessionID {
				sessions[i].Status = agent.StatusDone
				sessions[i].Items = append(sessions[i].Items, agent.Item{
					ID:   "r1-" + mem.id,
					Kind: agent.ItemAgent,
					Text: "Round 1 proposal from " + mem.displayName(),
				})
			}
		}
	}
	core.replace(sessions)
	m.Refresh()
	tt.Frame()

	for _, mem := range m.discussion.members {
		want := "Round 1 proposal from " + mem.displayName()
		if !tt.HasText(want) {
			t.Fatalf("missing round 1 output %q", want)
		}
	}

	// Trigger Cross-Critique Round 2.
	if err := tt.Click(locales.DiscussionNextRound()); err != nil {
		t.Fatalf("click Cross-Critique Round: %v", err)
	}
	if m.discussion.round != 2 {
		t.Fatalf("round = %d, want 2", m.discussion.round)
	}

	// Targeted @mention follow-up routes only to the first member.
	first := m.discussion.members[0]
	beforeSent := len(core.sentMessages())
	m.discussion.followUp = "@" + first.role + " what about Windows named pipes?"
	m.sendDiscussionFollowUp()
	afterSent := core.sentMessages()
	if len(afterSent)-beforeSent != 1 {
		t.Fatalf("targeted follow-up sent %d messages, want 1", len(afterSent)-beforeSent)
	}

	// Synthesize Moderator Summary and click Create Task from Conclusion.
	m.runDiscussionSummary()
	mod, _ := m.discussionModerator()
	sessions = core.Sessions()
	for i := range sessions {
		if sessions[i].ID == mod.sessionID {
			sessions[i].Status = agent.StatusDone
			// Append agent replies until summaryIdx is populated.
			agentCount := 0
			for _, it := range sessions[i].Items {
				if it.Kind == agent.ItemAgent {
					agentCount++
				}
			}
			for agentCount < m.discussion.summaryIdx {
				sessions[i].Items = append(sessions[i].Items, agent.Item{Kind: agent.ItemAgent, Text: "prior reply"})
				agentCount++
			}
			sessions[i].Items = append(sessions[i].Items, agent.Item{
				ID:   "sum-1",
				Kind: agent.ItemAgent,
				Text: "Consensus: Use Unix socket + NDJSON RPC daemon with event replay.",
			})
		}
	}
	core.replace(sessions)
	m.Refresh()
	tt.Frame()

	if !tt.HasText(locales.DiscussionSummaryTitle()) || !tt.HasText(locales.DiscussionCreateTask()) {
		t.Fatalf("summary card or Create Task CTA missing: %q", strings.Join(tt.Texts(), " | "))
	}
	if err := tt.Click(locales.DiscussionCreateTask()); err != nil {
		t.Fatalf("click Create Task from Conclusion: %v", err)
	}
	if m.discussion.open {
		t.Fatal("discussion should close after Create Task from Conclusion")
	}
	if !m.newSession.open {
		t.Fatal("expected new session draft to open")
	}
	draft := *m.draft(draftSessionID)
	if !strings.Contains(draft, "Consensus: Use Unix socket + NDJSON RPC daemon") {
		t.Fatalf("new task draft missing discussion summary: %q", draft)
	}
}

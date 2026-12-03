package view

import (
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestStepsCardRendersAndTogglesCollapse(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusWorking
	sessions[0].Steps = []agent.Step{
		{Title: "Locate download-center PR", Status: agent.StepDone},
		{Title: "Compare merge conflict diff", Status: agent.StepInProgress},
		{Title: "Summarize logic changes", Status: agent.StepPending},
	}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)

	if !tt.HasText(locales.StepsProgress("1", "3")) {
		t.Fatalf("missing steps header: %q", tt.Texts())
	}
	if !tt.HasText("Locate download-center PR") || !tt.HasText("Compare merge conflict diff") || !tt.HasText("Summarize logic changes") {
		t.Fatalf("missing step rows: %q", tt.Texts())
	}

	// Collapse shows active step inline and hides non-active steps.
	if err := tt.Click(locales.StepsToggle()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("Summarize logic changes") {
		t.Fatalf("pending step should hide when collapsed: %q", tt.Texts())
	}
	if !tt.HasText("· Compare merge conflict diff") {
		t.Fatalf("collapsed header should preview active step: %q", tt.Texts())
	}
}

func TestStepsCardDoesNotSpinWhenSessionIdle(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusIdle
	sessions[0].Steps = []agent.Step{
		{Title: "Read Slack thread", Status: agent.StepDone},
		{Title: "Trace git blame", Status: agent.StepInProgress},
	}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)
	if !tt.HasText(locales.StepsProgress("1", "2")) || !tt.HasText("Trace git blame") {
		t.Fatalf("idle steps card did not render: %q", tt.Texts())
	}
}

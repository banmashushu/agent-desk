package view

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/locales"
)

func TestOnboardingFirstRunWalkthroughAndPersistence(t *testing.T) {
	r := newSettingsRig(t)
	r.core.sessions = nil
	r.m.Refresh()

	// Fresh install with no sessions and OnboardingDone=false auto-opens onboarding.
	r.m.MaybeOpenOnboarding()
	if !r.m.onboarding.open || r.m.onboarding.step != 0 {
		t.Fatalf("expected onboarding open at step 0, got open=%v step=%d", r.m.onboarding.open, r.m.onboarding.step)
	}

	tt := ui.NewTester(r.m.Root, 1280, 900)
	for _, want := range []string{
		locales.OnboardingTitle(),
		locales.OnboardingWelcomeHeadline(),
		"Claude Code",
		locales.OnboardingCliReady(),
		locales.OnboardingCliMissing(),
		locales.OnboardingStepCounter("1", "4"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("step 1 missing %q; texts=%q", want, tt.Texts())
		}
	}

	// Step 1 -> Step 2
	if err := tt.Click(locales.OnboardingNext()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if r.m.onboarding.step != 1 || !tt.HasText(locales.OnboardingSessionHeadline()) {
		t.Fatalf("expected step 2, got step=%d texts=%q", r.m.onboarding.step, tt.Texts())
	}

	// Step 2 -> Step 3
	if err := tt.Click(locales.OnboardingNext()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if r.m.onboarding.step != 2 || !tt.HasText(locales.OnboardingReviewHeadline()) {
		t.Fatalf("expected step 3, got step=%d texts=%q", r.m.onboarding.step, tt.Texts())
	}

	// Step 3 -> Step 4
	if err := tt.Click(locales.OnboardingNext()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if r.m.onboarding.step != 3 || !tt.HasText(locales.OnboardingPowerHeadline()) || !tt.HasText(locales.OnboardingFinishStart()) {
		t.Fatalf("expected step 4, got step=%d texts=%q", r.m.onboarding.step, tt.Texts())
	}

	// Clicking "Start First Session" closes onboarding, persists OnboardingDone, and opens draft new session.
	if err := tt.Click(locales.OnboardingFinishStart()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if r.m.onboarding.open {
		t.Fatal("onboarding modal should close after finishing")
	}
	if !r.store.Get().OnboardingDone {
		t.Fatal("OnboardingDone should be persisted in settings store")
	}
	if !r.m.newSession.open || r.m.selected != draftSessionID {
		t.Fatalf("expected draft new session to open, got open=%v selected=%q", r.m.newSession.open, r.m.selected)
	}

	// Subsequent launch does not auto-open onboarding again.
	r.m.MaybeOpenOnboarding()
	if r.m.onboarding.open {
		t.Fatal("onboarding should not auto-open once OnboardingDone is true")
	}
}

func TestOnboardingSkipsAutoOpenForExistingUsersAndCanReopenManually(t *testing.T) {
	r := newSettingsRig(t)
	// Existing user already has sessions -> do not pop up automatically.
	r.m.MaybeOpenOnboarding()
	if r.m.onboarding.open {
		t.Fatal("onboarding should not auto-open when sessions already exist")
	}

	// User can still open it manually from the sidebar footer button.
	tt := ui.NewTester(r.m.Root, 1280, 900)
	if err := tt.Click(locales.OnboardingOpen()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !r.m.onboarding.open {
		t.Fatal("expected onboarding modal to open on manual click")
	}

	// Skipping persists OnboardingDone and closes cleanly.
	if err := tt.Click(locales.OnboardingSkip()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if r.m.onboarding.open {
		t.Fatal("expected onboarding modal to close after Skip")
	}
	if !r.store.Get().OnboardingDone {
		t.Fatal("expected Skip to persist OnboardingDone=true")
	}
}

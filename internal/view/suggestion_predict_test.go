package view

import (
	"context"
	"errors"
	"testing"

	"agent-desk/internal/agent"
)

// syncModel returns a model over core whose background work and posts run
// at once, so a test can count predictor calls frame by frame.
func syncModel(core *fakeCore) *Model {
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	return m
}

// finishedCodexSession turns the fake's Codex session into a finished turn
// with a reply, so its composer would show ghost text.
func finishedCodexSession(core *fakeCore) {
	sessions := core.Sessions()
	sessions[1].Status = agent.StatusDone
	sessions[1].Live = nil
	sessions[1].Items = append(sessions[1].Items,
		agent.Item{ID: "c2", Kind: agent.ItemAgent, Text: "Fixed the CSV export quoting."})
	core.replace(sessions)
}

func TestGhostTextCodexSessionNeverReachesClaudePredictor(t *testing.T) {
	core := newFakeCore()
	finishedCodexSession(core)
	m := syncModel(core)

	calls := map[agent.Provider]int{}
	counting := func(p agent.Provider) Predictor {
		return func(context.Context, string, []string) (string, error) {
			calls[p]++
			return "Run the tests again", nil
		}
	}
	m.SetPredictors(map[agent.Provider]Predictor{
		agent.Claude:      counting(agent.Claude),
		agent.Antigravity: counting(agent.Antigravity),
	})
	m.Select("s-codex")
	tt := newTester(t, m)
	for range 3 {
		tt.Frame()
	}
	if len(calls) != 0 {
		t.Fatalf("Codex session sent its conversation to other providers: %v", calls)
	}

	// The Claude session does use its own provider's predictor.
	m.Select("s-claude")
	tt.Frame()
	if calls[agent.Claude] != 1 || calls[agent.Antigravity] != 0 {
		t.Fatalf("Claude session predictor calls = %v, want only claude:1", calls)
	}
}

func TestGhostTextFailedPredictionIsNotRetriedEveryFrame(t *testing.T) {
	cases := map[string]func() (string, error){
		"error":        func() (string, error) { return "", errors.New("cli failed") },
		"empty output": func() (string, error) { return "  \n", nil },
	}
	for name, result := range cases {
		t.Run(name, func(t *testing.T) {
			core := newFakeCore()
			m := syncModel(core)
			calls := 0
			m.SetPredictors(map[agent.Provider]Predictor{
				agent.Claude: func(context.Context, string, []string) (string, error) {
					calls++
					return result()
				},
			})
			m.Select("s-claude")
			tt := newTester(t, m)
			for range 5 {
				tt.Frame()
			}
			if calls != 1 {
				t.Fatalf("predictor ran %d times over 6 frames of one turn, want 1", calls)
			}

			// A new turn is new state: it gets one fresh attempt.
			sessions := core.Sessions()
			sessions[0].Items = append(sessions[0].Items,
				agent.Item{ID: "6", Kind: agent.ItemUser, Text: "Now add a test"},
				agent.Item{ID: "7", Kind: agent.ItemAgent, Text: "Added the test."})
			core.replace(sessions)
			m.Refresh()
			for range 5 {
				tt.Frame()
			}
			if calls != 2 {
				t.Fatalf("predictor ran %d times after a new turn, want 2", calls)
			}
		})
	}
}

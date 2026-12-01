package view

import (
	"context"
	"maps"

	"agent-desk/internal/agent"
)

// Predictor guesses the user's next prompt from an excerpt of a session's
// conversation. env is the session's project environment, which the
// predictor adds to its own as the session's agent does. It runs off the
// main thread.
type Predictor func(ctx context.Context, prompt string, env []string) (string, error)

// SetPredictors installs the background next-prompt predictors for composer
// ghost text, keyed by the provider whose agent runs each one. A session's
// conversation is private to the agent it already uses, so it only ever goes
// to the predictor of its own provider; a provider with none gets the local
// suggestion only.
func (m *Model) SetPredictors(p map[agent.Provider]Predictor) {
	m.predictors = maps.Clone(p)
}

// predictorFor returns the predictor of s's own provider, or nil when that
// provider has none. There is no fallback to another provider's predictor.
func (m *Model) predictorFor(s agent.Snapshot) Predictor {
	return m.predictors[s.Provider]
}

// predictorEnv is the project environment s's agent runs with. A project
// may point its agent at another account or endpoint, and a prediction
// carries the conversation, so it goes the same way.
func (m *Model) predictorEnv(s agent.Snapshot) []string {
	if env, ok := m.environmentFor(projectOf(s)); ok {
		return env.EnvList()
	}
	return nil
}

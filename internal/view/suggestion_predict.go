package view

import (
	"context"
	"maps"
	"slices"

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
	for _, st := range m.suggestions {
		if !st.tried && !st.loading && !st.dismissed {
			st.text = ""
		}
	}
}

// predictorFor returns the predictor of s's own provider, or nil when that
// provider has none. There is no fallback to another provider's predictor.
func (m *Model) predictorFor(s agent.Snapshot) Predictor {
	return m.predictors[s.Provider]
}

type sessionEnvKey struct {
	id, project string
}

// latchSessionEnvs captures the initial project environment for sessions whose
// snapshots did not carry an explicit Env slice (such as synthetic view tests),
// so subsequent edits to the project environment profile do not reroute them.
func (m *Model) latchSessionEnvs() {
	if m.settings.hooks == nil || m.settings.hooks.Environments == nil {
		return
	}
	if m.sessionEnvs == nil {
		m.sessionEnvs = map[sessionEnvKey][]string{}
	}
	for _, s := range m.sessions {
		if s.Env != nil {
			continue
		}
		proj := projectOf(s)
		if proj == "" {
			continue
		}
		key := sessionEnvKey{id: s.ID, project: proj}
		if _, ok := m.sessionEnvs[key]; ok {
			continue
		}
		if env, ok := m.environmentFor(proj); ok {
			m.sessionEnvs[key] = env.EnvList()
		} else {
			m.sessionEnvs[key] = []string{}
		}
	}
}

// predictorEnv is the environment s's agent actually runs with. A project
// may later be edited to point at another account or endpoint, so predictions
// always reuse the session's own saved environment instead of re-reading the
// mutable project profile.
func (m *Model) predictorEnv(s agent.Snapshot) []string {
	if s.Env != nil {
		return slices.Clone(s.Env)
	}
	if proj := projectOf(s); proj != "" {
		if env, ok := m.sessionEnvs[sessionEnvKey{id: s.ID, project: proj}]; ok {
			return slices.Clone(env)
		}
		if env, ok := m.environmentFor(proj); ok {
			return env.EnvList()
		}
	}
	return nil
}

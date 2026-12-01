package config

import "agent-desk/internal/agent"

// NewSessionPermission is how freely a new session of provider p in folder
// cwd works when nobody picked a permission for it: the saved project's
// permission when cwd is a project that sets one (fitted to what p
// offers), and otherwise the settings' default for p. The new-session
// dialog, Quick Ask and scheduled automations all start sessions this way.
func NewSessionPermission(s Settings, envs *Environments, p agent.Provider, cwd string) agent.Permission {
	if env, ok := envs.ByPath(cwd); ok && env.Permission != "" {
		return agent.FitPermission(p, env.Permission)
	}
	return s.Permission(p)
}

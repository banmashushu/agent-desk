package session

import (
	"context"
	"path/filepath"
	"slices"
	"time"

	"agent-desk/internal/agent"
)

const (
	skillsTTL     = 2 * time.Minute
	skillsTimeout = 15 * time.Second
)

type skillKey struct {
	provider agent.Provider
	cwd      string
}

type skillCache struct {
	skills    []agent.Skill
	fetchedAt time.Time
	fetching  bool
}

// Skills returns the skills known for provider p in cwd. The first call (or
// one after skillsTTL) refreshes them in the background; subscribers hear
// when they arrive.
func (m *Manager) Skills(p agent.Provider, cwd string) []agent.Skill {
	key := skillKey{provider: p, cwd: filepath.Clean(cwd)}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.skills == nil {
		m.skills = map[skillKey]*skillCache{}
	}
	c := m.skills[key]
	if c == nil {
		c = &skillCache{}
		m.skills[key] = c
	}
	lister, ok := m.opts.Drivers[p].(agent.SkillLister)
	if ok && !m.closed && !c.fetching && (c.fetchedAt.IsZero() || m.opts.Now().Sub(c.fetchedAt) >= skillsTTL) {
		c.fetching = true
		go m.fetchSkills(key, lister)
	}
	return slices.Clone(c.skills)
}

func (m *Manager) fetchSkills(key skillKey, lister agent.SkillLister) {
	ctx, cancel := context.WithTimeout(m.ctx, skillsTimeout)
	defer cancel()
	list, err := lister.Skills(ctx, key.cwd)
	m.mu.Lock()
	c := m.skills[key]
	if c != nil {
		c.fetching = false
		c.fetchedAt = m.opts.Now()
		if err == nil {
			c.skills = list
		}
	}
	m.mu.Unlock()
	if err != nil {
		m.opts.Logger.Debug("session: listing skills failed", "provider", key.provider, "error", err)
		return
	}
	m.changes.Notify()
}

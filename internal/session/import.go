package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

// ListExternal lists existing external CLI sessions across every configured
// provider that supports listing, excluding ones already tracked by agent-desk.
func (m *Manager) ListExternal(ctx context.Context) ([]agent.ExternalSession, error) {
	known := map[string]bool{}
	for _, sm := range m.opts.Store.List() {
		if sm.ProviderID != "" && !sm.Archived {
			known[string(sm.Provider)+":"+sm.ProviderID] = true
		}
	}
	var out []agent.ExternalSession
	for _, p := range m.Providers() {
		lister, ok := m.opts.Drivers[p].(agent.SessionLister)
		if !ok {
			continue
		}
		list, err := lister.ListExternal(ctx)
		if err != nil {
			m.opts.Logger.Debug("session: listing external sessions failed", "provider", p, "error", err)
			continue
		}
		for _, ext := range list {
			if ext.ProviderID == "" || !filepath.IsAbs(ext.Cwd) {
				continue
			}
			if known[string(ext.Provider)+":"+ext.ProviderID] {
				continue
			}
			out = append(out, ext)
		}
	}
	slices.SortFunc(out, func(a, b agent.ExternalSession) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ProviderID, b.ProviderID)
	})
	return out, nil
}

// Import creates an agent-desk session wired to resume an existing external
// CLI session (via ProviderID). If an active session with the same ProviderID
// already exists, its ID is returned.
func (m *Manager) Import(ext agent.ExternalSession) (string, error) {
	if _, ok := m.opts.Drivers[ext.Provider]; !ok {
		return "", fmt.Errorf("session: no driver for %q", ext.Provider)
	}
	if ext.ProviderID == "" {
		return "", errors.New("session: import needs a provider session ID")
	}
	if !filepath.IsAbs(ext.Cwd) {
		return "", fmt.Errorf("session: working directory %q is not absolute", ext.Cwd)
	}
	for _, sm := range m.opts.Store.List() {
		if !sm.Archived && sm.Provider == ext.Provider && sm.ProviderID == ext.ProviderID {
			return sm.ID, nil
		}
	}
	now := m.opts.Now()
	updated := ext.UpdatedAt
	if updated.IsZero() {
		updated = now
	}
	meta := store.SessionMeta{
		ID:         newID(),
		Title:      ext.Title,
		Provider:   ext.Provider,
		ProviderID: ext.ProviderID,
		Cwd:        filepath.Clean(ext.Cwd),
		Permission: agent.DefaultPermission(ext.Provider),
		Status:     agent.StatusIdle,
		CreatedAt:  now,
		UpdatedAt:  updated,
	}
	if err := m.opts.Store.Put(meta); err != nil {
		return "", fmt.Errorf("session: import: %w", err)
	}
	if m.add(meta, meta, nil) == nil {
		_ = m.opts.Store.Delete([]string{meta.ID})
		return "", fmt.Errorf("session: import: %w", agent.ErrClosed)
	}
	m.changes.Notify()
	return meta.ID, nil
}

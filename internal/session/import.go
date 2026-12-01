package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

const importHistoryTimeout = 15 * time.Second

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
	at := map[string]int{} // where each listed session is in out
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
			key := string(ext.Provider) + ":" + ext.ProviderID
			if known[key] {
				continue
			}
			if i, twice := at[key]; twice { // an agent may list a session twice
				if ext.UpdatedAt.After(out[i].UpdatedAt) {
					out[i] = ext
				}
				continue
			}
			at[key] = len(out)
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
	var hist agent.SessionHistory
	if loader, ok := m.opts.Drivers[ext.Provider].(agent.SessionHistoryLoader); ok {
		ctx, cancel := context.WithTimeout(m.ctx, importHistoryTimeout)
		h, err := loader.LoadExternalHistory(ctx, ext)
		cancel()
		if err != nil {
			m.opts.Logger.Debug("session: loading external history failed", "provider", ext.Provider, "id", ext.ProviderID, "error", err)
		} else {
			hist = h
		}
	}
	id := newID()
	// A loader may give only the newest of a long history: note how much it
	// left out, so a later sync counts the history from the same place.
	items, skipped := historyToAdd(0, 0, hist)
	if len(items) > 0 {
		log, err := m.opts.Store.OpenLog(id)
		if err == nil {
			for _, it := range items {
				if err := log.Append(it); err != nil {
					m.opts.Logger.Warn("session: writing imported transcript failed", "session", id, "error", err)
					break
				}
			}
			_ = log.Close()
		}
	}
	meta := store.SessionMeta{
		ID:             id,
		Title:          ext.Title,
		Provider:       ext.Provider,
		ProviderID:     ext.ProviderID,
		HistorySkipped: skipped,
		StepsJSON:      encodeStepsJSON(hist.Steps),
		Model:          hist.Model,
		Usage:          hist.Usage,
		Cwd:            filepath.Clean(ext.Cwd),
		Permission:     m.startPermission(ext.Provider),
		Status:         agent.StatusIdle,
		CreatedAt:      now,
		UpdatedAt:      updated,
	}
	if err := m.opts.Store.Put(meta); err != nil {
		return "", fmt.Errorf("session: import: %w", err)
	}
	if m.add(meta, meta, items) == nil {
		_ = m.opts.Store.Delete([]string{meta.ID})
		return "", fmt.Errorf("session: import: %w", agent.ErrClosed)
	}
	m.changes.Notify()
	return meta.ID, nil
}

// HydrateImported loads historical transcript and context usage for any active
// imported session (ProviderID != "") whose local transcript is still empty.
func (m *Manager) HydrateImported(ctx context.Context, provider agent.Provider) {
	loader, ok := m.opts.Drivers[provider].(agent.SessionHistoryLoader)
	if !ok {
		return
	}
	for _, sm := range m.opts.Store.List() {
		if ctx.Err() != nil {
			return
		}
		if sm.Archived || sm.Provider != provider || sm.ProviderID == "" {
			continue
		}
		a, err := m.actor(sm.ID)
		if err != nil {
			continue
		}
		snap := *a.published.Load()
		if len(snap.Items) > 0 && snap.Usage.ContextWindow > 0 {
			continue
		}
		hctx, cancel := context.WithTimeout(ctx, importHistoryTimeout)
		hist, err := loader.LoadExternalHistory(hctx, agent.ExternalSession{
			Provider:   sm.Provider,
			ProviderID: sm.ProviderID,
			Title:      sm.Title,
			Cwd:        sm.Cwd,
		})
		cancel()
		if err != nil || (len(hist.Items) == 0 && len(hist.Steps) == 0 && hist.Usage.ContextWindow == 0) {
			continue
		}
		_ = m.queue(sm.ID, cmdHydrate{hist: hist})
	}
}

// SyncSession reloads newer turns and context usage from the external CLI
// provider for an existing session.
func (m *Manager) SyncSession(ctx context.Context, sessionID string) error {
	a, err := m.actor(sessionID)
	if err != nil {
		return err
	}
	snap := *a.published.Load()
	if snap.Status.Busy() {
		return ErrBusy
	}
	var providerID string
	for _, sm := range m.opts.Store.List() {
		if sm.ID == sessionID {
			providerID = sm.ProviderID
			break
		}
	}
	if providerID == "" {
		return nil
	}
	loader, ok := m.opts.Drivers[snap.Provider].(agent.SessionHistoryLoader)
	if !ok {
		return nil
	}
	hctx, cancel := context.WithTimeout(ctx, importHistoryTimeout)
	hist, err := loader.LoadExternalHistory(hctx, agent.ExternalSession{
		Provider:   snap.Provider,
		ProviderID: providerID,
		Title:      snap.Title,
		Cwd:        snap.Cwd,
	})
	cancel()
	if err != nil {
		return err
	}
	return m.queue(sessionID, cmdHydrate{hist: hist, replace: true})
}

// historyToAdd is what of hist a session does not have yet: one with have
// items, after skipped its first import left out. A loader may give only
// the newest of a history; it is counted from its start all the same, so a
// history longer than the window brings what is new, and turns of the
// session's own the agent wrote into it do not come twice. It returns the
// items, and skipped, set by the first import, when have is 0.
func historyToAdd(have, skipped int, hist agent.SessionHistory) ([]agent.Item, int) {
	total := max(hist.Total, len(hist.Items))
	if have == 0 {
		skipped = total - len(hist.Items)
	}
	fresh := min(total-skipped-have, len(hist.Items))
	if fresh <= 0 {
		return nil, skipped
	}
	return hist.Items[len(hist.Items)-fresh:], skipped
}

// historyHave is how many of items the agent's own history has too: all
// but agent-desk's own notes.
func historyHave(items []agent.Item) int {
	n := 0
	for _, it := range items {
		if !localOnly(it) {
			n++
		}
	}
	return n
}

// localOnly reports whether only agent-desk has it. Only a task or a
// child's result can reach the agent, as the message that hands it over;
// every other note is agent-desk's alone, which also places the notes of
// transcripts written before notes were marked.
func localOnly(it agent.Item) bool {
	if it.Local {
		return true
	}
	return it.Kind == agent.ItemNote && it.Code != agent.NoteTask && it.Code != agent.NoteChildResult
}

// carrierNote is the note that stands for the message out hands the agent
// when only notes show it, as results or a task: the agent's history keeps
// that message once. It is -1 when there is no such note.
func carrierNote(items []agent.Item, out outgoing) int {
	if out.empty() {
		return -1
	}
	first := -1
	for i, it := range items {
		if it.Kind != agent.ItemNote {
			return -1
		}
		if first < 0 {
			first = i
		}
	}
	return first
}

// startPermission is how the user starts sessions of agent p.
func (m *Manager) startPermission(p agent.Provider) agent.Permission {
	if m.opts.StartPermission == nil {
		return agent.DefaultPermission(p)
	}
	return agent.FitPermission(p, m.opts.StartPermission(p))
}

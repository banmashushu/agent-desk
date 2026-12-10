package session

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

// ErrCannotFork is returned for a fork of a session whose agent keeps a
// conversation the copy could not take: its driver cannot fork it.
var ErrCannotFork = errors.New("session: this agent cannot fork its conversation")

// Fork creates a new top-level session branched from sessionID's conversation:
// its transcript is copied to the new session's log and, on its first turn,
// the driver forks the underlying provider session (thread/fork for Codex,
// --resume --fork-session for Claude).
func (m *Manager) Fork(sessionID string) (string, error) {
	src, err := m.actor(sessionID)
	if err != nil {
		return "", err
	}
	snap := *src.published.Load()
	if m.driver(snap.Provider) == nil {
		return "", fmt.Errorf("session: no driver for %q", snap.Provider)
	}
	// Read the source's stored ProviderID (or pending ForkFrom if the source
	// itself was forked and has not run a turn yet).
	var forkFrom string
	skipped := 0
	for _, sm := range m.opts.Store.List() {
		if sm.ID == sessionID {
			// The fork's history is a copy of the source's, so it counts
			// from where the source's import started.
			skipped = sm.HistorySkipped
			if sm.ProviderID != "" {
				forkFrom = sm.ProviderID
			} else {
				forkFrom = sm.ForkFrom
			}
			break
		}
	}
	if _, ok := m.driver(snap.Provider).(agent.Forker); forkFrom != "" && !ok {
		return "", ErrCannotFork
	}

	now := m.opts.Now()
	id := newID()
	items := slices.Clone(snap.Items)
	cleanupLog := func() {
		if len(items) == 0 {
			return
		}
		if err := m.opts.Store.Delete([]string{id}); err != nil {
			m.opts.Logger.Warn("session: cleaning up a failed fork failed", "session", id, "error", err)
		}
	}
	if len(items) > 0 {
		log, err := m.opts.Store.OpenLog(id)
		if err != nil {
			return "", fmt.Errorf("session: fork log: %w", err)
		}
		for _, it := range items {
			if err := log.Append(it); err != nil {
				_ = log.Close()
				cleanupLog()
				return "", fmt.Errorf("session: fork log: %w", err)
			}
		}
		if err := log.Close(); err != nil {
			cleanupLog()
			return "", fmt.Errorf("session: fork log: %w", err)
		}
	}

	title := snap.Title
	if title != "" {
		title += " (fork)"
	}
	meta := store.SessionMeta{
		ID:             id,
		Title:          title,
		Provider:       snap.Provider,
		Model:          snap.Model,
		ModelChoice:    snap.ModelChoice,
		Effort:         snap.Effort,
		ServiceTier:    snap.ServiceTier,
		ForkFrom:       forkFrom,
		Cwd:            snap.Cwd,
		HistorySkipped: skipped,
		Permission:     agent.FitPermission(snap.Provider, snap.Permission),
		// A fork of a session that plans, on its own or for a session
		// above it, plans too; its permission stays for when it stops.
		PlanMode:  snap.PlanMode,
		Repo:      snap.Repo,
		EnvText:   strings.Join(snap.Env, "\n"),
		Status:    agent.StatusIdle,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if m.add(meta, store.SessionMeta{}, items) == nil {
		cleanupLog()
		return "", fmt.Errorf("session: fork: %w", agent.ErrClosed)
	}
	m.changes.Notify()
	return id, nil
}

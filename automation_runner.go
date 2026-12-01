package main

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"agent-desk/internal/app"
	"agent-desk/internal/config"
)

type automationCore interface {
	NewSession(req app.NewSessionRequest) (string, error)
	Rename(sessionID, title string) error
	Send(sessionID, text string) error
}

// automationScheduler periodically evaluates saved cron automations and runs
// due jobs in isolated worktree sessions without blocking the UI thread.
type automationScheduler struct {
	store  *config.Automations
	core   automationCore
	logger *slog.Logger
	now    func() time.Time

	mu        sync.Mutex
	lastFired map[string]time.Time // automation ID -> minute truncated timestamp
}

func newAutomationScheduler(store *config.Automations, core automationCore, logger *slog.Logger) *automationScheduler {
	if logger == nil {
		logger = slog.Default()
	}
	return &automationScheduler{
		store:     store,
		core:      core,
		logger:    logger,
		now:       time.Now,
		lastFired: map[string]time.Time{},
	}
}

func (s *automationScheduler) run(ctx context.Context) {
	if s == nil || s.store == nil || s.core == nil {
		return
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tick(ctx, s.now())
		}
	}
}

func (s *automationScheduler) tick(ctx context.Context, t time.Time) {
	minute := t.Truncate(time.Minute)
	for _, item := range s.store.List() {
		if !item.Enabled {
			continue
		}
		cs, err := config.ParseCron(item.Schedule)
		if err != nil || !cs.Matches(minute) {
			continue
		}
		if !s.claimMinute(item.ID, minute) {
			continue
		}
		go func(job config.Automation) {
			if _, err := s.RunJob(ctx, job); err != nil {
				s.logger.Warn("scheduled automation failed", "id", job.ID, "name", job.Name, "error", err)
			}
		}(item)
	}
}

func (s *automationScheduler) claimMinute(id string, minute time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.lastFired[id]; ok && prev.Equal(minute) {
		return false
	}
	s.lastFired[id] = minute
	return true
}

// RunJob launches a single automation immediately (used both by the cron ticker
// and the UI "Run now" button) and records the result back to automations.json.
func (s *automationScheduler) RunJob(_ context.Context, job config.Automation) (string, error) {
	if s == nil || s.core == nil {
		return "", fmt.Errorf("automation runner unavailable")
	}
	now := s.now()
	sessionID, err := s.core.NewSession(app.NewSessionRequest{
		Provider: job.Provider,
		Cwd:      job.Cwd,
		Worktree: job.Worktree,
	})
	if err != nil {
		if s.store != nil {
			_ = s.store.RecordRun(job.ID, now, "", err)
		}
		return "", err
	}
	if job.Name != "" {
		_ = s.core.Rename(sessionID, "[Auto] "+job.Name)
	}
	if err := s.core.Send(sessionID, job.Prompt); err != nil {
		if s.store != nil {
			_ = s.store.RecordRun(job.ID, now, sessionID, err)
		}
		return sessionID, err
	}
	if s.store != nil {
		_ = s.store.RecordRun(job.ID, now, sessionID, nil)
	}
	return sessionID, nil
}

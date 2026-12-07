// Package schedule persists and dispatches quota-reset auto-resumes and
// user-scheduled delayed composer sends across desktop restarts.
package schedule

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
)

// Kind distinguishes quota-reset auto-resumes from user-scheduled sends.
type Kind string

const (
	KindQuotaResume Kind = "quota_resume"
	KindScheduled   Kind = "scheduled_send"
)

// Entry is one persisted delayed send or quota-reset auto-resume.
type Entry struct {
	ID        string         `json:"id"`
	SessionID string         `json:"sessionId"`
	Provider  agent.Provider `json:"provider,omitempty"`
	Kind      Kind           `json:"kind"`
	Prompt    string         `json:"prompt"`
	FireAt    time.Time      `json:"fireAt"`
	Reason    string         `json:"reason,omitempty"`
	CreatedAt time.Time      `json:"createdAt"`
}

// Store holds pending scheduled entries with optional JSON file persistence.
type Store struct {
	mu      sync.Mutex
	path    string
	entries []Entry
	onChg   []func()
}

// NewMemoryStore creates an in-memory Store (for tests or fallback).
func NewMemoryStore() *Store {
	return &Store{}
}

// Open loads or initializes a persistent schedule store at path.
func Open(path string) (*Store, error) {
	st := &Store{path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return st, nil
	}
	var entries []Entry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, err
	}
	st.entries = entries
	return st, nil
}

// OnChange registers a listener invoked whenever entries are added or removed.
func (s *Store) OnChange(fn func()) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	s.onChg = append(s.onChg, fn)
	s.mu.Unlock()
}

func (s *Store) notify() {
	s.mu.Lock()
	cbs := slices.Clone(s.onChg)
	s.mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
}

// List returns a copy of all pending entries ordered by FireAt ascending.
func (s *Store) List() []Entry {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	out := slices.Clone(s.entries)
	s.mu.Unlock()
	slices.SortFunc(out, func(a, b Entry) int {
		if a.FireAt.Before(b.FireAt) {
			return -1
		}
		if a.FireAt.After(b.FireAt) {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// ForSession returns all pending entries targeting sessionID.
func (s *Store) ForSession(sessionID string) []Entry {
	if s == nil || sessionID == "" {
		return nil
	}
	all := s.List()
	var out []Entry
	for _, e := range all {
		if e.SessionID == sessionID {
			out = append(out, e)
		}
	}
	return out
}

var scheduleIDSeq atomic.Uint64

// Upsert inserts or replaces an entry by ID (or replaces an existing
// KindQuotaResume for the same session so only one auto-resume waits).
func (s *Store) Upsert(e Entry) error {
	if s == nil {
		return nil
	}
	if e.ID == "" {
		e.ID = fmt.Sprintf("sch-%d-%d", time.Now().UnixNano(), scheduleIDSeq.Add(1))
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now()
	}
	s.mu.Lock()
	replaced := false
	for i := range s.entries {
		if s.entries[i].ID == e.ID || (e.Kind == KindQuotaResume && s.entries[i].Kind == KindQuotaResume && s.entries[i].SessionID == e.SessionID) {
			s.entries[i] = e
			replaced = true
			break
		}
	}
	if !replaced {
		s.entries = append(s.entries, e)
	}
	err := s.saveLocked()
	s.mu.Unlock()
	s.notify()
	return err
}

// Delete removes one scheduled entry by ID.
func (s *Store) Delete(id string) error {
	if s == nil || id == "" {
		return nil
	}
	s.mu.Lock()
	before := len(s.entries)
	s.entries = slices.DeleteFunc(s.entries, func(e Entry) bool { return e.ID == id })
	changed := len(s.entries) != before
	var err error
	if changed {
		err = s.saveLocked()
	}
	s.mu.Unlock()
	if changed {
		s.notify()
	}
	return err
}

// Due returns entries whose FireAt is at or before now.
func (s *Store) Due(now time.Time) []Entry {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	var due []Entry
	for _, e := range s.entries {
		if !e.FireAt.After(now) {
			due = append(due, e)
		}
	}
	s.mu.Unlock()
	return due
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.entries, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// ProviderResetTime returns the soonest future ResetsAt window for provider p.
func ProviderResetTime(p agent.Provider, quotas []quota.Snapshot, now time.Time) (time.Time, bool) {
	var best time.Time
	for _, snap := range quotas {
		if snap.Provider != p || !snap.Available {
			continue
		}
		for _, w := range snap.PrimaryWindows() {
			if w.ResetsAt.After(now) && (best.IsZero() || w.ResetsAt.Before(best)) {
				best = w.ResetsAt
			}
		}
	}
	if best.IsZero() {
		return time.Time{}, false
	}
	return best, true
}

// DetectQuotaExhaustion reports whether session s appears paused due to a rate
// limit or exhausted quota window, returning the recommended auto-resume time.
func DetectQuotaExhaustion(s agent.Snapshot, quotas []quota.Snapshot, now time.Time) (time.Time, string, bool) {
	if s.ID == "" || s.AtWork() {
		return time.Time{}, "", false
	}
	quotaMsg := ""
	if s.Status == agent.StatusFailed {
		for i := len(s.Items) - 1; i >= 0; i-- {
			txt := strings.TrimSpace(s.Items[i].Text)
			if txt == "" {
				continue
			}
			low := strings.ToLower(txt)
			if strings.Contains(low, "rate limit") ||
				strings.Contains(low, "429") ||
				strings.Contains(low, "quota") ||
				strings.Contains(low, "usage limit") ||
				strings.Contains(low, "too many requests") ||
				strings.Contains(low, "limit reached") ||
				strings.Contains(low, "credit") {
				quotaMsg = txt
				break
			}
			if s.Items[i].Kind == agent.ItemUser {
				break
			}
		}
	}
	// Also detect when the provider's primary quota window is >= 99% exhausted on a failed turn.
	windowExhausted := false
	var resetAt time.Time
	for _, snap := range quotas {
		if snap.Provider != s.Provider || !snap.Available {
			continue
		}
		for _, w := range snap.PrimaryWindows() {
			if w.UsedPercent >= 99 {
				windowExhausted = true
				if w.ResetsAt.After(now) && (resetAt.IsZero() || w.ResetsAt.Before(resetAt)) {
					resetAt = w.ResetsAt
				}
			}
		}
	}
	if quotaMsg == "" && !(s.Status == agent.StatusFailed && windowExhausted) {
		return time.Time{}, "", false
	}
	if resetAt.IsZero() {
		if t, ok := ProviderResetTime(s.Provider, quotas, now); ok {
			resetAt = t
		} else {
			resetAt = now.Add(15 * time.Minute)
		}
	} else {
		// Add a 15s grace buffer after the reported quota reset window.
		resetAt = resetAt.Add(15 * time.Second)
	}
	return resetAt, quotaMsg, true
}

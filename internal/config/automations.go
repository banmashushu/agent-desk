package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

const (
	TriggerCron            = "cron"
	TriggerGitHubCIFailure = "github_ci_failure"

	// MaxConsecutiveFailures is the number of consecutive failed runs after
	// which an automation is automatically paused by the circuit breaker.
	MaxConsecutiveFailures = 5
)

var automationIDSeq atomic.Uint64

// Automation defines a scheduled or event-driven background job that runs
// either a single agent session or a full headless workflow in an isolated worktree.
type Automation struct {
	ID                  string         `json:"id"`
	Name                string         `json:"name"`
	Trigger             string         `json:"trigger,omitempty"` // "" / "cron" or "github_ci_failure"
	Schedule            string         `json:"schedule"`          // standard 5-field cron (when Trigger is cron)
	WorkflowID          string         `json:"workflowId,omitempty"`
	Branch              string         `json:"branch,omitempty"`        // optional branch filter for GitHub CI triggers
	VerifyCommand       string         `json:"verifyCommand,omitempty"` // optional local verify command for CI auto-fix
	Provider            agent.Provider `json:"provider"`
	Cwd                 string         `json:"cwd"`
	Prompt              string         `json:"prompt"`
	Worktree            bool           `json:"worktree"`
	Enabled             bool           `json:"enabled"`
	LastRunAt           time.Time      `json:"lastRunAt,omitempty"`
	LastSessionID       string         `json:"lastSessionId,omitempty"`
	LastCIRunID         int64          `json:"lastCiRunId,omitempty"`
	LastError           string         `json:"lastError,omitempty"`
	ConsecutiveFailures int            `json:"consecutiveFailures,omitempty"`
	PausedReason        string         `json:"pausedReason,omitempty"`
}

// EffectiveTrigger returns the normalized trigger kind for a.
func (a Automation) EffectiveTrigger() string {
	if strings.TrimSpace(a.Trigger) == TriggerGitHubCIFailure {
		return TriggerGitHubCIFailure
	}
	return TriggerCron
}

// Automations persists scheduled automation definitions to disk.
type Automations struct {
	path string
	mu   sync.Mutex
	list []Automation
}

// OpenAutomations loads scheduled automations from path; a missing file starts empty.
func OpenAutomations(path string) (*Automations, error) {
	a := &Automations{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return a, nil
	}
	if err := json.Unmarshal(data, &a.list); err != nil {
		return nil, err
	}
	return a, nil
}

// List returns a copy of all saved automations.
func (a *Automations) List() []Automation {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.list)
}

// Upsert creates or updates an automation after validating its trigger & schedule.
func (a *Automations) Upsert(item Automation) (Automation, error) {
	item.Name = strings.TrimSpace(item.Name)
	item.Trigger = item.EffectiveTrigger()
	item.Schedule = strings.TrimSpace(item.Schedule)
	item.WorkflowID = strings.TrimSpace(item.WorkflowID)
	item.Branch = strings.TrimSpace(item.Branch)
	item.VerifyCommand = strings.TrimSpace(item.VerifyCommand)
	item.Cwd = strings.TrimSpace(item.Cwd)
	item.Prompt = strings.TrimSpace(item.Prompt)
	needPrompt := item.Trigger == TriggerCron && item.WorkflowID == ""
	if item.Name == "" || item.Cwd == "" || (needPrompt && item.Prompt == "") {
		return Automation{}, errors.New("automation: name, workspace and prompt are required")
	}
	if item.Trigger == TriggerCron {
		if _, err := ParseCron(item.Schedule); err != nil {
			return Automation{}, fmt.Errorf("automation: invalid cron %q: %w", item.Schedule, err)
		}
	}
	if !item.Provider.Valid() {
		item.Provider = agent.Claude
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if item.ID == "" {
		item.ID = fmt.Sprintf("auto-%d-%d", time.Now().UnixNano(), automationIDSeq.Add(1))
	}
	next := slices.Clone(a.list)
	idx := slices.IndexFunc(next, func(x Automation) bool { return x.ID == item.ID })
	if idx >= 0 {
		prev := next[idx]
		if item.Enabled && !prev.Enabled && (prev.PausedReason != "" || item.PausedReason != "" || prev.ConsecutiveFailures > 0 || item.ConsecutiveFailures > 0) {
			item.ConsecutiveFailures = 0
			item.PausedReason = ""
		}
		next[idx] = item
	} else {
		next = append(next, item)
	}
	if err := a.commitLocked(next); err != nil {
		return Automation{}, err
	}
	return item, nil
}

// SetEnabled toggles an automation on or off. Re-enabling a paused automation
// resets its consecutive failure counter and paused reason.
func (a *Automations) SetEnabled(id string, enabled bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	idx := slices.IndexFunc(a.list, func(x Automation) bool { return x.ID == id })
	if idx < 0 {
		return nil
	}
	next := slices.Clone(a.list)
	wasEnabled := next[idx].Enabled
	next[idx].Enabled = enabled
	if enabled && (!wasEnabled || next[idx].PausedReason != "") {
		next[idx].ConsecutiveFailures = 0
		next[idx].PausedReason = ""
	}
	return a.commitLocked(next)
}

// applyRunOutcome updates run error and circuit-breaker fields on item and
// reports whether this failure tripped the circuit breaker (auto-pausing an
// enabled automation).
func applyRunOutcome(item *Automation, runErr error) (autoPaused bool) {
	if runErr == nil {
		item.LastError = ""
		item.ConsecutiveFailures = 0
		item.PausedReason = ""
		return false
	}
	errMsg := runErr.Error()
	item.LastError = errMsg
	item.ConsecutiveFailures++
	if item.ConsecutiveFailures >= MaxConsecutiveFailures {
		wasEnabled := item.Enabled
		item.Enabled = false
		item.PausedReason = fmt.Sprintf("Auto-paused after %d consecutive failures: %s", item.ConsecutiveFailures, errMsg)
		return wasEnabled
	}
	return false
}

// RecordRun updates an automation's last execution timestamp, session ID, and error.
func (a *Automations) RecordRun(id string, at time.Time, sessionID string, runErr error) error {
	_, err := a.RecordRunResult(id, at, sessionID, runErr)
	return err
}

// RecordRunResult updates an automation's last execution timestamp, session ID,
// error, and circuit-breaker state, reporting whether this run auto-paused it.
func (a *Automations) RecordRunResult(id string, at time.Time, sessionID string, runErr error) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	idx := slices.IndexFunc(a.list, func(x Automation) bool { return x.ID == id })
	if idx < 0 {
		return false, nil
	}
	next := slices.Clone(a.list)
	next[idx].LastRunAt = at.UTC()
	if sessionID != "" {
		next[idx].LastSessionID = sessionID
	}
	autoPaused := applyRunOutcome(&next[idx], runErr)
	if err := a.commitLocked(next); err != nil {
		return false, err
	}
	return autoPaused, nil
}

// RecordCIRun updates the last processed GitHub Actions run ID alongside run status.
func (a *Automations) RecordCIRun(id string, ciRunID int64, at time.Time, refID string, runErr error) error {
	_, err := a.RecordCIRunResult(id, ciRunID, at, refID, runErr)
	return err
}

// RecordCIRunResult updates the last processed GitHub Actions run ID alongside
// run status and circuit-breaker state, reporting whether this run auto-paused it.
func (a *Automations) RecordCIRunResult(id string, ciRunID int64, at time.Time, refID string, runErr error) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	idx := slices.IndexFunc(a.list, func(x Automation) bool { return x.ID == id })
	if idx < 0 {
		return false, nil
	}
	next := slices.Clone(a.list)
	next[idx].LastRunAt = at.UTC()
	if ciRunID > 0 {
		next[idx].LastCIRunID = ciRunID
	}
	if refID != "" {
		next[idx].LastSessionID = refID
	}
	autoPaused := applyRunOutcome(&next[idx], runErr)
	if err := a.commitLocked(next); err != nil {
		return false, err
	}
	return autoPaused, nil
}

// Delete removes an automation by ID.
func (a *Automations) Delete(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	next := slices.DeleteFunc(slices.Clone(a.list), func(x Automation) bool { return x.ID == id })
	if len(next) == len(a.list) {
		return nil
	}
	return a.commitLocked(next)
}

// commitLocked writes next to disk and only then makes it the live list,
// so a failed write leaves memory matching what was last saved: the
// scheduler never runs a job the user was told could not be saved.
func (a *Automations) commitLocked(next []Automation) error {
	if a.path != "" {
		if err := os.MkdirAll(filepath.Dir(a.path), 0o700); err != nil {
			return err
		}
		data, err := json.MarshalIndent(next, "", "  ")
		if err != nil {
			return err
		}
		if err := store.WriteFileAtomic(a.path, append(data, '\n')); err != nil {
			return err
		}
	}
	a.list = next
	return nil
}

// CronSchedule is a parsed 5-field cron expression (minute, hour, day-of-month,
// month, day-of-week).
type CronSchedule struct {
	min   [60]bool
	hour  [24]bool
	dom   [32]bool // 1..31
	month [13]bool // 1..12
	dow   [7]bool  // 0..6 (Sunday=0, 7 also maps to 0)
	// domStar and dowStar record a day field written as * (or */n). As in
	// Vixie cron, when both day fields are restricted a day matches when
	// either one does; when one is *, only the other restricts.
	domStar bool
	dowStar bool
}

// ParseCron parses a standard 5-field cron expression supporting *, */n,
// single values, ranges (a-b), stepped ranges (a-b/n), and comma lists.
func ParseCron(expr string) (CronSchedule, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return CronSchedule{}, errors.New("expected 5 fields (min hour dom month dow)")
	}
	var cs CronSchedule
	if err := parseCronField(fields[0], 0, 59, cs.min[:]); err != nil {
		return CronSchedule{}, fmt.Errorf("minute: %w", err)
	}
	if err := parseCronField(fields[1], 0, 23, cs.hour[:]); err != nil {
		return CronSchedule{}, fmt.Errorf("hour: %w", err)
	}
	cs.domStar = strings.HasPrefix(fields[2], "*")
	cs.dowStar = strings.HasPrefix(fields[4], "*")
	if err := parseCronField(fields[2], 1, 31, cs.dom[:]); err != nil {
		return CronSchedule{}, fmt.Errorf("day-of-month: %w", err)
	}
	if err := parseCronField(fields[3], 1, 12, cs.month[:]); err != nil {
		return CronSchedule{}, fmt.Errorf("month: %w", err)
	}
	var dow8 [8]bool
	if err := parseCronField(fields[4], 0, 7, dow8[:]); err != nil {
		return CronSchedule{}, fmt.Errorf("day-of-week: %w", err)
	}
	for i := 0; i < 7; i++ {
		cs.dow[i] = dow8[i]
	}
	if dow8[7] {
		cs.dow[0] = true
	}
	return cs, nil
}

// Matches reports whether t (evaluated in its own timezone) satisfies cs.
func (cs CronSchedule) Matches(t time.Time) bool {
	return cs.min[t.Minute()] &&
		cs.hour[t.Hour()] &&
		cs.month[int(t.Month())] &&
		cs.dayMatches(t)
}

// dayMatches applies the day-of-month / day-of-week rule: both must hold
// when either is *, and either suffices when both are restricted.
func (cs CronSchedule) dayMatches(t time.Time) bool {
	dom, dow := cs.dom[t.Day()], cs.dow[int(t.Weekday())]
	if cs.domStar || cs.dowStar {
		return dom && dow
	}
	return dom || dow
}

// NextAfter returns the earliest minute strictly after after that matches cs,
// searching up to 366 days ahead.
func (cs CronSchedule) NextAfter(after time.Time) (time.Time, bool) {
	cur := after.Truncate(time.Minute).Add(time.Minute)
	limit := cur.Add(366 * 24 * time.Hour)
	for !cur.After(limit) {
		if !cs.month[int(cur.Month())] {
			cur = time.Date(cur.Year(), cur.Month()+1, 1, 0, 0, 0, 0, cur.Location())
			continue
		}
		if !cs.dayMatches(cur) {
			cur = time.Date(cur.Year(), cur.Month(), cur.Day()+1, 0, 0, 0, 0, cur.Location())
			continue
		}
		if !cs.hour[cur.Hour()] {
			cur = cur.Truncate(time.Hour).Add(time.Hour)
			continue
		}
		if cs.min[cur.Minute()] {
			return cur, true
		}
		cur = cur.Add(time.Minute)
	}
	return time.Time{}, false
}

func parseCronField(raw string, minVal, maxVal int, dst []bool) error {
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return errors.New("empty field")
		}
		step := 1
		if base, stepStr, hasStep := strings.Cut(part, "/"); hasStep {
			n, err := strconv.Atoi(stepStr)
			if err != nil || n <= 0 {
				return fmt.Errorf("bad step %q", stepStr)
			}
			step = n
			part = base
		}
		start, end := minVal, maxVal
		if part != "*" {
			if aStr, bStr, isRange := strings.Cut(part, "-"); isRange {
				a, err1 := strconv.Atoi(aStr)
				b, err2 := strconv.Atoi(bStr)
				if err1 != nil || err2 != nil || a < minVal || b > maxVal || a > b {
					return fmt.Errorf("bad range %q", part)
				}
				start, end = a, b
			} else {
				v, err := strconv.Atoi(part)
				if err != nil || v < minVal || v > maxVal {
					return fmt.Errorf("bad value %q", part)
				}
				start, end = v, v
				if step > 1 {
					end = maxVal
				}
			}
		}
		for v := start; v <= end; v += step {
			dst[v] = true
		}
	}
	return nil
}

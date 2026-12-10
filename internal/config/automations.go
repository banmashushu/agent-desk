package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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
	TriggerManual          = "manual"
	TriggerGitHubCIFailure = "github_ci_failure"

	// MaxConsecutiveFailures is the number of consecutive failed runs after
	// which an automation is automatically paused by the circuit breaker.
	MaxConsecutiveFailures = 5

	// MaxAutomationHistory caps how many recent run records are kept per automation.
	MaxAutomationHistory = 20
)

var (
	automationIDSeq    atomic.Uint64
	automationRunIDSeq atomic.Uint64

	// ErrAutomationsUnreadable is returned when automations.json on disk could
	// not be read or parsed. Writes are refused until the file becomes readable
	// again so external edits are never clobbered.
	ErrAutomationsUnreadable = errors.New("config: automations file could not be read")
)

// AutomationRun records a single execution of an Automation so users can
// inspect past runs, outcomes, summaries, and jump directly to the session or
// workflow run it produced.
type AutomationRun struct {
	ID         string    `json:"id"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt,omitempty"`
	Trigger    string    `json:"trigger,omitempty"` // "cron", "manual", "github_ci_failure"
	Status     string    `json:"status"`            // "running", "done", "failed", "interrupted"
	SessionID  string    `json:"sessionId,omitempty"`
	WorkflowID string    `json:"workflowId,omitempty"`
	RunID      string    `json:"runId,omitempty"`
	CIRunID    int64     `json:"ciRunId,omitempty"`
	Summary    string    `json:"summary,omitempty"`
	Error      string    `json:"error,omitempty"`
}

// Automation defines a scheduled or event-driven background job that runs
// either a single agent session or a full headless workflow in an isolated worktree.
type Automation struct {
	ID                  string           `json:"id"`
	Name                string           `json:"name"`
	Trigger             string           `json:"trigger,omitempty"` // "" / "cron" or "github_ci_failure"
	Schedule            string           `json:"schedule"`          // standard 5-field cron (when Trigger is cron)
	WorkflowID          string           `json:"workflowId,omitempty"`
	Branch              string           `json:"branch,omitempty"`        // optional branch filter for GitHub CI triggers
	VerifyCommand       string           `json:"verifyCommand,omitempty"` // optional local verify command for CI auto-fix
	Provider            agent.Provider   `json:"provider"`
	Permission          agent.Permission `json:"permission,omitempty"` // defaults to PermissionAuto for unattended runs
	Cwd                 string           `json:"cwd"`
	Prompt              string           `json:"prompt"`
	Worktree            bool             `json:"worktree"`
	ReuseSession        bool             `json:"reuseSession,omitempty"` // append each run to the same session instead of creating a new one
	Enabled             bool             `json:"enabled"`
	LastRunAt           time.Time        `json:"lastRunAt,omitempty"`
	LastSessionID       string           `json:"lastSessionId,omitempty"`
	LastCIRunID         int64            `json:"lastCiRunId,omitempty"`
	LastError           string           `json:"lastError,omitempty"`
	ConsecutiveFailures int              `json:"consecutiveFailures,omitempty"`
	PausedReason        string           `json:"pausedReason,omitempty"`
	ExternalSource      string           `json:"externalSource,omitempty"` // "codex" or "claude" when imported from an external agent
	ExternalID          string           `json:"externalId,omitempty"`     // original automation ID in the external agent
	History             []AutomationRun  `json:"history,omitempty"`
}

// EffectivePermission returns the permission level for unattended automation runs.
// When unset, scheduled automations default to PermissionAuto so background runs
// execute without blocking on interactive approval dialogs.
func (a Automation) EffectivePermission() agent.Permission {
	if a.Permission != "" {
		return a.Permission
	}
	return agent.PermissionAuto
}

// EffectiveTrigger returns the normalized trigger kind for a.
func (a Automation) EffectiveTrigger() string {
	if strings.TrimSpace(a.Trigger) == TriggerGitHubCIFailure {
		return TriggerGitHubCIFailure
	}
	return TriggerCron
}

// ImportAutomationsResult reports the outcome of a batch import into Automations.
type ImportAutomationsResult struct {
	Added       int
	Updated     int
	Skipped     int
	Automations []Automation
}

// Automations persists scheduled automation definitions to disk.
// Reads and writes automatically hot-reload external edits to automations.json.
type Automations struct {
	path string

	mu          sync.Mutex
	list        []Automation
	broken      bool
	lastLoadErr string
	fileExists  bool
	modTime     time.Time
	size        int64
	contentHash [32]byte
	version     atomic.Uint64
}

// Version returns a monotonically increasing counter bumped whenever the
// in-memory automation list or load error state changes. UI render loops can
// compare Version() lock-free to avoid calling List() / os.Stat() every frame.
func (a *Automations) Version() uint64 {
	if a == nil {
		return 0
	}
	return a.version.Load()
}

// OpenAutomations loads scheduled automations from path; a missing file starts empty.
// If the file is unreadable or contains invalid JSON, the returned store keeps
// broken=true so subsequent Reload/List calls recover once the file is fixed,
// while writes are refused until it parses cleanly.
func OpenAutomations(path string) (*Automations, error) {
	a := &Automations{path: path}
	if err := a.reloadLocked(true); err != nil {
		a.broken = true
		a.lastLoadErr = err.Error()
		return a, err
	}
	return a, nil
}

// Path returns the backing automations.json path (empty for in-memory stores).
func (a *Automations) Path() string {
	if a == nil {
		return ""
	}
	return a.path
}

// Reload forces a fresh read of automations.json from disk.
func (a *Automations) Reload() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reloadLocked(true)
}

// LastLoadError returns the latest disk parse/read error if automations.json is
// currently unreadable, or "" when healthy.
func (a *Automations) LastLoadError() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.broken {
		return ""
	}
	return a.lastLoadErr
}

// ParseAutomationsJSON parses external automation definitions from JSON.
// It accepts:
//   - a JSON array of Automation objects (native automations.json format)
//   - an object wrapper {"automations": [...]}
//   - a single Automation JSON object {...}
//
// For entries where "enabled" is omitted in JSON, Enabled defaults to true so
// hand-written or agent-generated configs activate immediately unless explicitly
// disabled ("enabled": false).
func ParseAutomationsJSON(data []byte) ([]Automation, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil
	}

	var rawItems []json.RawMessage
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &rawItems); err != nil {
			return nil, err
		}
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, err
		}
		if rawAuto, hasAuto := obj["automations"]; hasAuto {
			if len(bytes.TrimSpace(rawAuto)) > 0 {
				if err := json.Unmarshal(rawAuto, &rawItems); err != nil {
					return nil, err
				}
			}
		} else {
			if len(obj) == 0 {
				return nil, errors.New("config: empty automation object")
			}
			if !hasAutomationMeaningfulField(obj) {
				return nil, errors.New("config: automation object has no recognized automation fields")
			}
			rawItems = []json.RawMessage{trimmed}
		}
	default:
		return nil, errors.New("config: automations JSON must be an array or object")
	}

	out := make([]Automation, 0, len(rawItems))
	for _, raw := range rawItems {
		var present map[string]json.RawMessage
		if err := json.Unmarshal(raw, &present); err != nil {
			return nil, err
		}
		if len(present) == 0 {
			return nil, errors.New("config: empty automation object")
		}
		var item Automation
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		if _, hasEnabled := present["enabled"]; !hasEnabled {
			item.Enabled = true
		}
		out = append(out, item)
	}
	return out, nil
}

func hasAutomationMeaningfulField(obj map[string]json.RawMessage) bool {
	for _, k := range []string{"id", "name", "trigger", "schedule", "workflowId", "cwd", "prompt", "provider"} {
		if _, ok := obj[k]; ok {
			return true
		}
	}
	return false
}

func externalAutomationFallbackID(item Automation) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		strings.TrimSpace(item.Name),
		item.EffectiveTrigger(),
		strings.TrimSpace(item.Schedule),
		strings.TrimSpace(item.WorkflowID),
		strings.TrimSpace(item.Cwd),
		strings.TrimSpace(item.Prompt),
	}, "\x00")))
	return "ext-" + hex.EncodeToString(sum[:6])
}

func normalizeLoadedAutomation(item Automation) Automation {
	item.ID = strings.TrimSpace(item.ID)
	item.Name = strings.TrimSpace(item.Name)
	item.Trigger = item.EffectiveTrigger()
	item.Schedule = strings.TrimSpace(item.Schedule)
	item.WorkflowID = strings.TrimSpace(item.WorkflowID)
	item.Branch = strings.TrimSpace(item.Branch)
	item.VerifyCommand = strings.TrimSpace(item.VerifyCommand)
	item.Cwd = strings.TrimSpace(item.Cwd)
	item.Prompt = strings.TrimSpace(item.Prompt)
	if !item.Provider.Valid() {
		item.Provider = agent.Claude
	}
	if item.ID == "" {
		item.ID = externalAutomationFallbackID(item)
	}
	return item
}

func (a *Automations) reloadLocked(force bool) error {
	if a.path == "" {
		return nil
	}
	fi, err := os.Stat(a.path)
	if errors.Is(err, fs.ErrNotExist) {
		// On Windows, stating a path beneath a regular file yields
		// ERROR_PATH_NOT_FOUND which matches fs.ErrNotExist instead of ENOTDIR.
		if dirInfo, derr := os.Stat(filepath.Dir(a.path)); derr == nil && !dirInfo.IsDir() {
			a.broken = true
			a.lastLoadErr = fmt.Sprintf("parent %s is not a directory", filepath.Dir(a.path))
			a.version.Add(1)
			return fmt.Errorf("config: read %s: parent is not a directory", a.path)
		}
		changed := len(a.list) > 0 || a.broken || a.fileExists
		a.list = nil
		a.broken = false
		a.lastLoadErr = ""
		a.fileExists = false
		a.modTime = time.Time{}
		a.size = 0
		a.contentHash = [32]byte{}
		if changed {
			a.version.Add(1)
		}
		return nil
	}
	if err != nil {
		a.broken = true
		a.lastLoadErr = err.Error()
		a.version.Add(1)
		return fmt.Errorf("config: read %s: %w", a.path, err)
	}
	if !force && a.fileExists && !a.broken && fi.ModTime().Equal(a.modTime) && fi.Size() == a.size {
		return nil
	}
	data, err := os.ReadFile(a.path)
	if errors.Is(err, fs.ErrNotExist) {
		changed := len(a.list) > 0 || a.broken || a.fileExists
		a.list = nil
		a.broken = false
		a.lastLoadErr = ""
		a.fileExists = false
		a.modTime = time.Time{}
		a.size = 0
		a.contentHash = [32]byte{}
		if changed {
			a.version.Add(1)
		}
		return nil
	}
	if err != nil {
		a.broken = true
		a.lastLoadErr = err.Error()
		a.version.Add(1)
		return fmt.Errorf("config: read %s: %w", a.path, err)
	}
	sum := sha256.Sum256(data)
	if !force && a.fileExists && !a.broken && sum == a.contentHash {
		a.modTime = fi.ModTime()
		a.size = fi.Size()
		return nil
	}
	var loaded []Automation
	if len(bytes.TrimSpace(data)) > 0 {
		parsed, err := ParseAutomationsJSON(data)
		if err != nil {
			a.broken = true
			a.lastLoadErr = err.Error()
			a.version.Add(1)
			return fmt.Errorf("config: %s is unreadable: %w", a.path, err)
		}
		loaded = make([]Automation, 0, len(parsed))
		seenIDs := make(map[string]bool, len(parsed))
		for _, item := range parsed {
			item = normalizeLoadedAutomation(item)
			if seenIDs[item.ID] {
				base := item.ID
				for suffix := 2; ; suffix++ {
					cand := fmt.Sprintf("%s-%d", base, suffix)
					if !seenIDs[cand] {
						item.ID = cand
						break
					}
				}
			}
			seenIDs[item.ID] = true
			loaded = append(loaded, item)
		}
	}
	a.list = loaded
	a.fileExists = true
	a.modTime = fi.ModTime()
	a.size = fi.Size()
	a.contentHash = sum
	a.broken = false
	a.lastLoadErr = ""
	a.version.Add(1)
	return nil
}

// List returns a deep copy of all saved automations, transparently hot-reloading
// automations.json when modified externally on disk.
func (a *Automations) List() []Automation {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	_ = a.reloadLocked(false)
	out := slices.Clone(a.list)
	for i := range out {
		out[i].History = slices.Clone(out[i].History)
	}
	return out
}

func validateAndNormalizeAutomation(item Automation) (Automation, error) {
	item.ID = strings.TrimSpace(item.ID)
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
	return item, nil
}

func mergeRuntimeState(prev, item Automation) Automation {
	if item.LastRunAt.IsZero() {
		item.LastRunAt = prev.LastRunAt
	}
	if item.LastSessionID == "" {
		item.LastSessionID = prev.LastSessionID
	}
	if item.LastCIRunID == 0 {
		item.LastCIRunID = prev.LastCIRunID
	}
	if item.LastError == "" {
		item.LastError = prev.LastError
	}
	if len(item.History) == 0 && len(prev.History) > 0 {
		item.History = slices.Clone(prev.History)
	}
	if item.ConsecutiveFailures == 0 {
		item.ConsecutiveFailures = prev.ConsecutiveFailures
	}
	if item.PausedReason == "" {
		item.PausedReason = prev.PausedReason
	}
	if item.ExternalSource == "" {
		item.ExternalSource = prev.ExternalSource
	}
	if item.ExternalID == "" {
		item.ExternalID = prev.ExternalID
	}
	if item.Enabled && !prev.Enabled && (prev.PausedReason != "" || item.PausedReason != "" || prev.ConsecutiveFailures > 0 || item.ConsecutiveFailures > 0) {
		item.ConsecutiveFailures = 0
		item.PausedReason = ""
	}
	return item
}

// Upsert creates or updates an automation after validating its trigger & schedule
// and hot-reloading any external disk changes so sibling edits are preserved.
func (a *Automations) Upsert(item Automation) (Automation, error) {
	item, err := validateAndNormalizeAutomation(item)
	if err != nil {
		return Automation{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.reloadLocked(true); err != nil {
		return Automation{}, fmt.Errorf("%w: %v", ErrAutomationsUnreadable, err)
	}
	if a.broken {
		return Automation{}, ErrAutomationsUnreadable
	}
	if item.ID == "" {
		item.ID = fmt.Sprintf("auto-%d-%d", time.Now().UnixNano(), automationIDSeq.Add(1))
	}
	next := slices.Clone(a.list)
	idx := slices.IndexFunc(next, func(x Automation) bool { return x.ID == item.ID })
	if idx >= 0 {
		item = mergeRuntimeState(next[idx], item)
		next[idx] = item
	} else {
		next = append(next, item)
	}
	if err := a.commitLocked(next); err != nil {
		return Automation{}, err
	}
	return item, nil
}

func automationSignature(a Automation) string {
	return strings.Join([]string{
		strings.ToLower(strings.TrimSpace(a.Name)),
		a.EffectiveTrigger(),
		strings.TrimSpace(a.Schedule),
		strings.TrimSpace(a.WorkflowID),
		strings.TrimSpace(a.Cwd),
	}, "\x00")
}

// Import validates and batch-imports external automations into automations.json.
// When overwrite is false, entries matching an existing ID or (name, trigger,
// schedule, workflowId, cwd) signature are skipped; when overwrite is true,
// matching entries are updated in-place while preserving run history and state.
func (a *Automations) Import(items []Automation, overwrite bool) (ImportAutomationsResult, error) {
	if len(items) == 0 {
		return ImportAutomationsResult{}, errors.New("automation: no automations to import")
	}
	normalized := make([]Automation, 0, len(items))
	for i, raw := range items {
		item, err := validateAndNormalizeAutomation(raw)
		if err != nil {
			return ImportAutomationsResult{}, fmt.Errorf("item %d (%q): %w", i+1, raw.Name, err)
		}
		normalized = append(normalized, item)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.reloadLocked(true); err != nil {
		return ImportAutomationsResult{}, fmt.Errorf("%w: %v", ErrAutomationsUnreadable, err)
	}
	if a.broken {
		return ImportAutomationsResult{}, ErrAutomationsUnreadable
	}

	next := slices.Clone(a.list)
	var res ImportAutomationsResult
	for _, item := range normalized {
		matchIdx := -1
		if item.ID != "" {
			matchIdx = slices.IndexFunc(next, func(x Automation) bool { return x.ID == item.ID })
		}
		if matchIdx < 0 && item.ExternalSource != "" && item.ExternalID != "" {
			matchIdx = slices.IndexFunc(next, func(x Automation) bool {
				return x.ExternalSource == item.ExternalSource && x.ExternalID == item.ExternalID
			})
		}
		if matchIdx < 0 {
			sig := automationSignature(item)
			matchIdx = slices.IndexFunc(next, func(x Automation) bool { return automationSignature(x) == sig })
		}
		if matchIdx >= 0 {
			if !overwrite {
				res.Skipped++
				continue
			}
			item.ID = next[matchIdx].ID
			item = mergeRuntimeState(next[matchIdx], item)
			next[matchIdx] = item
			res.Updated++
			res.Automations = append(res.Automations, item)
			continue
		}
		if item.ID == "" {
			item.ID = fmt.Sprintf("auto-%d-%d", time.Now().UnixNano(), automationIDSeq.Add(1))
		}
		next = append(next, item)
		res.Added++
		res.Automations = append(res.Automations, item)
	}
	if res.Added > 0 || res.Updated > 0 {
		if err := a.commitLocked(next); err != nil {
			return ImportAutomationsResult{}, err
		}
	}
	return res, nil
}

// SetEnabled toggles an automation on or off. Re-enabling a paused automation
// resets its consecutive failure counter and paused reason.
func (a *Automations) SetEnabled(id string, enabled bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.reloadLocked(true); err != nil {
		return fmt.Errorf("%w: %v", ErrAutomationsUnreadable, err)
	}
	if a.broken {
		return ErrAutomationsUnreadable
	}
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

func appendHistory(hist []AutomationRun, run AutomationRun) []AutomationRun {
	next := make([]AutomationRun, 0, min(len(hist)+1, MaxAutomationHistory))
	next = append(next, run)
	for _, h := range hist {
		if len(next) >= MaxAutomationHistory {
			break
		}
		if run.ID != "" && h.ID == run.ID {
			continue
		}
		next = append(next, h)
	}
	return next
}

// RecordRunStarted prepends an active or completed AutomationRun entry into
// History and updates LastRunAt / LastSessionID, returning the assigned run ID.
func (a *Automations) RecordRunStarted(id string, run AutomationRun) (string, error) {
	if a == nil {
		return run.ID, nil
	}
	if run.ID == "" {
		run.ID = fmt.Sprintf("arun-%d-%d", time.Now().UnixNano(), automationRunIDSeq.Add(1))
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now().UTC()
	} else {
		run.StartedAt = run.StartedAt.UTC()
	}
	if run.Status == "" {
		run.Status = "running"
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.reloadLocked(true); err != nil {
		return "", fmt.Errorf("%w: %v", ErrAutomationsUnreadable, err)
	}
	if a.broken {
		return "", ErrAutomationsUnreadable
	}
	idx := slices.IndexFunc(a.list, func(x Automation) bool { return x.ID == id })
	if idx < 0 {
		return run.ID, nil
	}
	next := slices.Clone(a.list)
	next[idx].LastRunAt = run.StartedAt
	if run.CIRunID > 0 {
		next[idx].LastCIRunID = run.CIRunID
	}
	if run.SessionID != "" {
		next[idx].LastSessionID = run.SessionID
	} else if run.RunID != "" {
		next[idx].LastSessionID = run.RunID
	}
	next[idx].History = appendHistory(next[idx].History, run)
	if err := a.commitLocked(next); err != nil {
		return "", err
	}
	return run.ID, nil
}

// CompleteRunHistory updates a previously started AutomationRun entry with its
// final status, summary, error, and completion timestamp, updating circuit-breaker
// state when the run failed or succeeded.
func (a *Automations) CompleteRunHistory(id, historyID, status, summary, errMsg string, finishedAt time.Time) (bool, error) {
	if a == nil || historyID == "" {
		return false, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.reloadLocked(true); err != nil {
		return false, fmt.Errorf("%w: %v", ErrAutomationsUnreadable, err)
	}
	if a.broken {
		return false, ErrAutomationsUnreadable
	}
	idx := slices.IndexFunc(a.list, func(x Automation) bool { return x.ID == id })
	if idx < 0 {
		return false, nil
	}
	next := slices.Clone(a.list)
	hist := slices.Clone(next[idx].History)
	updated := false
	for i := range hist {
		if hist[i].ID == historyID {
			hist[i].Status = status
			if summary != "" {
				hist[i].Summary = summary
			}
			hist[i].Error = errMsg
			if !finishedAt.IsZero() {
				hist[i].FinishedAt = finishedAt.UTC()
			}
			updated = true
			break
		}
	}
	if !updated {
		return false, nil
	}
	next[idx].History = hist
	var autoPaused bool
	switch status {
	case "done":
		autoPaused = applyRunOutcome(&next[idx], nil)
	case "failed":
		msg := strings.TrimSpace(errMsg)
		if msg == "" {
			msg = "automation run failed"
		}
		autoPaused = applyRunOutcome(&next[idx], errors.New(msg))
	}
	if err := a.commitLocked(next); err != nil {
		return false, err
	}
	return autoPaused, nil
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
	if err := a.reloadLocked(true); err != nil {
		return false, fmt.Errorf("%w: %v", ErrAutomationsUnreadable, err)
	}
	if a.broken {
		return false, ErrAutomationsUnreadable
	}
	idx := slices.IndexFunc(a.list, func(x Automation) bool { return x.ID == id })
	if idx < 0 {
		return false, nil
	}
	next := slices.Clone(a.list)
	next[idx].LastRunAt = at.UTC()
	if sessionID != "" {
		next[idx].LastSessionID = sessionID
	}
	if runErr != nil {
		next[idx].History = appendHistory(next[idx].History, AutomationRun{
			ID:         fmt.Sprintf("arun-%d-%d", time.Now().UnixNano(), automationRunIDSeq.Add(1)),
			StartedAt:  at.UTC(),
			FinishedAt: at.UTC(),
			Trigger:    next[idx].EffectiveTrigger(),
			Status:     "failed",
			SessionID:  sessionID,
			Error:      runErr.Error(),
		})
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
	if err := a.reloadLocked(true); err != nil {
		return false, fmt.Errorf("%w: %v", ErrAutomationsUnreadable, err)
	}
	if a.broken {
		return false, ErrAutomationsUnreadable
	}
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
	if runErr != nil {
		next[idx].History = appendHistory(next[idx].History, AutomationRun{
			ID:         fmt.Sprintf("arun-%d-%d", time.Now().UnixNano(), automationRunIDSeq.Add(1)),
			StartedAt:  at.UTC(),
			FinishedAt: at.UTC(),
			Trigger:    TriggerGitHubCIFailure,
			Status:     "failed",
			RunID:      refID,
			Error:      runErr.Error(),
		})
	}
	autoPaused := applyRunOutcome(&next[idx], runErr)
	if err := a.commitLocked(next); err != nil {
		return false, err
	}
	return autoPaused, nil
}

// Delete removes an automation by ID after reloading external edits from disk.
func (a *Automations) Delete(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.reloadLocked(true); err != nil {
		return fmt.Errorf("%w: %v", ErrAutomationsUnreadable, err)
	}
	if a.broken {
		return ErrAutomationsUnreadable
	}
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
		payload := append(data, '\n')
		if err := store.WriteFileAtomic(a.path, payload); err != nil {
			return err
		}
		a.fileExists = true
		a.contentHash = sha256.Sum256(payload)
		if fi, err := os.Stat(a.path); err == nil {
			a.modTime = fi.ModTime()
			a.size = fi.Size()
		}
		a.broken = false
		a.lastLoadErr = ""
	}
	a.list = next
	a.version.Add(1)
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
			cur = time.Date(cur.Year(), cur.Month(), cur.Day(), cur.Hour()+1, 0, 0, 0, cur.Location())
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

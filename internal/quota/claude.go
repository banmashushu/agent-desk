package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"agent-desk/internal/proc"
)

// ClaudeCLI reads Claude Code subscription quota directly via the built-in
// zero-token `claude -p /usage --output-format json --no-session-persistence`
// local command.
type ClaudeCLI struct {
	Path string
	Env  []string
	Now  func() time.Time
	Run  func(ctx context.Context, name string, args ...string) ([]byte, error)
}

type claudeUsageJSON struct {
	IsError      bool   `json:"is_error"`
	Result       string `json:"result"`
	LocalCommand string `json:"local_command"`
}

type claudeAuthStatusJSON struct {
	SubscriptionType string `json:"subscriptionType"`
}

// Fetch runs `claude -p /usage --output-format json --no-session-persistence`
// and parses its session and weekly usage windows.
func (c ClaudeCLI) Fetch(ctx context.Context) (Snapshot, error) {
	snap, err := c.fetchCLI(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if len(snap.Windows) == 0 {
		return Snapshot{}, fmt.Errorf("quota: claude /usage returned no quota windows")
	}
	return snap, nil
}

func (c ClaudeCLI) fetchCLI(ctx context.Context) (Snapshot, error) {
	run := c.Run
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return proc.Output(ctx, proc.Spec{Path: name, Args: args, Env: c.Env})
		}
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	out, err := run(ctx, c.Path, "-p", "/usage", "--output-format", "json", "--no-session-persistence")
	if err != nil {
		return Snapshot{}, fmt.Errorf("quota: claude /usage: %w", err)
	}
	snap, err := parseClaudeCLIUsage(out, now())
	if err != nil {
		return Snapshot{}, err
	}
	// Best-effort subscription tier lookup (e.g. "pro", "max", "team").
	if authOut, aerr := run(ctx, c.Path, "auth", "status"); aerr == nil {
		if plan := parseClaudeAuthPlan(authOut); plan != "" {
			snap.Plan = plan
		}
	}
	return snap, nil
}

func extractJSONObject(raw []byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	start := bytes.IndexByte(trimmed, '{')
	end := bytes.LastIndexByte(trimmed, '}')
	if start >= 0 && end > start {
		return trimmed[start : end+1]
	}
	return trimmed
}

func parseClaudeAuthPlan(raw []byte) string {
	var st claudeAuthStatusJSON
	if err := json.Unmarshal(extractJSONObject(raw), &st); err != nil {
		return ""
	}
	return strings.TrimSpace(st.SubscriptionType)
}

var (
	claudeUsageLineRe = regexp.MustCompile(`(?i)^\s*(Current session|Current week(?:\s*\(([^)]+)\))?)\s*:\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*used(?:\s*[·•|-]\s*(.+))?\s*$`)
	claudeSegmentRe   = regexp.MustCompile(`\s*(?:[·•|]|\s-\s)\s*`)
)

func extractClaudeReset(meta string) string {
	for _, seg := range claudeSegmentRe.Split(meta, -1) {
		seg = strings.TrimSpace(seg)
		if len(seg) > len("resets") && strings.EqualFold(seg[:len("resets")], "resets") && (seg[len("resets")] == ' ' || seg[len("resets")] == '\t') {
			return strings.TrimSpace(seg[len("resets"):])
		}
	}
	return ""
}

func parseClaudeCLIUsage(raw []byte, now time.Time) (Snapshot, error) {
	var payload claudeUsageJSON
	if err := json.Unmarshal(extractJSONObject(raw), &payload); err != nil {
		return Snapshot{}, fmt.Errorf("quota: claude /usage printed invalid JSON: %w", err)
	}
	if payload.IsError {
		return Snapshot{}, fmt.Errorf("quota: claude /usage failed: %s", strings.TrimSpace(payload.Result))
	}
	var snap Snapshot
	for _, line := range strings.Split(payload.Result, "\n") {
		m := claudeUsageLineRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		header := strings.ToLower(strings.TrimSpace(m[1]))
		subset := strings.TrimSpace(m[2])
		pct, err := strconv.ParseFloat(m[3], 64)
		if err != nil {
			continue
		}
		if pct < 0 {
			pct = 0
		} else if pct > 100 {
			pct = 100
		}
		w := Window{UsedPercent: pct}
		if strings.HasPrefix(header, "current session") {
			w.Kind = FiveHour
		} else {
			w.Kind = Weekly
			if subset != "" && !strings.EqualFold(subset, "all models") {
				w.Label = subset
			}
		}
		if resetStr := extractClaudeReset(m[4]); resetStr != "" {
			if t, ok := parseClaudeResetTime(resetStr, now); ok {
				w.ResetsAt = t
			}
		}
		snap.Windows = append(snap.Windows, w)
	}
	return snap, nil
}

// parseClaudeResetTime parses Claude `/usage` reset strings such as:
//   - "Dec 4 at 2:20pm (Asia/Singapore)"
//   - "Dec 7 at 7pm (Asia/Singapore)"
//   - "2:20pm (America/Los_Angeles)"
//   - "Dec 7, 2026 at 7pm (UTC)"
func parseClaudeResetTime(raw string, now time.Time) (time.Time, bool) {
	loc := now.Location()
	if loc == nil {
		loc = time.UTC
	}
	s := strings.TrimSpace(raw)
	if open := strings.LastIndexByte(s, '('); open >= 0 && strings.HasSuffix(s, ")") {
		tzName := strings.TrimSpace(s[open+1 : len(s)-1])
		if l, err := time.LoadLocation(tzName); err == nil {
			loc = l
		}
		s = strings.TrimSpace(s[:open])
	}
	nowInLoc := now.In(loc)

	// Full date with explicit year.
	for _, layout := range []string{
		"Jan 2, 2006 at 3:04pm",
		"Jan 2, 2006 at 3pm",
		"Jan 2, 2006, 3:04pm",
		"Jan 2, 2006, 3pm",
		"Jan 2 2006 at 3:04pm",
		"Jan 2 2006 at 3pm",
	} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t.UTC(), true
		}
	}

	// Month + day without year.
	for _, layout := range []string{
		"Jan 2 at 3:04pm",
		"Jan 2 at 3pm",
		"Jan 2, 3:04pm",
		"Jan 2, 3pm",
		"Jan 2 3:04pm",
		"Jan 2 3pm",
	} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			cand := time.Date(nowInLoc.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, loc)
			// Handle year rollover (e.g. late December resetting in early January).
			if cand.Before(nowInLoc.Add(-24 * time.Hour)) {
				cand = time.Date(nowInLoc.Year()+1, t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, loc)
			}
			return cand.UTC(), true
		}
	}

	// Time-only (same day, or next day if already past).
	for _, layout := range []string{"3:04pm", "3pm"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			cand := time.Date(nowInLoc.Year(), nowInLoc.Month(), nowInLoc.Day(), t.Hour(), t.Minute(), 0, 0, loc)
			if cand.Before(nowInLoc) {
				cand = cand.AddDate(0, 0, 1)
			}
			return cand.UTC(), true
		}
	}

	return time.Time{}, false
}

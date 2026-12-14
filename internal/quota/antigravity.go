package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"agent-desk/internal/proc"
)

// AntigravityCLI reads Antigravity quota directly via `agy usage --json`.
type AntigravityCLI struct {
	Path string
	Env  []string
	Run  func(ctx context.Context, name string, args ...string) ([]byte, error)
}

type agyUsageOutput struct {
	Status  string `json:"status"`
	Command struct {
		Name string `json:"name"`
		Data struct {
			Groups []agyUsageGroup `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

type agyUsageGroup struct {
	Name    string           `json:"name"`
	Buckets []agyUsageBucket `json:"buckets"`
}

type agyUsageBucket struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Window            string   `json:"window"`
	Disabled          bool     `json:"disabled"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetTime         string   `json:"reset_time"`
}

// Fetch runs `agy usage --json` and converts its quota groups into Windows.
func (a AntigravityCLI) Fetch(ctx context.Context) (Snapshot, error) {
	run := a.Run
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return proc.Output(ctx, proc.Spec{Path: name, Args: args, Env: a.Env})
		}
	}
	out, err := run(ctx, a.Path, "usage", "--json")
	if err != nil {
		return Snapshot{}, fmt.Errorf("quota: agy usage: %w", err)
	}
	snap, err := parseAntigravityCLIUsage(out)
	if err != nil {
		return Snapshot{}, err
	}
	// A read whose buckets are all switched off is an answer too: it says
	// there is no limit to show, not that the read failed.
	if len(snap.Windows) == 0 && len(snap.disabled) == 0 {
		return Snapshot{}, fmt.Errorf("quota: agy usage returned no quota windows")
	}
	return snap, nil
}

func hasFiveHourWindow(windows []Window) bool {
	for _, w := range windows {
		if w.Kind == FiveHour {
			return true
		}
	}
	return false
}

func hasWeeklyWindow(windows []Window) bool {
	for _, w := range windows {
		if w.Kind == Weekly {
			return true
		}
	}
	return false
}

func isCompleteAntigravitySummary(windows []Window) bool {
	return hasFiveHourWindow(windows) && hasWeeklyWindow(windows)
}

func parseAntigravityCLIUsage(raw []byte) (Snapshot, error) {
	trimmed := bytes.TrimSpace(raw)
	if idx := bytes.IndexByte(trimmed, '{'); idx > 0 {
		trimmed = trimmed[idx:]
	}
	var payload agyUsageOutput
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return Snapshot{}, fmt.Errorf("quota: agy usage printed invalid JSON: %w", err)
	}
	if payload.Status != "" && !strings.EqualFold(payload.Status, "SUCCESS") {
		return Snapshot{}, fmt.Errorf("quota: agy usage status %q", payload.Status)
	}
	var snap Snapshot
	off := map[windowKey]bool{}
	var offOrder []windowKey
	for _, grp := range payload.Command.Data.Groups {
		label := formatAgyGroupLabel(grp.Name)
		var fiveHour, weekly, other []Window
		for _, b := range grp.Buckets {
			if b.Disabled {
				// Remembered, not dropped: a bucket switched off must
				// replace what an earlier read said of it.
				k := windowKey{Kind: agyWindowKind(b.Window, b.Name), Label: label}
				if !off[k] {
					off[k] = true
					offOrder = append(offOrder, k)
				}
				continue
			}
			if b.RemainingFraction == nil {
				continue
			}
			used := math.Round((1.0-*b.RemainingFraction)*1000) / 10
			if used < 0 {
				used = 0
			} else if used > 100 {
				used = 100
			}
			w := Window{
				Kind:        agyWindowKind(b.Window, b.Name),
				Label:       label,
				UsedPercent: used,
			}
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(b.ResetTime)); err == nil {
				w.ResetsAt = t.UTC()
			}
			switch w.Kind {
			case FiveHour:
				fiveHour = append(fiveHour, w)
			case Weekly:
				weekly = append(weekly, w)
			default:
				other = append(other, w)
			}
		}
		snap.Windows = append(snap.Windows, fiveHour...)
		snap.Windows = append(snap.Windows, weekly...)
		snap.Windows = append(snap.Windows, other...)
	}
	// A bucket is off only when no bucket of the same kind and part of the
	// plan is on in this read.
	for _, k := range offOrder {
		if !slices.ContainsFunc(snap.Windows, func(w Window) bool { return keyOf(w) == k }) {
			snap.disabled = append(snap.disabled, k)
		}
	}
	return snap, nil
}

func formatAgyGroupLabel(name string) string {
	trimmed := strings.TrimSpace(name)
	low := strings.ToLower(trimmed)
	switch {
	case strings.Contains(low, "gemini"):
		return "Gemini"
	case strings.Contains(low, "claude") && strings.Contains(low, "gpt"):
		return "Claude / GPT"
	default:
		return trimmed
	}
}

func agyWindowKind(window, name string) WindowKind {
	switch strings.ToLower(strings.TrimSpace(window)) {
	case "5h", "5-hour", "5hour", "five_hour":
		return FiveHour
	case "weekly", "week", "7d":
		return Weekly
	}
	low := strings.ToLower(name)
	switch {
	case strings.Contains(low, "five hour") || strings.Contains(low, "5-hour") || strings.Contains(low, "5h"):
		return FiveHour
	case strings.Contains(low, "weekly") || strings.Contains(low, "7-day"):
		return Weekly
	default:
		return OtherWindow
	}
}

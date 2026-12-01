package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"agent-desk/internal/proc"
)

// DefaultCodexBarPath is where the CodexBar app keeps its command-line tool.
const DefaultCodexBarPath = "/Applications/CodexBar.app/Contents/Helpers/CodexBarCLI"

// CodexBar reads a provider's quota through the CodexBar command-line tool.
// Only the windows and the plan name are kept; account email and organization
// are dropped.
type CodexBar struct {
	// Path is the CodexBarCLI program.
	Path string
	// Provider names the CodexBar provider ("claude" when empty, or "antigravity").
	Provider string
	// Env is the tool's whole environment; when nil, the current one
	// without API credentials.
	Env []string
	// Run runs the tool and returns its stdout; tests replace it.
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// FindCodexBar reports whether an executable CodexBarCLI is at path.
func FindCodexBar(path string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return "", false
	}
	return path, true
}

type codexBarWindow struct {
	UsedPercent   float64 `json:"usedPercent"`
	WindowMinutes int     `json:"windowMinutes"`
	ResetsAt      string  `json:"resetsAt"`
}

type codexBarEntry struct {
	Provider         string `json:"provider"`
	RateWindowLabels struct {
		Primary   string `json:"primary"`
		Secondary string `json:"secondary"`
		Tertiary  string `json:"tertiary"`
	} `json:"rateWindowLabels"`
	Usage struct {
		Primary   *codexBarWindow `json:"primary"`
		Secondary *codexBarWindow `json:"secondary"`
		Tertiary  *codexBarWindow `json:"tertiary"`
		Extra     []struct {
			ID     string         `json:"id"`
			Window codexBarWindow `json:"window"`
			Title  string         `json:"title"`
		} `json:"extraRateWindows"`
		LoginMethod string `json:"loginMethod"`
	} `json:"usage"`
}

// Fetch reads the configured provider's usage windows from CodexBarCLI.
func (c CodexBar) Fetch(ctx context.Context) (Snapshot, error) {
	run := c.Run
	if run == nil {
		run = c.runTool
	}
	provider := c.Provider
	if provider == "" {
		provider = "claude"
	}
	args := []string{"usage", "--provider", provider}
	if provider == "claude" || provider == "antigravity" {
		args = append(args, "--source", "cli")
	}
	args = append(args, "--format", "json")
	snap, err := c.fetchOnce(ctx, run, provider, args)
	if err != nil {
		return Snapshot{}, err
	}
	// CodexBar's Antigravity CLI probe occasionally returns a degraded fallback
	// (missing weekly or 5-hour summary buckets) before the local agy daemon
	// finishes warming up its quota summary endpoint. Retry once briefly so all
	// 4 summary buckets (Gemini 5h/weekly, Claude/GPT 5h/weekly) populate reliably.
	if provider == "antigravity" && c.Run == nil && !isCompleteAntigravitySummary(snap.Windows) {
		timer := time.NewTimer(1500 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return snap, nil
		case <-timer.C:
		}
		if retry, rerr := c.fetchOnce(ctx, run, provider, args); rerr == nil &&
			(isCompleteAntigravitySummary(retry.Windows) || len(retry.Windows) > len(snap.Windows)) {
			return retry, nil
		}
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

func isCompleteAntigravitySummary(windows []Window) bool {
	return hasFiveHourWindow(windows) && hasWeeklyWindow(windows)
}

func (c CodexBar) fetchOnce(ctx context.Context, run func(context.Context, string, ...string) ([]byte, error), provider string, args []string) (Snapshot, error) {
	out, err := run(ctx, c.Path, args...)
	if err != nil {
		return Snapshot{}, fmt.Errorf("quota: CodexBar: %w", err)
	}
	var entries []codexBarEntry
	if err := json.Unmarshal(out, &entries); err != nil {
		return Snapshot{}, fmt.Errorf("quota: CodexBar printed something other than its JSON: %w", err)
	}
	for _, e := range entries {
		if e.Provider == provider {
			return e.snapshot(), nil
		}
	}
	return Snapshot{}, fmt.Errorf("quota: CodexBar reported no %s usage", provider)
}

func hasWeeklyWindow(windows []Window) bool {
	for _, w := range windows {
		if w.Kind == Weekly {
			return true
		}
	}
	return false
}

func (e codexBarEntry) snapshot() Snapshot {
	snap := Snapshot{Plan: e.Usage.LoginMethod}
	// Antigravity CLI exposes 4 summary buckets (Gemini 5h/weekly, Claude/GPT
	// 5h/weekly) in extraRateWindows with windowMinutes > 0. The local IDE
	// source instead dumps 20+ per-model entries with windowMinutes == 0, which
	// we skip in favor of primary/secondary/tertiary summary windows.
	if e.Provider == "antigravity" {
		for _, x := range e.Usage.Extra {
			if x.Window.WindowMinutes > 0 || strings.HasPrefix(x.ID, "antigravity-quota-summary-") {
				snap.Windows = append(snap.Windows, x.Window.toWindow(cleanAntigravityLabel(x.Title)))
			}
		}
		if len(snap.Windows) > 0 {
			return snap
		}
		labeled := []struct {
			w     *codexBarWindow
			label string
		}{
			{e.Usage.Primary, e.RateWindowLabels.Primary},
			{e.Usage.Secondary, e.RateWindowLabels.Secondary},
			{e.Usage.Tertiary, e.RateWindowLabels.Tertiary},
		}
		for _, item := range labeled {
			if item.w != nil {
				snap.Windows = append(snap.Windows, item.w.toWindow(cleanAntigravityLabel(item.label)))
			}
		}
		return snap
	}
	for _, w := range []*codexBarWindow{e.Usage.Primary, e.Usage.Secondary, e.Usage.Tertiary} {
		if w != nil {
			snap.Windows = append(snap.Windows, w.toWindow(""))
		}
	}
	for _, x := range e.Usage.Extra {
		snap.Windows = append(snap.Windows, x.Window.toWindow(x.Title))
	}
	return snap
}

func cleanAntigravityLabel(title string) string {
	t := strings.TrimSpace(title)
	for _, suffix := range []string{" 5-hour", " weekly", " Weekly"} {
		if strings.HasSuffix(t, suffix) {
			return strings.TrimSpace(strings.TrimSuffix(t, suffix))
		}
	}
	return t
}

func (w codexBarWindow) toWindow(label string) Window {
	win := Window{Kind: kindFor(w.WindowMinutes), Label: label, UsedPercent: w.UsedPercent}
	if t, err := time.Parse(time.RFC3339, w.ResetsAt); err == nil {
		win.ResetsAt = t.UTC()
	}
	return win
}

func (c CodexBar) runTool(ctx context.Context, name string, args ...string) ([]byte, error) {
	return proc.Output(ctx, proc.Spec{Path: name, Args: args, Env: c.Env})
}

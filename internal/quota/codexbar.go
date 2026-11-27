package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"agent-desk/internal/proc"
)

// DefaultCodexBarPath is where the CodexBar app keeps its command-line tool.
const DefaultCodexBarPath = "/Applications/CodexBar.app/Contents/Helpers/CodexBarCLI"

// CodexBar reads Claude's quota through the CodexBar command-line tool,
// which asks the user's own `claude` for its usage. Only the windows and the
// plan name are kept; the account's email and organization are dropped.
type CodexBar struct {
	// Path is the CodexBarCLI program.
	Path string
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
	Provider string `json:"provider"`
	Usage    struct {
		Primary   *codexBarWindow `json:"primary"`
		Secondary *codexBarWindow `json:"secondary"`
		Tertiary  *codexBarWindow `json:"tertiary"`
		Extra     []struct {
			Window codexBarWindow `json:"window"`
			Title  string         `json:"title"`
		} `json:"extraRateWindows"`
		LoginMethod string `json:"loginMethod"`
	} `json:"usage"`
}

// Fetch reads Claude's windows.
func (c CodexBar) Fetch(ctx context.Context) (Snapshot, error) {
	run := c.Run
	if run == nil {
		run = c.runTool
	}
	out, err := run(ctx, c.Path, "usage", "--provider", "claude", "--source", "cli", "--format", "json")
	if err != nil {
		return Snapshot{}, fmt.Errorf("quota: CodexBar: %w", err)
	}
	var entries []codexBarEntry
	if err := json.Unmarshal(out, &entries); err != nil {
		return Snapshot{}, fmt.Errorf("quota: CodexBar printed something other than its JSON: %w", err)
	}
	for _, e := range entries {
		if e.Provider == "claude" {
			return e.snapshot(), nil
		}
	}
	return Snapshot{}, errors.New("quota: CodexBar reported no Claude usage")
}

func (e codexBarEntry) snapshot() Snapshot {
	snap := Snapshot{Plan: e.Usage.LoginMethod}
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

package claude

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"agent-desk/internal/agent"
)

// maxToolText caps a tool's output as kept; the agent's context has it all.
const maxToolText = 64 << 10

// RateLimits are Claude's usage windows, as the stream reports them.
type RateLimits struct {
	FiveHour *Window
	SevenDay *Window
}

// Window is one usage window.
type Window struct {
	// Utilization is the share used, from 0 to 1.
	Utilization float64
	ResetsAt    time.Time
}

type wireWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    int64    `json:"resetsAt"`
}

func (w wireWindow) toWindow() *Window {
	if w.Utilization == nil {
		return nil
	}
	out := &Window{Utilization: *w.Utilization}
	if w.ResetsAt > 0 {
		out.ResetsAt = time.Unix(w.ResetsAt, 0)
	}
	return out
}

var fileTools = map[string]bool{"Write": true, "Edit": true, "MultiEdit": true, "NotebookEdit": true}

const (
	// maxValue is how much of a file's new or replaced text an approval
	// shows; the rest is marked as left out. The path, which says where the
	// text goes, is always whole.
	maxValue = 1 << 10
	// maxShown bounds everything an approval shows. An input that does not
	// fit cannot be shown whole, so it can only be refused.
	maxShown = 16 << 10
)

// fileBodies are the arguments that only carry a file's text.
var (
	fileBodies      = []string{"content", "old_string", "new_string", "new_source"}
	multiEditBodies = []string{"content", "old_string", "new_string", "new_source", "edits"}
	planBodies      = []string{"plan"}
)

var systemReminderRE = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)

// stripSystemReminders removes embedded or trailing <system-reminder>...</system-reminder>
// blocks injected by Claude Code into tool outputs and user messages.
func stripSystemReminders(s string) string {
	if !strings.Contains(s, "<system-reminder>") {
		return s
	}
	return strings.TrimSpace(systemReminderRE.ReplaceAllString(s, ""))
}

// fields is a tool's input read by exact key, as Claude Code reads it: Go's
// struct decoding would also match keys that differ only in case.
type fields map[string]json.RawMessage

func parseFields(raw json.RawMessage) (fields, bool) {
	var f fields
	if json.Unmarshal(raw, &f) != nil || f == nil {
		return nil, false
	}
	return f, true
}

// str is a string argument, or "" when the key is missing or not a string.
func (f fields) str(key string) string {
	var s string
	if json.Unmarshal(f[key], &s) != nil {
		return ""
	}
	return s
}

// toolTitle names a tool call for the transcript.
func toolTitle(name string, input json.RawMessage, roots ...string) string {
	f, _ := parseFields(input)
	if name == "Bash" {
		return firstNonEmpty(f.str("command"), name)
	}
	arg := ""
	switch {
	case f.str("file_path") != "" || f.str("notebook_path") != "":
		arg = relPath(firstNonEmpty(f.str("file_path"), f.str("notebook_path")), roots...)
	case f.str("pattern") != "":
		arg = f.str("pattern")
	case f.str("url") != "":
		arg = f.str("url")
	case f.str("query") != "":
		arg = f.str("query")
	case name == "Task" || name == "Agent":
		arg = f.str("description")
	}
	if arg == "" {
		return name
	}
	return name + " " + arg
}

// newApproval describes a permission request: the exact command, or the
// file, and every other argument the tool was given. A request that cannot
// be shown whole offers only refusals.
func newApproval(id, name string, input json.RawMessage, roots ...string) agent.Approval {
	a := agent.Approval{
		ID: id, Kind: agent.ApprovalTool, Title: name,
		Options: []agent.Decision{agent.Allow, agent.Deny, agent.DenyAndStop},
	}
	f, ok := parseFields(input)
	var shown bool
	switch {
	case !ok:
		shown = false
	case name == "Bash":
		a.Kind, a.Title = agent.ApprovalCommand, f.str("command")
		var rest string
		rest, shown = describe(f, nil, "command", "description", "timeout")
		a.Detail = joinLines(f.str("description"), rest)
		// A command that is not a plain string cannot be shown as it runs.
		shown = shown && a.Title != ""
	case fileTools[name]:
		a.Kind, a.Title = agent.ApprovalFileChange, relPath(firstNonEmpty(f.str("file_path"), f.str("notebook_path")), roots...)
		bodies := fileBodies
		if name == "MultiEdit" {
			bodies = multiEditBodies
		}
		a.Detail, shown = describe(f, bodies)
	case name == "ExitPlanMode":
		a.Detail, shown = describe(f, planBodies)
	default:
		a.Detail, shown = describe(f, nil)
	}
	if !shown {
		a.Partial = true
		a.Options = []agent.Decision{agent.Deny, agent.DenyAndStop}
	} else if a.Kind == agent.ApprovalTool && strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "mcp__") {
		a.Options = []agent.Decision{agent.Allow, agent.AllowForSession, agent.Deny, agent.DenyAndStop}
	}
	return a
}

func shortenString(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	kept := cut(s, limit)
	return fmt.Sprintf("%s… (%d more bytes)", kept, len(s)-len(kept))
}

func shortenEditEntries(raw json.RawMessage, bodies []string) ([]map[string]any, bool) {
	var edits []fields
	if json.Unmarshal(raw, &edits) != nil {
		return nil, false
	}
	limit := maxValue
	if n := len(edits); n > 4 {
		if scaled := (maxShown / 2) / (n * 2); scaled < limit {
			limit = max(scaled, 64)
		}
	}
	out := make([]map[string]any, len(edits))
	for i, ed := range edits {
		entry := make(map[string]any, len(ed))
		for k, v := range ed {
			var s string
			if slices.Contains(bodies, k) && json.Unmarshal(v, &s) == nil && len(s) > limit {
				entry[k] = shortenString(s, limit)
				continue
			}
			entry[k] = v
		}
		out[i] = entry
	}
	return out, true
}

// describe shows the arguments but the skipped ones as a JSON object: every
// key and every value, whole, except the long text of the keys in bodies,
// which is shortened and marked. It reports false when that does not fit.
func describe(f fields, bodies []string, skip ...string) (string, bool) {
	shown := make(map[string]any, len(f))
	for key, raw := range f {
		if slices.Contains(skip, key) {
			continue
		}
		if key == "edits" && slices.Contains(bodies, key) {
			if edits, ok := shortenEditEntries(raw, fileBodies); ok {
				shown[key] = edits
				continue
			}
		}
		var s string
		if slices.Contains(bodies, key) && json.Unmarshal(raw, &s) == nil && len(s) > maxValue {
			shown[key] = shortenString(s, maxValue)
			continue
		}
		shown[key] = raw
	}
	if len(shown) == 0 {
		return "", true
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // show && and < as they are
	if err := enc.Encode(shown); err != nil || b.Len() > maxShown {
		return "", false
	}
	return strings.TrimSuffix(b.String(), "\n"), true
}

// resultText is a tool result's text: a string, or text / tool_reference blocks.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ToolName string `json:"tool_name"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "tool_reference":
			if name := strings.TrimSpace(b.ToolName); name != "" {
				parts = append(parts, name)
			}
		}
	}
	return strings.Join(parts, "\n")
}

// relPath shows a path inside the working directory relative to it. roots
// are the directory as given and as resolved: Claude Code reports real
// paths, and on macOS /tmp and /var are links.
func relPath(path string, roots ...string) string {
	if !filepath.IsAbs(path) {
		return path
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		rel, err := filepath.Rel(root, path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return rel
		}
	}
	return path
}

// rootsOf is a directory as given and, when it differs, as resolved.
func rootsOf(dir string) []string {
	if dir == "" {
		return nil
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		return []string{dir, real}
	}
	return []string{dir}
}

func clip(s string) string { return clipTo(s, maxToolText) }

func clipTo(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return cut(s, n) + "\n…"
}

// cut keeps at most n bytes of s, ending on a whole character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func joinLines(parts ...string) string {
	out := parts[:0:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n")
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

package codex

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"agent-desk/internal/agent"
)

// maxToolText caps the output a tool item keeps; the agent's own context
// holds the rest.
const maxToolText = 64 << 10

// wireItem is the part of a thread item agent-desk shows. Items are flat on
// the wire, so one struct reads every kind.
type wireItem struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	// agentMessage, plan
	Text string `json:"text"`
	// commandExecution
	Command          string          `json:"command"`
	CommandActions   []commandAction `json:"commandActions"`
	AggregatedOutput *string         `json:"aggregatedOutput"`
	ExitCode         *int            `json:"exitCode"`
	Status           string          `json:"status"`
	// fileChange
	Changes []fileChange `json:"changes"`
	// mcpToolCall, dynamicToolCall
	Server  string                    `json:"server"`
	Tool    string                    `json:"tool"`
	Result  json.RawMessage           `json:"result"`
	Error   *struct{ Message string } `json:"error"`
	Success *bool                     `json:"success"`
	// webSearch
	Query string `json:"query"`
}

type commandAction struct {
	Command string `json:"command"`
}

type fileChange struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
}

// toItem maps a thread item to a transcript item. It reports false for items
// the transcript leaves out: the user's own messages, which agent-desk
// records when they are sent, and the agent's hidden reasoning.
func (w wireItem) toItem(cwd string) (agent.Item, bool) {
	it := agent.Item{ID: w.ID, Kind: agent.ItemTool}
	switch w.Type {
	case "agentMessage", "plan":
		it.Kind, it.Text = agent.ItemAgent, w.Text
	case "commandExecution":
		it.Title = commandTitle(w.CommandActions, w.Command)
		if w.AggregatedOutput != nil {
			it.Text = clip(*w.AggregatedOutput)
		}
		it.Failed = failedStatus(w.Status) || (w.ExitCode != nil && *w.ExitCode != 0)
	case "fileChange":
		it.Title = changedPaths(w.Changes, cwd)
		it.Text = clip(diffs(w.Changes, cwd))
		it.Failed = failedStatus(w.Status)
	case "mcpToolCall":
		it.Title = w.Server + "." + w.Tool
		it.Text, it.Failed = toolResult(w)
	case "dynamicToolCall":
		it.Title = w.Tool
		it.Text, it.Failed = toolResult(w)
		it.Failed = it.Failed || (w.Success != nil && !*w.Success)
	case "webSearch":
		it.Title = w.Query
	default:
		return agent.Item{}, false
	}
	return it, true
}

func failedStatus(s string) bool { return s == "failed" || s == "declined" }

func toolResult(w wireItem) (string, bool) {
	if w.Error != nil {
		return clip(w.Error.Message), true
	}
	if len(w.Result) == 0 || string(w.Result) == "null" {
		return "", failedStatus(w.Status)
	}
	return clip(string(w.Result)), failedStatus(w.Status)
}

// commandTitle prefers the parsed commands over the shell wrapper the agent
// runs them in.
func commandTitle(actions []commandAction, command string) string {
	parts := make([]string, 0, len(actions))
	for _, a := range actions {
		if a.Command != "" {
			parts = append(parts, a.Command)
		}
	}
	if len(parts) == 0 {
		return command
	}
	return strings.Join(parts, " && ")
}

func changedPaths(changes []fileChange, cwd string) string {
	paths := make([]string, 0, len(changes))
	for _, c := range changes {
		paths = append(paths, relPath(c.Path, cwd))
	}
	return strings.Join(paths, ", ")
}

func diffs(changes []fileChange, cwd string) string {
	if len(changes) == 1 {
		return changes[0].Diff
	}
	var b strings.Builder
	for _, c := range changes {
		b.WriteString("--- " + relPath(c.Path, cwd) + "\n" + c.Diff)
		if !strings.HasSuffix(c.Diff, "\n") {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// relPath shows a path inside the working directory relative to it.
func relPath(path, cwd string) string {
	if cwd == "" || !filepath.IsAbs(path) {
		return path
	}
	rel, err := filepath.Rel(cwd, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return path
	}
	return rel
}

func clip(s string) string {
	if len(s) <= maxToolText {
		return s
	}
	cut := maxToolText
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	return s[:cut] + "\n…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

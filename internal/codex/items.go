package codex

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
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
	Text      string          `json:"text"`
	Questions []asyncQuestion `json:"questions"`
	// reasoning
	Summary []string `json:"summary"`
	Content []string `json:"content"`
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
	// collabAgentToolCall
	Prompt            *string                     `json:"prompt"`
	Model             *string                     `json:"model"`
	ReasoningEffort   *string                     `json:"reasoningEffort"`
	SenderThreadID    string                      `json:"senderThreadId"`
	ReceiverThreadIDs []string                    `json:"receiverThreadIds"`
	AgentsStates      map[string]collabAgentState `json:"agentsStates"`
	// subAgentActivity
	AgentPath     string `json:"agentPath"`
	AgentThreadID string `json:"agentThreadId"`
	Kind          string `json:"kind"`
}

type asyncQuestion struct {
	Title   string   `json:"title"`
	Options []string `json:"options"`
}

type collabAgentState struct {
	Status  string  `json:"status"`
	Message *string `json:"message"`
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
// records when they are sent, and empty reasoning items.
func (w wireItem) toItem(cwd string) (agent.Item, bool) {
	it := agent.Item{ID: w.ID, Kind: agent.ItemTool}
	switch w.Type {
	case "agentMessage", "plan":
		it.Kind, it.Text = agent.ItemAgent, w.Text
		it.Questions = asyncQuestions(w.ID, w.Questions)
	case "reasoning":
		text := reasoningText(w.Summary, w.Content)
		if text == "" {
			return agent.Item{}, false
		}
		it.Kind, it.Text = agent.ItemThinking, clip(text)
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
	case "collabAgentToolCall":
		it.Title = collabToolTitle(w)
		it.Text = clip(collabToolText(w))
		it.Failed = failedStatus(w.Status)
	case "subAgentActivity":
		it.Title = subAgentActivityTitle(w)
		it.Failed = w.Kind == "interrupted"
	default:
		return agent.Item{}, false
	}
	return it, true
}

func asyncQuestions(itemID string, raw []asyncQuestion) []agent.Question {
	if len(raw) == 0 {
		return nil
	}
	out := make([]agent.Question, 0, len(raw))
	for i, aq := range raw {
		title := strings.TrimSpace(aq.Title)
		if title == "" {
			continue
		}
		opts := make([]agent.QuestionOption, 0, len(aq.Options))
		for _, opt := range aq.Options {
			if lbl := strings.TrimSpace(opt); lbl != "" {
				opts = append(opts, agent.QuestionOption{Label: lbl})
			}
		}
		out = append(out, agent.Question{
			ID:         fmt.Sprintf("%s-q%d", itemID, i+1),
			Text:       title,
			Options:    opts,
			AllowOther: true,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func collabToolTitle(w wireItem) string {
	label := "Sub-agent"
	switch w.Tool {
	case "spawnAgent":
		label = "Spawn sub-agent"
	case "followupTask":
		label = "Follow-up sub-agent"
	case "sendInput", "sendMessage":
		label = "Message sub-agent"
	case "wait":
		label = "Wait for sub-agent"
	case "resumeAgent":
		label = "Resume sub-agent"
	case "closeAgent":
		label = "Close sub-agent"
	case "interruptAgent":
		label = "Interrupt sub-agent"
	case "listAgents":
		label = "List sub-agents"
	default:
		if strings.TrimSpace(w.Tool) != "" {
			label = w.Tool
		}
	}
	if w.Prompt != nil {
		if brief := firstLineSummary(*w.Prompt, 72); brief != "" {
			return label + ": " + brief
		}
	}
	if len(w.ReceiverThreadIDs) == 1 {
		return fmt.Sprintf("%s (%s)", label, shortThreadID(w.ReceiverThreadIDs[0]))
	}
	if len(w.ReceiverThreadIDs) > 1 {
		return fmt.Sprintf("%s (%d)", label, len(w.ReceiverThreadIDs))
	}
	return label
}

func collabToolText(w wireItem) string {
	var parts []string
	if w.Prompt != nil {
		if p := strings.TrimSpace(*w.Prompt); p != "" {
			parts = append(parts, p)
		}
	}
	ids := orderedCollabIDs(w.ReceiverThreadIDs, w.AgentsStates)
	for _, tid := range ids {
		st, ok := w.AgentsStates[tid]
		if !ok {
			continue
		}
		line := fmt.Sprintf("[%s] %s", shortThreadID(tid), st.Status)
		if st.Message != nil {
			if msg := strings.TrimSpace(*st.Message); msg != "" {
				line += ": " + msg
			}
		}
		parts = append(parts, line)
	}
	return strings.Join(parts, "\n\n")
}

func subAgentActivityTitle(w wireItem) string {
	name := shortAgentPath(w.AgentPath)
	if name == "" {
		name = shortThreadID(w.AgentThreadID)
	}
	if name == "" {
		name = "sub-agent"
	}
	if w.Kind != "" {
		return fmt.Sprintf("Sub-agent %s (%s)", name, w.Kind)
	}
	return "Sub-agent " + name
}

func shortAgentPath(p string) string {
	p = strings.Trim(strings.TrimSpace(p), "/")
	if p == "" {
		return ""
	}
	if i := strings.LastIndex(p, "/"); i >= 0 && i+1 < len(p) {
		return p[i+1:]
	}
	return p
}

func shortThreadID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 12 {
		return id[:8]
	}
	return id
}

func firstLineSummary(s string, maxRunes int) string {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		r := []rune(t)
		if len(r) > maxRunes {
			return string(r[:maxRunes]) + "…"
		}
		return t
	}
	return ""
}

func orderedCollabIDs(receivers []string, states map[string]collabAgentState) []string {
	seen := make(map[string]bool, len(receivers)+len(states))
	out := make([]string, 0, len(receivers)+len(states))
	for _, id := range receivers {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	var extra []string
	for id := range states {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			extra = append(extra, id)
		}
	}
	slices.Sort(extra)
	return append(out, extra...)
}

func failedStatus(s string) bool { return s == "failed" || s == "declined" }

// reasoningText joins the non-empty summary parts (or raw content parts when
// there is no summary) of a reasoning item.
func reasoningText(summary, content []string) string {
	join := func(parts []string) string {
		kept := make([]string, 0, len(parts))
		for _, p := range parts {
			if strings.TrimSpace(p) != "" {
				kept = append(kept, strings.TrimSpace(p))
			}
		}
		return strings.Join(kept, "\n\n")
	}
	if s := join(summary); s != "" {
		return s
	}
	return join(content)
}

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

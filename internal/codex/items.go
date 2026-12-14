package codex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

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
	Server       string                    `json:"server"`
	Tool         string                    `json:"tool"`
	Namespace    string                    `json:"namespace"`
	Arguments    json.RawMessage           `json:"arguments"`
	Result       json.RawMessage           `json:"result"`
	ContentItems []contentOutputItem       `json:"contentItems"`
	Error        *struct{ Message string } `json:"error"`
	Success      *bool                     `json:"success"`
	// webSearch
	Query   string            `json:"query"`
	Action  *webSearchAction  `json:"action"`
	Results []webSearchResult `json:"results"`
	// imageView
	Path string `json:"path"`
	// imageGeneration
	RevisedPrompt string          `json:"revisedPrompt"`
	SavedPath     string          `json:"savedPath"`
	Failure       json.RawMessage `json:"failure"`
	// enteredReviewMode, exitedReviewMode
	Review string `json:"review"`
	// functionCallOutput
	Name   string          `json:"name"`
	Output json.RawMessage `json:"output"`
	// sleep
	DurationMs int64 `json:"durationMs"`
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

type webSearchAction struct {
	Type    string   `json:"type"`
	Query   string   `json:"query"`
	Queries []string `json:"queries"`
	URL     string   `json:"url"`
	Pattern string   `json:"pattern"`
}

type webSearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Domain  string `json:"domain"`
	Snippet string `json:"snippet"`
}

type contentOutputItem struct {
	Type          string `json:"type"`
	Text          string `json:"text"`
	ImageURL      string `json:"imageUrl"`
	ImageURLSnake string `json:"image_url"`
	AudioURL      string `json:"audioUrl"`
	AudioURLSnake string `json:"audio_url"`
	MimeType      string `json:"mimeType"`
	MimeTypeSnake string `json:"mime_type"`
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
		it.Title = mcpToolTitle(w)
		it.Text, it.Failed = toolResult(w)
	case "dynamicToolCall":
		it.Title = dynamicToolTitle(w)
		if len(w.ContentItems) > 0 {
			it.Text = clip(formatContentItems(w.ContentItems))
			it.Failed = failedStatus(w.Status) || w.Error != nil
			if w.Error != nil && it.Text == "" {
				it.Text = clip(w.Error.Message)
			}
		} else {
			it.Text, it.Failed = toolResult(w)
		}
		it.Failed = it.Failed || (w.Success != nil && !*w.Success)
	case "webSearch":
		it.Title = webSearchTitle(w)
		it.Text = webSearchText(w.Results)
	case "imageView":
		p := cleanFilePath(w.Path)
		if p == "" {
			it.Title = "View image"
		} else {
			it.Title = "View image: " + filepath.Base(p)
			it.Text = p
		}
	case "imageGeneration":
		it.Title = "Generate image"
		it.Text, it.Failed = imageGenerationDetails(w)
	case "enteredReviewMode":
		it.Title, it.Text = reviewModeItem("Entered review", w.Review)
	case "exitedReviewMode":
		it.Title, it.Text = reviewModeItem("Exited review", w.Review)
	case "functionCallOutput":
		it.Title = functionCallOutputTitle(w)
		it.Text = functionCallOutputText(w.Output)
	case "sleep":
		it.Title = "Wait " + formatDurationMs(w.DurationMs)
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
	if text, isErr, ok := formatMCPResult(w.Result); ok {
		return text, failedStatus(w.Status) || isErr
	}
	return clip(string(w.Result)), failedStatus(w.Status)
}

func mcpToolTitle(w wireItem) string {
	base := w.Server + "." + w.Tool
	if w.Server == "" {
		base = w.Tool
	}
	if arg := conciseToolArg(w.Arguments); arg != "" && base != "" {
		return base + " — " + arg
	}
	return base
}

func dynamicToolTitle(w wireItem) string {
	base := strings.TrimSpace(w.Tool)
	if ns := strings.TrimSpace(w.Namespace); ns != "" {
		if base != "" {
			base = ns + "." + base
		} else {
			base = ns
		}
	}
	if arg := conciseToolArg(w.Arguments); arg != "" && base != "" {
		return base + " — " + arg
	}
	return base
}

func conciseToolArg(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || len(obj) == 0 {
		return ""
	}
	for _, key := range []string{"title", "url", "path", "query", "command"} {
		if s, ok := obj[key].(string); ok {
			if brief := firstLineSummary(s, 72); brief != "" {
				return brief
			}
		}
	}
	return ""
}

func formatMCPResult(raw json.RawMessage) (string, bool, bool) {
	var res struct {
		Content           []json.RawMessage `json:"content"`
		StructuredContent json.RawMessage   `json:"structuredContent"`
		IsError           bool              `json:"isError"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return "", false, false
	}
	hasStructured := len(res.StructuredContent) > 0 && string(res.StructuredContent) != "null"
	if res.Content == nil && !hasStructured {
		return "", false, false
	}
	var parts []string
	for _, elem := range res.Content {
		if blockText := formatMCPContentBlock(elem); blockText != "" {
			parts = append(parts, blockText)
		}
	}
	if len(parts) == 0 && hasStructured {
		var buf bytes.Buffer
		if json.Compact(&buf, res.StructuredContent) == nil {
			parts = append(parts, buf.String())
		} else {
			parts = append(parts, string(res.StructuredContent))
		}
	}
	return clip(strings.Join(parts, "\n\n")), res.IsError, true
}

func formatMCPContentBlock(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var b struct {
		Type          string `json:"type"`
		Text          string `json:"text"`
		MimeType      string `json:"mimeType"`
		MimeTypeSnake string `json:"mime_type"`
		Data          string `json:"data"`
		URI           string `json:"uri"`
		Name          string `json:"name"`
		Resource      *struct {
			URI           string `json:"uri"`
			MimeType      string `json:"mimeType"`
			MimeTypeSnake string `json:"mime_type"`
			Text          string `json:"text"`
			Blob          string `json:"blob"`
		} `json:"resource"`
	}
	if json.Unmarshal(raw, &b) != nil {
		return ""
	}
	mime := firstNonEmpty(strings.TrimSpace(b.MimeType), strings.TrimSpace(b.MimeTypeSnake))
	switch b.Type {
	case "text", "inputText", "input_text":
		return strings.TrimSpace(b.Text)
	case "image", "inputImage", "input_image":
		if mime != "" {
			return "[image: " + mime + "]"
		}
		return "[image]"
	case "audio", "inputAudio", "input_audio":
		if mime != "" {
			return "[audio: " + mime + "]"
		}
		return "[audio]"
	case "resource":
		if b.Resource == nil {
			return ""
		}
		if t := strings.TrimSpace(b.Resource.Text); t != "" {
			return t
		}
		rmime := firstNonEmpty(strings.TrimSpace(b.Resource.MimeType), strings.TrimSpace(b.Resource.MimeTypeSnake))
		if b.Resource.Blob != "" {
			if rmime != "" {
				return "[resource: " + rmime + "]"
			}
			return "[resource]"
		}
		if u := strings.TrimSpace(b.Resource.URI); u != "" {
			return "[resource: " + u + "]"
		}
		return ""
	case "resource_link":
		if label := firstNonEmpty(strings.TrimSpace(b.Name), strings.TrimSpace(b.URI)); label != "" {
			return "[resource: " + label + "]"
		}
		return ""
	default:
		if t := strings.TrimSpace(b.Text); t != "" {
			return t
		}
		if b.Data != "" {
			kind := firstNonEmpty(strings.TrimSpace(b.Type), "binary")
			if mime != "" {
				return "[" + kind + ": " + mime + "]"
			}
			return "[" + kind + "]"
		}
		var buf bytes.Buffer
		if json.Compact(&buf, raw) == nil {
			return buf.String()
		}
		return strings.TrimSpace(string(raw))
	}
}

func formatContentItems(items []contentOutputItem) string {
	var parts []string
	for _, it := range items {
		mime := firstNonEmpty(strings.TrimSpace(it.MimeType), strings.TrimSpace(it.MimeTypeSnake))
		switch it.Type {
		case "inputText", "input_text", "text", "":
			if t := strings.TrimSpace(it.Text); t != "" {
				parts = append(parts, t)
			}
		case "inputImage", "input_image", "image":
			if mime != "" {
				parts = append(parts, "[image: "+mime+"]")
			} else {
				parts = append(parts, "[image]")
			}
		case "inputAudio", "input_audio", "audio":
			if mime != "" {
				parts = append(parts, "[audio: "+mime+"]")
			} else {
				parts = append(parts, "[audio]")
			}
		case "encrypted_content":
			parts = append(parts, "[encrypted]")
		default:
			if t := strings.TrimSpace(it.Text); t != "" {
				parts = append(parts, t)
			} else if firstNonEmpty(it.ImageURL, it.ImageURLSnake) != "" {
				parts = append(parts, "[image]")
			} else if firstNonEmpty(it.AudioURL, it.AudioURLSnake) != "" {
				parts = append(parts, "[audio]")
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

func webSearchTitle(w wireItem) string {
	if q := strings.TrimSpace(w.Query); q != "" {
		return q
	}
	if w.Action != nil {
		if q := strings.TrimSpace(w.Action.Query); q != "" {
			return q
		}
		if len(w.Action.Queries) > 0 {
			var qs []string
			for _, q := range w.Action.Queries {
				if t := strings.TrimSpace(q); t != "" {
					qs = append(qs, t)
				}
			}
			if len(qs) > 0 {
				return strings.Join(qs, ", ")
			}
		}
		if u := strings.TrimSpace(w.Action.URL); u != "" {
			return u
		}
		if p := strings.TrimSpace(w.Action.Pattern); p != "" {
			return p
		}
	}
	return "Web search"
}

func webSearchText(results []webSearchResult) string {
	var blocks []string
	for _, r := range results {
		title := strings.TrimSpace(r.Title)
		loc := firstNonEmpty(strings.TrimSpace(r.URL), strings.TrimSpace(r.Domain))
		snippet := strings.TrimSpace(r.Snippet)
		var lines []string
		header := title
		switch {
		case header != "" && loc != "":
			header += " — " + loc
		case header == "":
			header = loc
		}
		if header != "" {
			lines = append(lines, header)
		}
		if snippet != "" {
			lines = append(lines, snippet)
		}
		if len(lines) > 0 {
			blocks = append(blocks, strings.Join(lines, "\n"))
		}
	}
	return clip(strings.Join(blocks, "\n\n"))
}

func cleanFilePath(raw string) string {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "file://") {
		return s
	}
	if u, err := url.Parse(s); err == nil && u.Scheme == "file" {
		p := u.Path
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			p = "//" + u.Host + p
		}
		if len(p) >= 3 && p[0] == '/' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' {
			p = p[1:]
		}
		if p != "" {
			return p
		}
	}
	trimmed := strings.TrimPrefix(s, "file://")
	if unescaped, err := url.PathUnescape(trimmed); err == nil {
		return unescaped
	}
	return trimmed
}

func imageGenerationDetails(w wireItem) (string, bool) {
	failMsg, hasFailure := formatImageGenerationFailure(w.Failure)
	failed := failedStatus(w.Status) || hasFailure
	var lines []string
	if st := strings.TrimSpace(w.Status); st != "" {
		lines = append(lines, "Status: "+st)
	}
	if failMsg != "" {
		lines = append(lines, "Error: "+failMsg)
	}
	if saved := cleanFilePath(w.SavedPath); saved != "" {
		lines = append(lines, "Saved: "+saved)
	}
	if prompt := strings.TrimSpace(w.RevisedPrompt); prompt != "" {
		lines = append(lines, "Prompt: "+prompt)
	}
	return clip(strings.Join(lines, "\n")), failed
}

func formatImageGenerationFailure(raw json.RawMessage) (string, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if msg := strings.TrimSpace(s); msg != "" {
			return msg, true
		}
		return "", false
	}
	var obj struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Reason  string `json:"reason"`
		LimitID string `json:"limitId"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		if msg := firstNonEmpty(strings.TrimSpace(obj.Message), strings.TrimSpace(obj.Reason)); msg != "" {
			return msg, true
		}
		if obj.Type == "usageLimitExceeded" {
			if id := strings.TrimSpace(obj.LimitID); id != "" {
				return "usage limit exceeded (" + id + ")", true
			}
			return "usage limit exceeded", true
		}
		if t := strings.TrimSpace(obj.Type); t != "" {
			return t, true
		}
	}
	return trimmed, true
}

func reviewModeItem(prefix, review string) (string, string) {
	r := strings.TrimSpace(review)
	if r == "" {
		return prefix, ""
	}
	if brief := firstLineSummary(r, 72); brief != "" {
		return prefix + ": " + brief, clip(r)
	}
	return prefix, clip(r)
}

func functionCallOutputTitle(w wireItem) string {
	base := strings.TrimSpace(w.Name)
	if ns := strings.TrimSpace(w.Namespace); ns != "" {
		if base != "" {
			base = ns + "." + base
		} else {
			base = ns
		}
	}
	if base == "" {
		return "Function output"
	}
	return base
}

func functionCallOutputText(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return clip(s)
	}
	var items []contentOutputItem
	if json.Unmarshal(raw, &items) == nil {
		return clip(formatContentItems(items))
	}
	return clip(trimmed)
}

func formatDurationMs(ms int64) string {
	if ms <= 0 {
		return "0s"
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	s := (time.Duration(ms) * time.Millisecond).String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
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

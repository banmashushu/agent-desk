package antigravity

import (
	"bufio"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"agent-desk/internal/agent"
)

const (
	subagentPollInterval = 1500 * time.Millisecond
	maxTranscriptLineLen = 4 << 20
)

// subagentCall is what earlier updates of a subagent tool call said: ACP
// sends later updates of the same toolCallId sparsely, often with only the
// status and the result, so the tool's name and input are kept by ID.
type subagentCall struct {
	name, title string
	input       json.RawMessage
}

type subagentTask struct {
	seq        int
	toolCallID string
	info       agent.BackgroundTask
}

var (
	reConvID = regexp.MustCompile(`"conversationId"\s*:\s*"([^"]+)"`)
	reLogURI = regexp.MustCompile(`"logAbsoluteUri"\s*:\s*"([^"]+)"`)
)

func isInvokeSubagentTool(name, title string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	t := strings.ToLower(strings.TrimSpace(title))
	return strings.Contains(n, "invoke_subagent") || strings.Contains(t, "invoke_subagent")
}

func isManageSubagentsTool(name, title string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	t := strings.ToLower(strings.TrimSpace(title))
	return strings.Contains(n, "manage_subagents") || strings.Contains(t, "manage_subagents")
}

type invokeSubagentInput struct {
	Role      string `json:"role"`
	TypeName  string `json:"typeName"`
	TypeSnake string `json:"type_name"`
	Prompt    string `json:"prompt"`
}

func parseInvokeSubagentInput(raw json.RawMessage) (role, kind, prompt string) {
	if len(raw) == 0 {
		return "", "", ""
	}
	var in invokeSubagentInput
	if json.Unmarshal(raw, &in) != nil {
		return "", "", ""
	}
	role = strings.TrimSpace(in.Role)
	kind = strings.TrimSpace(in.TypeName)
	if kind == "" {
		kind = strings.TrimSpace(in.TypeSnake)
	}
	prompt = strings.TrimSpace(in.Prompt)
	return role, kind, prompt
}

func parseSubagentOutput(raw json.RawMessage) (convID, logPath string) {
	if len(raw) == 0 {
		return "", ""
	}
	// 1. Direct JSON object.
	var direct struct {
		ConversationID string `json:"conversationId"`
		LogAbsoluteURI string `json:"logAbsoluteUri"`
	}
	if json.Unmarshal(raw, &direct) == nil {
		if direct.ConversationID != "" || direct.LogAbsoluteURI != "" {
			return strings.TrimSpace(direct.ConversationID), fileURIToPath(direct.LogAbsoluteURI)
		}
	}
	// 2. Embedded JSON inside string / ACP output envelope.
	text := extractToolOutput(raw)
	if text == "" {
		text = string(raw)
	}
	if m := reConvID.FindStringSubmatch(text); len(m) == 2 {
		convID = strings.TrimSpace(m[1])
	}
	if m := reLogURI.FindStringSubmatch(text); len(m) == 2 {
		logPath = fileURIToPath(m[1])
	}
	return convID, logPath
}

func fileURIToPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.HasPrefix(strings.ToLower(raw), "file://") {
		return filepath.Clean(raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	p := u.Path
	// Handle file:///C:/... on Windows.
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

// trackSubagentToolCallLocked updates background task state for invoke_subagent
// and manage_subagents ACP tool calls. Returns true if the background poller
// should be ensured running.
func (s *acpSession) trackSubagentToolCallLocked(toolCallID, name, title, status string, rawInput, rawOutput json.RawMessage) bool {
	name, title, rawInput = s.mergeSubagentCallLocked(toolCallID, name, title, status, rawInput)
	if isManageSubagentsTool(name, title) && (status == "completed" || status == "") {
		s.applyManageSubagentsLocked(rawInput)
		return false
	}
	if !isInvokeSubagentTool(name, title) {
		return false
	}
	role, kind, prompt := parseInvokeSubagentInput(rawInput)
	convID, logPath := parseSubagentOutput(rawOutput)

	// Locate existing entry by toolCallID or convID.
	key := ""
	for k, t := range s.subagents {
		if t.toolCallID == toolCallID || (convID != "" && k == convID) {
			key = k
			break
		}
	}
	var entry subagentTask
	if key != "" {
		entry = s.subagents[key]
		if convID != "" && key != convID {
			delete(s.subagents, key)
			key = convID
			entry.info.ID = convID
		}
	} else {
		s.subagentSeq++
		key = toolCallID
		if convID != "" {
			key = convID
		}
		entry = subagentTask{
			seq:        s.subagentSeq,
			toolCallID: toolCallID,
			info: agent.BackgroundTask{
				ID:      key,
				Status:  "running",
				Started: time.Now(),
			},
		}
	}

	if role != "" {
		entry.info.Description = role
	} else if entry.info.Description == "" {
		if kind != "" {
			entry.info.Description = kind
		} else {
			entry.info.Description = "Subagent"
		}
	}
	if kind != "" {
		entry.info.Kind = kind
	}
	if prompt != "" {
		entry.info.Prompt = prompt
	}
	if logPath != "" {
		entry.info.OutputFile = logPath
	}
	if status == "failed" {
		entry.info.Status = "failed"
		entry.info.Stopped = time.Now()
	}

	if s.subagents == nil {
		s.subagents = map[string]subagentTask{}
	}
	s.subagents[key] = entry
	s.reportTasksLocked()
	return entry.info.Running() && entry.info.OutputFile != ""
}

// mergeSubagentCallLocked fills in what a sparse update of toolCallID
// left out from the earlier updates of the same call, and remembers the
// call while it is a subagent tool still in progress.
func (s *acpSession) mergeSubagentCallLocked(toolCallID, name, title, status string, rawInput json.RawMessage) (string, string, json.RawMessage) {
	if toolCallID == "" {
		return name, title, rawInput
	}
	prev, seen := s.subagentCalls[toolCallID]
	if !seen {
		// A call first seen without its name may still be a known task.
		for _, t := range s.subagents {
			if t.toolCallID == toolCallID && !isInvokeSubagentTool(name, title) && !isManageSubagentsTool(name, title) {
				prev, seen = subagentCall{name: "invoke_subagent"}, true
				break
			}
		}
	}
	if seen {
		if strings.TrimSpace(name) == "" {
			name = prev.name
		}
		if strings.TrimSpace(title) == "" {
			title = prev.title
		}
		if len(rawInput) == 0 {
			rawInput = prev.input
		}
	}
	if !isInvokeSubagentTool(name, title) && !isManageSubagentsTool(name, title) {
		return name, title, rawInput
	}
	if status == "completed" || status == "failed" {
		delete(s.subagentCalls, toolCallID)
		return name, title, rawInput
	}
	if s.subagentCalls == nil {
		s.subagentCalls = map[string]subagentCall{}
	}
	s.subagentCalls[toolCallID] = subagentCall{name: name, title: title, input: rawInput}
	return name, title, rawInput
}

func (s *acpSession) applyManageSubagentsLocked(rawInput json.RawMessage) {
	if len(rawInput) == 0 || len(s.subagents) == 0 {
		return
	}
	var in struct {
		Action          string   `json:"action"`
		ConversationIDs []string `json:"conversationIds"`
	}
	if json.Unmarshal(rawInput, &in) != nil {
		return
	}
	now := time.Now()
	changed := false
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "kill_all":
		for k, t := range s.subagents {
			if t.info.Running() {
				t.info.Status = "killed"
				t.info.Stopped = now
				s.subagents[k] = t
				changed = true
			}
		}
	case "kill":
		for _, id := range in.ConversationIDs {
			if t, ok := s.subagents[id]; ok && t.info.Running() {
				t.info.Status = "killed"
				t.info.Stopped = now
				s.subagents[id] = t
				changed = true
			}
		}
	}
	if changed {
		s.reportTasksLocked()
	}
}

// forgetEndedTasksLocked drops tasks that ended in a previous turn when a new
// user turn starts, matching claude/background_report.go.
func (s *acpSession) forgetEndedTasksLocked() {
	for id, t := range s.subagents {
		if !t.info.Running() {
			delete(s.subagents, id)
		}
	}
	s.reportTasksLocked()
}

// finishTurnTasks synchronizes subagent status when the parent turn finishes:
// polls live transcripts once synchronously, marks unobservable tasks done on
// normal completion, and marks running tasks cancelled on interrupt/failure.
func (s *acpSession) finishTurnTasks(endStatus agent.Status) {
	s.syncSubagentTranscripts()

	s.mu.Lock()
	if s.closed || len(s.subagents) == 0 {
		s.mu.Unlock()
		return
	}
	now := time.Now()
	for id, t := range s.subagents {
		if !t.info.Running() {
			continue
		}
		switch endStatus {
		case agent.StatusInterrupted:
			t.info.Status = "cancelled"
			t.info.Stopped = now
			s.subagents[id] = t
		case agent.StatusFailed:
			t.info.Status = "stopped"
			t.info.Stopped = now
			s.subagents[id] = t
		default:
			// Tasks without an observable transcript file cannot report
			// completion asynchronously, so close them with the turn.
			if t.info.OutputFile == "" {
				t.info.Status = "completed"
				t.info.Stopped = now
				s.subagents[id] = t
			}
		}
	}
	s.reportTasksLocked()
	evs := s.drainPendingEventsLocked()
	s.mu.Unlock()
	for _, ev := range evs {
		s.emit(ev)
	}
}

// reportTasksLocked emits agent.BackgroundTasks sorted by start order whenever
// the list changed (mirroring internal/claude/background_report.go).
func (s *acpSession) reportTasksLocked() {
	list := make([]subagentTask, 0, len(s.subagents))
	for _, t := range s.subagents {
		list = append(list, t)
	}
	slices.SortFunc(list, func(a, b subagentTask) int { return a.seq - b.seq })
	out := make([]agent.BackgroundTask, len(list))
	for i, t := range list {
		out[i] = t.info
	}
	if slices.Equal(out, s.background) {
		return
	}
	s.background = out
	s.pendingEvents = append(s.pendingEvents, agent.BackgroundTasks{Tasks: slices.Clone(out)})
}

func (s *acpSession) drainPendingEventsLocked() []agent.Event {
	if len(s.pendingEvents) == 0 {
		return nil
	}
	evs := s.pendingEvents
	s.pendingEvents = nil
	return evs
}

func (s *acpSession) ensureTaskPoller() {
	s.mu.Lock()
	if s.closed || s.pollRunning {
		s.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	s.pollStop = stop
	s.pollRunning = true
	s.mu.Unlock()

	go func() {
		interval := s.pollInterval
		if interval <= 0 {
			interval = subagentPollInterval
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if !s.syncSubagentTranscripts() {
					s.mu.Lock()
					if s.pollStop == stop {
						s.pollRunning = false
						s.pollStop = nil
					}
					s.mu.Unlock()
					return
				}
			}
		}
	}()
}

func (s *acpSession) stopTaskPollerLocked() {
	if s.pollStop != nil {
		close(s.pollStop)
		s.pollStop = nil
	}
	s.pollRunning = false
}

// syncSubagentTranscripts inspects transcript.jsonl files of running subagents
// and emits updated BackgroundTasks events. Returns true while at least one
// observable subagent is still running.
func (s *acpSession) syncSubagentTranscripts() bool {
	type target struct {
		id   string
		path string
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	var targets []target
	for id, t := range s.subagents {
		if t.info.Running() && t.info.OutputFile != "" {
			targets = append(targets, target{id: id, path: t.info.OutputFile})
		}
	}
	s.mu.Unlock()
	if len(targets) == 0 {
		return false
	}

	type probe struct {
		id     string
		status subagentTranscriptState
	}
	results := make([]probe, 0, len(targets))
	for _, tg := range targets {
		if st, ok := probeSubagentTranscript(tg.path); ok {
			results = append(results, probe{id: tg.id, status: st})
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	now := time.Now()
	for _, r := range results {
		t, ok := s.subagents[r.id]
		if !ok || !t.info.Running() {
			continue
		}
		if r.status.toolUses > t.info.ToolUses {
			t.info.ToolUses = r.status.toolUses
		}
		if r.status.lastTool != "" {
			t.info.LastTool = r.status.lastTool
		}
		if r.status.summary != "" {
			t.info.Summary = r.status.summary
		}
		if r.status.status != "" && r.status.status != "running" {
			t.info.Status = r.status.status
			if !r.status.stoppedAt.IsZero() {
				t.info.Stopped = r.status.stoppedAt
			} else {
				t.info.Stopped = now
			}
		}
		s.subagents[r.id] = t
	}
	s.reportTasksLocked()
	evs := s.drainPendingEventsLocked()
	stillRunning := false
	for _, t := range s.subagents {
		if t.info.Running() && t.info.OutputFile != "" {
			stillRunning = true
			break
		}
	}
	s.mu.Unlock()

	for _, ev := range evs {
		s.emit(ev)
	}
	return stillRunning
}

type subagentTranscriptState struct {
	status    string
	toolUses  int
	lastTool  string
	summary   string
	stoppedAt time.Time
}

type agyTranscriptRecord struct {
	StepIndex       int       `json:"step_index"`
	Source          string    `json:"source"`
	Type            string    `json:"type"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
	Model           string    `json:"model"`
	InputTokens     int64     `json:"input_tokens"`
	CacheReadTokens int64     `json:"cache_read_tokens"`
	OutputTokens    int64     `json:"output_tokens"`
	Thinking        string    `json:"thinking"`
	Content         string    `json:"content"`
	ToolCalls       []struct {
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	} `json:"tool_calls"`
}

func probeSubagentTranscript(path string) (subagentTranscriptState, bool) {
	f, err := os.Open(path)
	if err != nil {
		return subagentTranscriptState{}, false
	}
	defer f.Close()

	st := subagentTranscriptState{status: "running"}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 16<<10), maxTranscriptLineLen)
	var lastPlanner *agyTranscriptRecord
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec agyTranscriptRecord
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		if rec.Type != "PLANNER_RESPONSE" {
			continue
		}
		cp := rec
		lastPlanner = &cp
		for _, tc := range rec.ToolCalls {
			st.toolUses++
			if tc.Name != "" {
				st.lastTool = tc.Name
			}
			if tc.Name == "send_message" {
				if msg := unquoteTranscriptArg(tc.Args["Message"]); msg != "" {
					st.summary = firstSummaryLine(msg)
				}
			}
		}
		if txt := strings.TrimSpace(rec.Content); txt != "" && st.summary == "" {
			st.summary = firstSummaryLine(txt)
		}
	}
	if lastPlanner == nil {
		return st, true
	}
	switch strings.ToUpper(strings.TrimSpace(lastPlanner.Status)) {
	case "CANCELED", "CANCELLED":
		st.status = "cancelled"
		st.stoppedAt = lastPlanner.CreatedAt
	case "FAILED", "ERROR":
		st.status = "failed"
		st.stoppedAt = lastPlanner.CreatedAt
	case "DONE":
		// A DONE planner response with no further tool_calls marks the end of
		// the subagent's run.
		if len(lastPlanner.ToolCalls) == 0 {
			st.status = "completed"
			st.stoppedAt = lastPlanner.CreatedAt
			if txt := strings.TrimSpace(lastPlanner.Content); txt != "" && st.summary == "" {
				st.summary = firstSummaryLine(txt)
			}
		}
	}
	return st, true
}

func unquoteTranscriptArg(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var unquoted string
		if json.Unmarshal([]byte(s), &unquoted) == nil {
			return strings.TrimSpace(unquoted)
		}
	}
	return s
}

func firstSummaryLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "#*- "))
		if line != "" {
			if len([]rune(line)) > 120 {
				return string([]rune(line)[:120]) + "…"
			}
			return line
		}
	}
	return ""
}

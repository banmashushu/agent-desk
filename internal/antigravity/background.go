package antigravity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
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
	subagentPollInterval     = 1500 * time.Millisecond
	subagentStalePollTimeout = 10 * time.Minute
	maxTranscriptLineLen     = 4 << 20
)

// subagentCall is what earlier updates of a subagent tool call said: ACP
// sends later updates of the same toolCallId sparsely, often with only the
// status and the result, so the tool's name and input are kept by ID.
type subagentCall struct {
	name, title string
	input       json.RawMessage
}

type subagentTask struct {
	seq          int
	turnID       string
	toolCallID   string
	info         agent.BackgroundTask
	lastActivity time.Time
	pollStale    bool
}

func (s *acpSession) nowTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *acpSession) stalePollTimeout() time.Duration {
	if s.pollStaleTimeout > 0 {
		return s.pollStaleTimeout
	}
	return subagentStalePollTimeout
}

func isSubagentStale(t subagentTask, now time.Time, timeout time.Duration) bool {
	if timeout <= 0 {
		return false
	}
	last := t.lastActivity
	if last.IsZero() {
		last = t.info.Started
	}
	if last.IsZero() {
		return false
	}
	return now.Sub(last) > timeout
}

type versionedBgEvent struct {
	seq uint64
	ev  agent.Event
}

type transcriptStat struct {
	size    int64
	modTime time.Time
}

func (a transcriptStat) equal(b transcriptStat) bool {
	return a.size == b.size && a.modTime.Equal(b.modTime)
}

type parentTranscriptCache struct {
	path     string
	stat     transcriptStat
	launches []parentSubagentLaunch
}

type subagentTranscriptCache struct {
	stat  transcriptStat
	state subagentTranscriptState
}

var (
	reConvID = regexp.MustCompile(`"conversationId"\s*:\s*"((?:[^"\\]|\\.)+)"`)
	reLogURI = regexp.MustCompile(`"logAbsoluteUri"\s*:\s*"((?:[^"\\]|\\.)+)"`)
)

func isEmptyJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func unescapeJSONString(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var out string
	if json.Unmarshal([]byte(`"`+s+`"`), &out) == nil {
		return out
	}
	return s
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// forEachBoundedLine streams lines from r, calling fn for each non-empty line
// whose length (excluding trailing \r\n) does not exceed maxLen. Lines larger
// than maxLen are cleanly drained and skipped so subsequent records still parse.
func forEachBoundedLine(r io.Reader, maxLen int, fn func(line []byte)) {
	br := bufio.NewReaderSize(r, 64<<10)
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		if err == nil {
			line := trimLineEnding(frag)
			if len(line) > 0 && (maxLen <= 0 || len(line) <= maxLen) {
				fn(line)
			}
			continue
		}
		if err == bufio.ErrBufferFull {
			buf = append(buf[:0], frag...)
			oversized := maxLen > 0 && len(buf) > maxLen+2
			for err == bufio.ErrBufferFull {
				frag, err = br.ReadSlice('\n')
				if !oversized {
					if maxLen > 0 && len(buf)+len(frag) > maxLen+2 {
						oversized = true
						buf = nil
					} else {
						buf = append(buf, frag...)
					}
				}
			}
			if !oversized && (err == nil || err == io.EOF) {
				line := trimLineEnding(buf)
				if len(line) > 0 && (maxLen <= 0 || len(line) <= maxLen) {
					fn(line)
				}
			}
			if err != nil {
				return
			}
			continue
		}
		if err == io.EOF {
			line := trimLineEnding(frag)
			if len(line) > 0 && (maxLen <= 0 || len(line) <= maxLen) {
				fn(line)
			}
		}
		return
	}
}

func trimLineEnding(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	if len(b) > 0 && b[len(b)-1] == '\r' {
		b = b[:len(b)-1]
	}
	return b
}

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
	if isEmptyJSON(raw) {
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
	if isEmptyJSON(raw) {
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
		convID = strings.TrimSpace(unescapeJSONString(m[1]))
	}
	if m := reLogURI.FindStringSubmatch(text); len(m) == 2 {
		logPath = fileURIToPath(unescapeJSONString(m[1]))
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
	switch {
	case u.Host != "" && !strings.EqualFold(u.Host, "localhost"):
		if len(u.Host) == 2 && isASCIIAlpha(u.Host[0]) && u.Host[1] == ':' {
			// Handle 2-slash Windows drive URIs like file://C:/Users/...
			p = u.Host + p
		} else {
			// Preserve host for Windows UNC URIs like file://server/share/...
			p = "//" + u.Host + p
		}
	case len(p) >= 3 && p[0] == '/' && isASCIIAlpha(p[1]) && p[2] == ':':
		// Handle 3-slash Windows drive URIs like file:///C:/Users/...
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

func antigravityBrainDir(override string) string {
	if override != "" {
		return override
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "brain")
}

func antigravityTranscriptPath(brainDir, convID string) string {
	convID = strings.TrimSpace(convID)
	if convID == "" || convID == "." || convID == ".." || strings.ContainsAny(convID, "/\\\x00") {
		return ""
	}
	root := antigravityBrainDir(brainDir)
	if root == "" {
		return ""
	}
	return filepath.Join(root, convID, ".system_generated", "logs", "transcript.jsonl")
}

func (s *acpSession) parentTranscriptPath() string {
	return antigravityTranscriptPath(s.brainDir, s.id)
}

type parentSubagentLaunch struct {
	role      string
	kind      string
	prompt    string
	convID    string
	logPath   string
	createdAt time.Time
}

// parseParentSubagentLaunches reads the parent Antigravity session's own
// transcript.jsonl and pairs each invoke_subagent tool call with its GENERIC
// result containing conversationId and logAbsoluteUri. This recovers subagent
// identity and transcript paths because `agy acp` omits rawOutput on
// invoke_subagent tool_call / tool_call_update notifications.
func parseParentSubagentLaunches(path, brainDir string) []parentSubagentLaunch {
	launches, _, _ := parseParentSubagentLaunchesStamped(path, brainDir)
	return launches
}

func parseParentSubagentLaunchesStamped(path, brainDir string) ([]parentSubagentLaunch, transcriptStat, bool) {
	if path == "" {
		return nil, transcriptStat{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, transcriptStat{}, false
	}
	defer f.Close()

	var stamp transcriptStat
	if fi, err := f.Stat(); err == nil {
		stamp = transcriptStat{size: fi.Size(), modTime: fi.ModTime()}
	}

	type pendingCall struct {
		isSubagent bool
		role       string
		kind       string
		prompt     string
	}
	var (
		pending  []pendingCall
		launches []parentSubagentLaunch
	)
	forEachBoundedLine(f, maxTranscriptLineLen, func(line []byte) {
		var rec agyTranscriptRecord
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		switch rec.Type {
		case "PLANNER_RESPONSE":
			pending = pending[:0]
			for _, tc := range rec.ToolCalls {
				pc := pendingCall{isSubagent: isInvokeSubagentTool(tc.Name, "")}
				if pc.isSubagent {
					pc.role = firstNonEmptyArg(tc.Args, "Role", "role")
					pc.kind = firstNonEmptyArg(tc.Args, "TypeName", "typeName", "type_name")
					pc.prompt = firstNonEmptyArg(tc.Args, "Prompt", "prompt")
				}
				pending = append(pending, pc)
			}
		case "GENERIC":
			var pc pendingCall
			if len(pending) > 0 {
				pc = pending[0]
				pending = pending[1:]
			}
			convID := ""
			logPath := ""
			if m := reConvID.FindStringSubmatch(rec.Content); len(m) == 2 {
				convID = strings.TrimSpace(unescapeJSONString(m[1]))
			}
			if m := reLogURI.FindStringSubmatch(rec.Content); len(m) == 2 {
				logPath = fileURIToPath(unescapeJSONString(m[1]))
			}
			if convID == "" && logPath == "" {
				return
			}
			if !pc.isSubagent && !strings.Contains(rec.Content, "Created the following subagent") {
				return
			}
			if logPath == "" && convID != "" {
				logPath = antigravityTranscriptPath(brainDir, convID)
			}
			launches = append(launches, parentSubagentLaunch{
				role:      pc.role,
				kind:      pc.kind,
				prompt:    pc.prompt,
				convID:    convID,
				logPath:   logPath,
				createdAt: rec.CreatedAt,
			})
		}
	})
	return launches, stamp, true
}

func firstNonEmptyArg(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if v := unquoteTranscriptArg(args[k]); v != "" {
			return v
		}
	}
	return ""
}

func promptsMatch(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	// Compact transcript.jsonl truncates long tool args in the middle with
	// "\n<truncated N bytes>\n"; compare the leading prefix before truncation.
	if i := strings.Index(a, "\n<truncated "); i > 0 {
		a = strings.TrimSpace(a[:i])
	}
	if i := strings.Index(b, "\n<truncated "); i > 0 {
		b = strings.TrimSpace(b[:i])
	}
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	const minPrefix = 40
	if len(a) >= minPrefix && strings.HasPrefix(b, a) {
		return true
	}
	if len(b) >= minPrefix && strings.HasPrefix(a, b) {
		return true
	}
	return false
}

func matchParentLaunch(task agent.BackgroundTask, launches []parentSubagentLaunch, claimed map[string]bool, enforceTimeGuard bool) (parentSubagentLaunch, bool) {
	pick := func(match func(parentSubagentLaunch) bool) (parentSubagentLaunch, bool) {
		var (
			best     parentSubagentLaunch
			found    bool
			bestDiff time.Duration
		)
		for _, l := range launches {
			if l.convID != "" && claimed[l.convID] {
				continue
			}
			if enforceTimeGuard && !task.Started.IsZero() && !l.createdAt.IsZero() && l.createdAt.Before(task.Started.Add(-30*time.Second)) {
				continue
			}
			if !match(l) {
				continue
			}
			if !found {
				best = l
				found = true
				if !task.Started.IsZero() && !l.createdAt.IsZero() {
					bestDiff = absDuration(l.createdAt.Sub(task.Started))
				}
				continue
			}
			if !task.Started.IsZero() && !l.createdAt.IsZero() {
				d := absDuration(l.createdAt.Sub(task.Started))
				if d < bestDiff {
					best = l
					bestDiff = d
				}
			} else {
				// Without timestamps, prefer the most recent matching launch.
				best = l
			}
		}
		return best, found
	}

	roleMatches := func(l parentSubagentLaunch) bool {
		return l.role != "" && task.Description != "" && strings.EqualFold(l.role, task.Description)
	}
	kindMatches := func(l parentSubagentLaunch) bool {
		return task.Kind == "" || l.kind == "" || strings.EqualFold(l.kind, task.Kind)
	}

	if l, ok := pick(func(l parentSubagentLaunch) bool {
		return roleMatches(l) && promptsMatch(l.prompt, task.Prompt)
	}); ok {
		return l, true
	}
	if l, ok := pick(func(l parentSubagentLaunch) bool {
		return promptsMatch(l.prompt, task.Prompt)
	}); ok {
		return l, true
	}
	if l, ok := pick(func(l parentSubagentLaunch) bool {
		return roleMatches(l) && kindMatches(l)
	}); ok {
		return l, true
	}
	return parentSubagentLaunch{}, false
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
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
	now := s.nowTime()
	var entry subagentTask
	if key != "" {
		entry = s.subagents[key]
		if convID != "" && key != convID {
			delete(s.subagents, key)
			key = convID
			entry.info.ID = convID
		}
		entry.lastActivity = now
		entry.pollStale = false
	} else {
		s.subagentSeq++
		key = toolCallID
		if convID != "" {
			key = convID
		}
		entry = subagentTask{
			seq:        s.subagentSeq,
			turnID:     s.turnID,
			toolCallID: toolCallID,
			info: agent.BackgroundTask{
				ID:      key,
				Status:  "running",
				Started: now,
			},
			lastActivity: now,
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
		entry.info.Stopped = now
	}

	if s.subagents == nil {
		s.subagents = map[string]subagentTask{}
	}
	s.subagents[key] = entry
	s.reportTasksLocked()
	return entry.info.Running() && (entry.info.OutputFile != "" || s.parentTranscriptPath() != "")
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
		if isEmptyJSON(rawInput) {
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
	if isEmptyJSON(rawInput) || len(s.subagents) == 0 {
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
			if t.info.OutputFile != "" {
				delete(s.subagentCache, t.info.OutputFile)
			}
			delete(s.subagents, id)
		}
	}
	s.reportTasksLocked()
}

// finishTurnTasks synchronizes subagent status when the parent turn finishes:
// polls live transcripts once synchronously, marks unobservable tasks done on
// normal completion, and marks running tasks cancelled on interrupt/failure.
func (s *acpSession) finishTurnTasks(endStatus agent.Status) {
	s.finishTurnTasksForTurn("", endStatus)
}

func (s *acpSession) finishTurnTasksForTurn(turnID string, endStatus agent.Status) {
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
		if turnID != "" && t.turnID != "" && t.turnID != turnID {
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
	evs := s.drainVersionedBgEventsLocked()
	s.mu.Unlock()
	s.emitBgEvents(evs)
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
	s.bgSeq++
	s.pendingEvents = append(s.pendingEvents, versionedBgEvent{
		seq: s.bgSeq,
		ev:  agent.BackgroundTasks{Tasks: slices.Clone(out)},
	})
}

func (s *acpSession) drainVersionedBgEventsLocked() []versionedBgEvent {
	if len(s.pendingEvents) == 0 {
		return nil
	}
	evs := s.pendingEvents
	s.pendingEvents = nil
	return evs
}

func (s *acpSession) drainPendingEventsLocked() []agent.Event {
	vevs := s.drainVersionedBgEventsLocked()
	if len(vevs) == 0 {
		return nil
	}
	out := make([]agent.Event, len(vevs))
	for i, v := range vevs {
		out[i] = v.ev
	}
	return out
}

// emitBgEvents serializes full-replacement BackgroundTasks snapshot delivery
// and drops any stale snapshot superseded by a newer one emitted concurrently
// (e.g. when the background poller marks subagents completed before an earlier
// onUpdate goroutine resumes after releasing s.mu).
func (s *acpSession) emitBgEvents(evs []versionedBgEvent) {
	if len(evs) == 0 {
		return
	}
	s.bgEmitMu.Lock()
	defer s.bgEmitMu.Unlock()
	for _, v := range evs {
		if v.seq <= s.bgEmittedSeq {
			continue
		}
		s.bgEmittedSeq = v.seq
		s.emit(v.ev)
	}
}

func (s *acpSession) hasObservableRunningSubagentLocked() bool {
	if s.closed {
		return false
	}
	parentPath := s.parentTranscriptPath()
	for _, t := range s.subagents {
		if t.info.Running() && !t.pollStale && (t.info.OutputFile != "" || parentPath != "") {
			return true
		}
	}
	return false
}

func (s *acpSession) ensureTaskPoller() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.pollRunning {
		if s.pollKick != nil {
			select {
			case s.pollKick <- struct{}{}:
			default:
			}
		}
		s.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	kick := make(chan struct{}, 1)
	s.pollStop = stop
	s.pollKick = kick
	s.pollRunning = true
	s.mu.Unlock()

	go func() {
		interval := s.pollInterval
		if interval <= 0 {
			interval = subagentPollInterval
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		shouldExit := func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.closed || s.pollStop != stop {
				return true
			}
			// Re-check under s.mu before shutting down so a subagent launched
			// or a kick queued right as syncSubagentTranscripts() returned is
			// never stranded without a poller.
			if s.hasObservableRunningSubagentLocked() || len(kick) > 0 {
				return false
			}
			s.pollRunning = false
			s.pollStop = nil
			s.pollKick = nil
			s.parentCache = parentTranscriptCache{}
			return true
		}

		// Probe once right away so subagents whose ACP tool_call omitted
		// rawOutput bind to their parent transcript entry immediately.
		if !s.syncSubagentTranscripts() && shouldExit() {
			return
		}
		for {
			select {
			case <-stop:
				return
			case <-kick:
				if !s.syncSubagentTranscripts() && shouldExit() {
					return
				}
			case <-ticker.C:
				if !s.syncSubagentTranscripts() && shouldExit() {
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
	s.pollKick = nil
	s.pollRunning = false
	s.parentCache = parentTranscriptCache{}
}

// syncSubagentTranscripts inspects transcript.jsonl files of running subagents
// and emits updated BackgroundTasks events. When ACP omitted rawOutput on
// invoke_subagent, it first resolves missing conversationId / logAbsoluteUri
// from the parent session's transcript.jsonl. Returns true while at least one
// observable subagent is still running.
func (s *acpSession) syncSubagentTranscripts() bool {
	type target struct {
		id       string
		path     string
		hasCache bool
		cached   subagentTranscriptCache
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	parentPath := s.parentTranscriptPath()
	brainDir := s.brainDir
	cachedParent := s.parentCache
	needParentLookup := false
	for _, t := range s.subagents {
		if t.info.Running() && !t.pollStale && t.info.OutputFile == "" {
			needParentLookup = true
			break
		}
	}
	s.mu.Unlock()

	var (
		parentLaunches []parentSubagentLaunch
		updatedParent  *parentTranscriptCache
	)
	if needParentLookup && parentPath != "" {
		if fi, err := os.Stat(parentPath); err == nil {
			stamp := transcriptStat{size: fi.Size(), modTime: fi.ModTime()}
			if cachedParent.path == parentPath && cachedParent.stat.equal(stamp) {
				parentLaunches = cachedParent.launches
			} else if launches, parsedStamp, ok := parseParentSubagentLaunchesStamped(parentPath, brainDir); ok {
				parentLaunches = launches
				updatedParent = &parentTranscriptCache{
					path:     parentPath,
					stat:     parsedStamp,
					launches: launches,
				}
			}
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	if updatedParent != nil {
		s.parentCache = *updatedParent
	}
	if len(parentLaunches) > 0 {
		now := s.nowTime()
		claimed := make(map[string]bool, len(s.subagents))
		var unresolved []subagentTask
		for id, t := range s.subagents {
			if t.info.OutputFile != "" {
				claimed[id] = true
			} else if t.info.Running() && !t.pollStale {
				unresolved = append(unresolved, t)
			}
		}
		slices.SortFunc(unresolved, func(a, b subagentTask) int { return a.seq - b.seq })
		for _, t := range unresolved {
			launch, ok := matchParentLaunch(t.info, parentLaunches, claimed, true)
			if !ok || launch.logPath == "" {
				continue
			}
			oldKey := t.info.ID
			newKey := oldKey
			if launch.convID != "" {
				newKey = launch.convID
				claimed[launch.convID] = true
			}
			if cur, exists := s.subagents[oldKey]; exists {
				if newKey != oldKey {
					delete(s.subagents, oldKey)
					cur.info.ID = newKey
				}
				cur.info.OutputFile = launch.logPath
				cur.lastActivity = now
				cur.pollStale = false
				s.subagents[newKey] = cur
			}
		}
	}

	now := s.nowTime()
	staleTimeout := s.stalePollTimeout()
	var targets []target
	hasUnresolved := false
	for id, t := range s.subagents {
		if !t.info.Running() || t.pollStale {
			continue
		}
		if t.info.OutputFile != "" {
			cached, hasCache := s.subagentCache[t.info.OutputFile]
			targets = append(targets, target{
				id:       id,
				path:     t.info.OutputFile,
				hasCache: hasCache,
				cached:   cached,
			})
		} else if parentPath != "" {
			if !s.turnActive && isSubagentStale(t, now, staleTimeout) {
				t.pollStale = true
				s.subagents[id] = t
				continue
			}
			hasUnresolved = true
		}
	}
	s.mu.Unlock()
	if len(targets) == 0 {
		return hasUnresolved
	}

	type probe struct {
		id           string
		path         string
		missing      bool
		unchanged    bool
		status       subagentTranscriptState
		updateCache  bool
		updatedStamp transcriptStat
	}
	results := make([]probe, 0, len(targets))
	for _, tg := range targets {
		fi, err := os.Stat(tg.path)
		if err != nil {
			results = append(results, probe{
				id:      tg.id,
				path:    tg.path,
				missing: true,
			})
			continue
		}
		stamp := transcriptStat{size: fi.Size(), modTime: fi.ModTime()}
		if tg.hasCache && tg.cached.stat.equal(stamp) {
			results = append(results, probe{
				id:        tg.id,
				path:      tg.path,
				unchanged: true,
				status:    tg.cached.state,
			})
			continue
		}
		if st, parsedStamp, ok := probeSubagentTranscriptStamped(tg.path); ok {
			results = append(results, probe{
				id:           tg.id,
				path:         tg.path,
				status:       st,
				updateCache:  true,
				updatedStamp: parsedStamp,
			})
		} else {
			results = append(results, probe{
				id:      tg.id,
				path:    tg.path,
				missing: true,
			})
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	now = s.nowTime()
	staleTimeout = s.stalePollTimeout()
	for _, r := range results {
		if r.updateCache {
			if s.subagentCache == nil {
				s.subagentCache = map[string]subagentTranscriptCache{}
			}
			s.subagentCache[r.path] = subagentTranscriptCache{
				stat:  r.updatedStamp,
				state: r.status,
			}
		}
		t, ok := s.subagents[r.id]
		if !ok || !t.info.Running() {
			continue
		}
		if r.missing {
			if !s.turnActive && isSubagentStale(t, now, staleTimeout) {
				t.pollStale = true
				delete(s.subagentCache, r.path)
				s.subagents[r.id] = t
			}
			continue
		}
		if r.updateCache {
			t.lastActivity = now
			t.pollStale = false
		} else if r.unchanged && !s.turnActive && isSubagentStale(t, now, staleTimeout) {
			t.pollStale = true
			delete(s.subagentCache, r.path)
			s.subagents[r.id] = t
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
	evs := s.drainVersionedBgEventsLocked()
	stillRunning := s.hasObservableRunningSubagentLocked()
	s.mu.Unlock()

	s.emitBgEvents(evs)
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
	st, _, ok := probeSubagentTranscriptStamped(path)
	return st, ok
}

func probeSubagentTranscriptStamped(path string) (subagentTranscriptState, transcriptStat, bool) {
	f, err := os.Open(path)
	if err != nil {
		return subagentTranscriptState{}, transcriptStat{}, false
	}
	defer f.Close()

	var stamp transcriptStat
	if fi, err := f.Stat(); err == nil {
		stamp = transcriptStat{size: fi.Size(), modTime: fi.ModTime()}
	}

	st := subagentTranscriptState{status: "running"}
	var (
		lastPlanner *agyTranscriptRecord
		hasSendMsg  bool
	)
	forEachBoundedLine(f, maxTranscriptLineLen, func(line []byte) {
		var rec agyTranscriptRecord
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		if rec.Type != "PLANNER_RESPONSE" {
			return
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
					if sum := firstSummaryLine(msg); sum != "" {
						st.summary = sum
						hasSendMsg = true
					}
				}
			}
		}
		if !hasSendMsg {
			if txt := strings.TrimSpace(rec.Content); txt != "" {
				if sum := firstSummaryLine(txt); sum != "" {
					st.summary = sum
				}
			}
		}
	})
	if lastPlanner == nil {
		return st, stamp, true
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
		}
	}
	return st, stamp, true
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

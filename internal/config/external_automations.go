package config

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"agent-desk/internal/agent"
)

const (
	ExternalSourceCodex  = "codex"
	ExternalSourceClaude = "claude"

	maxExternalAutomationRuns = 20
	claudeHeaderProbeBytes    = 16 << 10
	externalScanLineMaxBytes  = 4 << 20
	maxClaudeSkillFileBytes   = 1 << 20
)

func isSafeExternalID(id string) bool {
	if id == "" || id == "." || id == ".." {
		return false
	}
	if strings.Contains(id, "..") || strings.ContainsAny(id, `/\`+"\x00") {
		return false
	}
	return true
}

// forEachBoundedJSONLLine iterates lines from r up to maxBytes each.
// Lines longer than maxBytes are discarded cleanly up to the next '\n' so a
// single oversized JSONL event never aborts parsing of subsequent lines.
func forEachBoundedJSONLLine(r io.Reader, maxBytes int, fn func(line []byte)) {
	br := bufio.NewReaderSize(r, 32<<10)
	var buf []byte
	for {
		frag, isPrefix, err := br.ReadLine()
		if err != nil && len(frag) == 0 {
			break
		}
		if !isPrefix && len(buf) == 0 {
			if len(frag) <= maxBytes {
				fn(frag)
			}
		} else {
			buf = append(buf[:0], frag...)
			oversized := len(buf) > maxBytes
			for isPrefix {
				var rerr error
				frag, isPrefix, rerr = br.ReadLine()
				if !oversized {
					if len(buf)+len(frag) > maxBytes {
						oversized = true
						buf = buf[:0]
					} else {
						buf = append(buf, frag...)
					}
				}
				if rerr != nil {
					err = rerr
					break
				}
			}
			if !oversized {
				fn(buf)
			}
			buf = buf[:0]
		}
		if err != nil {
			break
		}
	}
}

// ExternalAutomationRun represents a single historical execution recorded by an
// external coding agent's native scheduler (Codex App automations or Claude
// Desktop / CLI scheduled tasks).
type ExternalAutomationRun struct {
	ID         string    `json:"id"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt,omitempty"`
	Status     string    `json:"status"`             // "done", "failed", "interrupted"
	Decision   string    `json:"decision,omitempty"` // e.g. Codex heartbeat "NOTIFY" / "SILENT"
	Summary    string    `json:"summary,omitempty"`
	FullText   string    `json:"fullText,omitempty"`
	SessionID  string    `json:"sessionId,omitempty"`
	Cwd        string    `json:"cwd,omitempty"`
	SourcePath string    `json:"sourcePath,omitempty"`
}

// ExternalAutomation describes a scheduled task discovered from an external
// agent's native storage (Codex ~/.codex/automations or Claude scheduled-tasks)
// together with its recent execution history.
type ExternalAutomation struct {
	Source       string                  `json:"source"` // "codex" or "claude"
	ID           string                  `json:"id"`
	Name         string                  `json:"name"`
	Description  string                  `json:"description,omitempty"`
	Schedule     string                  `json:"schedule,omitempty"`    // 5-field cron (converted from RRULE for Codex)
	RawSchedule  string                  `json:"rawSchedule,omitempty"` // original RRULE or cron string
	Provider     agent.Provider          `json:"provider"`
	Permission   agent.Permission        `json:"permission,omitempty"`
	Cwd          string                  `json:"cwd,omitempty"`
	Prompt       string                  `json:"prompt,omitempty"`
	Enabled      bool                    `json:"enabled"`
	Status       string                  `json:"status,omitempty"` // e.g. "ACTIVE", "PAUSED"
	ReuseSession bool                    `json:"reuseSession,omitempty"`
	LastRunAt    time.Time               `json:"lastRunAt,omitempty"`
	ThreadID     string                  `json:"threadId,omitempty"` // Codex target_thread_id
	SourcePath   string                  `json:"sourcePath,omitempty"`
	Runs         []ExternalAutomationRun `json:"runs,omitempty"`
}

// Key returns a stable composite key "<source>:<id>" for UI maps and deduplication.
func (e ExternalAutomation) Key() string {
	return e.Source + ":" + e.ID
}

// ToAutomation converts an external Codex or Claude scheduled task into an
// Agent Desk Automation ready for import.
func (e ExternalAutomation) ToAutomation(fallbackCwd string, enabled bool) Automation {
	cwd := strings.TrimSpace(e.Cwd)
	if cwd == "" {
		cwd = strings.TrimSpace(fallbackCwd)
	}
	sched := strings.TrimSpace(e.Schedule)
	if sched == "" {
		sched = "0 9 * * *"
	}
	perm := e.Permission
	if perm == "" {
		perm = agent.PermissionAuto
	}
	prov := e.Provider
	if !prov.Valid() {
		prov = agent.Claude
	}
	prompt := strings.TrimSpace(e.Prompt)
	if prompt == "" {
		prompt = strings.TrimSpace(e.Description)
	}
	name := strings.TrimSpace(e.Name)
	if name == "" {
		name = e.ID
	}
	return Automation{
		Name:           name,
		Trigger:        TriggerCron,
		Schedule:       sched,
		Provider:       prov,
		Permission:     perm,
		Cwd:            cwd,
		Prompt:         prompt,
		Worktree:       false,
		ReuseSession:   e.ReuseSession,
		Enabled:        enabled,
		ExternalSource: e.Source,
		ExternalID:     e.ID,
	}
}

// ExternalAutomationOptions overrides default filesystem locations for tests.
type ExternalAutomationOptions struct {
	HomeDir             string
	CodexDir            string
	ClaudeDir           string
	ClaudeAppSupportDir string
	MaxRunsPerTask      int
}

func (o ExternalAutomationOptions) resolved() ExternalAutomationOptions {
	home := o.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	o.HomeDir = home
	if o.CodexDir == "" && home != "" {
		o.CodexDir = filepath.Join(home, ".codex")
	}
	if o.ClaudeDir == "" && home != "" {
		o.ClaudeDir = filepath.Join(home, ".claude")
	}
	if o.ClaudeAppSupportDir == "" && home != "" {
		o.ClaudeAppSupportDir = defaultClaudeAppSupportDir(home)
	}
	if o.MaxRunsPerTask <= 0 {
		o.MaxRunsPerTask = maxExternalAutomationRuns
	}
	return o
}

func defaultClaudeAppSupportDir(home string) string {
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Claude")
	case "windows":
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, "Claude")
		}
		return filepath.Join(home, "AppData", "Roaming", "Claude")
	default:
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
			return filepath.Join(xdg, "Claude")
		}
		return filepath.Join(home, ".config", "Claude")
	}
}

// DiscoverExternalAutomations scans native scheduled task configurations and
// execution histories for Codex and Claude on the local machine.
func DiscoverExternalAutomations() ([]ExternalAutomation, error) {
	return DiscoverExternalAutomationsWithOptions(ExternalAutomationOptions{})
}

// DiscoverExternalAutomationsWithOptions scans Codex and Claude scheduled tasks
// and execution histories using the given directory overrides.
func DiscoverExternalAutomationsWithOptions(opts ExternalAutomationOptions) ([]ExternalAutomation, error) {
	opts = opts.resolved()
	var out []ExternalAutomation
	out = append(out, discoverCodexAutomations(opts)...)
	out = append(out, discoverClaudeAutomations(opts)...)

	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].LastRunAt.Equal(out[j].LastRunAt) {
			return out[i].LastRunAt.After(out[j].LastRunAt)
		}
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// --- Codex Automations (~/.codex/automations/*/automation.toml + rollout JSONL) ---

func discoverCodexAutomations(opts ExternalAutomationOptions) []ExternalAutomation {
	if opts.CodexDir == "" {
		return nil
	}
	autoDir := filepath.Join(opts.CodexDir, "automations")
	entries, err := os.ReadDir(autoDir)
	if err != nil {
		return nil
	}
	type parsedCodex struct {
		id       string
		name     string
		status   string
		rrule    string
		cronExpr string
		threadID string
		cwd      string
		prompt   string
		kind     string
		tomlPath string
	}
	var defs []parsedCodex
	wantedThreads := map[string]bool{}
	for _, ent := range entries {
		if !ent.IsDir() || !isSafeExternalID(ent.Name()) {
			continue
		}
		tomlPath := filepath.Join(autoDir, ent.Name(), "automation.toml")
		data, err := os.ReadFile(tomlPath)
		if err != nil {
			continue
		}
		fields := parseSimpleTOML(string(data))
		id := strings.TrimSpace(fields.str("id"))
		if !isSafeExternalID(id) {
			id = ent.Name()
		}
		name := strings.TrimSpace(fields.str("name"))
		if name == "" {
			name = id
		}
		status := strings.ToUpper(strings.TrimSpace(fields.str("status")))
		if status == "" {
			status = "ACTIVE"
		}
		rrule := strings.TrimSpace(fields.str("rrule"))
		cronExpr, _ := RRuleToCron(rrule)
		threadID := strings.TrimSpace(fields.str("target_thread_id"))
		if threadID != "" {
			wantedThreads[threadID] = true
		}
		cwd := ""
		if cwds := fields.list("cwds"); len(cwds) > 0 {
			cwd = strings.TrimSpace(cwds[0])
		}
		defs = append(defs, parsedCodex{
			id:       id,
			name:     name,
			status:   status,
			rrule:    rrule,
			cronExpr: cronExpr,
			threadID: threadID,
			cwd:      cwd,
			prompt:   strings.TrimSpace(fields.str("prompt")),
			kind:     fields.str("kind"),
			tomlPath: tomlPath,
		})
	}
	if len(defs) == 0 {
		return nil
	}
	rolloutIndex := indexCodexRolloutPaths(opts.CodexDir, wantedThreads)
	out := make([]ExternalAutomation, 0, len(defs))
	for _, d := range defs {
		runs := loadCodexAutomationRunsFromPath(rolloutIndex[d.threadID], d.threadID, d.cwd, opts.MaxRunsPerTask)
		var lastRun time.Time
		if len(runs) > 0 {
			lastRun = runs[0].StartedAt
		}
		cwd := d.cwd
		if cwd == "" && len(runs) > 0 && runs[0].Cwd != "" {
			cwd = runs[0].Cwd
		}
		out = append(out, ExternalAutomation{
			Source:       ExternalSourceCodex,
			ID:           d.id,
			Name:         d.name,
			Schedule:     d.cronExpr,
			RawSchedule:  d.rrule,
			Provider:     agent.Codex,
			Permission:   agent.PermissionAuto,
			Cwd:          cwd,
			Prompt:       d.prompt,
			Enabled:      d.status == "ACTIVE",
			Status:       d.status,
			ReuseSession: d.threadID != "" || strings.EqualFold(d.kind, "heartbeat"),
			LastRunAt:    lastRun,
			ThreadID:     d.threadID,
			SourcePath:   d.tomlPath,
			Runs:         runs,
		})
	}
	return out
}

type simpleTOML struct {
	strings map[string]string
	lists   map[string][]string
}

func (t simpleTOML) str(k string) string    { return t.strings[k] }
func (t simpleTOML) list(k string) []string { return t.lists[k] }

// parseSimpleTOML extracts top-level key = value string and string-array fields
// from Codex automation.toml files without external dependencies.
func parseSimpleTOML(src string) simpleTOML {
	res := simpleTOML{
		strings: map[string]string{},
		lists:   map[string][]string{},
	}
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Entering a [table] or [[array_of_tables]] header ends top-level keys.
		if strings.HasPrefix(line, "[") {
			break
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if key == "" || val == "" {
			continue
		}
		// Multi-line basic string """..."""
		if strings.HasPrefix(val, `"""`) {
			rest := val[3:]
			if end := strings.Index(rest, `"""`); end >= 0 {
				res.strings[key] = unescapeTOMLBasic(rest[:end])
				continue
			}
			var buf strings.Builder
			buf.WriteString(rest)
			for i+1 < len(lines) {
				i++
				if end := strings.Index(lines[i], `"""`); end >= 0 {
					buf.WriteByte('\n')
					buf.WriteString(lines[i][:end])
					break
				}
				buf.WriteByte('\n')
				buf.WriteString(lines[i])
			}
			// Per TOML spec, trim the immediate newline after opening """ BEFORE unescaping.
			res.strings[key] = unescapeTOMLBasic(strings.TrimPrefix(buf.String(), "\n"))
			continue
		}
		// Multi-line literal string '''...'''
		if strings.HasPrefix(val, `'''`) {
			rest := val[3:]
			if end := strings.Index(rest, `'''`); end >= 0 {
				res.strings[key] = rest[:end]
				continue
			}
			var buf strings.Builder
			buf.WriteString(rest)
			for i+1 < len(lines) {
				i++
				if end := strings.Index(lines[i], `'''`); end >= 0 {
					buf.WriteByte('\n')
					buf.WriteString(lines[i][:end])
					break
				}
				buf.WriteByte('\n')
				buf.WriteString(lines[i])
			}
			res.strings[key] = strings.TrimPrefix(buf.String(), "\n")
			continue
		}
		// Array of strings ["a", 'b'] (supports multi-line, single quotes, comments, and ']' inside strings)
		if strings.HasPrefix(val, "[") {
			arr, nextIdx := parseTOMLStringArray(lines, i, val)
			i = nextIdx
			res.lists[key] = arr
			continue
		}
		val = stripTOMLComment(val)
		if val == "" {
			continue
		}
		// Single-line basic string "..."
		if strings.HasPrefix(val, `"`) {
			if unq, err := strconv.Unquote(val); err == nil {
				res.strings[key] = unq
			} else if end := strings.LastIndex(val, `"`); end > 0 {
				res.strings[key] = unescapeTOMLBasic(val[1:end])
			}
			continue
		}
		// Single-line literal string '...'
		if strings.HasPrefix(val, `'`) && strings.HasSuffix(val, `'`) && len(val) >= 2 {
			res.strings[key] = val[1 : len(val)-1]
			continue
		}
		res.strings[key] = val
	}
	return res
}

// stripTOMLComment removes trailing `# ...` comments that appear outside
// single- or double-quoted strings.
func stripTOMLComment(s string) string {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		switch ch {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

// parseTOMLStringArray parses a TOML array of basic ("...") or literal ('...')
// strings starting at lines[startIdx] with firstVal beginning with '['.
func parseTOMLStringArray(lines []string, startIdx int, firstVal string) ([]string, int) {
	var items []string
	curIdx := startIdx
	curLine := firstVal
	pos := 1 // skip opening '['
	for {
		for pos < len(curLine) {
			ch := curLine[pos]
			switch ch {
			case ' ', '\t', ',':
				pos++
			case '#':
				pos = len(curLine)
			case ']':
				return items, curIdx
			case '"':
				pos++
				start := pos
				escaped := false
				for pos < len(curLine) {
					c := curLine[pos]
					if escaped {
						escaped = false
						pos++
						continue
					}
					if c == '\\' {
						escaped = true
						pos++
						continue
					}
					if c == '"' {
						break
					}
					pos++
				}
				items = append(items, unescapeTOMLBasic(curLine[start:pos]))
				if pos < len(curLine) && curLine[pos] == '"' {
					pos++
				}
			case '\'':
				pos++
				start := pos
				for pos < len(curLine) && curLine[pos] != '\'' {
					pos++
				}
				items = append(items, curLine[start:pos])
				if pos < len(curLine) && curLine[pos] == '\'' {
					pos++
				}
			default:
				pos++
			}
		}
		if curIdx+1 >= len(lines) {
			return items, curIdx
		}
		curIdx++
		curLine = lines[curIdx]
		pos = 0
	}
}

func unescapeTOMLBasic(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '"':
				b.WriteByte('"')
			case '\\':
				b.WriteByte('\\')
			default:
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

var rruleDayMap = map[string]string{
	"SU": "0",
	"MO": "1",
	"TU": "2",
	"WE": "3",
	"TH": "4",
	"FR": "5",
	"SA": "6",
}

// RRuleToCron converts common iCalendar RRULE strings used by Codex automations
// (e.g. "FREQ=DAILY;BYHOUR=9;BYMINUTE=0;BYSECOND=0") into standard 5-field cron.
func RRuleToCron(rrule string) (string, bool) {
	raw := strings.TrimSpace(strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(rrule)), "RRULE:"))
	if raw == "" {
		return "", false
	}
	// If it already parses as a 5-field cron, keep it as-is.
	if _, err := ParseCron(rrule); err == nil {
		return strings.TrimSpace(rrule), true
	}
	parts := map[string]string{}
	for _, seg := range strings.Split(raw, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(seg), "=")
		if ok && k != "" && v != "" {
			parts[k] = v
		}
	}
	freq := parts["FREQ"]
	if freq == "" {
		return "", false
	}
	interval := 1
	if ivStr, hasInterval := parts["INTERVAL"]; hasInterval {
		iv, err := strconv.Atoi(ivStr)
		if err != nil || iv < 1 {
			return "", false
		}
		interval = iv
	}
	if parts["BYSETPOS"] != "" || parts["BYWEEKNO"] != "" || parts["BYYEARDAY"] != "" {
		return "", false
	}
	minute := parts["BYMINUTE"]
	if minute == "" {
		minute = "0"
	}
	hour := parts["BYHOUR"]
	if hour == "" {
		hour = "9"
	}

	var expr string
	switch freq {
	case "MINUTELY":
		if parts["BYDAY"] != "" || parts["BYMONTHDAY"] != "" || parts["BYMONTH"] != "" {
			return "", false
		}
		if interval > 1 {
			expr = "*/" + strconv.Itoa(interval) + " * * * *"
		} else {
			expr = "* * * * *"
		}
	case "HOURLY":
		if parts["BYDAY"] != "" || parts["BYMONTHDAY"] != "" || parts["BYMONTH"] != "" {
			return "", false
		}
		h := "*"
		if interval > 1 {
			h = "*/" + strconv.Itoa(interval)
		}
		expr = minute + " " + h + " * * *"
	case "DAILY":
		if parts["BYDAY"] != "" || parts["BYMONTHDAY"] != "" || parts["BYMONTH"] != "" {
			return "", false
		}
		dom := "*"
		if interval > 1 {
			dom = "*/" + strconv.Itoa(interval)
		}
		expr = minute + " " + hour + " " + dom + " * *"
	case "WEEKLY":
		if interval > 1 || parts["BYMONTHDAY"] != "" || parts["BYMONTH"] != "" {
			return "", false
		}
		dow := "*"
		if byDay := parts["BYDAY"]; byDay != "" {
			var days []string
			for _, d := range strings.Split(byDay, ",") {
				num, ok := rruleDayMap[strings.TrimSpace(d)]
				if !ok {
					return "", false
				}
				days = append(days, num)
			}
			if len(days) == 0 {
				return "", false
			}
			dow = compactDayList(days)
		}
		expr = minute + " " + hour + " * * " + dow
	case "MONTHLY":
		if interval > 1 || parts["BYMONTH"] != "" || parts["BYDAY"] != "" {
			return "", false
		}
		dom := parts["BYMONTHDAY"]
		if dom == "" {
			dom = "1"
		}
		expr = minute + " " + hour + " " + dom + " * *"
	default:
		return "", false
	}
	if _, err := ParseCron(expr); err != nil {
		return "", false
	}
	return expr, true
}

func compactDayList(days []string) string {
	if slices.Equal(days, []string{"1", "2", "3", "4", "5"}) {
		return "1-5"
	}
	return strings.Join(days, ",")
}

var (
	reHeartbeatDecision = regexp.MustCompile(`(?s)<decision>\s*([^<]+?)\s*</decision>`)
	reHeartbeatMessage  = regexp.MustCompile(`(?s)<message>\s*(.*?)\s*</message>`)
)

func parseCodexHeartbeatMessage(raw string) (decision, msg string) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "<heartbeat>") {
		return "", raw
	}
	if m := reHeartbeatDecision.FindStringSubmatch(raw); len(m) == 2 {
		decision = strings.ToUpper(strings.TrimSpace(m[1]))
	}
	if m := reHeartbeatMessage.FindStringSubmatch(raw); len(m) == 2 {
		msg = strings.TrimSpace(m[1])
	}
	if msg == "" {
		msg = raw
	}
	return decision, msg
}

func indexCodexRolloutPaths(codexDir string, wanted map[string]bool) map[string]string {
	index := map[string]string{}
	if codexDir == "" || len(wanted) == 0 {
		return index
	}
	remaining := make(map[string]string, len(wanted))
	for tid := range wanted {
		if tid != "" {
			remaining[tid] = "-" + tid + ".jsonl"
		}
	}
	if len(remaining) == 0 {
		return index
	}
	sessionsDir := filepath.Join(codexDir, "sessions")
	_ = filepath.WalkDir(sessionsDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".jsonl") {
			return nil
		}
		for tid, suffix := range remaining {
			if strings.HasSuffix(name, suffix) {
				index[tid] = path
				delete(remaining, tid)
				if len(remaining) == 0 {
					return filepath.SkipAll
				}
				break
			}
		}
		return nil
	})
	return index
}

func loadCodexAutomationRunsFromPath(rolloutPath, threadID, defaultCwd string, maxRuns int) []ExternalAutomationRun {
	if rolloutPath == "" {
		return nil
	}
	f, err := os.Open(rolloutPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	cwd := defaultCwd
	var runs []ExternalAutomationRun
	var lastTurnStart time.Time
	seq := 0
	forEachBoundedJSONLLine(f, externalScanLineMaxBytes, func(line []byte) {
		if len(line) == 0 {
			return
		}
		// Fast pre-filter before JSON unmarshaling large rollout lines.
		if !bytes.Contains(line, []byte(`"session_meta"`)) &&
			!bytes.Contains(line, []byte(`"turn_started"`)) &&
			!bytes.Contains(line, []byte(`"user_message"`)) &&
			!bytes.Contains(line, []byte(`"task_complete"`)) &&
			!bytes.Contains(line, []byte(`"turn_aborted"`)) {
			return
		}
		var env struct {
			Timestamp string `json:"timestamp"`
			Type      string `json:"type"`
			Payload   struct {
				Type             string `json:"type"`
				Cwd              string `json:"cwd"`
				TurnID           string `json:"turn_id"`
				RootTurnID       string `json:"root_turn_id"`
				LastAgentMessage string `json:"last_agent_message"`
				Reason           string `json:"reason"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &env) != nil {
			return
		}
		ts, _ := time.Parse(time.RFC3339Nano, env.Timestamp)
		if env.Type == "session_meta" && env.Payload.Cwd != "" && cwd == "" {
			cwd = env.Payload.Cwd
			return
		}
		if env.Type != "event_msg" {
			return
		}
		switch env.Payload.Type {
		case "turn_started", "user_message":
			if !ts.IsZero() {
				lastTurnStart = ts
			}
		case "task_complete", "turn_aborted":
			seq++
			status := "done"
			if env.Payload.Type == "turn_aborted" {
				status = "interrupted"
			}
			decision, fullMsg := parseCodexHeartbeatMessage(env.Payload.LastAgentMessage)
			if fullMsg == "" && env.Payload.Reason != "" {
				fullMsg = env.Payload.Reason
			}
			started := lastTurnStart
			if started.IsZero() {
				started = ts
			}
			runID := env.Payload.RootTurnID
			if runID == "" {
				runID = env.Payload.TurnID
			}
			if runID == "" {
				runID = "codex-run-" + strconv.Itoa(seq)
			}
			runs = append(runs, ExternalAutomationRun{
				ID:         runID,
				StartedAt:  started.UTC(),
				FinishedAt: ts.UTC(),
				Status:     status,
				Decision:   decision,
				Summary:    firstSummaryRunLine(fullMsg),
				FullText:   fullMsg,
				SessionID:  threadID,
				Cwd:        cwd,
				SourcePath: rolloutPath,
			})
			lastTurnStart = time.Time{}
		}
	})
	// Newest first, capped to maxRuns.
	slices.Reverse(runs)
	if maxRuns > 0 && len(runs) > maxRuns {
		runs = runs[:maxRuns]
	}
	return runs
}

// --- Claude Desktop / CLI Scheduled Tasks ---

type claudeScheduledTasksFile struct {
	ScheduledTasks []claudeScheduledTaskEntry `json:"scheduledTasks"`
}

type claudeScheduledTaskEntry struct {
	ID             string `json:"id"`
	DisplayName    string `json:"displayName"`
	CronExpression string `json:"cronExpression"`
	Enabled        bool   `json:"enabled"`
	FilePath       string `json:"filePath"`
	CreatedAt      int64  `json:"createdAt"`
	LastRunAt      string `json:"lastRunAt"`
	Cwd            string `json:"cwd"`
	PermissionMode string `json:"permissionMode"`
}

func discoverClaudeAutomations(opts ExternalAutomationOptions) []ExternalAutomation {
	byID := map[string]ExternalAutomation{}

	// 1. Scan Claude Desktop scheduled-tasks.json files.
	if opts.ClaudeAppSupportDir != "" {
		patterns := []string{
			filepath.Join(opts.ClaudeAppSupportDir, "claude-code-sessions", "*", "*", "scheduled-tasks.json"),
			filepath.Join(opts.ClaudeAppSupportDir, "local-agent-mode-sessions", "*", "*", "scheduled-tasks.json"),
		}
		for _, pat := range patterns {
			matches, _ := filepath.Glob(pat)
			for _, p := range matches {
				data, err := os.ReadFile(p)
				if err != nil {
					continue
				}
				var f claudeScheduledTasksFile
				if json.Unmarshal(data, &f) != nil {
					continue
				}
				for _, entry := range f.ScheduledTasks {
					id := strings.TrimSpace(entry.ID)
					if !isSafeExternalID(id) {
						continue
					}
					lastRun, _ := time.Parse(time.RFC3339Nano, strings.TrimSpace(entry.LastRunAt))
					if prev, exists := byID[id]; exists && !lastRun.After(prev.LastRunAt) && prev.Schedule != "" {
						continue
					}
					skillPath := strings.TrimSpace(entry.FilePath)
					if skillPath == "" && opts.ClaudeDir != "" {
						skillPath = filepath.Join(opts.ClaudeDir, "scheduled-tasks", id, "SKILL.md")
					}
					fmName, fmDesc, prompt := readClaudeSkillFile(skillPath)
					name := strings.TrimSpace(entry.DisplayName)
					if name == "" {
						name = fmName
					}
					if name == "" {
						name = id
					}
					perm := parseExternalClaudePermission(entry.PermissionMode)
					status := "PAUSED"
					if entry.Enabled {
						status = "ACTIVE"
					}
					byID[id] = ExternalAutomation{
						Source:      ExternalSourceClaude,
						ID:          id,
						Name:        name,
						Description: fmDesc,
						Schedule:    strings.TrimSpace(entry.CronExpression),
						RawSchedule: strings.TrimSpace(entry.CronExpression),
						Provider:    agent.Claude,
						Permission:  perm,
						Cwd:         strings.TrimSpace(entry.Cwd),
						Prompt:      prompt,
						Enabled:     entry.Enabled,
						Status:      status,
						LastRunAt:   lastRun.UTC(),
						SourcePath:  skillPath,
					}
				}
			}
		}
	}

	// 2. Also scan ~/.claude/scheduled-tasks/*/SKILL.md for tasks not present in Desktop JSON.
	if opts.ClaudeDir != "" {
		tasksDir := filepath.Join(opts.ClaudeDir, "scheduled-tasks")
		if entries, err := os.ReadDir(tasksDir); err == nil {
			for _, ent := range entries {
				if !ent.IsDir() {
					continue
				}
				id := ent.Name()
				if !isSafeExternalID(id) {
					continue
				}
				if _, exists := byID[id]; exists {
					continue
				}
				skillPath := filepath.Join(tasksDir, id, "SKILL.md")
				fmName, fmDesc, prompt := readClaudeSkillFile(skillPath)
				if prompt == "" && fmDesc == "" {
					continue
				}
				name := fmName
				if name == "" {
					name = id
				}
				byID[id] = ExternalAutomation{
					Source:      ExternalSourceClaude,
					ID:          id,
					Name:        name,
					Description: fmDesc,
					Provider:    agent.Claude,
					Permission:  agent.PermissionAuto,
					Prompt:      prompt,
					Enabled:     true,
					Status:      "ACTIVE",
					SourcePath:  skillPath,
				}
			}
		}
	}

	if len(byID) == 0 {
		return nil
	}

	// 3. Index historical run sessions from ~/.claude/projects/*/*.jsonl in one pass.
	runsByTask := scanClaudeScheduledRuns(opts.ClaudeDir, byID, opts.MaxRunsPerTask)

	out := make([]ExternalAutomation, 0, len(byID))
	for id, item := range byID {
		runs := runsByTask[id]
		if len(runs) == 0 && opts.ClaudeDir != "" {
			if stRun, ok := loadClaudeTaskStateFallback(filepath.Join(opts.ClaudeDir, "scheduled-task-state", id+".json"), id); ok {
				runs = []ExternalAutomationRun{stRun}
			}
		}
		item.Runs = runs
		if len(runs) > 0 && runs[0].StartedAt.After(item.LastRunAt) {
			item.LastRunAt = runs[0].StartedAt
		}
		if item.Cwd == "" && len(runs) > 0 && runs[0].Cwd != "" {
			item.Cwd = runs[0].Cwd
		}
		out = append(out, item)
	}
	return out
}

func parseExternalClaudePermission(raw string) agent.Permission {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto", "bypasspermissions", "dontask":
		return agent.PermissionAuto
	case "edit", "acceptedits":
		return agent.PermissionEdit
	case "plan":
		return agent.PermissionPlan
	case "ask", "default":
		return agent.PermissionAsk
	default:
		return agent.PermissionAuto
	}
}

func readClaudeSkillFile(path string) (name, description, body string) {
	if path == "" {
		return "", "", ""
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", ""
	}
	f, err := os.Open(path)
	if err != nil {
		return "", "", ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxClaudeSkillFileBytes))
	if err != nil {
		return "", "", ""
	}
	txt := strings.ReplaceAll(string(data), "\r\n", "\n")
	if strings.HasPrefix(txt, "---\n") {
		if end := strings.Index(txt[4:], "\n---"); end >= 0 {
			fm := txt[4 : 4+end]
			for _, line := range strings.Split(fm, "\n") {
				k, v, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				val := strings.Trim(strings.TrimSpace(v), `"'`)
				switch strings.ToLower(strings.TrimSpace(k)) {
				case "name":
					name = val
				case "description":
					description = val
				}
			}
			body = strings.TrimSpace(txt[4+end+4:])
			return name, description, body
		}
	}
	return "", "", strings.TrimSpace(txt)
}

var reClaudeScheduledTag = regexp.MustCompile(`<scheduled-task\s+name="([^"]+)"`)

func claudeProjectSlugMatches(dirName string, cwds []string) bool {
	if dirName == "" || len(cwds) == 0 {
		return false
	}
	lowerDir := strings.ToLower(dirName)
	for _, cwd := range cwds {
		cleaned := filepath.Clean(strings.TrimSpace(cwd))
		if cleaned == "" || cleaned == "." {
			continue
		}
		slash := filepath.ToSlash(cleaned)
		slug1 := strings.ReplaceAll(slash, "/", "-")
		if strings.EqualFold(dirName, slug1) {
			return true
		}
		var b strings.Builder
		b.Grow(len(slash))
		for i := 0; i < len(slash); i++ {
			c := slash[i]
			switch c {
			case '/', '\\', ':', '_', '.', ' ':
				b.WriteByte('-')
			default:
				b.WriteByte(c)
			}
		}
		if strings.EqualFold(dirName, b.String()) || lowerDir == strings.ToLower(b.String()) {
			return true
		}
	}
	return false
}

func scanClaudeScheduledRuns(claudeDir string, tasks map[string]ExternalAutomation, maxRuns int) map[string][]ExternalAutomationRun {
	result := map[string][]ExternalAutomationRun{}
	if claudeDir == "" || len(tasks) == 0 {
		return result
	}
	projectsDir := filepath.Join(claudeDir, "projects")
	projEntries, err := os.ReadDir(projectsDir)
	if err != nil {
		return result
	}

	var taskCwds []string
	for _, t := range tasks {
		if strings.TrimSpace(t.Cwd) != "" {
			taskCwds = append(taskCwds, t.Cwd)
		}
	}

	var priorityDirs, otherDirs []string
	for _, pe := range projEntries {
		if !pe.IsDir() {
			continue
		}
		dir := filepath.Join(projectsDir, pe.Name())
		if claudeProjectSlugMatches(pe.Name(), taskCwds) {
			priorityDirs = append(priorityDirs, dir)
		} else {
			otherDirs = append(otherDirs, dir)
		}
	}

	allFull := func() bool {
		if maxRuns <= 0 {
			return false
		}
		for id := range tasks {
			if len(result[id]) < maxRuns {
				return false
			}
		}
		return true
	}

	type fileCandidate struct {
		path    string
		modTime time.Time
	}
	scanDirs := func(dirs []string) {
		var files []fileCandidate
		for _, dir := range dirs {
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, fe := range entries {
				if fe.IsDir() || !strings.HasSuffix(fe.Name(), ".jsonl") {
					continue
				}
				var mt time.Time
				if info, err := fe.Info(); err == nil {
					mt = info.ModTime()
				}
				files = append(files, fileCandidate{
					path:    filepath.Join(dir, fe.Name()),
					modTime: mt,
				})
			}
		}
		// Sort newest files first so we stop as soon as all tasks hit maxRuns.
		sort.Slice(files, func(i, j int) bool {
			return files[i].modTime.After(files[j].modTime)
		})
		for _, f := range files {
			if allFull() {
				return
			}
			taskID := sniffClaudeScheduledTaskID(f.path)
			if taskID == "" {
				continue
			}
			if _, ok := tasks[taskID]; !ok {
				continue
			}
			if maxRuns > 0 && len(result[taskID]) >= maxRuns {
				continue
			}
			if run, ok := parseClaudeScheduledRunJSONL(f.path); ok {
				result[taskID] = append(result[taskID], run)
			}
		}
	}

	if len(priorityDirs) > 0 {
		scanDirs(priorityDirs)
	}
	if !allFull() && len(otherDirs) > 0 {
		scanDirs(otherDirs)
	}
	for id := range result {
		sort.Slice(result[id], func(i, j int) bool {
			return result[id][i].StartedAt.After(result[id][j].StartedAt)
		})
	}
	return result
}

func sniffClaudeScheduledTaskID(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, claudeHeaderProbeBytes)
	n, _ := io.ReadFull(f, buf)
	head := buf[:n]
	if !bytes.Contains(head, []byte("<scheduled-task")) {
		return ""
	}
	// Unescape JSON-encoded quotes inside the raw JSONL header.
	s := strings.ReplaceAll(string(head), `\"`, `"`)
	if m := reClaudeScheduledTag.FindStringSubmatch(s); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

func parseClaudeScheduledRunJSONL(path string) (ExternalAutomationRun, bool) {
	f, err := os.Open(path)
	if err != nil {
		return ExternalAutomationRun{}, false
	}
	defer f.Close()

	var (
		sessionID string
		cwd       string
		startedAt time.Time
		lastAt    time.Time
		lastReply string
		isErr     bool
	)
	forEachBoundedJSONLLine(f, externalScanLineMaxBytes, func(line []byte) {
		if len(line) == 0 {
			return
		}
		var rec struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			SessionID string `json:"sessionId"`
			Cwd       string `json:"cwd"`
			IsError   bool   `json:"isApiErrorMessage"`
			Message   struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		if sessionID == "" && rec.SessionID != "" {
			sessionID = rec.SessionID
		}
		if cwd == "" && rec.Cwd != "" {
			cwd = rec.Cwd
		}
		if ts, err := time.Parse(time.RFC3339Nano, rec.Timestamp); err == nil {
			if startedAt.IsZero() || ts.Before(startedAt) {
				startedAt = ts
			}
			if ts.After(lastAt) {
				lastAt = ts
			}
		}
		if rec.Type == "assistant" || rec.Message.Role == "assistant" {
			if txt := extractClaudeMessageText(rec.Message.Content); txt != "" {
				lastReply = txt
				isErr = rec.IsError
			}
		}
	})
	if sessionID == "" {
		sessionID = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	}
	if startedAt.IsZero() {
		if info, err := os.Stat(path); err == nil {
			startedAt = info.ModTime()
			lastAt = info.ModTime()
		}
	}
	status := "done"
	if isErr {
		status = "failed"
	}
	return ExternalAutomationRun{
		ID:         sessionID,
		StartedAt:  startedAt.UTC(),
		FinishedAt: lastAt.UTC(),
		Status:     status,
		Summary:    firstSummaryRunLine(lastReply),
		FullText:   lastReply,
		SessionID:  sessionID,
		Cwd:        cwd,
		SourcePath: path,
	}, true
}

func extractClaudeMessageText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	var direct string
	if json.Unmarshal(raw, &direct) == nil {
		return strings.TrimSpace(direct)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			if (b.Type == "" || b.Type == "text") && strings.TrimSpace(b.Text) != "" {
				parts = append(parts, strings.TrimSpace(b.Text))
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func loadClaudeTaskStateFallback(path, id string) (ExternalAutomationRun, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ExternalAutomationRun{}, false
	}
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return ExternalAutomationRun{}, false
	}
	var at time.Time
	if raw, ok := m["run_time"].(string); ok {
		// e.g. "2026-12-10T10:09+08:00 (Thu, Asia/Singapore)" or "2026-12-10 15:04 (Thu)"
		fields := strings.Fields(raw)
		if len(fields) > 0 {
			for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04Z07:00", "2006-01-02T15:04"} {
				if parsed, err := time.Parse(layout, fields[0]); err == nil {
					at = parsed
					break
				}
			}
		}
		if at.IsZero() && len(fields) >= 2 {
			two := fields[0] + " " + fields[1]
			for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04"} {
				if parsed, err := time.Parse(layout, two); err == nil {
					at = parsed
					break
				}
			}
		}
	}
	if at.IsZero() {
		if info, err := os.Stat(path); err == nil {
			at = info.ModTime()
		}
	}
	pretty, _ := json.MarshalIndent(m, "", "  ")
	summary := "State snapshot updated"
	if rt, ok := m["run_time"].(string); ok && strings.TrimSpace(rt) != "" {
		summary = "Last state: " + strings.TrimSpace(rt)
	}
	return ExternalAutomationRun{
		ID:         "state-" + id,
		StartedAt:  at.UTC(),
		FinishedAt: at.UTC(),
		Status:     "done",
		Summary:    summary,
		FullText:   string(pretty),
		SourcePath: path,
	}, true
}

func firstSummaryRunLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "#*- "))
		if line != "" {
			runes := []rune(line)
			if len(runes) > 140 {
				return string(runes[:140]) + "…"
			}
			return line
		}
	}
	return ""
}

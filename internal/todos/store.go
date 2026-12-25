// Package todos persists personal and chat-sourced workbench todo items,
// inbox triage drafts, idempotent message fingerprints, and Slack MCP sync
// preferences.
package todos

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

const (
	currentFileVersion = 1
	maxIgnoredRecords  = 500
	defaultLookbackHrs = 24
	maxLookbackHrs     = 168 // 7 days
)

// ErrCorruptStore refuses writes while an existing todos.json could not be parsed.
var ErrCorruptStore = errors.New("todos: todos.json is unreadable; refusing to overwrite")

// Status represents a todo item's lifecycle stage.
type Status string

const (
	StatusInbox   Status = "inbox"
	StatusTodo    Status = "todo"
	StatusDoing   Status = "doing"
	StatusDone    Status = "done"
	StatusIgnored Status = "ignored"
)

// Category classifies the nature of a work todo item.
type Category string

const (
	CategoryDev     Category = "dev"
	CategoryReview  Category = "review"
	CategoryComm    Category = "comm"
	CategoryMeeting Category = "meeting"
	CategoryOps     Category = "ops"
	CategoryGeneral Category = "general"
)

// Priority ranks how urgently a todo item needs attention.
type Priority string

const (
	PriorityHigh   Priority = "high"
	PriorityMedium Priority = "medium"
	PriorityLow    Priority = "low"
)

// PrepStatus tracks Option A automatic read-only pre-processing (ingest ->
// cluster -> context hydration -> pre-analysis -> plan draft) before human
// approval to execute.
type PrepStatus string

const (
	PrepNone     PrepStatus = ""
	PrepPrepping PrepStatus = "prepping"
	PrepReady    PrepStatus = "ready"
	PrepFailed   PrepStatus = "failed"
)

// Platform identifies where a todo item originated.
type Platform string

const (
	PlatformManual     Platform = "manual"
	PlatformSlack      Platform = "slack"
	PlatformPaste      Platform = "paste"
	PlatformChat       Platform = "chat"
	PlatformJira       Platform = "jira"
	PlatformConfluence Platform = "confluence"
	PlatformGitHub     Platform = "github"
	PlatformLinear     Platform = "linear"
	PlatformNotion     Platform = "notion"
	PlatformLink       Platform = "link"
	PlatformFeishu     Platform = "feishu"
	PlatformDingTalk   Platform = "dingtalk"
	PlatformWeCom      Platform = "wecom"
	PlatformWeChat     Platform = "wechat"
)

// SubTask is one checkable step inside a todo item.
type SubTask struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Done  bool   `json:"done,omitempty"`
}

// Source records the provenance of a chat-extracted todo item so the user can
// inspect the original message context and jump back to the conversation.
type Source struct {
	Platform    Platform  `json:"platform,omitempty"`
	Connector   string    `json:"connector,omitempty"`
	ChannelID   string    `json:"channelId,omitempty"`
	ChannelName string    `json:"channelName,omitempty"`
	SenderName  string    `json:"senderName,omitempty"`
	MessageTS   string    `json:"messageTs,omitempty"`
	ThreadTS    string    `json:"threadTs,omitempty"`
	Permalink   string    `json:"permalink,omitempty"`
	RawSnippet  string    `json:"rawSnippet,omitempty"`
	MessageAt   time.Time `json:"messageAt,omitempty"`
}

// Item is a personal or chat-extracted todo item on the Workbench.
type Item struct {
	ID                  string         `json:"id"`
	Title               string         `json:"title"`
	Notes               string         `json:"notes,omitempty"`
	Checklist           []SubTask      `json:"checklist,omitempty"`
	Status              Status         `json:"status"`
	Category            Category       `json:"category"`
	Priority            Priority       `json:"priority"`
	PinnedToday         bool           `json:"pinnedToday,omitempty"`
	DueAt               *time.Time     `json:"dueAt,omitempty"`
	LastNotifiedDueUnix int64          `json:"lastNotifiedDueUnix,omitempty"`
	ProjectDir          string         `json:"projectDir,omitempty"`
	Provider            agent.Provider `json:"provider,omitempty"`
	WorkflowID          string         `json:"workflowId,omitempty"`
	SquadID             string         `json:"squadId,omitempty"`
	Worktree            bool           `json:"worktree,omitempty"`
	Source              Source         `json:"source,omitempty"`
	MergedSources       []Source       `json:"mergedSources,omitempty"`
	Fingerprint         string         `json:"fingerprint,omitempty"`
	LinkedSessionID     string         `json:"linkedSessionId,omitempty"`
	LinkedWorkflowRunID string         `json:"linkedWorkflowRunId,omitempty"`
	LinkedTaskID        string         `json:"linkedTaskId,omitempty"`
	DossierID           string         `json:"dossierId,omitempty"`
	PrepStatus          PrepStatus     `json:"prepStatus,omitempty"`
	PrepSummary         string         `json:"prepSummary,omitempty"`
	PrepError           string         `json:"prepError,omitempty"`
	UnreadSignals       int            `json:"unreadSignals,omitempty"`
	LastSignalAt        time.Time      `json:"lastSignalAt,omitempty"`
	SplitFromCaseIDs    []string       `json:"splitFromCaseIds,omitempty"`
	CreatedAt           time.Time      `json:"createdAt"`
	UpdatedAt           time.Time      `json:"updatedAt"`
}

// IsInbox reports whether the item is an unconfirmed chat-extracted draft.
func (it Item) IsInbox() bool { return it.Status == StatusInbox }

// IsDone reports whether the item is completed.
func (it Item) IsDone() bool { return it.Status == StatusDone }

// IsIgnored reports whether the item has been dismissed into the Ignored list.
func (it Item) IsIgnored() bool { return it.Status == StatusIgnored }

// IsToday reports whether an active item belongs in Today's Focus (pinned,
// currently in progress, or due on or before the end of now's local day).
func (it Item) IsToday(now time.Time) bool {
	if it.IsInbox() || it.IsDone() || it.IsIgnored() {
		return false
	}
	if it.PinnedToday || it.Status == StatusDoing {
		return true
	}
	if it.DueAt == nil || it.DueAt.IsZero() {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	loc := now.Location()
	y, m, d := now.In(loc).Date()
	endOfDay := time.Date(y, m, d, 23, 59, 59, int(time.Second-time.Nanosecond), loc)
	return !it.DueAt.In(loc).After(endOfDay)
}

// ChecklistProgress returns completed and total checklist step counts.
func (it Item) ChecklistProgress() (done, total int) {
	total = len(it.Checklist)
	for _, st := range it.Checklist {
		if st.Done {
			done++
		}
	}
	return done, total
}

// BuildAgentPrompt formats the todo item and any original chat provenance into
// a clear, actionable initial prompt for an AI coding session.
func (it Item) BuildAgentPrompt() string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(it.Title))
	if notes := strings.TrimSpace(it.Notes); notes != "" {
		b.WriteString("\n\n")
		b.WriteString(notes)
	}
	if len(it.Checklist) > 0 {
		b.WriteString("\n\nChecklist:\n")
		for _, st := range it.Checklist {
			mark := "[ ]"
			if st.Done {
				mark = "[x]"
			}
			b.WriteString("- ")
			b.WriteString(mark)
			b.WriteString(" ")
			b.WriteString(strings.TrimSpace(st.Title))
			b.WriteString("\n")
		}
	}
	link := strings.TrimSpace(it.Source.Permalink)
	hasExternalSource := (it.Source.Platform != "" && it.Source.Platform != PlatformManual) || link != ""
	if hasExternalSource {
		var meta []string
		if it.Source.Platform != "" && it.Source.Platform != PlatformManual {
			meta = append(meta, string(it.Source.Platform))
		} else if link != "" {
			meta = append(meta, "link")
		}
		if ch := strings.TrimSpace(it.Source.ChannelName); ch != "" {
			meta = append(meta, ch)
		}
		if sender := strings.TrimSpace(it.Source.SenderName); sender != "" {
			meta = append(meta, "@"+strings.TrimPrefix(sender, "@"))
		}
		b.WriteString("\n\n---\nSource (")
		b.WriteString(strings.Join(meta, " · "))
		b.WriteString("):")
		if link != "" {
			b.WriteString("\nLink: ")
			b.WriteString(link)
			b.WriteString("\n(Inspect the linked ticket, PR, thread, or document via available MCP connectors, gh CLI, or web fetch tools for full context.)")
		}
		if snippet := strings.TrimSpace(it.Source.RawSnippet); snippet != "" {
			b.WriteString("\nContext:\n")
			b.WriteString(snippet)
		}
	}
	return strings.TrimSpace(b.String())
}

// Counts summarizes todo item totals across primary views.
type Counts struct {
	Inbox   int
	Today   int
	Active  int
	Done    int
	Ignored int
}

// SlackSyncConfig stores user preferences and incremental cursor state for
// pulling Slack messages via Claude's connected Slack MCP.
type SlackSyncConfig struct {
	IncludeMentions       bool      `json:"includeMentions"`
	IncludeSaved          bool      `json:"includeSaved"`
	IncludeAppMessages    bool      `json:"includeAppMessages,omitempty"`
	DisableDirectMessages bool      `json:"disableDirectMessages,omitempty"`
	DisableSelfMessages   bool      `json:"disableSelfMessages,omitempty"`
	Channels              string    `json:"channels,omitempty"`
	LookbackHours         int       `json:"lookbackHours,omitempty"`
	AutoSyncMinutes       int       `json:"autoSyncMinutes,omitempty"`
	DisableDueReminders   bool      `json:"disableDueReminders,omitempty"`
	Model                 string    `json:"model,omitempty"`
	LastSyncedAt          time.Time `json:"lastSyncedAt,omitempty"`
	LastConnector         string    `json:"lastConnector,omitempty"`
	KnownChannels         []string  `json:"knownChannels,omitempty"`
}

// EffectiveDirectMessages reports whether 1-on-1 DMs and group DMs (even
// without @mentions) should be scanned for actionable work items (default true).
func (c SlackSyncConfig) EffectiveDirectMessages() bool {
	return !c.DisableDirectMessages
}

// EffectiveSelfMessages reports whether actionable messages sent by the user
// themselves (self-DM memos and commitments made in chats) should be extracted
// (default true).
func (c SlackSyncConfig) EffectiveSelfMessages() bool {
	return !c.DisableSelfMessages
}

// DefaultSlackSyncConfig returns balanced defaults for first-time Slack sync.
func DefaultSlackSyncConfig() SlackSyncConfig {
	return SlackSyncConfig{
		IncludeMentions: true,
		IncludeSaved:    true,
		LookbackHours:   defaultLookbackHrs,
	}
}

// EffectiveLookbackHours clamps LookbackHours into a safe range [1, 168].
func (c SlackSyncConfig) EffectiveLookbackHours() int {
	if c.LookbackHours <= 0 {
		return defaultLookbackHrs
	}
	if c.LookbackHours > maxLookbackHrs {
		return maxLookbackHrs
	}
	return c.LookbackHours
}

// ChannelList parses Channels into deduplicated, trimmed channel names.
func (c SlackSyncConfig) ChannelList() []string {
	fields := strings.FieldsFunc(c.Channels, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r'
	})
	seen := map[string]bool{}
	var out []string
	for _, f := range fields {
		s := strings.TrimSpace(f)
		if s == "" {
			continue
		}
		key := strings.ToLower(strings.TrimPrefix(s, "#"))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		if !strings.HasPrefix(s, "#") && !strings.HasPrefix(s, "@") && !looksLikeSlackConversationID(s) {
			s = "#" + s
		}
		out = append(out, s)
	}
	return out
}

func looksLikeSlackConversationID(s string) bool {
	if len(s) < 6 {
		return false
	}
	switch s[0] {
	case 'C', 'G', 'D', 'W', 'U':
	default:
		return false
	}
	hasDigit := false
	for i := 1; i < len(s); i++ {
		ch := s[i]
		if ch >= '0' && ch <= '9' {
			hasDigit = true
			continue
		}
		if ch < 'A' || ch > 'Z' {
			return false
		}
	}
	return hasDigit
}

// NormalizeStatus maps raw status text to a valid Status.
func NormalizeStatus(raw Status) Status {
	switch Status(strings.ToLower(strings.TrimSpace(string(raw)))) {
	case StatusInbox:
		return StatusInbox
	case StatusDoing, "in_progress", "active":
		return StatusDoing
	case StatusDone, "completed":
		return StatusDone
	case StatusIgnored, "dismissed":
		return StatusIgnored
	default:
		return StatusTodo
	}
}

// NormalizeCategory maps raw category labels or LLM aliases to a valid Category.
func NormalizeCategory(raw Category) Category {
	switch strings.ToLower(strings.TrimSpace(string(raw))) {
	case "dev", "code", "coding", "engineering", "bug", "feature", "fix":
		return CategoryDev
	case "review", "pr", "cr", "code_review", "audit":
		return CategoryReview
	case "comm", "communication", "chat", "reply", "followup", "follow-up", "align":
		return CategoryComm
	case "meeting", "sync", "call", "calendar":
		return CategoryMeeting
	case "ops", "deploy", "release", "infra", "oncall", "incident":
		return CategoryOps
	default:
		return CategoryGeneral
	}
}

// NormalizePriority maps raw priority strings or aliases to a valid Priority.
func NormalizePriority(raw Priority) Priority {
	switch strings.ToLower(strings.TrimSpace(string(raw))) {
	case "high", "urgent", "critical", "p0", "p1":
		return PriorityHigh
	case "low", "minor", "p3", "p4", "later":
		return PriorityLow
	default:
		return PriorityMedium
	}
}

// ComputeFingerprint returns a stable deduplication digest for chat-extracted
// items so repeated pulls over overlapping time windows never duplicate drafts
// or resurrect ignored/completed items. Manual items return "" unless they carry
// an explicit external source anchor.
//
// Importantly, MessageTS (and reply Permalink) take precedence over ThreadTS so
// that a brand-new @mention or follow-up reply inside an older existing Slack
// thread receives its own fingerprint instead of colliding with the thread root.
func ComputeFingerprint(src Source) string {
	src = NormalizeSlackSource(src)
	plat := strings.ToLower(strings.TrimSpace(string(src.Platform)))
	if plat == "" || plat == string(PlatformManual) {
		return ""
	}
	anchor := firstNonEmpty(
		strings.TrimSpace(src.MessageTS),
		strings.TrimSpace(src.Permalink),
		strings.TrimSpace(src.ThreadTS),
	)
	ch := strings.ToLower(firstNonEmpty(
		strings.TrimSpace(src.ChannelID),
		strings.TrimPrefix(strings.TrimSpace(src.ChannelName), "#"),
	))
	if anchor != "" {
		sum := sha1.Sum([]byte(plat + "\x00" + ch + "\x00" + anchor))
		return hex.EncodeToString(sum[:12])
	}
	snippet := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(src.RawSnippet))), " ")
	if snippet != "" {
		sum := sha1.Sum([]byte(plat + "\x00" + ch + "\x00" + snippet))
		return hex.EncodeToString(sum[:12])
	}
	return ""
}

// NormalizeSlackSource backfills missing ChannelID, MessageTS, and ThreadTS from
// Slack message/reply permalinks (`.../archives/<CH>/p<16-digits>?thread_ts=...`)
// and repairs cases where an LLM placed the parent thread_ts in MessageTS while
// linking to a newer thread reply permalink.
func NormalizeSlackSource(src Source) Source {
	src.ChannelID = strings.TrimSpace(src.ChannelID)
	src.ChannelName = strings.TrimSpace(src.ChannelName)
	src.MessageTS = normalizeSlackTSString(src.MessageTS)
	src.ThreadTS = normalizeSlackTSString(src.ThreadTS)
	src.Permalink = strings.TrimSpace(src.Permalink)

	lowLink := strings.ToLower(src.Permalink)
	isSlack := strings.EqualFold(strings.TrimSpace(string(src.Platform)), string(PlatformSlack)) ||
		strings.Contains(lowLink, ".slack.com/archives/")
	if !isSlack || src.Permalink == "" {
		return src
	}

	permChID, permMsgTS, permThreadTS := parseSlackPermalinkMeta(src.Permalink)
	if src.ChannelID == "" && permChID != "" {
		src.ChannelID = permChID
	}
	if src.ThreadTS == "" && permThreadTS != "" {
		src.ThreadTS = permThreadTS
	}
	if src.MessageTS == "" && permMsgTS != "" {
		src.MessageTS = permMsgTS
	} else if permMsgTS != "" && src.ThreadTS != "" && src.MessageTS == src.ThreadTS {
		if cmp, ok := compareSlackTS(permMsgTS, src.MessageTS); ok && cmp > 0 {
			src.MessageTS = permMsgTS
		}
	}
	return src
}

func parseSlackPermalinkMeta(rawURL string) (channelID, messageTS, threadTS string) {
	u := strings.TrimSpace(rawURL)
	if hash := strings.IndexByte(u, '#'); hash >= 0 {
		u = u[:hash]
	}
	pathPart, queryPart, _ := strings.Cut(u, "?")
	if idx := strings.Index(strings.ToLower(pathPart), "/archives/"); idx >= 0 {
		rest := pathPart[idx+len("/archives/"):]
		chSeg, msgSeg, hasSecond := strings.Cut(rest, "/")
		chSeg = strings.TrimSpace(chSeg)
		if looksLikeSlackConversationID(chSeg) {
			channelID = chSeg
		}
		if hasSecond {
			msgSeg, _, _ = strings.Cut(msgSeg, "/")
			msgSeg = strings.TrimSpace(msgSeg)
			if len(msgSeg) > 7 && (msgSeg[0] == 'p' || msgSeg[0] == 'P') {
				messageTS = normalizeSlackTSString(msgSeg[1:])
			}
		}
	}
	if queryPart != "" {
		for _, kv := range strings.Split(queryPart, "&") {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "thread_ts":
				threadTS = normalizeSlackTSString(v)
			case "cid":
				if channelID == "" && looksLikeSlackConversationID(strings.TrimSpace(v)) {
					channelID = strings.TrimSpace(v)
				}
			}
		}
	}
	return channelID, messageTS, threadTS
}

func normalizeSlackTSString(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if (s[0] == 'p' || s[0] == 'P') && len(s) > 7 {
		allDigits := true
		for i := 1; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			s = s[1:]
		}
	}
	if !strings.Contains(s, ".") && len(s) >= 15 {
		allDigits := true
		for i := 0; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return s[:len(s)-6] + "." + s[len(s)-6:]
		}
	}
	return s
}

func parseSlackTSParts(ts string) (sec int64, nsec int64, ok bool) {
	ts = normalizeSlackTSString(ts)
	if ts == "" {
		return 0, 0, false
	}
	secStr, fracStr, hasDot := strings.Cut(ts, ".")
	if len(secStr) < 9 {
		return 0, 0, false
	}
	for i := 0; i < len(secStr); i++ {
		if secStr[i] < '0' || secStr[i] > '9' {
			return 0, 0, false
		}
		sec = sec*10 + int64(secStr[i]-'0')
	}
	if sec <= 1_000_000_000 {
		return 0, 0, false
	}
	if hasDot {
		digits := 0
		for i := 0; i < len(fracStr); i++ {
			if fracStr[i] < '0' || fracStr[i] > '9' {
				return 0, 0, false
			}
			if digits < 9 {
				nsec = nsec*10 + int64(fracStr[i]-'0')
				digits++
			}
		}
		for digits < 9 {
			nsec *= 10
			digits++
		}
	}
	return sec, nsec, true
}

func compareSlackTS(a, b string) (int, bool) {
	sa, na, okA := parseSlackTSParts(a)
	sb, nb, okB := parseSlackTSParts(b)
	if !okA || !okB {
		return 0, false
	}
	switch {
	case sa < sb:
		return -1, true
	case sa > sb:
		return 1, true
	case na < nb:
		return -1, true
	case na > nb:
		return 1, true
	default:
		return 0, true
	}
}

// SlackChannelDisplay returns a normalized bucket key and human-friendly channel
// or DM label (e.g. "#backend" or "@alice") when src originated from Slack.
func SlackChannelDisplay(src Source) (key string, label string, ok bool) {
	src = NormalizeSlackSource(src)
	if !strings.EqualFold(strings.TrimSpace(string(src.Platform)), string(PlatformSlack)) {
		return "", "", false
	}
	ch := strings.TrimSpace(src.ChannelName)
	sender := strings.TrimPrefix(strings.TrimSpace(src.SenderName), "@")
	isDM := strings.HasPrefix(src.ChannelID, "D") ||
		strings.EqualFold(ch, "dm") ||
		strings.EqualFold(ch, "direct message") ||
		ch == "私信"
	if isDM {
		if ch == "" || strings.EqualFold(ch, "dm") || strings.EqualFold(ch, "direct message") || ch == "私信" {
			if sender != "" {
				ch = "@" + sender
			} else if src.ChannelID != "" {
				ch = src.ChannelID
			} else {
				ch = "DM"
			}
		} else if strings.HasPrefix(ch, "#") {
			ch = "@" + strings.TrimPrefix(ch, "#")
		} else if !strings.HasPrefix(ch, "@") && !looksLikeSlackConversationID(ch) {
			ch = "@" + ch
		}
	} else {
		if ch == "" {
			if src.ChannelID != "" {
				ch = src.ChannelID
			} else {
				ch = "Slack"
			}
		} else if !strings.HasPrefix(ch, "#") && !strings.HasPrefix(ch, "@") && !looksLikeSlackConversationID(ch) {
			ch = "#" + ch
		}
	}
	return "slack:" + strings.ToLower(ch), ch, true
}

func slackThreadKeys(src Source) []string {
	src = NormalizeSlackSource(src)
	if !strings.EqualFold(strings.TrimSpace(string(src.Platform)), string(PlatformSlack)) {
		return nil
	}
	rootTS := firstNonEmpty(src.ThreadTS, src.MessageTS)
	if _, _, ok := parseSlackTSParts(rootTS); !ok {
		return nil
	}
	var keys []string
	if id := strings.ToLower(strings.TrimSpace(src.ChannelID)); id != "" {
		keys = append(keys, "id:"+id+"\x00"+rootTS)
	}
	if nm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(src.ChannelName), "#")); nm != "" {
		keys = append(keys, "nm:"+nm+"\x00"+rootTS)
	}
	if len(keys) == 0 {
		keys = append(keys, "ts:\x00"+rootTS)
	}
	return keys
}

type ignoredRecord struct {
	Fingerprint string    `json:"fingerprint"`
	Platform    Platform  `json:"platform,omitempty"`
	ChannelID   string    `json:"channelId,omitempty"`
	ChannelName string    `json:"channelName,omitempty"`
	Permalink   string    `json:"permalink,omitempty"`
	Title       string    `json:"title,omitempty"`
	RawSnippet  string    `json:"rawSnippet,omitempty"`
	ThreadKeys  []string  `json:"threadKeys,omitempty"`
	IssueKeys   []string  `json:"issueKeys,omitempty"`
	MessageTS   string    `json:"messageTs,omitempty"`
	WatermarkTS string    `json:"watermarkTs,omitempty"`
	MessageAt   time.Time `json:"messageAt,omitempty"`
	IgnoredAt   time.Time `json:"ignoredAt"`
	FoldedOnly  bool      `json:"foldedOnly,omitempty"`
}

type sourceAnchorIndex struct {
	seen map[string]bool
	byTS map[string]string
}

func newSourceAnchorIndex(capHint int) *sourceAnchorIndex {
	if capHint < 16 {
		capHint = 16
	}
	return &sourceAnchorIndex{
		seen: make(map[string]bool, capHint),
		byTS: make(map[string]string, capHint/2),
	}
}

func normalizePermalinkKey(raw string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
}

func normalizeChannelKey(raw string) string {
	return strings.ToLower(strings.TrimLeft(strings.TrimSpace(raw), "#@"))
}

func (idx *sourceAnchorIndex) add(src Source, explicitFP string) {
	if fp := strings.TrimSpace(explicitFP); fp != "" {
		idx.seen[fp] = true
	}
	norm := NormalizeSlackSource(src)
	if cfp := ComputeFingerprint(norm); cfp != "" {
		idx.seen[cfp] = true
	}
	if link := normalizePermalinkKey(norm.Permalink); link != "" {
		idx.seen["link:"+link] = true
	}
	plat := strings.ToLower(strings.TrimSpace(string(norm.Platform)))
	if plat == "" || plat == string(PlatformManual) {
		return
	}
	anchor := firstNonEmpty(
		strings.TrimSpace(norm.MessageTS),
		strings.TrimSpace(norm.Permalink),
		strings.TrimSpace(norm.ThreadTS),
	)
	if anchor != "" {
		if cid := strings.ToLower(strings.TrimSpace(norm.ChannelID)); cid != "" {
			idx.seen["cid:"+plat+"\x00"+cid+"\x00"+anchor] = true
		}
		if cnm := normalizeChannelKey(norm.ChannelName); cnm != "" {
			idx.seen["cnm:"+plat+"\x00"+cnm+"\x00"+anchor] = true
		}
	}
	if _, _, ok := parseSlackTSParts(norm.MessageTS); ok {
		tsKey := plat + "\x00" + norm.MessageTS
		cid := strings.ToLower(strings.TrimSpace(norm.ChannelID))
		if cid == "" {
			idx.byTS[tsKey] = "*"
		} else if prev, exists := idx.byTS[tsKey]; !exists {
			idx.byTS[tsKey] = cid
		} else if prev != "*" && prev != cid {
			if strings.HasPrefix(prev, "multi:") {
				parts := strings.Split(strings.TrimPrefix(prev, "multi:"), ",")
				if !slices.Contains(parts, cid) {
					idx.byTS[tsKey] = prev + "," + cid
				}
			} else {
				idx.byTS[tsKey] = "multi:" + prev + "," + cid
			}
		}
	}
}

func (idx *sourceAnchorIndex) has(src Source, explicitFP string) bool {
	if fp := strings.TrimSpace(explicitFP); fp != "" && idx.seen[fp] {
		return true
	}
	norm := NormalizeSlackSource(src)
	if cfp := ComputeFingerprint(norm); cfp != "" && idx.seen[cfp] {
		return true
	}
	if link := normalizePermalinkKey(norm.Permalink); link != "" && idx.seen["link:"+link] {
		return true
	}
	plat := strings.ToLower(strings.TrimSpace(string(norm.Platform)))
	if plat == "" || plat == string(PlatformManual) {
		return false
	}
	anchor := firstNonEmpty(
		strings.TrimSpace(norm.MessageTS),
		strings.TrimSpace(norm.Permalink),
		strings.TrimSpace(norm.ThreadTS),
	)
	if anchor != "" {
		if cid := strings.ToLower(strings.TrimSpace(norm.ChannelID)); cid != "" && idx.seen["cid:"+plat+"\x00"+cid+"\x00"+anchor] {
			return true
		}
		if cnm := normalizeChannelKey(norm.ChannelName); cnm != "" && idx.seen["cnm:"+plat+"\x00"+cnm+"\x00"+anchor] {
			return true
		}
	}
	if _, _, ok := parseSlackTSParts(norm.MessageTS); ok {
		tsKey := plat + "\x00" + norm.MessageTS
		if prev, exists := idx.byTS[tsKey]; exists {
			cid := strings.ToLower(strings.TrimSpace(norm.ChannelID))
			switch {
			case cid == "" || prev == "*" || prev == cid:
				return true
			case strings.HasPrefix(prev, "multi:"):
				if slices.Contains(strings.Split(strings.TrimPrefix(prev, "multi:"), ","), cid) {
					return true
				}
			}
		}
	}
	return false
}

func maxSlackTS(a, b string) string {
	a = normalizeSlackTSString(a)
	b = normalizeSlackTSString(b)
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	if cmp, ok := compareSlackTS(b, a); ok && cmp > 0 {
		return b
	}
	return a
}

func isSameTodoSource(a, b Source) bool {
	na := NormalizeSlackSource(a)
	nb := NormalizeSlackSource(b)
	if fa, fb := ComputeFingerprint(na), ComputeFingerprint(nb); fa != "" && fb != "" && fa == fb {
		return true
	}
	if la, lb := normalizePermalinkKey(na.Permalink), normalizePermalinkKey(nb.Permalink); la != "" && lb != "" && la == lb {
		return true
	}
	if na.MessageTS != "" && na.MessageTS == nb.MessageTS {
		if na.ChannelID == "" || nb.ChannelID == "" || strings.EqualFold(na.ChannelID, nb.ChannelID) {
			return true
		}
	}
	return false
}

func appendUniqueMergedSource(dst []Source, primary Source, cand Source) []Source {
	norm := NormalizeSlackSource(cand)
	if norm.Platform == "" && norm.Permalink == "" && norm.MessageTS == "" && norm.RawSnippet == "" {
		return dst
	}
	if isSameTodoSource(primary, norm) {
		return dst
	}
	for _, ex := range dst {
		if isSameTodoSource(ex, norm) {
			return dst
		}
	}
	return append(dst, norm)
}

type diskFile struct {
	Version      int             `json:"version"`
	Items        []Item          `json:"items"`
	IgnoredItems []Item          `json:"ignoredItems,omitempty"`
	Ignored      []ignoredRecord `json:"ignored,omitempty"`
	SlackSync    SlackSyncConfig `json:"slackSync"`
}

// Store persists workbench todos, ignored items, ignored message fingerprints,
// and Slack MCP sync configuration with atomic writes and corruption protection.
type Store struct {
	mu           sync.Mutex
	path         string
	readErr      error
	items        []Item
	ignoredItems []Item
	ignored      []ignoredRecord
	slackSync    SlackSyncConfig
}

var todoIDSeq atomic.Uint64

// NewMemoryStore creates an in-memory todo store with default Slack settings.
func NewMemoryStore() *Store {
	return &Store{
		slackSync: DefaultSlackSyncConfig(),
	}
}

// Open loads or initializes a persistent todo store at path. If an existing
// file cannot be parsed, both a non-nil *Store (marked read-only to prevent
// clobbering the file) and the parse error are returned.
func Open(path string) (*Store, error) {
	st := &Store{
		path:      strings.TrimSpace(path),
		slackSync: DefaultSlackSyncConfig(),
	}
	if st.path == "" {
		return st, nil
	}
	if err := st.Reload(); err != nil {
		return st, err
	}
	return st, nil
}

// Reload re-reads the disk file into memory.
func (s *Store) Reload() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path == "" {
		s.readErr = nil
		return nil
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			s.readErr = nil
			return nil
		}
		s.readErr = err
		return err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		s.items = nil
		s.ignoredItems = nil
		s.ignored = nil
		s.slackSync = DefaultSlackSyncConfig()
		s.readErr = nil
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []Item
		if err := json.Unmarshal(raw, &list); err != nil {
			s.readErr = err
			return err
		}
		for i := range list {
			list[i] = sanitizeItem(list[i])
		}
		s.items = list
		s.ignoredItems = nil
		s.ignored = nil
		s.slackSync = DefaultSlackSyncConfig()
		s.readErr = nil
		return nil
	}
	var df diskFile
	if err := json.Unmarshal(raw, &df); err != nil {
		s.readErr = err
		return err
	}
	var activeItems []Item
	var migratedIgnored []Item
	for i := range df.Items {
		san := sanitizeItem(df.Items[i])
		if san.Status == StatusIgnored {
			migratedIgnored = append(migratedIgnored, san)
		} else {
			activeItems = append(activeItems, san)
		}
	}
	for i := range df.IgnoredItems {
		san := sanitizeItem(df.IgnoredItems[i])
		san.Status = StatusIgnored
		migratedIgnored = append(migratedIgnored, san)
	}
	s.items = activeItems
	s.ignoredItems = migratedIgnored
	s.ignored = df.Ignored
	if !df.SlackSync.IncludeMentions && !df.SlackSync.IncludeSaved && !df.SlackSync.IncludeAppMessages &&
		df.SlackSync.Channels == "" && df.SlackSync.LookbackHours == 0 &&
		df.SlackSync.AutoSyncMinutes == 0 && df.SlackSync.LastSyncedAt.IsZero() &&
		df.Version == 0 {
		s.slackSync = DefaultSlackSyncConfig()
	} else {
		if df.SlackSync.LookbackHours <= 0 {
			df.SlackSync.LookbackHours = defaultLookbackHrs
		}
		s.slackSync = df.SlackSync
	}
	s.readErr = nil
	return nil
}

// ReadErr returns any parse/read failure preventing writes to disk.
func (s *Store) ReadErr() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readErr
}

// List returns a deep copy of all non-ignored todo items (Inbox, Todo, Doing, Done).
func (s *Store) List() []Item {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Item, len(s.items))
	for i := range s.items {
		out[i] = cloneItem(s.items[i])
	}
	return out
}

// IgnoredList returns a deep copy of all dismissed/ignored todo items.
func (s *Store) IgnoredList() []Item {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Item, len(s.ignoredItems))
	for i := range s.ignoredItems {
		out[i] = cloneItem(s.ignoredItems[i])
	}
	return out
}

// ByID looks up a single todo item by ID across active, completed, and ignored items.
func (s *Store) ByID(id string) (Item, bool) {
	if s == nil || id == "" {
		return Item{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.items {
		if s.items[i].ID == id {
			return cloneItem(s.items[i]), true
		}
	}
	for i := range s.ignoredItems {
		if s.ignoredItems[i].ID == id {
			return cloneItem(s.ignoredItems[i]), true
		}
	}
	return Item{}, false
}

// Counts returns live item counts for Inbox, Today, Active (Todo+Doing), Done, and Ignored.
func (s *Store) Counts(now time.Time) Counts {
	if s == nil {
		return Counts{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := Counts{Ignored: len(s.ignoredItems)}
	for _, it := range s.items {
		switch it.Status {
		case StatusInbox:
			c.Inbox++
		case StatusDone:
			c.Done++
		case StatusIgnored:
			c.Ignored++
		default:
			c.Active++
			if it.IsToday(now) {
				c.Today++
			}
		}
	}
	return c
}

// Save creates or updates a todo item and persists the store.
func (s *Store) Save(it Item) (Item, error) {
	if s == nil {
		return Item{}, errors.New("todos: store is nil")
	}
	it.Title = strings.TrimSpace(it.Title)
	if it.Title == "" {
		return Item{}, errors.New("todos: title is required")
	}
	now := time.Now()
	if it.ID == "" {
		it.ID = nextTodoID(now)
	}
	if it.Status == "" {
		it.Status = StatusTodo
	}
	it = sanitizeItem(it)
	if it.Source.Platform == "" {
		it.Source.Platform = PlatformManual
	}
	it.Source = NormalizeSlackSource(it.Source)
	if it.Fingerprint == "" {
		it.Fingerprint = ComputeFingerprint(it.Source)
	}
	if it.CreatedAt.IsZero() {
		it.CreatedAt = now
	}
	it.UpdatedAt = now

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}

	if it.Status == StatusIgnored {
		if idx := s.indexLocked(it.ID); idx >= 0 {
			if it.CreatedAt.IsZero() && !s.items[idx].CreatedAt.IsZero() {
				it.CreatedAt = s.items[idx].CreatedAt
			}
			s.items = slices.Delete(s.items, idx, idx+1)
		}
		it.PinnedToday = false
		s.upsertIgnoredItemLocked(it)
		s.rememberIgnoredItemLocked(it, now)
		if err := s.saveLocked(); err != nil {
			return Item{}, err
		}
		return cloneItem(it), nil
	}

	// If item was previously in ignoredItems, restore it out of ignoredItems.
	if igIdx := s.ignoredIndexLocked(it.ID); igIdx >= 0 {
		if it.CreatedAt.IsZero() && !s.ignoredItems[igIdx].CreatedAt.IsZero() {
			it.CreatedAt = s.ignoredItems[igIdx].CreatedAt
		}
		s.ignoredItems = slices.Delete(s.ignoredItems, igIdx, igIdx+1)
		s.forgetIgnoredItemLocked(it)
	}

	replaced := false
	for i := range s.items {
		if s.items[i].ID == it.ID {
			if it.CreatedAt.IsZero() && !s.items[i].CreatedAt.IsZero() {
				it.CreatedAt = s.items[i].CreatedAt
			}
			if it.DueAt == nil || it.DueAt.IsZero() {
				it.LastNotifiedDueUnix = 0
			} else if s.items[i].DueAt != nil && s.items[i].DueAt.Unix() == it.DueAt.Unix() {
				if it.LastNotifiedDueUnix == 0 {
					it.LastNotifiedDueUnix = s.items[i].LastNotifiedDueUnix
				}
			} else {
				it.LastNotifiedDueUnix = 0
			}
			s.items[i] = cloneItem(it)
			replaced = true
			break
		}
	}
	if !replaced {
		// Prepend new items so fresh todos appear at the top of their list.
		s.items = append([]Item{cloneItem(it)}, s.items...)
	}
	if err := s.saveLocked(); err != nil {
		return Item{}, err
	}
	return cloneItem(it), nil
}

// FilterIgnoredOrSeenDrafts filters incoming synced drafts against existing
// fingerprints, ignored history, thread watermarks, and ignored issue keys
// without mutating the store. Newer replies in an existing/ignored thread pass
// through normally.
func (s *Store) FilterIgnoredOrSeenDrafts(drafts []Item) (fresh []Item, skipped int) {
	if s == nil || len(drafts) == 0 {
		return nil, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return nil, len(drafts)
	}
	anchors := newSourceAnchorIndex((len(s.items) + len(s.ignored) + len(drafts)) * 3)
	maxThreadTS := make(map[string]string, len(s.items)+len(s.ignored))
	recordWatermark := func(keys []string, msgTS string) {
		if _, _, ok := parseSlackTSParts(msgTS); !ok {
			return
		}
		for _, k := range keys {
			if cur, exists := maxThreadTS[k]; !exists {
				maxThreadTS[k] = msgTS
			} else if cmp, ok := compareSlackTS(msgTS, cur); ok && cmp > 0 {
				maxThreadTS[k] = msgTS
			}
		}
	}
	for _, it := range s.items {
		normSrc := NormalizeSlackSource(it.Source)
		anchors.add(normSrc, it.Fingerprint)
		recordWatermark(slackThreadKeys(normSrc), firstNonEmpty(normSrc.MessageTS, normSrc.ThreadTS))
		for _, ms := range it.MergedSources {
			normMS := NormalizeSlackSource(ms)
			anchors.add(normMS, "")
			recordWatermark(slackThreadKeys(normMS), firstNonEmpty(normMS.MessageTS, normMS.ThreadTS))
		}
	}
	ignoredIssueAt := make(map[string]time.Time)
	for _, ig := range s.ignored {
		anchors.add(Source{
			Platform:    ig.Platform,
			ChannelID:   ig.ChannelID,
			ChannelName: ig.ChannelName,
			Permalink:   ig.Permalink,
			MessageTS:   ig.MessageTS,
			RawSnippet:  ig.RawSnippet,
		}, ig.Fingerprint)
		recordWatermark(ig.ThreadKeys, maxSlackTS(ig.MessageTS, ig.WatermarkTS))
		if ig.FoldedOnly {
			continue
		}
		for _, k := range ig.IssueKeys {
			if prev, exists := ignoredIssueAt[k]; !exists || ig.IgnoredAt.After(prev) {
				ignoredIssueAt[k] = ig.IgnoredAt
			}
		}
	}
	isCoveredByIgnoredIssueKeys := func(dKeys []string, dMsgTime time.Time) bool {
		if len(dKeys) == 0 || len(ignoredIssueAt) == 0 {
			return false
		}
		for _, k := range dKeys {
			igAt, ok := ignoredIssueAt[k]
			if !ok {
				return false
			}
			if !dMsgTime.IsZero() && dMsgTime.After(igAt) {
				return false
			}
		}
		return true
	}
	isCoveredByIgnoredSimilarity := func(d Item, dKeys []string, dMsgTime time.Time) bool {
		for _, ig := range s.ignored {
			if ig.FoldedOnly || (ig.Title == "" && ig.RawSnippet == "") {
				continue
			}
			if !dMsgTime.IsZero() && !ig.IgnoredAt.IsZero() && dMsgTime.After(ig.IgnoredAt) {
				continue
			}
			igItem := Item{
				Title: ig.Title,
				Source: Source{
					Platform:    ig.Platform,
					ChannelID:   ig.ChannelID,
					ChannelName: ig.ChannelName,
					Permalink:   ig.Permalink,
					RawSnippet:  ig.RawSnippet,
				},
			}
			if areSimilarTodoItems(d, igItem, dKeys, ig.IssueKeys) {
				return true
			}
		}
		return false
	}

	for _, d := range drafts {
		d.Title = strings.TrimSpace(d.Title)
		if d.Title == "" {
			continue
		}
		if d.Source.Platform == "" {
			d.Source.Platform = PlatformSlack
		}
		d.Source = NormalizeSlackSource(d.Source)
		d.Fingerprint = ComputeFingerprint(d.Source)
		if d.Fingerprint == "" {
			sum := sha1.Sum([]byte(string(d.Source.Platform) + "\x00" + strings.ToLower(d.Source.ChannelName) + "\x00" + strings.ToLower(d.Title)))
			d.Fingerprint = hex.EncodeToString(sum[:12])
		}
		if anchors.has(d.Source, d.Fingerprint) {
			skipped++
			continue
		}
		tKeys := slackThreadKeys(d.Source)
		dMsgTS := firstNonEmpty(d.Source.MessageTS, d.Source.ThreadTS)
		if len(tKeys) > 0 && dMsgTS != "" {
			var knownMax string
			for _, k := range tKeys {
				if ts := maxThreadTS[k]; ts != "" {
					if knownMax == "" {
						knownMax = ts
					} else if cmp, ok := compareSlackTS(ts, knownMax); ok && cmp > 0 {
						knownMax = ts
					}
				}
			}
			if knownMax != "" {
				if cmp, ok := compareSlackTS(dMsgTS, knownMax); ok && cmp <= 0 {
					skipped++
					continue
				}
			}
		}
		dKeys := ExtractIssueKeys(d)
		dMsgTime := slackMessageTime(d.Source)
		if isCoveredByIgnoredIssueKeys(dKeys, dMsgTime) || isCoveredByIgnoredSimilarity(d, dKeys, dMsgTime) {
			skipped++
			continue
		}
		anchors.add(d.Source, d.Fingerprint)
		recordWatermark(tKeys, dMsgTS)
		fresh = append(fresh, d)
	}
	return fresh, skipped
}

// IngestDrafts deduplicates and inserts chat-extracted todo candidates into the
// Inbox. Items whose message fingerprint, per-thread messageTs watermark,
// canonical external ticket key (e.g. Jira/Linear/GitHub), or near-duplicate
// title/snippet is already covered by active/done todos or ignored history are
// skipped or folded into the existing Inbox draft rather than creating
// duplicate todo items, whereas brand-new replies (`messageTs > maxSeenThreadTs`)
// inside an existing Slack thread either upgrade an untriaged Inbox draft in
// place or create a fresh Inbox draft so new @mentions in older threads are
// never lost.
func (s *Store) IngestDrafts(drafts []Item) (added int, skipped int, err error) {
	if s == nil || len(drafts) == 0 {
		return 0, 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return 0, 0, ErrCorruptStore
	}
	anchors := newSourceAnchorIndex((len(s.items) + len(s.ignored) + len(drafts)) * 3)
	maxThreadTS := make(map[string]string, len(s.items)+len(s.ignored))
	recordWatermark := func(keys []string, msgTS string) {
		if _, _, ok := parseSlackTSParts(msgTS); !ok {
			return
		}
		for _, k := range keys {
			if cur, exists := maxThreadTS[k]; !exists {
				maxThreadTS[k] = msgTS
			} else if cmp, ok := compareSlackTS(msgTS, cur); ok && cmp > 0 {
				maxThreadTS[k] = msgTS
			}
		}
	}

	inboxByThread := make(map[string]int)
	existingKeys := make([][]string, len(s.items))
	existingKeySets := make([]map[string]bool, len(s.items))
	for i, it := range s.items {
		normSrc := NormalizeSlackSource(it.Source)
		anchors.add(normSrc, it.Fingerprint)
		tKeys := slackThreadKeys(normSrc)
		recordWatermark(tKeys, firstNonEmpty(normSrc.MessageTS, normSrc.ThreadTS))
		for _, ms := range it.MergedSources {
			normMS := NormalizeSlackSource(ms)
			anchors.add(normMS, "")
			recordWatermark(slackThreadKeys(normMS), firstNonEmpty(normMS.MessageTS, normMS.ThreadTS))
		}
		if it.Status == StatusInbox {
			for _, k := range tKeys {
				if _, exists := inboxByThread[k]; !exists {
					inboxByThread[k] = i
				}
			}
		}
		iKeys := ExtractIssueKeys(it)
		existingKeys[i] = iKeys
		if len(iKeys) > 0 {
			set := make(map[string]bool, len(iKeys))
			for _, k := range iKeys {
				set[k] = true
			}
			existingKeySets[i] = set
		}
	}
	ignoredIssueAt := make(map[string]time.Time)
	for _, ig := range s.ignored {
		anchors.add(Source{
			Platform:    ig.Platform,
			ChannelID:   ig.ChannelID,
			ChannelName: ig.ChannelName,
			Permalink:   ig.Permalink,
			MessageTS:   ig.MessageTS,
			RawSnippet:  ig.RawSnippet,
		}, ig.Fingerprint)
		recordWatermark(ig.ThreadKeys, maxSlackTS(ig.MessageTS, ig.WatermarkTS))
		if ig.FoldedOnly {
			continue
		}
		for _, k := range ig.IssueKeys {
			if prev, exists := ignoredIssueAt[k]; !exists || ig.IgnoredAt.After(prev) {
				ignoredIssueAt[k] = ig.IgnoredAt
			}
		}
	}

	now := time.Now()
	var fresh []Item
	var freshKeys [][]string
	var freshKeySets []map[string]bool
	freshByThread := make(map[string]int)
	promotedExistingIDs := make(map[string]bool)
	dirty := false

	refreshItemKeys := func(it Item) ([]string, map[string]bool) {
		ks := ExtractIssueKeys(it)
		if len(ks) == 0 {
			return nil, nil
		}
		set := make(map[string]bool, len(ks))
		for _, k := range ks {
			set[k] = true
		}
		return ks, set
	}

	findDuplicateFresh := func(d Item, dKeys []string) int {
		// 1. Prefer exact external ticket/issue key match (e.g. same Jira key).
		if len(dKeys) > 0 {
			for i := range fresh {
				if allIssueKeysCovered(dKeys, freshKeySets[i]) {
					return i
				}
			}
		}
		// 2. Fallback to near-duplicate title/snippet similarity.
		for i := range fresh {
			if areSimilarTodoItems(d, fresh[i], dKeys, freshKeys[i]) {
				return i
			}
		}
		return -1
	}

	findDuplicateExisting := func(d Item, dKeys []string, dMsgTime time.Time) int {
		isCoveredDone := func(it Item) bool {
			if it.Status != StatusDone {
				return true
			}
			// Do not resurrect a Done bug from older/concurrent echoes in other
			// channels, while still allowing genuinely newer messages sent after
			// completion to reopen it.
			return dMsgTime.IsZero() || !dMsgTime.After(it.UpdatedAt)
		}

		// 1. Match open items (Inbox -> Todo/Doing) by issue key first.
		if len(dKeys) > 0 {
			for _, wantInbox := range []bool{true, false} {
				for i, it := range s.items {
					if it.Status == StatusDone {
						continue
					}
					if (it.Status == StatusInbox) != wantInbox {
						continue
					}
					if allIssueKeysCovered(dKeys, existingKeySets[i]) {
						return i
					}
				}
			}
			for i, it := range s.items {
				if it.Status != StatusDone || !isCoveredDone(it) {
					continue
				}
				if allIssueKeysCovered(dKeys, existingKeySets[i]) {
					return i
				}
			}
		}

		// 2. Match open items (Inbox -> Todo/Doing) by text similarity, then
		// concurrent Done items.
		for _, wantInbox := range []bool{true, false} {
			for i, it := range s.items {
				if it.Status == StatusDone {
					continue
				}
				if (it.Status == StatusInbox) != wantInbox {
					continue
				}
				if areSimilarTodoItems(d, it, dKeys, existingKeys[i]) {
					return i
				}
			}
		}
		for i, it := range s.items {
			if it.Status != StatusDone || !isCoveredDone(it) {
				continue
			}
			if areSimilarTodoItems(d, it, dKeys, existingKeys[i]) {
				return i
			}
		}
		return -1
	}

	isCoveredByIgnoredIssueKeys := func(dKeys []string, dMsgTime time.Time) bool {
		if len(dKeys) == 0 || len(ignoredIssueAt) == 0 {
			return false
		}
		for _, k := range dKeys {
			igAt, ok := ignoredIssueAt[k]
			if !ok {
				return false
			}
			if !dMsgTime.IsZero() && dMsgTime.After(igAt) {
				return false
			}
		}
		return true
	}

	isCoveredByIgnoredSimilarity := func(d Item, dKeys []string, dMsgTime time.Time) bool {
		for _, ig := range s.ignored {
			if ig.FoldedOnly || (ig.Title == "" && ig.RawSnippet == "") {
				continue
			}
			if !dMsgTime.IsZero() && !ig.IgnoredAt.IsZero() && dMsgTime.After(ig.IgnoredAt) {
				continue
			}
			igItem := Item{
				Title: ig.Title,
				Source: Source{
					Platform:    ig.Platform,
					ChannelID:   ig.ChannelID,
					ChannelName: ig.ChannelName,
					Permalink:   ig.Permalink,
					RawSnippet:  ig.RawSnippet,
				},
			}
			if areSimilarTodoItems(d, igItem, dKeys, ig.IssueKeys) {
				return true
			}
		}
		return false
	}

	for _, d := range drafts {
		d.Title = strings.TrimSpace(d.Title)
		if d.Title == "" {
			continue
		}
		if d.Source.Platform == "" {
			d.Source.Platform = PlatformSlack
		}
		d.Source = NormalizeSlackSource(d.Source)
		d.Fingerprint = ComputeFingerprint(d.Source)
		if d.Fingerprint == "" {
			// Ensure every ingested draft has a deterministic dedup fingerprint
			// even if the model omitted message_ts and raw_snippet.
			sum := sha1.Sum([]byte(string(d.Source.Platform) + "\x00" + strings.ToLower(d.Source.ChannelName) + "\x00" + strings.ToLower(d.Title)))
			d.Fingerprint = hex.EncodeToString(sum[:12])
		}
		if anchors.has(d.Source, d.Fingerprint) {
			skipped++
			continue
		}

		tKeys := slackThreadKeys(d.Source)
		dMsgTS := firstNonEmpty(d.Source.MessageTS, d.Source.ThreadTS)
		if len(tKeys) > 0 && dMsgTS != "" {
			var knownMax string
			for _, k := range tKeys {
				if ts := maxThreadTS[k]; ts != "" {
					if knownMax == "" {
						knownMax = ts
					} else if cmp, ok := compareSlackTS(ts, knownMax); ok && cmp > 0 {
						knownMax = ts
					}
				}
			}
			if knownMax != "" {
				if cmp, ok := compareSlackTS(dMsgTS, knownMax); ok && cmp <= 0 {
					skipped++
					continue
				}
			}
		}

		anchors.add(d.Source, d.Fingerprint)
		recordWatermark(tKeys, dMsgTS)
		d = sanitizeItem(d)
		dKeys := ExtractIssueKeys(d)
		dMsgTime := slackMessageTime(d.Source)

		// If an untriaged StatusInbox draft already exists for this exact Slack
		// thread (either in s.items or earlier in fresh), upgrade it in place
		// with the latest reply context rather than stacking duplicate drafts.
		freshIdx := -1
		for _, k := range tKeys {
			if idx, ok := freshByThread[k]; ok {
				freshIdx = idx
				break
			}
		}
		if freshIdx >= 0 {
			mergeNewerThreadDraft(&fresh[freshIdx], d, now)
			freshKeys[freshIdx], freshKeySets[freshIdx] = refreshItemKeys(fresh[freshIdx])
			continue
		}

		existingInboxIdx := -1
		for _, k := range tKeys {
			if idx, ok := inboxByThread[k]; ok {
				existingInboxIdx = idx
				break
			}
		}
		if existingInboxIdx >= 0 {
			alreadyCounted := promotedExistingIDs[s.items[existingInboxIdx].ID]
			mergeNewerThreadDraft(&s.items[existingInboxIdx], d, now)
			existingKeys[existingInboxIdx], existingKeySets[existingInboxIdx] = refreshItemKeys(s.items[existingInboxIdx])
			promotedExistingIDs[s.items[existingInboxIdx].ID] = true
			if !alreadyCounted {
				added++
			}
			continue
		}

		// Cross-channel / cross-thread deduplication by external ticket key
		// (e.g. Jira POS-60536) or near-duplicate message content:
		// 1) Fold into an earlier draft in the same sync batch.
		if dupFreshIdx := findDuplicateFresh(d, dKeys); dupFreshIdx >= 0 {
			mergeDuplicateDraft(&fresh[dupFreshIdx], d, now)
			freshKeys[dupFreshIdx], freshKeySets[dupFreshIdx] = refreshItemKeys(fresh[dupFreshIdx])
			s.rememberFoldedDraftLocked(d, now)
			dirty = true
			skipped++
			continue
		}

		// 2) Match an existing stored todo (Inbox -> enrich in place; Todo/Doing/Done -> skip).
		if dupExistingIdx := findDuplicateExisting(d, dKeys, dMsgTime); dupExistingIdx >= 0 {
			if s.items[dupExistingIdx].Status == StatusInbox {
				mergeDuplicateDraft(&s.items[dupExistingIdx], d, now)
				existingKeys[dupExistingIdx], existingKeySets[dupExistingIdx] = refreshItemKeys(s.items[dupExistingIdx])
			}
			s.rememberFoldedDraftLocked(d, now)
			dirty = true
			skipped++
			continue
		}

		// 3) Skip echoes of recently ignored/deleted tickets or similar topics from the same window.
		if isCoveredByIgnoredIssueKeys(dKeys, dMsgTime) || isCoveredByIgnoredSimilarity(d, dKeys, dMsgTime) {
			s.rememberFoldedDraftLocked(d, now)
			dirty = true
			skipped++
			continue
		}

		d.ID = nextTodoID(now)
		d.Status = StatusInbox
		if d.CreatedAt.IsZero() {
			d.CreatedAt = now
		}
		d.UpdatedAt = now
		newIdx := len(fresh)
		fresh = append(fresh, cloneItem(d))
		ks, kset := refreshItemKeys(d)
		freshKeys = append(freshKeys, ks)
		freshKeySets = append(freshKeySets, kset)
		for _, k := range tKeys {
			freshByThread[k] = newIdx
		}
		added++
	}
	if added == 0 && len(promotedExistingIDs) == 0 && !dirty {
		return 0, skipped, nil
	}
	if len(promotedExistingIDs) > 0 {
		var promoted, rest []Item
		for _, it := range s.items {
			if promotedExistingIDs[it.ID] {
				promoted = append(promoted, it)
			} else {
				rest = append(rest, it)
			}
		}
		s.items = append(append(fresh, promoted...), rest...)
	} else if len(fresh) > 0 {
		s.items = append(fresh, s.items...)
	}
	if err := s.saveLocked(); err != nil {
		return 0, skipped, err
	}
	return added, skipped, nil
}

func mergeDuplicateDraft(dst *Item, dup Item, now time.Time) {
	// If dup's title surfaces an explicit issue key that dst's title lacked,
	// promote dup's title so the ticket key is visible on the card.
	if len(ExtractIssueKeys(Item{Title: dst.Title})) == 0 && len(ExtractIssueKeys(Item{Title: dup.Title})) > 0 {
		dst.Title = dup.Title
	}
	// Upgrade priority & category and keep earliest due date.
	dst.Priority = mergeTodoPriorityRank([]Item{*dst, dup})
	if (dst.Category == "" || dst.Category == CategoryGeneral) && dup.Category != "" && dup.Category != CategoryGeneral {
		dst.Category = dup.Category
	}
	if dup.DueAt != nil && !dup.DueAt.IsZero() {
		if dst.DueAt == nil || dst.DueAt.IsZero() || dup.DueAt.Before(*dst.DueAt) {
			t := *dup.DueAt
			dst.DueAt = &t
		}
	}
	// Merge unique checklist steps.
	if len(dup.Checklist) > 0 {
		existingSteps := make(map[string]bool, len(dst.Checklist))
		for _, st := range dst.Checklist {
			existingSteps[strings.ToLower(strings.TrimSpace(st.Title))] = true
		}
		for _, st := range dup.Checklist {
			t := strings.TrimSpace(st.Title)
			if t == "" || existingSteps[strings.ToLower(t)] {
				continue
			}
			existingSteps[strings.ToLower(t)] = true
			id := strings.TrimSpace(st.ID)
			if id == "" {
				id = fmt.Sprintf("sub-%d-%d", now.UnixNano(), todoIDSeq.Add(1))
			}
			dst.Checklist = append(dst.Checklist, SubTask{ID: id, Title: t, Done: st.Done})
		}
	}
	// Backfill missing source metadata on dst.
	normDup := NormalizeSlackSource(dup.Source)
	if dst.Source.Permalink == "" && normDup.Permalink != "" {
		dst.Source.Permalink = normDup.Permalink
	}
	if dst.Source.ChannelID == "" && normDup.ChannelID != "" {
		dst.Source.ChannelID = normDup.ChannelID
	}
	if dst.Source.ChannelName == "" && normDup.ChannelName != "" {
		dst.Source.ChannelName = normDup.ChannelName
	}
	if dst.Source.RawSnippet == "" && normDup.RawSnippet != "" {
		dst.Source.RawSnippet = normDup.RawSnippet
	}
	if dst.Source.Connector == "" && normDup.Connector != "" {
		dst.Source.Connector = normDup.Connector
	}

	// Append novel context (notes, snippet, permalink) without duplicating text.
	var lines []string
	dupNotes := strings.TrimSpace(dup.Notes)
	if dupNotes != "" && !strings.Contains(dst.Notes, dupNotes) && !strings.Contains(dst.Source.RawSnippet, dupNotes) {
		lines = append(lines, dupNotes)
	}
	dupSnip := strings.TrimSpace(normDup.RawSnippet)
	if dupSnip != "" && !strings.Contains(dst.Notes, dupSnip) && !strings.Contains(dst.Source.RawSnippet, dupSnip) && !strings.Contains(dupNotes, dupSnip) {
		lines = append(lines, "> "+strings.ReplaceAll(dupSnip, "\n", " "))
	}
	dupLink := strings.TrimSpace(normDup.Permalink)
	if dupLink != "" && dupLink != strings.TrimSpace(dst.Source.Permalink) && !strings.Contains(dst.Notes, dupLink) {
		lines = append(lines, "Link: "+dupLink)
	}
	if len(lines) > 0 {
		var meta []string
		ch := strings.TrimSpace(normDup.ChannelName)
		sender := strings.TrimPrefix(strings.TrimSpace(normDup.SenderName), "@")
		if ch != "" {
			meta = append(meta, ch)
		}
		if sender != "" && !strings.EqualFold(ch, "@"+sender) {
			meta = append(meta, "@"+sender)
		}
		var block string
		if len(meta) > 0 {
			block = "[" + strings.Join(meta, " · ") + "]\n" + strings.Join(lines, "\n")
		} else {
			block = strings.Join(lines, "\n")
		}
		if strings.TrimSpace(dst.Notes) == "" {
			dst.Notes = block
		} else {
			dst.Notes = strings.TrimSpace(dst.Notes) + "\n\n" + block
		}
	}
	dst.UpdatedAt = now
}

func mergeNewerThreadDraft(dst *Item, newer Item, now time.Time) {
	if newer.Title != "" {
		dst.Title = newer.Title
	}
	if newer.Notes != "" {
		dst.Notes = newer.Notes
	}
	if len(newer.Checklist) > 0 {
		dst.Checklist = slices.Clone(newer.Checklist)
	}
	if newer.Category != "" {
		dst.Category = newer.Category
	}
	if newer.Priority != "" {
		dst.Priority = newer.Priority
	}
	if newer.DueAt != nil {
		t := *newer.DueAt
		dst.DueAt = &t
	}
	dst.Source = newer.Source
	dst.Fingerprint = newer.Fingerprint
	dst.UpdatedAt = now
}

// Approve promotes an Inbox draft into an active Todo (optionally pinned to Today).
func (s *Store) Approve(id string, pinToday bool) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	idx := s.indexLocked(id)
	if idx < 0 {
		return Item{}, fmt.Errorf("todos: unknown item %q", id)
	}
	s.items[idx].Status = StatusTodo
	if pinToday {
		s.items[idx].PinnedToday = true
	}
	s.items[idx].UpdatedAt = time.Now()
	if err := s.saveLocked(); err != nil {
		return Item{}, err
	}
	return cloneItem(s.items[idx]), nil
}

// ApproveAll promotes every pending Inbox draft into StatusTodo.
func (s *Store) ApproveAll() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return 0, ErrCorruptStore
	}
	now := time.Now()
	count := 0
	for i := range s.items {
		if s.items[i].Status == StatusInbox {
			s.items[i].Status = StatusTodo
			s.items[i].UpdatedAt = now
			count++
		}
	}
	if count == 0 {
		return 0, nil
	}
	if err := s.saveLocked(); err != nil {
		return 0, err
	}
	return count, nil
}

// BatchApprove promotes matching Inbox draft IDs into StatusTodo (optionally
// pinned to Today) in a single atomic write.
func (s *Store) BatchApprove(ids []string, pinToday bool) (int, error) {
	if s == nil || len(ids) == 0 {
		return 0, nil
	}
	idSet := toIDSet(ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return 0, ErrCorruptStore
	}
	now := time.Now()
	count := 0
	for i := range s.items {
		if !idSet[s.items[i].ID] {
			continue
		}
		changed := false
		if s.items[i].Status == StatusInbox {
			s.items[i].Status = StatusTodo
			changed = true
		}
		if pinToday && !s.items[i].PinnedToday {
			s.items[i].PinnedToday = true
			changed = true
		}
		if changed {
			s.items[i].UpdatedAt = now
			count++
		}
	}
	if count == 0 {
		return 0, nil
	}
	if err := s.saveLocked(); err != nil {
		return 0, err
	}
	return count, nil
}

// MergeItems consolidates two or more todo items (kept in caller-supplied ID
// order, with the first valid item acting as primary) into a single cohesive
// todo item. Original item titles and subtasks become deduplicated checklist
// steps, per-message context and permalinks are combined into Notes so AI
// Agents receive complete provenance, and merged-away Slack message fingerprints
// and thread watermarks are recorded in ignored history so future Slack syncs
// never resurrect merged items.
func (s *Store) MergeItems(ids []string) (Item, error) {
	if s == nil {
		return Item{}, errors.New("todos: store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}

	seenID := make(map[string]bool, len(ids))
	var targets []Item
	for _, rawID := range ids {
		id := strings.TrimSpace(rawID)
		if id == "" || seenID[id] {
			continue
		}
		idx := s.indexLocked(id)
		if idx < 0 {
			continue
		}
		seenID[id] = true
		targets = append(targets, cloneItem(s.items[idx]))
	}
	if len(targets) < 2 {
		return Item{}, errors.New("todos: at least two items are required to merge")
	}

	now := time.Now()
	merged := cloneItem(targets[0])
	merged.Source = NormalizeSlackSource(merged.Source)

	// Determine whether all merged items come from the same Slack channel/DM.
	commonChKey, commonChLabel, allSameSlackCh := SlackChannelDisplay(merged.Source)
	for _, it := range targets[1:] {
		k, _, ok := SlackChannelDisplay(it.Source)
		if !ok || k != commonChKey {
			allSameSlackCh = false
			break
		}
	}

	// 1. Synthesize concise merged title.
	if len(targets) == 2 {
		pair := merged.Title + " / " + targets[1].Title
		if len([]rune(pair)) <= 46 {
			merged.Title = pair
		} else if allSameSlackCh && commonChLabel != "" {
			base := stripLeadingChannelTag(merged.Title, commonChLabel)
			merged.Title = fmt.Sprintf("[%s] %s (+1)", commonChLabel, base)
		} else {
			merged.Title = fmt.Sprintf("%s (+1)", merged.Title)
		}
	} else if allSameSlackCh && commonChLabel != "" {
		base := stripLeadingChannelTag(merged.Title, commonChLabel)
		merged.Title = fmt.Sprintf("[%s] %s (+%d)", commonChLabel, base, len(targets)-1)
	} else {
		merged.Title = fmt.Sprintf("%s (+%d)", merged.Title, len(targets)-1)
	}

	// 2. Build deduplicated checklist combining each item's title + existing subtasks.
	var combinedSteps []SubTask
	stepIdxByKey := map[string]int{}
	addStep := func(title string, done bool) {
		t := strings.TrimSpace(title)
		if t == "" {
			return
		}
		k := strings.ToLower(t)
		if idx, exists := stepIdxByKey[k]; exists {
			if done {
				combinedSteps[idx].Done = true
			}
			return
		}
		stepIdxByKey[k] = len(combinedSteps)
		combinedSteps = append(combinedSteps, SubTask{
			ID:    fmt.Sprintf("sub-%d-%d", now.UnixNano(), todoIDSeq.Add(1)),
			Title: t,
			Done:  done,
		})
	}
	for _, it := range targets {
		baseTitle := it.Title
		if allSameSlackCh && commonChLabel != "" {
			baseTitle = stripLeadingChannelTag(baseTitle, commonChLabel)
		}
		if len(it.Checklist) == 0 {
			addStep(baseTitle, it.Status == StatusDone)
		} else {
			addStep(baseTitle, it.Status == StatusDone)
			for _, st := range it.Checklist {
				addStep(st.Title, st.Done || it.Status == StatusDone)
			}
		}
	}
	merged.Checklist = combinedSteps

	// 3. Combine Notes, quotes, senders, and permalinks without duplicating blocks.
	var noteBlocks []string
	seenLine := map[string]bool{}
	appendUniqueBlock := func(block string) {
		b := strings.TrimSpace(block)
		if b == "" {
			return
		}
		if seenLine[b] {
			return
		}
		for _, existing := range noteBlocks {
			if strings.Contains(existing, b) {
				return
			}
		}
		seenLine[b] = true
		noteBlocks = append(noteBlocks, b)
	}
	for _, it := range targets {
		normSrc := NormalizeSlackSource(it.Source)
		var lines []string
		var meta []string
		if sender := strings.TrimPrefix(strings.TrimSpace(normSrc.SenderName), "@"); sender != "" {
			meta = append(meta, "@"+sender)
		}
		if ch := strings.TrimSpace(normSrc.ChannelName); ch != "" {
			meta = append(meta, ch)
		}
		header := "• " + strings.TrimSpace(it.Title)
		if len(meta) > 0 {
			header += " (" + strings.Join(meta, " · ") + ")"
		}
		lines = append(lines, header)
		if n := strings.TrimSpace(it.Notes); n != "" {
			lines = append(lines, "  "+strings.ReplaceAll(n, "\n", "\n  "))
		}
		if snip := strings.TrimSpace(normSrc.RawSnippet); snip != "" && !strings.Contains(it.Notes, snip) {
			lines = append(lines, "  > "+strings.ReplaceAll(snip, "\n", " "))
		}
		if link := strings.TrimSpace(normSrc.Permalink); link != "" && !strings.Contains(it.Notes, link) {
			lines = append(lines, "  Link: "+link)
		}
		appendUniqueBlock(strings.Join(lines, "\n"))
	}
	merged.Notes = strings.Join(noteBlocks, "\n\n")

	// 4. Merge status, priority, due date, execution bindings, and Slack provenance.
	merged.Status = mergeTodoStatusRank(targets)
	merged.Priority = mergeTodoPriorityRank(targets)
	for _, it := range targets[1:] {
		normSrc := NormalizeSlackSource(it.Source)
		if it.PinnedToday {
			merged.PinnedToday = true
		}
		if it.DueAt != nil && !it.DueAt.IsZero() {
			if merged.DueAt == nil || merged.DueAt.IsZero() || it.DueAt.Before(*merged.DueAt) {
				t := *it.DueAt
				merged.DueAt = &t
				merged.LastNotifiedDueUnix = 0
			}
		}
		if merged.Category == "" || merged.Category == CategoryGeneral {
			if it.Category != "" && it.Category != CategoryGeneral {
				merged.Category = it.Category
			}
		}
		if merged.ProjectDir == "" && it.ProjectDir != "" {
			merged.ProjectDir = it.ProjectDir
		}
		if merged.Provider == "" && it.Provider != "" {
			merged.Provider = it.Provider
		}
		if merged.WorkflowID == "" && it.WorkflowID != "" {
			merged.WorkflowID = it.WorkflowID
		}
		if merged.SquadID == "" && it.SquadID != "" {
			merged.SquadID = it.SquadID
		}
		if merged.LinkedSessionID == "" && it.LinkedSessionID != "" {
			merged.LinkedSessionID = it.LinkedSessionID
		}
		if merged.LinkedWorkflowRunID == "" && it.LinkedWorkflowRunID != "" {
			merged.LinkedWorkflowRunID = it.LinkedWorkflowRunID
		}
		if merged.LinkedTaskID == "" && it.LinkedTaskID != "" {
			merged.LinkedTaskID = it.LinkedTaskID
		}
		if merged.DossierID == "" && it.DossierID != "" {
			merged.DossierID = it.DossierID
		}
		if (merged.Source.Platform == "" || merged.Source.Platform == PlatformManual) && normSrc.Platform != "" && normSrc.Platform != PlatformManual {
			merged.Source = normSrc
		} else {
			if merged.Source.Permalink == "" && normSrc.Permalink != "" {
				merged.Source.Permalink = normSrc.Permalink
			}
			if merged.Source.ChannelID == "" && normSrc.ChannelID != "" {
				merged.Source.ChannelID = normSrc.ChannelID
			}
			if merged.Source.ChannelName == "" && normSrc.ChannelName != "" {
				merged.Source.ChannelName = normSrc.ChannelName
			}
			if merged.Source.Connector == "" && normSrc.Connector != "" {
				merged.Source.Connector = normSrc.Connector
			}
			if merged.Source.RawSnippet == "" && normSrc.RawSnippet != "" {
				merged.Source.RawSnippet = normSrc.RawSnippet
			}
			if normSrc.MessageAt.After(merged.Source.MessageAt) {
				merged.Source.MessageAt = normSrc.MessageAt
			}
		}
	}

	merged = sanitizeItem(merged)
	if merged.Fingerprint == "" {
		merged.Fingerprint = ComputeFingerprint(merged.Source)
	}
	merged.UpdatedAt = now

	// 5. Carry secondary provenance onto merged.MergedSources and remember all
	// secondary items' fingerprints & thread watermarks so future Slack syncs
	// never re-import items that were folded into merged, nor resurrect them if
	// merged itself is later ignored or deleted.
	secondarySet := make(map[string]bool, len(targets)-1)
	for _, sec := range targets[1:] {
		secondarySet[sec.ID] = true
		merged.MergedSources = appendUniqueMergedSource(merged.MergedSources, merged.Source, sec.Source)
		for _, ms := range sec.MergedSources {
			merged.MergedSources = appendUniqueMergedSource(merged.MergedSources, merged.Source, ms)
		}
		s.rememberFoldedDraftLocked(sec, now)
	}
	kept := make([]Item, 0, len(s.items)-len(secondarySet))
	kept = append(kept, cloneItem(merged))
	for _, it := range s.items {
		if it.ID == merged.ID || secondarySet[it.ID] {
			continue
		}
		kept = append(kept, it)
	}
	s.items = kept

	if err := s.saveLocked(); err != nil {
		return Item{}, err
	}
	return cloneItem(merged), nil
}

func stripLeadingChannelTag(title, chLabel string) string {
	t := strings.TrimSpace(title)
	prefix := "[" + chLabel + "]"
	if len(t) > len(prefix) && strings.EqualFold(t[:len(prefix)], prefix) {
		return strings.TrimSpace(t[len(prefix):])
	}
	return t
}

func mergeTodoStatusRank(items []Item) Status {
	best := StatusDone
	rankOf := func(st Status) int {
		switch st {
		case StatusDoing:
			return 4
		case StatusTodo:
			return 3
		case StatusInbox:
			return 2
		default:
			return 1
		}
	}
	for _, it := range items {
		if rankOf(it.Status) > rankOf(best) {
			best = it.Status
		}
	}
	return best
}

func mergeTodoPriorityRank(items []Item) Priority {
	best := PriorityLow
	rankOf := func(p Priority) int {
		switch p {
		case PriorityHigh:
			return 3
		case PriorityMedium:
			return 2
		default:
			return 1
		}
	}
	for _, it := range items {
		if rankOf(it.Priority) > rankOf(best) {
			best = it.Priority
		}
	}
	return best
}

// Ignore moves an item into the Ignored list and remembers its fingerprints so
// future chat pulls will not recreate it.
func (s *Store) Ignore(id string) error {
	return s.ignoreAndRemember(id, nil)
}

// IgnoreWithExtraSources moves an item into the Ignored list along with any
// additional clustered sources (e.g. from a TaskDossier) so none of the merged
// signals recreate it.
func (s *Store) IgnoreWithExtraSources(id string, extra []Source) error {
	return s.ignoreAndRemember(id, extra)
}

func (s *Store) ignoreAndRemember(id string, extra []Source) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return ErrCorruptStore
	}
	now := time.Now()
	if idx := s.indexLocked(id); idx >= 0 {
		rem := s.items[idx]
		for _, ex := range extra {
			rem.MergedSources = appendUniqueMergedSource(rem.MergedSources, rem.Source, ex)
		}
		s.items = slices.Delete(s.items, idx, idx+1)
		rem.Status = StatusIgnored
		rem.PinnedToday = false
		rem.UpdatedAt = now
		s.upsertIgnoredItemLocked(rem)
		s.rememberIgnoredItemLocked(rem, now)
		return s.saveLocked()
	}
	if igIdx := s.ignoredIndexLocked(id); igIdx >= 0 {
		rem := s.ignoredItems[igIdx]
		for _, ex := range extra {
			rem.MergedSources = appendUniqueMergedSource(rem.MergedSources, rem.Source, ex)
		}
		rem.Status = StatusIgnored
		rem.UpdatedAt = now
		s.ignoredItems[igIdx] = cloneItem(rem)
		s.rememberIgnoredItemLocked(rem, now)
		return s.saveLocked()
	}
	return nil
}

// Restore moves an ignored item back into the active Todo list and clears its
// ignore-suppression entry so future conversation updates can attach normally.
func (s *Store) Restore(id string) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	now := time.Now()
	if igIdx := s.ignoredIndexLocked(id); igIdx >= 0 {
		it := s.ignoredItems[igIdx]
		s.ignoredItems = slices.Delete(s.ignoredItems, igIdx, igIdx+1)
		it.Status = StatusTodo
		it.UpdatedAt = now
		s.forgetIgnoredItemLocked(it)
		s.items = append([]Item{cloneItem(it)}, s.items...)
		if err := s.saveLocked(); err != nil {
			return Item{}, err
		}
		return cloneItem(it), nil
	}
	if idx := s.indexLocked(id); idx >= 0 {
		if s.items[idx].Status == StatusIgnored {
			s.items[idx].Status = StatusTodo
			s.items[idx].UpdatedAt = now
			s.forgetIgnoredItemLocked(s.items[idx])
			if err := s.saveLocked(); err != nil {
				return Item{}, err
			}
		}
		return cloneItem(s.items[idx]), nil
	}
	return Item{}, fmt.Errorf("todos: unknown item %q", id)
}

// ClearIgnored permanently removes all cards from the Ignored list while
// keeping their fingerprints in ignored history so Slack syncs never re-import them.
func (s *Store) ClearIgnored() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return 0, ErrCorruptStore
	}
	removed := len(s.ignoredItems)
	if removed == 0 {
		return 0, nil
	}
	now := time.Now()
	for _, it := range s.ignoredItems {
		s.rememberIgnoredItemLocked(it, now)
	}
	s.ignoredItems = nil
	if err := s.saveLocked(); err != nil {
		return 0, err
	}
	return removed, nil
}

// Delete removes a todo item (from active or ignored items) and remembers chat
// fingerprints so overlapping sync windows do not resurrect deleted chat todos.
func (s *Store) Delete(id string) error {
	return s.removeAndRemember(id, nil, true)
}

// DeleteWithExtraSources removes a todo item and remembers both its primary and
// extra clustered sources so overlapping sync windows do not resurrect it.
func (s *Store) DeleteWithExtraSources(id string, extra []Source) error {
	return s.removeAndRemember(id, extra, true)
}

func (s *Store) removeAndRemember(id string, extra []Source, rememberFP bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return ErrCorruptStore
	}
	if idx := s.indexLocked(id); idx >= 0 {
		rem := s.items[idx]
		for _, ex := range extra {
			rem.MergedSources = appendUniqueMergedSource(rem.MergedSources, rem.Source, ex)
		}
		s.items = slices.Delete(s.items, idx, idx+1)
		if rememberFP {
			s.rememberIgnoredItemLocked(rem, time.Now())
		}
		return s.saveLocked()
	}
	if igIdx := s.ignoredIndexLocked(id); igIdx >= 0 {
		rem := s.ignoredItems[igIdx]
		for _, ex := range extra {
			rem.MergedSources = appendUniqueMergedSource(rem.MergedSources, rem.Source, ex)
		}
		s.ignoredItems = slices.Delete(s.ignoredItems, igIdx, igIdx+1)
		if rememberFP {
			s.rememberIgnoredItemLocked(rem, time.Now())
		}
		return s.saveLocked()
	}
	return nil
}

// AppendMergedSource records an absorbed secondary signal source on todoID so
// subsequent Slack syncs deduplicate against it and future Ignore/Delete calls
// remember every clustered message of the Case.
func (s *Store) AppendMergedSource(todoID string, src Source) (Item, error) {
	if s == nil {
		return Item{}, errors.New("todos: store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	idx := s.indexLocked(todoID)
	if idx >= 0 {
		before := len(s.items[idx].MergedSources)
		s.items[idx].MergedSources = appendUniqueMergedSource(s.items[idx].MergedSources, s.items[idx].Source, src)
		if len(s.items[idx].MergedSources) != before {
			if err := s.saveLocked(); err != nil {
				return Item{}, err
			}
		}
		return cloneItem(s.items[idx]), nil
	}
	if igIdx := s.ignoredIndexLocked(todoID); igIdx >= 0 {
		before := len(s.ignoredItems[igIdx].MergedSources)
		s.ignoredItems[igIdx].MergedSources = appendUniqueMergedSource(s.ignoredItems[igIdx].MergedSources, s.ignoredItems[igIdx].Source, src)
		if len(s.ignoredItems[igIdx].MergedSources) != before {
			if err := s.saveLocked(); err != nil {
				return Item{}, err
			}
		}
		return cloneItem(s.ignoredItems[igIdx]), nil
	}
	return Item{}, fmt.Errorf("todos: unknown item %q", todoID)
}

// RemoveMergedSource removes a previously clustered secondary source from
// todoID (used when the user splits or moves a source into another Case).
func (s *Store) RemoveMergedSource(todoID string, target Source) (Item, error) {
	if s == nil {
		return Item{}, errors.New("todos: store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	idx := s.indexLocked(todoID)
	if idx < 0 {
		return Item{}, fmt.Errorf("todos: unknown item %q", todoID)
	}
	before := len(s.items[idx].MergedSources)
	s.items[idx].MergedSources = slices.DeleteFunc(s.items[idx].MergedSources, func(ms Source) bool {
		return isSameTodoSource(ms, target)
	})
	if len(s.items[idx].MergedSources) != before {
		if err := s.saveLocked(); err != nil {
			return Item{}, err
		}
	}
	return cloneItem(s.items[idx]), nil
}

// IgnoredSyncHints formats recently ignored/dismissed items into concise prompt
// hints (prefixed with "[IGNORED] ") so Slack MCP sync does not re-extract
// conversations or threads the user already dismissed.
func (s *Store) IgnoredSyncHints(since time.Time, limit int) []string {
	if s == nil || limit <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := make(map[string]bool)
	var out []string
	for i := len(s.ignored) - 1; i >= 0 && len(out) < limit; i-- {
		ig := s.ignored[i]
		if ig.FoldedOnly {
			continue
		}
		if !since.IsZero() && !ig.IgnoredAt.IsZero() && ig.IgnoredAt.Before(since) {
			continue
		}
		label := strings.TrimSpace(ig.Title)
		if label == "" {
			label = strings.TrimSpace(ig.RawSnippet)
			if r := []rune(label); len(r) > 48 {
				label = string(r[:48]) + "…"
			}
		}
		var keyLabels []string
		lowLabel := strings.ToLower(label)
		for _, k := range ig.IssueKeys {
			clean := strings.TrimPrefix(strings.TrimPrefix(k, "issue:"), "gh:")
			if clean != "" && !strings.Contains(lowLabel, strings.ToLower(clean)) {
				keyLabels = append(keyLabels, clean)
			}
		}
		if label == "" && len(keyLabels) > 0 {
			label = strings.Join(keyLabels, ", ")
			keyLabels = nil
		}
		if label == "" {
			continue
		}
		head := label
		if len(keyLabels) > 0 {
			head += " [" + strings.Join(keyLabels, ", ") + "]"
		}
		wm := maxSlackTS(ig.MessageTS, ig.WatermarkTS)
		ch := firstNonEmpty(strings.TrimSpace(ig.ChannelName), strings.TrimSpace(ig.ChannelID))
		var hint string
		switch {
		case ch != "" && wm != "":
			hint = "[IGNORED] " + head + " (" + ch + ", ignoredUpToTs=" + wm + ")"
		case wm != "":
			hint = "[IGNORED] " + head + " (ignoredUpToTs=" + wm + ")"
		case ch != "":
			hint = "[IGNORED] " + head + " (" + ch + ")"
		default:
			hint = "[IGNORED] " + head
		}
		dedupKey := strings.ToLower(head + "\x00" + ch)
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true
		out = append(out, hint)
	}
	return out
}

// ClearCompleted removes all StatusDone items while remembering their source
// fingerprints so completed chat items are never re-imported.
func (s *Store) ClearCompleted() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return 0, ErrCorruptStore
	}
	now := time.Now()
	removed := 0
	kept := s.items[:0]
	for _, it := range s.items {
		if it.Status == StatusDone {
			removed++
			s.rememberIgnoredItemLocked(it, now)
			continue
		}
		kept = append(kept, it)
	}
	s.items = kept
	if removed == 0 {
		return 0, nil
	}
	if err := s.saveLocked(); err != nil {
		return 0, err
	}
	return removed, nil
}

// SetStatus updates a todo item's status (seamlessly moving between active and
// ignored lists when transitioning to or from StatusIgnored).
func (s *Store) SetStatus(id string, st Status) (Item, error) {
	st = NormalizeStatus(st)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	now := time.Now()
	if idx := s.indexLocked(id); idx >= 0 {
		if st == StatusIgnored {
			rem := s.items[idx]
			s.items = slices.Delete(s.items, idx, idx+1)
			rem.Status = StatusIgnored
			rem.PinnedToday = false
			rem.UpdatedAt = now
			s.upsertIgnoredItemLocked(rem)
			s.rememberIgnoredItemLocked(rem, now)
			if err := s.saveLocked(); err != nil {
				return Item{}, err
			}
			return cloneItem(rem), nil
		}
		s.items[idx].Status = st
		s.items[idx].UpdatedAt = now
		if err := s.saveLocked(); err != nil {
			return Item{}, err
		}
		return cloneItem(s.items[idx]), nil
	}
	if igIdx := s.ignoredIndexLocked(id); igIdx >= 0 {
		if st == StatusIgnored {
			return cloneItem(s.ignoredItems[igIdx]), nil
		}
		it := s.ignoredItems[igIdx]
		s.ignoredItems = slices.Delete(s.ignoredItems, igIdx, igIdx+1)
		it.Status = st
		it.UpdatedAt = now
		s.forgetIgnoredItemLocked(it)
		s.items = append([]Item{cloneItem(it)}, s.items...)
		if err := s.saveLocked(); err != nil {
			return Item{}, err
		}
		return cloneItem(it), nil
	}
	return Item{}, fmt.Errorf("todos: unknown item %q", id)
}

// TogglePinnedToday flips PinnedToday on an item (promoting Inbox items to Todo).
func (s *Store) TogglePinnedToday(id string) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	idx := s.indexLocked(id)
	if idx < 0 {
		return Item{}, fmt.Errorf("todos: unknown item %q", id)
	}
	s.items[idx].PinnedToday = !s.items[idx].PinnedToday
	if s.items[idx].Status == StatusInbox && s.items[idx].PinnedToday {
		s.items[idx].Status = StatusTodo
	}
	s.items[idx].UpdatedAt = time.Now()
	if err := s.saveLocked(); err != nil {
		return Item{}, err
	}
	return cloneItem(s.items[idx]), nil
}

func (s *Store) findMutItemLocked(id string) *Item {
	if idx := s.indexLocked(id); idx >= 0 {
		return &s.items[idx]
	}
	if igIdx := s.ignoredIndexLocked(id); igIdx >= 0 {
		return &s.ignoredItems[igIdx]
	}
	return nil
}

// ToggleSubTask flips Done on one checklist step of todoID.
func (s *Store) ToggleSubTask(todoID, subID string) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	target := s.findMutItemLocked(todoID)
	if target == nil {
		return Item{}, fmt.Errorf("todos: unknown item %q", todoID)
	}
	for j := range target.Checklist {
		if target.Checklist[j].ID == subID {
			target.Checklist[j].Done = !target.Checklist[j].Done
			target.UpdatedAt = time.Now()
			if err := s.saveLocked(); err != nil {
				return Item{}, err
			}
			return cloneItem(*target), nil
		}
	}
	return cloneItem(*target), nil
}

// AddSubTask appends a new checklist item to todoID.
func (s *Store) AddSubTask(todoID, title string) (Item, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return Item{}, errors.New("todos: subtask title is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	target := s.findMutItemLocked(todoID)
	if target == nil {
		return Item{}, fmt.Errorf("todos: unknown item %q", todoID)
	}
	now := time.Now()
	target.Checklist = append(target.Checklist, SubTask{
		ID:    fmt.Sprintf("sub-%d-%d", now.UnixNano(), todoIDSeq.Add(1)),
		Title: title,
	})
	target.UpdatedAt = now
	if err := s.saveLocked(); err != nil {
		return Item{}, err
	}
	return cloneItem(*target), nil
}

// DeleteSubTask removes a checklist item from todoID.
func (s *Store) DeleteSubTask(todoID, subID string) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	target := s.findMutItemLocked(todoID)
	if target == nil {
		return Item{}, fmt.Errorf("todos: unknown item %q", todoID)
	}
	target.Checklist = slices.DeleteFunc(target.Checklist, func(st SubTask) bool {
		return st.ID == subID
	})
	target.UpdatedAt = time.Now()
	if err := s.saveLocked(); err != nil {
		return Item{}, err
	}
	return cloneItem(*target), nil
}

// LinkSession associates an AI Agent session with todoID and advances Inbox/Todo
// items to StatusDoing when sessionID is non-empty.
func (s *Store) LinkSession(todoID, sessionID string) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	idx := s.indexLocked(todoID)
	if idx < 0 {
		return Item{}, fmt.Errorf("todos: unknown item %q", todoID)
	}
	sid := strings.TrimSpace(sessionID)
	s.items[idx].LinkedSessionID = sid
	if sid != "" && (s.items[idx].Status == StatusInbox || s.items[idx].Status == StatusTodo) {
		s.items[idx].Status = StatusDoing
	}
	s.items[idx].UpdatedAt = time.Now()
	if err := s.saveLocked(); err != nil {
		return Item{}, err
	}
	return cloneItem(s.items[idx]), nil
}

// UnlinkSession detaches any linked AI Agent session from todoID without
// forcing a status change.
func (s *Store) UnlinkSession(todoID string) (Item, error) {
	return s.LinkSession(todoID, "")
}

// LinkTask associates a Kanban engineering task with todoID (promoting Inbox
// items to StatusTodo).
func (s *Store) LinkTask(todoID, taskID string) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	idx := s.indexLocked(todoID)
	if idx < 0 {
		return Item{}, fmt.Errorf("todos: unknown item %q", todoID)
	}
	s.items[idx].LinkedTaskID = strings.TrimSpace(taskID)
	if s.items[idx].Status == StatusInbox {
		s.items[idx].Status = StatusTodo
	}
	s.items[idx].UpdatedAt = time.Now()
	if err := s.saveLocked(); err != nil {
		return Item{}, err
	}
	return cloneItem(s.items[idx]), nil
}

// LinkWorkflowRun associates a multi-stage Workflow run with todoID and advances
// Inbox/Todo items to StatusDoing when runID is non-empty.
func (s *Store) LinkWorkflowRun(todoID, runID string) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	idx := s.indexLocked(todoID)
	if idx < 0 {
		return Item{}, fmt.Errorf("todos: unknown item %q", todoID)
	}
	rid := strings.TrimSpace(runID)
	s.items[idx].LinkedWorkflowRunID = rid
	if rid != "" && (s.items[idx].Status == StatusInbox || s.items[idx].Status == StatusTodo) {
		s.items[idx].Status = StatusDoing
	}
	s.items[idx].UpdatedAt = time.Now()
	if err := s.saveLocked(); err != nil {
		return Item{}, err
	}
	return cloneItem(s.items[idx]), nil
}

// UnlinkWorkflowRun detaches any linked Workflow run from todoID without
// forcing a status change.
func (s *Store) UnlinkWorkflowRun(todoID string) (Item, error) {
	return s.LinkWorkflowRun(todoID, "")
}

// LinkDossier associates a persistent TaskDossier with todoID.
func (s *Store) LinkDossier(todoID, dossierID string) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	idx := s.indexLocked(todoID)
	if idx < 0 {
		return Item{}, fmt.Errorf("todos: unknown item %q", todoID)
	}
	s.items[idx].DossierID = strings.TrimSpace(dossierID)
	s.items[idx].UpdatedAt = time.Now()
	if err := s.saveLocked(); err != nil {
		return Item{}, err
	}
	return cloneItem(s.items[idx]), nil
}

// SetPrepState updates the Option A automatic read-only pre-analysis status on todoID.
func (s *Store) SetPrepState(todoID string, status PrepStatus, summary, errText string) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	idx := s.indexLocked(todoID)
	if idx < 0 {
		return Item{}, fmt.Errorf("todos: unknown item %q", todoID)
	}
	s.items[idx].PrepStatus = status
	if summary != "" || status == PrepReady {
		s.items[idx].PrepSummary = strings.TrimSpace(summary)
	}
	s.items[idx].PrepError = strings.TrimSpace(errText)
	s.items[idx].UpdatedAt = time.Now()
	if err := s.saveLocked(); err != nil {
		return Item{}, err
	}
	return cloneItem(s.items[idx]), nil
}

// RecordSplitExclusion records a persistent bidirectional exclusion between
// caseA and caseB so automatic clustering/consolidation will not re-merge a
// pair the user manually split apart.
func (s *Store) RecordSplitExclusion(caseA, caseB string) error {
	if s == nil || caseA == "" || caseB == "" || caseA == caseB {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return ErrCorruptStore
	}
	idxA := s.indexLocked(caseA)
	idxB := s.indexLocked(caseB)
	if idxA >= 0 && !slices.Contains(s.items[idxA].SplitFromCaseIDs, caseB) {
		s.items[idxA].SplitFromCaseIDs = append(s.items[idxA].SplitFromCaseIDs, caseB)
	}
	if idxB >= 0 && !slices.Contains(s.items[idxB].SplitFromCaseIDs, caseA) {
		s.items[idxB].SplitFromCaseIDs = append(s.items[idxB].SplitFromCaseIDs, caseA)
	}
	return s.saveLocked()
}

// ClearSplitExclusion removes any persisted split exclusion between caseA and
// caseB (called when the user explicitly merges them back together).
func (s *Store) ClearSplitExclusion(caseA, caseB string) error {
	if s == nil || caseA == "" || caseB == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return ErrCorruptStore
	}
	if idxA := s.indexLocked(caseA); idxA >= 0 {
		s.items[idxA].SplitFromCaseIDs = slices.DeleteFunc(s.items[idxA].SplitFromCaseIDs, func(id string) bool { return id == caseB })
	}
	if idxB := s.indexLocked(caseB); idxB >= 0 {
		s.items[idxB].SplitFromCaseIDs = slices.DeleteFunc(s.items[idxB].SplitFromCaseIDs, func(id string) bool { return id == caseA })
	}
	return s.saveLocked()
}

// RecordIncomingSignal increments UnreadSignals when a new external signal is
// automatically clustered into an existing Case.
func (s *Store) RecordIncomingSignal(todoID string, at time.Time) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	idx := s.indexLocked(todoID)
	if idx < 0 {
		return Item{}, fmt.Errorf("todos: unknown item %q", todoID)
	}
	if at.IsZero() {
		at = time.Now()
	}
	s.items[idx].UnreadSignals++
	s.items[idx].LastSignalAt = at
	s.items[idx].UpdatedAt = time.Now()
	updated := cloneItem(s.items[idx])
	if idx > 0 {
		copy(s.items[1:idx+1], s.items[0:idx])
		s.items[0] = cloneItem(updated)
	}
	if err := s.saveLocked(); err != nil {
		return Item{}, err
	}
	return updated, nil
}

// ClearUnreadSignals marks newly merged signals on todoID as reviewed by the user.
func (s *Store) ClearUnreadSignals(todoID string) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return Item{}, ErrCorruptStore
	}
	idx := s.indexLocked(todoID)
	if idx < 0 {
		return Item{}, fmt.Errorf("todos: unknown item %q", todoID)
	}
	if s.items[idx].UnreadSignals == 0 {
		return cloneItem(s.items[idx]), nil
	}
	s.items[idx].UnreadSignals = 0
	if err := s.saveLocked(); err != nil {
		return Item{}, err
	}
	return cloneItem(s.items[idx]), nil
}

// BatchSetStatus updates Status on all matching item IDs in one atomic write.
func (s *Store) BatchSetStatus(ids []string, st Status) (int, error) {
	if s == nil || len(ids) == 0 {
		return 0, nil
	}
	st = NormalizeStatus(st)
	idSet := toIDSet(ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return 0, ErrCorruptStore
	}
	now := time.Now()
	changed := 0
	if st == StatusIgnored {
		kept := s.items[:0]
		for _, it := range s.items {
			if idSet[it.ID] {
				it.Status = StatusIgnored
				it.PinnedToday = false
				it.UpdatedAt = now
				s.upsertIgnoredItemLocked(it)
				s.rememberIgnoredItemLocked(it, now)
				changed++
				continue
			}
			kept = append(kept, it)
		}
		s.items = kept
	} else {
		for i := range s.items {
			if !idSet[s.items[i].ID] {
				continue
			}
			if s.items[i].Status != st {
				s.items[i].Status = st
				s.items[i].UpdatedAt = now
				changed++
			}
		}
		var restored []Item
		keptIg := s.ignoredItems[:0]
		for _, it := range s.ignoredItems {
			if idSet[it.ID] {
				it.Status = st
				it.UpdatedAt = now
				s.forgetIgnoredItemLocked(it)
				restored = append(restored, cloneItem(it))
				changed++
				continue
			}
			keptIg = append(keptIg, it)
		}
		s.ignoredItems = keptIg
		if len(restored) > 0 {
			s.items = append(restored, s.items...)
		}
	}
	if changed == 0 {
		return 0, nil
	}
	if err := s.saveLocked(); err != nil {
		return 0, err
	}
	return changed, nil
}

// BatchSetPinnedToday pins or unpins matching item IDs to Today in one write.
func (s *Store) BatchSetPinnedToday(ids []string, pinned bool) (int, error) {
	if s == nil || len(ids) == 0 {
		return 0, nil
	}
	idSet := toIDSet(ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return 0, ErrCorruptStore
	}
	now := time.Now()
	changed := 0
	for i := range s.items {
		if !idSet[s.items[i].ID] {
			continue
		}
		if s.items[i].PinnedToday != pinned || (pinned && s.items[i].Status == StatusInbox) {
			s.items[i].PinnedToday = pinned
			if pinned && s.items[i].Status == StatusInbox {
				s.items[i].Status = StatusTodo
			}
			s.items[i].UpdatedAt = now
			changed++
		}
	}
	if pinned {
		var restored []Item
		keptIg := s.ignoredItems[:0]
		for _, it := range s.ignoredItems {
			if idSet[it.ID] {
				it.Status = StatusTodo
				it.PinnedToday = true
				it.UpdatedAt = now
				s.forgetIgnoredItemLocked(it)
				restored = append(restored, cloneItem(it))
				changed++
				continue
			}
			keptIg = append(keptIg, it)
		}
		s.ignoredItems = keptIg
		if len(restored) > 0 {
			s.items = append(restored, s.items...)
		}
	}
	if changed == 0 {
		return 0, nil
	}
	if err := s.saveLocked(); err != nil {
		return 0, err
	}
	return changed, nil
}

// BatchSetPriority sets Priority on all matching item IDs in one atomic write.
func (s *Store) BatchSetPriority(ids []string, prio Priority) (int, error) {
	if s == nil || len(ids) == 0 {
		return 0, nil
	}
	prio = NormalizePriority(prio)
	idSet := toIDSet(ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return 0, ErrCorruptStore
	}
	now := time.Now()
	changed := 0
	for i := range s.items {
		if !idSet[s.items[i].ID] {
			continue
		}
		if s.items[i].Priority != prio {
			s.items[i].Priority = prio
			s.items[i].UpdatedAt = now
			changed++
		}
	}
	for i := range s.ignoredItems {
		if !idSet[s.ignoredItems[i].ID] {
			continue
		}
		if s.ignoredItems[i].Priority != prio {
			s.ignoredItems[i].Priority = prio
			s.ignoredItems[i].UpdatedAt = now
			changed++
		}
	}
	if changed == 0 {
		return 0, nil
	}
	if err := s.saveLocked(); err != nil {
		return 0, err
	}
	return changed, nil
}

// BatchDelete removes all matching item IDs (across active and ignored lists)
// while remembering their chat fingerprints so deleted items are not resurrected
// on future Slack syncs.
func (s *Store) BatchDelete(ids []string) (int, error) {
	if s == nil || len(ids) == 0 {
		return 0, nil
	}
	idSet := toIDSet(ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return 0, ErrCorruptStore
	}
	now := time.Now()
	removed := 0
	kept := s.items[:0]
	for _, it := range s.items {
		if idSet[it.ID] {
			removed++
			s.rememberIgnoredItemLocked(it, now)
			continue
		}
		kept = append(kept, it)
	}
	s.items = kept
	keptIg := s.ignoredItems[:0]
	for _, it := range s.ignoredItems {
		if idSet[it.ID] {
			removed++
			s.rememberIgnoredItemLocked(it, now)
			continue
		}
		keptIg = append(keptIg, it)
	}
	s.ignoredItems = keptIg
	if removed == 0 {
		return 0, nil
	}
	if err := s.saveLocked(); err != nil {
		return 0, err
	}
	return removed, nil
}

// ClaimDueReminders atomically claims active todos whose due time is within
// lead of now (or already overdue) and have not yet fired a notification for
// their current DueAt timestamp.
func (s *Store) ClaimDueReminders(now time.Time, lead time.Duration) []Item {
	if s == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	if lead < 0 {
		lead = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil || s.slackSync.DisableDueReminders {
		return nil
	}
	var claimed []Item
	for i := range s.items {
		it := &s.items[i]
		if it.IsInbox() || it.IsDone() || it.DueAt == nil || it.DueAt.IsZero() {
			continue
		}
		dueUnix := it.DueAt.Unix()
		if it.LastNotifiedDueUnix == dueUnix {
			continue
		}
		if now.Before(it.DueAt.Add(-lead)) {
			continue
		}
		it.LastNotifiedDueUnix = dueUnix
		claimed = append(claimed, cloneItem(*it))
	}
	if len(claimed) > 0 {
		_ = s.saveLocked()
	}
	return claimed
}

// BuildReplyDraftFallback synthesizes a concise, ready-to-send chat reply draft
// from the todo item, its checklist progress, and any linked Agent summary when
// no local AI CLI is available.
func BuildReplyDraftFallback(it Item, agentSummary string) string {
	var b strings.Builder
	if sender := strings.TrimPrefix(strings.TrimSpace(it.Source.SenderName), "@"); sender != "" {
		b.WriteString("@")
		b.WriteString(sender)
		b.WriteString(" ")
	}
	title := strings.TrimSpace(it.Title)
	switch it.Status {
	case StatusDone:
		fmt.Fprintf(&b, "「%s」已处理完成。", title)
	case StatusDoing:
		fmt.Fprintf(&b, "「%s」正在跟进处理中。", title)
	default:
		fmt.Fprintf(&b, "收到，关于「%s」我这边已记录跟进。", title)
	}
	if done, total := it.ChecklistProgress(); total > 0 {
		fmt.Fprintf(&b, "（当前进度：%d/%d）", done, total)
	}
	if sum := strings.TrimSpace(agentSummary); sum != "" {
		first := strings.TrimSpace(strings.Split(sum, "\n")[0])
		if r := []rune(first); len(r) > 180 {
			first = string(r[:180]) + "…"
		}
		if first != "" {
			b.WriteString("\n处理进展：")
			b.WriteString(first)
		}
	} else if notes := strings.TrimSpace(it.Notes); notes != "" {
		first := strings.TrimSpace(strings.Split(notes, "\n")[0])
		if r := []rune(first); len(r) > 140 {
			first = string(r[:140]) + "…"
		}
		if first != "" {
			b.WriteString("\n补充说明：")
			b.WriteString(first)
		}
	}
	return strings.TrimSpace(b.String())
}

func toIDSet(ids []string) map[string]bool {
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		if clean := strings.TrimSpace(id); clean != "" {
			out[clean] = true
		}
	}
	return out
}

// SlackConfig returns a copy of the current Slack MCP sync settings.
func (s *Store) SlackConfig() SlackSyncConfig {
	if s == nil {
		return DefaultSlackSyncConfig()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.slackSync
	out.KnownChannels = slices.Clone(s.slackSync.KnownChannels)
	if out.LookbackHours <= 0 {
		out.LookbackHours = defaultLookbackHrs
	}
	return out
}

// SaveSlackConfig updates user-editable Slack MCP sync preferences while
// preserving LastSyncedAt, LastConnector, and KnownChannels when unset in cfg.
func (s *Store) SaveSlackConfig(cfg SlackSyncConfig) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return ErrCorruptStore
	}
	cfg.LookbackHours = cfg.EffectiveLookbackHours()
	if cfg.AutoSyncMinutes < 0 {
		cfg.AutoSyncMinutes = 0
	}
	if cfg.LastSyncedAt.IsZero() {
		cfg.LastSyncedAt = s.slackSync.LastSyncedAt
	}
	if cfg.LastConnector == "" {
		cfg.LastConnector = s.slackSync.LastConnector
	}
	if len(cfg.KnownChannels) == 0 && len(s.slackSync.KnownChannels) > 0 {
		cfg.KnownChannels = slices.Clone(s.slackSync.KnownChannels)
	} else {
		cfg.KnownChannels = slices.Clone(cfg.KnownChannels)
	}
	s.slackSync = cfg
	return s.saveLocked()
}

// RecordSlackSync stamps the latest successful Slack sync timestamp and
// connected MCP server name.
func (s *Store) RecordSlackSync(at time.Time, connector string) error {
	if s == nil {
		return nil
	}
	if at.IsZero() {
		at = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return ErrCorruptStore
	}
	s.slackSync.LastSyncedAt = at
	if c := strings.TrimSpace(connector); c != "" {
		s.slackSync.LastConnector = c
	}
	return s.saveLocked()
}

// ClearSlackCursor resets LastSyncedAt to zero so the next Slack sync scans
// the full initial lookback window.
func (s *Store) ClearSlackCursor() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return
	}
	s.slackSync.LastSyncedAt = time.Time{}
	_ = s.saveLocked()
}

// SetKnownChannels caches discovered Slack channel names for quick picking.
func (s *Store) SetKnownChannels(channels []string) error {
	if s == nil {
		return nil
	}
	seen := map[string]bool{}
	var clean []string
	for _, ch := range channels {
		c := strings.TrimSpace(ch)
		if c == "" {
			continue
		}
		if !strings.HasPrefix(c, "#") && !strings.HasPrefix(c, "@") {
			c = "#" + c
		}
		key := strings.ToLower(c)
		if seen[key] {
			continue
		}
		seen[key] = true
		clean = append(clean, c)
	}
	slices.SortFunc(clean, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return ErrCorruptStore
	}
	s.slackSync.KnownChannels = clean
	return s.saveLocked()
}

func (s *Store) indexLocked(id string) int {
	for i := range s.items {
		if s.items[i].ID == id {
			return i
		}
	}
	return -1
}

func (s *Store) syncedWatermarkTSLocked(msgTS string) string {
	if s.slackSync.LastSyncedAt.IsZero() {
		return ""
	}
	syncedTS := fmt.Sprintf("%d.999999", s.slackSync.LastSyncedAt.Unix())
	if msgTS == "" {
		return syncedTS
	}
	if cmp, ok := compareSlackTS(syncedTS, msgTS); ok && cmp > 0 {
		return syncedTS
	}
	return msgTS
}

func (s *Store) rememberIgnoredItemLocked(it Item, now time.Time) {
	issueKeys := ExtractIssueKeys(it)
	recordOne := func(src Source, explicitFP string, title string) {
		norm := NormalizeSlackSource(src)
		tKeys := slackThreadKeys(norm)
		msgTS := firstNonEmpty(norm.MessageTS, norm.ThreadTS)
		wmTS := ""
		if len(tKeys) > 0 || norm.Platform == PlatformSlack {
			wmTS = s.syncedWatermarkTSLocked(msgTS)
		}
		msgAt := slackMessageTime(norm)
		recBase := ignoredRecord{
			Platform:    norm.Platform,
			ChannelID:   norm.ChannelID,
			ChannelName: norm.ChannelName,
			Permalink:   norm.Permalink,
			Title:       strings.TrimSpace(title),
			RawSnippet:  strings.TrimSpace(norm.RawSnippet),
			ThreadKeys:  tKeys,
			IssueKeys:   issueKeys,
			MessageTS:   msgTS,
			WatermarkTS: wmTS,
			MessageAt:   msgAt,
			IgnoredAt:   now,
		}
		fp := strings.TrimSpace(explicitFP)
		if cfp := ComputeFingerprint(norm); cfp != "" {
			if fp == "" {
				fp = cfp
			} else if fp != cfp {
				dup := recBase
				dup.Fingerprint = cfp
				s.upsertIgnoredEntryLocked(dup)
			}
		}
		if fp == "" && len(issueKeys) > 0 {
			sum := sha1.Sum([]byte("issue\x00" + strings.Join(issueKeys, "\x00")))
			fp = hex.EncodeToString(sum[:12])
		}
		if fp == "" && strings.TrimSpace(title) != "" {
			sum := sha1.Sum([]byte("title\x00" + strings.ToLower(strings.TrimSpace(title))))
			fp = hex.EncodeToString(sum[:12])
		}
		if fp == "" {
			return
		}
		recBase.Fingerprint = fp
		s.upsertIgnoredEntryLocked(recBase)
	}

	recordOne(it.Source, it.Fingerprint, it.Title)
	for _, ms := range it.MergedSources {
		recordOne(ms, "", it.Title)
	}
}

// rememberFoldedDraftLocked records only the message fingerprint and thread
// watermark of a duplicate draft that was folded into (or skipped for) an
// existing todo, without marking the shared Jira/issue key or topic title as
// user-ignored.
func (s *Store) rememberFoldedDraftLocked(it Item, now time.Time) {
	norm := NormalizeSlackSource(it.Source)
	tKeys := slackThreadKeys(norm)
	msgTS := firstNonEmpty(norm.MessageTS, norm.ThreadTS)
	recBase := ignoredRecord{
		Platform:    norm.Platform,
		ChannelID:   norm.ChannelID,
		ChannelName: norm.ChannelName,
		Permalink:   norm.Permalink,
		ThreadKeys:  tKeys,
		MessageTS:   msgTS,
		MessageAt:   slackMessageTime(norm),
		IgnoredAt:   now,
		FoldedOnly:  true,
	}
	fp := strings.TrimSpace(it.Fingerprint)
	if cfp := ComputeFingerprint(norm); cfp != "" {
		if fp == "" {
			fp = cfp
		} else if fp != cfp {
			dup := recBase
			dup.Fingerprint = cfp
			s.upsertIgnoredEntryLocked(dup)
		}
	}
	if fp == "" {
		return
	}
	recBase.Fingerprint = fp
	s.upsertIgnoredEntryLocked(recBase)
}

func (s *Store) upsertIgnoredEntryLocked(rec ignoredRecord) {
	rec.Fingerprint = strings.TrimSpace(rec.Fingerprint)
	if rec.Fingerprint == "" {
		return
	}
	rec.ThreadKeys = slices.Clone(rec.ThreadKeys)
	rec.IssueKeys = slices.Clone(rec.IssueKeys)
	for i := range s.ignored {
		if s.ignored[i].Fingerprint == rec.Fingerprint {
			cur := &s.ignored[i]
			cur.IgnoredAt = rec.IgnoredAt
			if !rec.FoldedOnly {
				cur.FoldedOnly = false
			}
			if rec.Platform != "" {
				cur.Platform = rec.Platform
			}
			if rec.ChannelID != "" {
				cur.ChannelID = rec.ChannelID
			}
			if rec.ChannelName != "" {
				cur.ChannelName = rec.ChannelName
			}
			if rec.Permalink != "" {
				cur.Permalink = rec.Permalink
			}
			if rec.Title != "" {
				cur.Title = rec.Title
			}
			if rec.RawSnippet != "" {
				cur.RawSnippet = rec.RawSnippet
			}
			if len(rec.ThreadKeys) > 0 {
				cur.ThreadKeys = rec.ThreadKeys
			}
			if len(rec.IssueKeys) > 0 {
				cur.IssueKeys = rec.IssueKeys
			}
			if rec.MessageTS != "" {
				cur.MessageTS = maxSlackTS(cur.MessageTS, rec.MessageTS)
			}
			if rec.WatermarkTS != "" {
				cur.WatermarkTS = maxSlackTS(cur.WatermarkTS, rec.WatermarkTS)
			}
			if !rec.MessageAt.IsZero() {
				cur.MessageAt = rec.MessageAt
			}
			return
		}
	}
	s.ignored = append(s.ignored, rec)
	if len(s.ignored) > maxIgnoredRecords {
		s.ignored = slices.Clone(s.ignored[len(s.ignored)-maxIgnoredRecords:])
	}
}

func (s *Store) ignoredIndexLocked(id string) int {
	for i := range s.ignoredItems {
		if s.ignoredItems[i].ID == id {
			return i
		}
	}
	return -1
}

func (s *Store) upsertIgnoredItemLocked(it Item) {
	it.Status = StatusIgnored
	if idx := s.ignoredIndexLocked(it.ID); idx >= 0 {
		s.ignoredItems = slices.Delete(s.ignoredItems, idx, idx+1)
	}
	s.ignoredItems = append([]Item{cloneItem(it)}, s.ignoredItems...)
	if len(s.ignoredItems) > maxIgnoredRecords {
		s.ignoredItems = slices.Clone(s.ignoredItems[:maxIgnoredRecords])
	}
}

func (s *Store) forgetIgnoredItemLocked(it Item) {
	fps := make(map[string]bool)
	addSourceFP := func(src Source, explicitFP string) {
		if fp := strings.TrimSpace(explicitFP); fp != "" {
			fps[fp] = true
		}
		if cfp := ComputeFingerprint(NormalizeSlackSource(src)); cfp != "" {
			fps[cfp] = true
		}
	}
	addSourceFP(it.Source, it.Fingerprint)
	for _, ms := range it.MergedSources {
		addSourceFP(ms, "")
	}
	if keys := ExtractIssueKeys(it); len(keys) > 0 {
		sum := sha1.Sum([]byte("issue\x00" + strings.Join(keys, "\x00")))
		fps[hex.EncodeToString(sum[:12])] = true
	}
	cleanTitle := strings.ToLower(strings.TrimSpace(it.Title))
	if cleanTitle != "" {
		sum := sha1.Sum([]byte("title\x00" + cleanTitle))
		fps[hex.EncodeToString(sum[:12])] = true
	}
	s.ignored = slices.DeleteFunc(s.ignored, func(ig ignoredRecord) bool {
		if fps[ig.Fingerprint] {
			return true
		}
		return !ig.FoldedOnly && cleanTitle != "" && strings.ToLower(strings.TrimSpace(ig.Title)) == cleanTitle
	})
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if s.readErr != nil {
		return ErrCorruptStore
	}
	df := diskFile{
		Version:      currentFileVersion,
		Items:        s.items,
		IgnoredItems: s.ignoredItems,
		Ignored:      s.ignored,
		SlackSync:    s.slackSync,
	}
	raw, err := json.MarshalIndent(df, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(s.path, append(raw, '\n'))
}

func nextTodoID(now time.Time) string {
	return fmt.Sprintf("todo-%d-%d", now.UnixNano(), todoIDSeq.Add(1))
}

func sanitizeItem(it Item) Item {
	it.Title = strings.TrimSpace(it.Title)
	it.Notes = strings.TrimSpace(it.Notes)
	it.Status = NormalizeStatus(it.Status)
	it.Category = NormalizeCategory(it.Category)
	it.Priority = NormalizePriority(it.Priority)
	it.ProjectDir = strings.TrimSpace(it.ProjectDir)
	now := time.Now()
	cleanSub := make([]SubTask, 0, len(it.Checklist))
	for _, st := range it.Checklist {
		t := strings.TrimSpace(st.Title)
		if t == "" {
			continue
		}
		id := strings.TrimSpace(st.ID)
		if id == "" {
			id = fmt.Sprintf("sub-%d-%d", now.UnixNano(), todoIDSeq.Add(1))
		}
		cleanSub = append(cleanSub, SubTask{ID: id, Title: t, Done: st.Done})
	}
	it.Checklist = cleanSub
	return it
}

func cloneItem(it Item) Item {
	out := it
	if len(it.Checklist) > 0 {
		out.Checklist = slices.Clone(it.Checklist)
	}
	if len(it.MergedSources) > 0 {
		out.MergedSources = slices.Clone(it.MergedSources)
	}
	if len(it.SplitFromCaseIDs) > 0 {
		out.SplitFromCaseIDs = slices.Clone(it.SplitFromCaseIDs)
	}
	if it.DueAt != nil {
		t := *it.DueAt
		out.DueAt = &t
	}
	return out
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

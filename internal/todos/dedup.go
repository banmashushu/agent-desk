package todos

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

var (
	// Plain-text uppercase Jira/Linear-style ticket keys (e.g., POS-60536, ENG-88, APP2-15).
	upperIssueKeyRE = regexp.MustCompile(`[A-Z][A-Z0-9_]{1,11}-[1-9]\d{0,6}`)
	// Lowercase/mixed-case ticket keys with 3-7 digits (e.g., pos-60536) in chat text.
	mixedIssueKeyRE = regexp.MustCompile(`[A-Za-z]{2,10}-[1-9]\d{2,6}`)
	// Explicit "jira/bug/ticket/issue <key>" prefix allowing 1-2 digit lowercase keys (e.g., "jira pos-42").
	explicitPrefixedIssueKeyRE = regexp.MustCompile(`(?i)\b(?:jira|ticket|issue|bug|linear)[\s:#/-]+([A-Za-z]{2,10}-[1-9]\d{0,6})`)
	// GitHub owner/repo#123 shorthand in text.
	githubRefTextRE = regexp.MustCompile(`(?i)([A-Za-z0-9][A-Za-z0-9_.-]{0,38})/([A-Za-z0-9][A-Za-z0-9_.-]{0,99})#([1-9]\d{0,6})`)
	// Slack mention & channel tag stripping for text similarity.
	slackMentionRE     = regexp.MustCompile(`<@[A-Z0-9]+(?:\|[^>]+)?>`)
	atHandleRE         = regexp.MustCompile(`@[A-Za-z0-9_.-]+`)
	leadingBracketRE   = regexp.MustCompile(`^\s*[\[【(（][^\]】)）]{1,32}[\]】)）]\s*`)
	leadingVerbPrefix  = []string{
		"follow up on ", "follow-up on ", "investigate ", "look into ", "check ",
		"resolve ", "handle ", "review ", "update ", "fix ", "debug ", "triage ",
		"bug:", "bug ", "issue:", "jira:", "re:", "fwd:",
		"排查并修复", "跟进排查", "跟进处理", "帮忙排查", "帮忙看下", "帮忙处理", "麻烦看下", "麻烦排查",
		"排查", "修复", "处理", "跟进", "解决", "查看", "看下", "核对", "确认", "定位", "复现",
	}
	nonIssueKeyPrefixes = map[string]bool{
		"UTF": true, "ASCII": true, "ISO": true, "RFC": true,
		"SHA": true, "MD": true, "AES": true, "RSA": true, "DES": true,
		"TLS": true, "SSL": true, "HTTP": true, "HTTPS": true, "GRPC": true,
		"TCP": true, "UDP": true, "DNS": true, "JWT": true, "CORS": true,
		"HTML": true, "CSS": true, "JSON": true, "XML": true, "YAML": true, "SQL": true,
		"JDK": true, "JRE": true, "JVM": true, "GCC": true, "LLVM": true,
		"NODE": true, "NPM": true, "PHP": true, "RUBY": true, "PYTHON": true, "RUST": true,
		"CUDA": true, "CPU": true, "GPU": true, "ARM": true, "AMD": true, "INTEL": true,
		"BASE": true, "HEX": true, "BIN": true,
		"GPT": true, "CLAUDE": true, "LLAMA": true, "GEMINI": true,
		"CVE": true, "CWE": true, "EIP": true, "PEP": true, "BIP": true,
		"FIPS": true, "IEEE": true, "ANSI": true, "POSIX": true,
		"K8S": true, "EC": true, "ES": true, "ERR": true,
	}
	lowerOnlyStopPrefixes = map[string]bool{
		"todo": true, "sub": true, "sess": true, "task": true, "run": true, "wf": true,
		"port": true, "code": true, "line": true, "page": true, "step": true, "part": true,
		"item": true, "test": true, "prod": true, "stage": true, "staging": true, "dev": true,
		"env": true, "host": true, "pod": true, "vm": true, "ver": true, "rel": true,
		"rc": true, "beta": true, "alpha": true, "build": true, "pr": true, "mr": true, "cr": true,
	}
	enSimStopWords = map[string]bool{
		"the": true, "a": true, "an": true, "to": true, "for": true, "of": true,
		"in": true, "on": true, "at": true, "by": true, "with": true, "from": true,
		"is": true, "are": true, "be": true, "this": true, "that": true, "it": true,
		"and": true, "or": true, "me": true, "please": true, "pls": true, "plz": true,
		"help": true, "can": true, "you": true, "check": true, "look": true, "into": true,
		"fix": true, "bug": true, "issue": true, "ticket": true, "jira": true, "thanks": true,
	}
	zhFillerPhrases = []string{
		"麻烦今天优先看下", "麻烦优先看下", "麻烦帮忙看下", "麻烦看下", "麻烦看一下",
		"帮忙看下", "帮忙看一下", "帮我看下", "帮我看一下", "帮看下", "有空看下", "有空帮忙看下",
		"再帮忙看下", "优先看下", "今天看下", "提了个", "刚刚提的", "刚提的", "这个问题",
		"麻烦", "帮忙", "谢谢", "收到", "好的",
	}
)

// ExtractIssueKeys extracts normalized canonical external ticket/PR keys
// (e.g. "issue:POS-60536", "gh:owner/repo#42") referenced anywhere in it's
// title, notes, permalink, raw snippet, or channel ref label.
func ExtractIssueKeys(it Item) []string {
	seen := make(map[string]bool)
	var keys []string
	add := func(k string) {
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		keys = append(keys, k)
	}

	fields := []string{
		it.Title,
		it.Source.Permalink,
		it.Source.ChannelName,
		it.Source.RawSnippet,
		it.Notes,
	}
	for _, ms := range it.MergedSources {
		fields = append(fields, ms.Permalink, ms.ChannelName, ms.RawSnippet)
	}
	for _, text := range fields {
		if strings.TrimSpace(text) == "" {
			continue
		}
		extractIssueKeysFromText(text, add)
	}
	slices.Sort(keys)
	return keys
}

// ExtractIssueKeyLabels returns human-friendly ticket labels (e.g. "POS-60536",
// "owner/repo#42") extracted from it.
func ExtractIssueKeyLabels(it Item) []string {
	keys := ExtractIssueKeys(it)
	if len(keys) == 0 {
		return nil
	}
	labels := make([]string, 0, len(keys))
	for _, k := range keys {
		switch {
		case strings.HasPrefix(k, "issue:"):
			labels = append(labels, strings.TrimPrefix(k, "issue:"))
		case strings.HasPrefix(k, "gh:"):
			labels = append(labels, strings.TrimPrefix(k, "gh:"))
		default:
			labels = append(labels, k)
		}
	}
	return labels
}

// FormatExistingSyncHint formats an existing todo item into a concise prompt
// hint for Slack sync, surfacing extracted Jira/ticket keys (even when they
// only appear in Notes or Permalink) plus Slack channel & thread watermarks.
func FormatExistingSyncHint(it Item) string {
	title := strings.TrimSpace(it.Title)
	if title == "" {
		return ""
	}
	lowTitle := strings.ToLower(title)
	var extraKeys []string
	for _, lbl := range ExtractIssueKeyLabels(it) {
		if !strings.Contains(lowTitle, strings.ToLower(lbl)) {
			extraKeys = append(extraKeys, lbl)
		}
	}
	head := title
	if len(extraKeys) > 0 {
		head += " [" + strings.Join(extraKeys, ", ") + "]"
	}
	var bestSlackTS, bestCh string
	considerSlack := func(src Source) {
		if src.Platform != PlatformSlack && !strings.Contains(strings.ToLower(src.Permalink), ".slack.com/archives/") {
			return
		}
		norm := NormalizeSlackSource(src)
		ts := firstNonEmpty(norm.MessageTS, norm.ThreadTS)
		ch := firstNonEmpty(norm.ChannelName, norm.ChannelID)
		if bestCh == "" && ch != "" {
			bestCh = ch
		}
		if ts != "" {
			if bestSlackTS == "" {
				bestSlackTS = ts
				if ch != "" {
					bestCh = ch
				}
			} else if cmp, ok := compareSlackTS(ts, bestSlackTS); ok && cmp > 0 {
				bestSlackTS = ts
				if ch != "" {
					bestCh = ch
				}
			}
		}
	}
	considerSlack(it.Source)
	for _, ms := range it.MergedSources {
		considerSlack(ms)
	}
	switch {
	case bestCh != "" && bestSlackTS != "":
		return head + " (" + bestCh + ", syncedUpToTs=" + bestSlackTS + ")"
	case bestSlackTS != "":
		return head + " (syncedUpToTs=" + bestSlackTS + ")"
	case bestCh != "":
		return head + " (" + bestCh + ")"
	}
	return head
}

func extractIssueKeysFromText(text string, add func(string)) {
	// 1. Parse URLs first (100% unambiguous for Jira/Linear/GitHub links).
	for _, rawMatch := range rawURLRE.FindAllString(text, -1) {
		cleanURL := cleanTrailingURLPunct(rawMatch)
		extractIssueKeysFromURL(cleanURL, add)
	}

	// 2. Strip URLs before plain-text scanning so URL path slugs/IDs don't
	// create noisy false positives.
	plain := rawURLRE.ReplaceAllString(text, " ")

	// 3. GitHub owner/repo#123 shorthand.
	for _, m := range githubRefTextRE.FindAllStringSubmatchIndex(plain, -1) {
		if !hasCleanIssueBoundaries(plain, m[0], m[1]) {
			continue
		}
		owner := strings.ToLower(plain[m[2]:m[3]])
		repo := strings.ToLower(plain[m[4]:m[5]])
		num := plain[m[6]:m[7]]
		add("gh:" + owner + "/" + repo + "#" + num)
	}

	// 4. Explicit "jira/ticket/issue/bug <KEY-123>" mentions.
	for _, m := range explicitPrefixedIssueKeyRE.FindAllStringSubmatchIndex(plain, -1) {
		start, end := m[2], m[3]
		if !hasCleanIssueBoundaries(plain, start, end) {
			continue
		}
		tok := plain[start:end]
		if norm, ok := normalizePlainIssueKey(tok, true); ok {
			add("issue:" + norm)
		}
	}

	// 5. Standard uppercase Jira/Linear keys (e.g. POS-60536, ENG-88, FE-12).
	for _, loc := range upperIssueKeyRE.FindAllStringIndex(plain, -1) {
		if !hasCleanIssueBoundaries(plain, loc[0], loc[1]) {
			continue
		}
		tok := plain[loc[0]:loc[1]]
		if norm, ok := normalizePlainIssueKey(tok, false); ok {
			add("issue:" + norm)
		}
	}

	// 6. Lowercase/mixed-case Jira keys with >=3 digits (e.g. pos-60536).
	for _, loc := range mixedIssueKeyRE.FindAllStringIndex(plain, -1) {
		if !hasCleanIssueBoundaries(plain, loc[0], loc[1]) {
			continue
		}
		tok := plain[loc[0]:loc[1]]
		if norm, ok := normalizePlainIssueKey(tok, false); ok {
			add("issue:" + norm)
		}
	}
}

func extractIssueKeysFromURL(rawURL string, add func(string)) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	path := u.Path

	// GitHub PR or Issue.
	if host == "github.com" {
		if m := githubItemRE.FindStringSubmatch(path); len(m) == 5 {
			add("gh:" + strings.ToLower(m[1]) + "/" + strings.ToLower(m[2]) + "#" + m[4])
		}
		return
	}

	// Jira (Atlassian cloud or self-hosted jira.*).
	if strings.Contains(host, "atlassian.net") || strings.HasPrefix(host, "jira.") || strings.Contains(host, ".jira.") || strings.Contains(path, "/browse/") {
		if m := jiraKeyInPathRE.FindStringSubmatch(path); len(m) == 2 {
			add("issue:" + strings.ToUpper(m[1]))
		}
		if sel := strings.TrimSpace(u.Query().Get("selectedIssue")); jiraKeyParamRE.MatchString(sel) {
			add("issue:" + strings.ToUpper(sel))
		}
		return
	}

	// Linear issue.
	if host == "linear.app" {
		if m := linearIssueRE.FindStringSubmatch(path); len(m) >= 2 {
			add("issue:" + strings.ToUpper(m[1]))
		}
		return
	}
}

func hasCleanIssueBoundaries(s string, start, end int) bool {
	if start > 0 {
		prev := s[start-1]
		if isASCIIAlphaNum(prev) || prev == '_' || prev == '-' {
			return false
		}
	}
	if end < len(s) {
		next := s[end]
		if isASCIIAlphaNum(next) || next == '_' {
			return false
		}
		// Reject date/UUID-like chains such as ABC-123-456.
		if next == '-' && end+1 < len(s) && s[end+1] >= '0' && s[end+1] <= '9' {
			return false
		}
	}
	return true
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func normalizePlainIssueKey(tok string, explicitContext bool) (string, bool) {
	prefix, num, ok := strings.Cut(tok, "-")
	if !ok || len(prefix) < 2 || len(num) == 0 || num[0] == '0' {
		return "", false
	}
	upperPrefix := strings.ToUpper(prefix)
	if nonIssueKeyPrefixes[upperPrefix] {
		return "", false
	}
	// Require at least 2 ASCII letters in the project key prefix (eliminates V1-2, S3-1, Q1-2026, P0-1).
	letterCount := 0
	isAllUpper := true
	for i := 0; i < len(prefix); i++ {
		ch := prefix[i]
		if ch >= 'A' && ch <= 'Z' {
			letterCount++
		} else if ch >= 'a' && ch <= 'z' {
			letterCount++
			isAllUpper = false
		}
	}
	if letterCount < 2 {
		return "", false
	}
	if !isAllUpper && !explicitContext {
		// Non-uppercase matches in free text must avoid common code/env prefixes.
		if lowerOnlyStopPrefixes[strings.ToLower(prefix)] {
			return "", false
		}
	}
	return upperPrefix + "-" + num, true
}

func allIssueKeysCovered(draftKeys []string, existingSet map[string]bool) bool {
	if len(draftKeys) == 0 || len(existingSet) == 0 {
		return false
	}
	for _, k := range draftKeys {
		if !existingSet[k] {
			return false
		}
	}
	return true
}

func hasConflictingIssueKeys(aKeys, bKeys []string) bool {
	if len(aKeys) == 0 || len(bKeys) == 0 {
		return false
	}
	bSet := make(map[string]bool, len(bKeys))
	for _, k := range bKeys {
		bSet[k] = true
	}
	for _, k := range aKeys {
		if bSet[k] {
			return false
		}
	}
	return true
}

func slackMessageTime(src Source) time.Time {
	if !src.MessageAt.IsZero() {
		return src.MessageAt
	}
	ts := firstNonEmpty(src.MessageTS, src.ThreadTS)
	if sec, nsec, ok := parseSlackTSParts(ts); ok {
		return time.Unix(sec, nsec)
	}
	return time.Time{}
}

// areSimilarTodoItems reports whether two todo items represent the same
// underlying bug/request (e.g. cross-posted in a channel and DM, or echoed via
// a teammate mention + user reply) even when they do not share a Slack thread
// or external ticket key. Items with disjoint explicit issue keys (e.g.
// POS-60536 vs POS-60537) are never treated as similar.
func areSimilarTodoItems(a, b Item, aKeys, bKeys []string) bool {
	if hasConflictingIssueKeys(aKeys, bKeys) {
		return false
	}

	// 1. Compare normalized title cores.
	aTitle := normalizeTitleForSimilarity(a.Title)
	bTitle := normalizeTitleForSimilarity(b.Title)
	if aTitle != "" && bTitle != "" {
		if aTitle == bTitle && len([]rune(aTitle)) >= 4 {
			return true
		}
		aTokens := similarityGrams(aTitle)
		bTokens := similarityGrams(bTitle)
		minLen := min(len(aTokens), len(bTokens))
		if minLen >= 3 {
			dice, contain := tokenSimilarity(aTokens, bTokens)
			if dice >= 0.72 || (minLen >= 4 && contain >= 0.85 && dice >= 0.65) {
				return true
			}
		}
	}

	// 2. Compare normalized raw snippets (catches cross-posted or forwarded
	// messages even when the LLM paraphrased the two titles slightly differently).
	aSnip := normalizeSnippetForSimilarity(a.Source.RawSnippet)
	bSnip := normalizeSnippetForSimilarity(b.Source.RawSnippet)
	if aSnip != "" && bSnip != "" {
		if aSnip == bSnip && len([]rune(aSnip)) >= 8 {
			return true
		}
		aTokens := similarityGrams(aSnip)
		bTokens := similarityGrams(bSnip)
		if min(len(aTokens), len(bTokens)) >= 6 {
			dice, contain := tokenSimilarity(aTokens, bTokens)
			if dice >= 0.78 || (contain >= 0.88 && dice >= 0.70) {
				return true
			}
		}
	}

	return false
}

func normalizeTitleForSimilarity(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = slackMentionRE.ReplaceAllString(s, " ")
	s = rawURLRE.ReplaceAllString(s, " ")
	// Strip leading channel/category bracket tags like "[#pos-release]".
	for leadingBracketRE.MatchString(s) {
		next := leadingBracketRE.ReplaceAllString(s, "")
		if next == s {
			break
		}
		s = next
	}
	s = strings.ToLower(strings.TrimSpace(s))
	// Strip common leading action verbs so "修复X" and "排查X" compare on "X".
	for range 2 {
		trimmed := false
		for _, pref := range leadingVerbPrefix {
			if strings.HasPrefix(s, pref) {
				rest := strings.TrimSpace(s[len(pref):])
				if len([]rune(rest)) >= 3 {
					s = rest
					trimmed = true
					break
				}
			}
		}
		if !trimmed {
			break
		}
	}
	return cleanSimilarityText(s)
}

func normalizeSnippetForSimilarity(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = slackMentionRE.ReplaceAllString(s, " ")
	s = atHandleRE.ReplaceAllString(s, " ")
	s = rawURLRE.ReplaceAllString(s, " ")
	s = strings.ToLower(s)
	for _, filler := range zhFillerPhrases {
		s = strings.ReplaceAll(s, filler, " ")
	}
	return cleanSimilarityText(s)
}

func cleanSimilarityText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := true
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func similarityGrams(norm string) map[string]bool {
	tokens := make(map[string]bool)
	runes := []rune(norm)
	i := 0
	for i < len(runes) {
		r := runes[i]
		if unicode.IsSpace(r) {
			i++
			continue
		}
		if isCJKRune(r) {
			j := i
			for j < len(runes) && isCJKRune(runes[j]) {
				j++
			}
			seg := runes[i:j]
			if len(seg) == 1 {
				tokens[string(seg)] = true
			} else {
				for k := 0; k+1 < len(seg); k++ {
					tokens[string(seg[k:k+2])] = true
				}
			}
			i = j
			continue
		}
		j := i
		for j < len(runes) && !unicode.IsSpace(runes[j]) && !isCJKRune(runes[j]) {
			j++
		}
		word := string(runes[i:j])
		if word != "" && !enSimStopWords[word] {
			tokens[word] = true
		}
		i = j
	}
	return tokens
}

func isCJKRune(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

func tokenSimilarity(a, b map[string]bool) (dice float64, containment float64) {
	if len(a) == 0 || len(b) == 0 {
		return 0, 0
	}
	small, large := a, b
	if len(a) > len(b) {
		small, large = b, a
	}
	shared := 0
	for tok := range small {
		if large[tok] {
			shared++
		}
	}
	dice = float64(2*shared) / float64(len(a)+len(b))
	containment = float64(shared) / float64(len(small))
	return dice, containment
}

// AreSplitExcluded reports whether the user previously split a and b apart
// manually so automatic clustering/consolidation must not re-merge them.
func AreSplitExcluded(a, b Item) bool {
	if a.ID != "" && slices.Contains(b.SplitFromCaseIDs, a.ID) {
		return true
	}
	if b.ID != "" && slices.Contains(a.SplitFromCaseIDs, b.ID) {
		return true
	}
	return false
}

// MatchExistingCase determines whether an incoming signal item belongs to an
// existing active Case (non-done item) using deterministic rules: shared ticket
// keys (Jira/Linear/GitHub), identical permalink, identical chat thread, or
// strong text similarity without conflicting issue keys.
func MatchExistingCase(candidate Item, existing []Item) (matched Item, reason string, ok bool) {
	candKeys := ExtractIssueKeys(candidate)
	candLink := strings.TrimRight(strings.ToLower(strings.TrimSpace(candidate.Source.Permalink)), "/")
	candThread := ""
	if candidate.Source.ChannelID != "" && candidate.Source.ThreadTS != "" {
		candThread = candidate.Source.ChannelID + ":" + candidate.Source.ThreadTS
	}

	// Pass 1: exact high-confidence matches (ticket key, permalink, thread).
	for _, ex := range existing {
		if ex.IsDone() || AreSplitExcluded(candidate, ex) {
			continue
		}
		exKeys := ExtractIssueKeys(ex)
		if len(candKeys) > 0 && len(exKeys) > 0 && !hasConflictingIssueKeys(candKeys, exKeys) {
			for _, ck := range candKeys {
				if slices.Contains(exKeys, ck) {
					return ex, "issue_key:" + strings.TrimPrefix(strings.TrimPrefix(ck, "issue:"), "gh:"), true
				}
			}
		}
		if candLink != "" {
			exLink := strings.TrimRight(strings.ToLower(strings.TrimSpace(ex.Source.Permalink)), "/")
			if exLink != "" && exLink == candLink {
				return ex, "permalink", true
			}
			for _, ms := range ex.MergedSources {
				msLink := strings.TrimRight(strings.ToLower(strings.TrimSpace(ms.Permalink)), "/")
				if msLink != "" && msLink == candLink {
					return ex, "permalink", true
				}
			}
		}
		if candThread != "" {
			if ex.Source.ChannelID != "" && ex.Source.ThreadTS != "" && ex.Source.ChannelID+":"+ex.Source.ThreadTS == candThread {
				return ex, "thread", true
			}
			for _, ms := range ex.MergedSources {
				normMS := NormalizeSlackSource(ms)
				if normMS.ChannelID != "" && normMS.ThreadTS != "" && normMS.ChannelID+":"+normMS.ThreadTS == candThread {
					return ex, "thread", true
				}
			}
		}
	}

	// Pass 2: strong semantic/bigram similarity (only when issue keys do not conflict).
	for _, ex := range existing {
		if ex.IsDone() || AreSplitExcluded(candidate, ex) {
			continue
		}
		exKeys := ExtractIssueKeys(ex)
		if hasConflictingIssueKeys(candKeys, exKeys) {
			continue
		}
		if areSimilarTodoItems(candidate, ex, candKeys, exKeys) {
			return ex, "similar_context", true
		}
	}

	return Item{}, "", false
}

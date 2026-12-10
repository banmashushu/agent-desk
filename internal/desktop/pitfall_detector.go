package desktop

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

const (
	maxCorrectionRunes = 280
	maxDraftTitleRunes = 80
	maxCommandRunes    = 220
	maxErrorLineRunes  = 260
	maxResolutionRunes = 280
)

// detectSessionPitfalls inspects the latest finished turn of a session using
// zero-token deterministic rules and returns candidate draft memories:
//   - Detector A (Fail -> Fix closed loop): a failed build/test/run command
//     followed by edits and a succeeding related command in the same turn.
//   - Detector B (Explicit User Correction): a concise user message containing
//     durable rule/prohibition cues ("不要用", "never run", "记住", etc.).
//
// All returned entries have Status == MemoryStatusDraft and must be confirmed
// by the user before becoming active rules.
func detectSessionPitfalls(snap agent.Snapshot) []config.MemoryEntry {
	project := strings.TrimSpace(snap.Repo)
	if project == "" {
		project = strings.TrimSpace(snap.Cwd)
	}
	if project == "" || len(snap.Items) == 0 {
		return nil
	}
	project = filepath.Clean(project)
	turn := lastTurnItems(snap.Items)
	if len(turn) == 0 {
		return nil
	}

	sessionLabel := strings.TrimSpace(snap.Title)
	if sessionLabel == "" {
		sessionLabel = snap.ID
	}

	var drafts []config.MemoryEntry
	if d, ok := detectFailFixPitfall(project, sessionLabel, turn); ok {
		drafts = append(drafts, d)
	}
	if d, ok := detectUserCorrection(project, sessionLabel, turn); ok {
		drafts = append(drafts, d)
	}
	return drafts
}

// lastTurnItems returns the items starting from the most recent user message
// (or the tail of items if the session has no user message item).
func lastTurnItems(items []agent.Item) []agent.Item {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == agent.ItemUser {
			return items[i:]
		}
	}
	if len(items) > 16 {
		return items[len(items)-16:]
	}
	return items
}

func detectFailFixPitfall(project, sessionLabel string, turn []agent.Item) (config.MemoryEntry, bool) {
	failIdx := -1
	var failItem agent.Item
	var failStem string
	for i, it := range turn {
		if it.Kind != agent.ItemTool || !it.Failed {
			continue
		}
		if isEditItem(it) || isNoisyExplorationTool(it.Title, it.Text) {
			continue
		}
		stem := commandStem(it.Title)
		if stem == "" || !isActionableFailStem(stem) {
			continue
		}
		failIdx = i
		failItem = it
		failStem = stem
		break
	}
	if failIdx < 0 {
		return config.MemoryEntry{}, false
	}

	// Look for a subsequent succeeding related command in the same turn,
	// collecting any files edited in between.
	passIdx := -1
	var passItem agent.Item
	var touchedFiles []string
	seenFiles := map[string]struct{}{}
	addFile := func(f string) {
		rel := normalizeRepoPath(project, f)
		if rel == "" {
			return
		}
		if _, ok := seenFiles[rel]; !ok {
			seenFiles[rel] = struct{}{}
			touchedFiles = append(touchedFiles, rel)
		}
	}

	// The first success that closes the loop: a related command that
	// verifies all the failure covered (no narrower target or test filter),
	// with a fix to stand on: an edit since the failure, or the failing
	// command itself corrected (settings or flags added). A success that
	// does not close it (another package, a narrowed run, a bare rerun) is
	// passed over, not taken for the end: a real fix may follow it.
	edited := false
	for i := failIdx + 1; i < len(turn); i++ {
		it := turn[i]
		if it.Kind != agent.ItemTool || it.Failed {
			continue
		}
		if stem := commandStem(it.Title); stem != "" && stemsRelated(failStem, stem) &&
			verifies(failItem.Title, it.Title) && checksFailure(failItem, it) &&
			(edited || correctedInvocation(failItem.Title, it.Title)) {
			passIdx = i
			passItem = it
			break
		}
		if isEditItem(it) {
			edited = true
			for _, f := range extractPathsFromText(it.Title + " " + it.Text) {
				addFile(f)
			}
		}
	}
	if passIdx < 0 {
		return config.MemoryEntry{}, false
	}

	errLine := extractKeyErrorLine(failItem.Text)
	if errLine == "" && len(touchedFiles) == 0 {
		return config.MemoryEntry{}, false
	}

	// Also extract any repo file paths mentioned in the error output itself.
	for _, f := range extractPathsFromText(errLine) {
		addFile(f)
	}

	// Pick a concise final assistant takeaway if available.
	resolution := extractResolutionSummary(turn[passIdx+1:])

	cat := config.MemoryCategoryPitfall
	if isBuildOrTestStem(failStem) {
		cat = config.MemoryCategoryBuildTest
	}

	title := buildFailFixTitle(failStem, touchedFiles, errLine)
	var body strings.Builder
	failCmd := smartTruncate(compactDisplayCommand(failItem.Title), maxCommandRunes)
	passCmd := smartTruncate(compactDisplayCommand(passItem.Title), maxCommandRunes)
	fmt.Fprintf(&body, "Failed: `%s`", failCmd)
	if errLine != "" {
		fmt.Fprintf(&body, "\nError: %s", errLine)
	}
	if len(touchedFiles) > 0 {
		limit := min(len(touchedFiles), 4)
		fmt.Fprintf(&body, "\nTouched: %s", strings.Join(touchedFiles[:limit], ", "))
	}
	if passCmd != "" && passCmd != failCmd {
		fmt.Fprintf(&body, "\nSucceeded with: `%s`", passCmd)
	}
	if resolution != "" {
		fmt.Fprintf(&body, "\nFix: %s", resolution)
	}

	globs := inferPathGlobs(touchedFiles)
	tags := inferFailFixTags(failStem, touchedFiles)
	fp := stableDetectorFingerprint("fail-fix", failStem, errLine)

	return config.MemoryEntry{
		Project:     project,
		Scope:       config.MemoryScopeProject,
		Status:      config.MemoryStatusDraft,
		Category:    cat,
		Title:       title,
		Content:     body.String(),
		Source:      "auto:fail-fix · " + sessionLabel,
		Paths:       globs,
		Tags:        tags,
		Fingerprint: fp,
	}, true
}

var (
	prohibitionCues = []string{
		"不要用", "别用", "不要再", "别再", "不要跑", "别跑", "千万别", "永远不要", "禁止",
		"don't use", "do not use", "never run", "never use", "stop using", "don't run", "do not run",
	}
	preferenceCues = []string{
		"以后都", "以后优先", "以后直接", "记住", "统一用", "统一使用", "一律用",
		"always use", "always prefer", "remember to", "from now on",
	}
	// weakPreferenceCues often appear in one-off edit requests ("use X instead of Y here");
	// they only capture a draft when paired with a durable scope cue.
	weakPreferenceCues = []string{
		"不对，应该", "不对,应该", "instead of",
	}
	durableScopeCues = []string{
		"以后", "统一", "一律", "永远", "默认", "规范", "记住", "项目里", "全局", "始终", "每次",
		"always", "never", "prefer", "avoid", "in this repo", "this project", "by default", "convention", "from now on", "every time",
	}
	ephemeralQualifiers = []string{
		"这次", "本次", "先别", "先不要", "先不用", "暂时别", "暂时不要", "临时",
		"for now", "this time", "temporarily", "just this once",
	}
	oneOffTargetPrefixes = []string{
		"把这里", "把这个", "把这行", "这一行", "这个按钮", "这个弹窗", "这块", "这处",
		"change this", "update this", "fix this", "for this button", "for this line",
	}
)

func detectUserCorrection(project, sessionLabel string, turn []agent.Item) (config.MemoryEntry, bool) {
	if len(turn) == 0 || turn[0].Kind != agent.ItemUser {
		return config.MemoryEntry{}, false
	}
	text := strings.TrimSpace(turn[0].Text)
	if text == "" {
		return config.MemoryEntry{}, false
	}
	runes := []rune(text)
	if len(runes) < 6 || len(runes) > maxCorrectionRunes {
		return config.MemoryEntry{}, false
	}
	// Skip questions, pasted code blocks, URLs, and multi-line logs — durable
	// rules are concise imperatives/corrections.
	if strings.HasSuffix(text, "?") || strings.HasSuffix(text, "？") ||
		strings.Contains(text, "```") ||
		strings.Contains(text, "http://") || strings.Contains(text, "https://") ||
		strings.Count(text, "\n") >= 4 {
		return config.MemoryEntry{}, false
	}

	lower := strings.ToLower(text)
	for _, q := range ephemeralQualifiers {
		if strings.Contains(lower, q) {
			return config.MemoryEntry{}, false
		}
	}
	hasDurableScope := false
	for _, cue := range durableScopeCues {
		if strings.Contains(lower, cue) {
			hasDurableScope = true
			break
		}
	}
	if !hasDurableScope {
		for _, prefix := range oneOffTargetPrefixes {
			if strings.HasPrefix(lower, prefix) {
				return config.MemoryEntry{}, false
			}
		}
	}

	cat := config.MemoryCategory("")
	for _, cue := range prohibitionCues {
		if strings.Contains(lower, cue) {
			cat = config.MemoryCategoryPitfall
			break
		}
	}
	if cat == "" {
		for _, cue := range preferenceCues {
			if strings.Contains(lower, cue) {
				cat = config.MemoryCategoryConvention
				break
			}
		}
	}
	if cat == "" && hasDurableScope {
		for _, cue := range weakPreferenceCues {
			if strings.Contains(lower, cue) {
				cat = config.MemoryCategoryConvention
				break
			}
		}
	}
	if cat == "" {
		return config.MemoryEntry{}, false
	}

	title := extractCorrectionTitle(text)
	var files []string
	for _, f := range turn[0].Files {
		if rel := normalizeRepoPath(project, f); rel != "" {
			files = append(files, rel)
		}
	}
	for _, f := range extractPathsFromText(text) {
		if rel := normalizeRepoPath(project, f); rel != "" {
			files = append(files, rel)
		}
	}

	fp := stableDetectorFingerprint("user-correction", string(cat), text)
	return config.MemoryEntry{
		Project:     project,
		Scope:       config.MemoryScopeProject,
		Status:      config.MemoryStatusDraft,
		Category:    cat,
		Title:       title,
		Content:     text,
		Source:      "auto:user-correction · " + sessionLabel,
		Paths:       inferPathGlobs(files),
		Tags:        []string{"user-rule"},
		Fingerprint: fp,
	}, true
}

var noisyCommandBins = map[string]bool{
	"ls": true, "ll": true, "la": true, "cat": true, "head": true, "tail": true,
	"rg": true, "grep": true, "egrep": true, "fgrep": true, "ag": true, "ack": true,
	"find": true, "fd": true, "tree": true, "which": true, "whereis": true, "type": true,
	"sed": true, "awk": true, "gawk": true, "cut": true, "tr": true, "sort": true,
	"uniq": true, "wc": true, "printf": true, "echo": true, "stat": true, "file": true,
	"pwd": true, "env": true, "printenv": true, "realpath": true, "dirname": true,
	"basename": true, "readlink": true, "xargs": true, "tee": true, "jq": true, "yq": true,
	"diff": true, "cmp": true, "comm": true, "nl": true, "strings": true, "xxd": true,
	"hexdump": true, "shasum": true, "sha256sum": true, "md5": true, "md5sum": true,
	"base64": true, "date": true, "uname": true, "whoami": true, "id": true, "ps": true,
	"lsof": true, "du": true, "df": true, "mkdir": true, "rm": true, "mv": true, "cp": true,
	"touch": true, "chmod": true, "chown": true, "ln": true, "cd": true, "true": true,
	"false": true, "test": true, "[": true, "sleep": true,
	// Network / remote / host utilities whose failures are transient or unrelated to repo code.
	"gh": true, "curl": true, "wget": true, "ssh": true, "scp": true, "rsync": true,
	"open": true, "pbcopy": true, "pbpaste": true, "osascript": true, "pkill": true, "kill": true, "killall": true,
	"run": true,
	// File/editor tool names that represent tool-invocation retries rather than project pitfalls.
	"read_file": true, "read": true, "view_file": true, "list_dir": true, "list_files": true,
	"edit_file": true, "write_file": true, "apply_patch": true, "patch_file": true,
	"replace_file_content": true, "multi_replace_file_content": true, "glob": true,
}

var noisyGitSubcommands = map[string]bool{
	"diff": true, "status": true, "log": true, "show": true, "rev-parse": true,
	"branch": true, "tag": true, "ls-files": true, "ls-tree": true, "blame": true,
	"grep": true, "describe": true, "remote": true, "config": true, "rev-list": true,
	"merge-base": true, "cat-file": true, "symbolic-ref": true, "shortlog": true,
	"reflog": true, "check-ignore": true, "for-each-ref": true, "show-ref": true,
	"name-rev": true, "whatchanged": true, "ls-remote": true, "version": true, "help": true,
	"push": true, "pull": true, "fetch": true, "clone": true,
}

var noisyToolOutputCues = []string{
	"command not found",
	"no edits were applied",
	"old_string not found",
	"target string not found",
	"failed to match target",
	// Transient polling, network, rate-limit, lock, and sandbox infrastructure errors.
	"is still in progress",
	"logs will be available when it is complete",
	"connection refused",
	"connection reset by peer",
	"dial tcp",
	"no such host",
	"context deadline exceeded",
	"context canceled",
	"i/o timeout",
	"tls handshake timeout",
	"rate limit",
	"429 too many requests",
	"502 bad gateway",
	"503 service unavailable",
	"index.lock",
	"could not lock",
	"no space left on device",
	"broken pipe",
	"operation not permitted",
}

// noisyNonBuildToolCues match MCP, browser, desktop-automation, CI-polling, and
// agent-orchestration tools that should never become code pitfall drafts.
var noisyNonBuildToolCues = []string{
	"mcp_", "mcp__", "agent_desk.", "github_ci_", "chrome_", "computer_",
	"shared_kv_", "memory_search", "memory_save",
	"create_agent", "send_agent_prompt", "get_agent_", "list_agents", "cancel_agent",
	"run_workflow", "rerun_workflow", "get_workflow_", "cancel_workflow",
	"list_automations", "upsert_automation", "import_automations", "toggle_automation", "delete_automation", "run_automation",
	"search_web", "web_search", "web_fetch", "fetch_url",
}

func isNoisyExplorationTool(title, output string) bool {
	stripped := stripToolPrefix(title)
	lowTitle := strings.ToLower(strings.TrimSpace(stripped))
	lowOut := strings.ToLower(output)
	if lowTitle == "" {
		return true
	}
	for _, cue := range noisyNonBuildToolCues {
		if strings.Contains(lowTitle, cue) {
			return true
		}
	}
	for _, cue := range noisyToolOutputCues {
		if strings.Contains(lowOut, cue) {
			return true
		}
	}
	// File / editor tool titles (e.g. "File internal/config/workflows.go", "Edit ...", "Read ...").
	for _, prefix := range []string{"file ", "edit ", "write ", "read ", "view ", "read_file", "edit_file", "write_file", "list_dir", "apply_patch", "patch "} {
		if strings.HasPrefix(lowTitle, prefix) {
			return true
		}
	}
	stem := commandStem(title)
	if stem == "" {
		return true
	}
	fields := strings.Fields(stem)
	if noisyCommandBins[fields[0]] {
		return true
	}
	if fields[0] == "git" && len(fields) >= 2 && noisyGitSubcommands[fields[1]] {
		return true
	}
	if fields[0] == "go" && len(fields) >= 2 && (fields[1] == "version" || fields[1] == "env" || fields[1] == "list" || fields[1] == "doc") {
		return true
	}
	return false
}

// isActionableFailStem reports whether stem is a build, test, lint, runtime, or
// mutating workflow command worth turning into a pitfall draft (excluding pure
// inspection/file-manipulation utilities).
func isActionableFailStem(stem string) bool {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(stem)))
	if len(fields) == 0 {
		return false
	}
	bin := fields[0]
	if noisyCommandBins[bin] {
		return false
	}
	if bin == "git" {
		if len(fields) < 2 || noisyGitSubcommands[fields[1]] {
			return false
		}
		return true
	}
	if isBuildOrTestStem(stem) {
		return true
	}
	switch bin {
	case "go", "npm", "pnpm", "yarn", "bun", "npx", "node", "deno",
		"cargo", "rustc", "rustup",
		"pytest", "python", "python3", "pip", "pip3", "uv", "poetry", "mypy", "ruff", "flake8",
		"swift", "swiftc", "xcodebuild",
		"make", "cmake", "ninja", "bazel", "blaze", "just",
		"gradle", "gradlew", "mvn", "mvnw", "javac", "java",
		"docker", "kubectl", "helm", "terraform", "tofu",
		"tsc", "eslint", "biome", "prettier", "vitest", "jest", "mocha", "playwright",
		"mygo", "golangci-lint", "staticcheck", "buf", "protoc", "sqlc":
		return true
	}
	return false
}

func commandStem(title string) string {
	s := unwrapShellCommand(stripToolPrefix(title))
	fields := strings.Fields(s)
	// Skip leading env / KEY=VALUE assignments like `env CGO_ENABLED=0 GOOS=linux`.
	i := skipLeadingEnv(fields)
	if i >= len(fields) {
		return ""
	}
	bin := path.Base(strings.Trim(fields[i], `"'`))
	if bin == "" || strings.HasPrefix(bin, "-") {
		return ""
	}
	// Keep subcommand for multi-verb CLIs (go test, go tool mygo, npm run, cargo test, etc.).
	if i+1 < len(fields) && !strings.HasPrefix(fields[i+1], "-") {
		sub := strings.Trim(fields[i+1], `"'`)
		if bin == "go" && sub == "tool" && i+2 < len(fields) {
			return strings.ToLower(bin + " " + sub + " " + strings.Trim(fields[i+2], `"'`))
		}
		switch bin {
		case "go", "npm", "pnpm", "yarn", "bun", "cargo", "git", "make", "pytest", "python", "python3", "uv", "docker", "kubectl", "swift", "xcodebuild", "gradle", "mvn":
			return strings.ToLower(bin + " " + sub)
		}
	}
	return strings.ToLower(bin)
}

// skipLeadingEnv advances past leading `env` wrapper and KEY=VALUE assignments.
func skipLeadingEnv(fields []string) int {
	i := 0
	for i < len(fields) {
		f := fields[i]
		if path.Base(f) == "env" {
			i++
			for i < len(fields) && strings.HasPrefix(fields[i], "-") {
				if fields[i] == "-u" && i+1 < len(fields) {
					i += 2
				} else {
					i++
				}
			}
			continue
		}
		if strings.Contains(f, "=") && !strings.HasPrefix(f, "-") && !strings.HasPrefix(f, "=") {
			i++
			continue
		}
		break
	}
	return i
}

// unwrapShellCommand strips outer shell invocation wrappers such as
// `/bin/zsh -lc '...'`, `/bin/bash -c "..."`, or nested shells so command
// detection inspects the actual command executed rather than "zsh"/"sh".
func unwrapShellCommand(s string) string {
	for depth := 0; depth < 3; depth++ {
		trimmed := strings.TrimSpace(s)
		fields := strings.Fields(trimmed)
		if len(fields) < 3 {
			return trimmed
		}
		bin := path.Base(fields[0])
		if bin != "sh" && bin != "zsh" && bin != "bash" && bin != "fish" {
			return trimmed
		}
		// Locate `-c` / `-lc` / `-ic` / `-lic` flag and extract the command string after it.
		flagIdx := -1
		for i := 1; i < len(fields)-1; i++ {
			f := fields[i]
			if strings.HasPrefix(f, "-") && strings.Contains(f, "c") && !strings.HasPrefix(f, "--") {
				flagIdx = i
				break
			}
		}
		if flagIdx < 0 {
			return trimmed
		}
		// Find the byte offset right after the flag in trimmed.
		pos := 0
		for i := 0; i <= flagIdx; i++ {
			idx := strings.Index(trimmed[pos:], fields[i])
			if idx < 0 {
				return trimmed
			}
			pos += idx + len(fields[i])
		}
		rest := strings.TrimSpace(trimmed[pos:])
		if len(rest) >= 2 && ((rest[0] == '\'' && rest[len(rest)-1] == '\'') || (rest[0] == '"' && rest[len(rest)-1] == '"')) {
			rest = rest[1 : len(rest)-1]
		}
		if rest == "" || rest == trimmed {
			return trimmed
		}
		s = rest
	}
	return strings.TrimSpace(s)
}

// stemsRelated reports whether a succeeding command b verifies what the
// failing command a did: the same command (stem), or, for build and test
// commands of one tool, another of them (a failed `go build` verified by
// `go test`). Merely sharing the program is not enough: `go version`
// passing says nothing about a failed `go test`.
func stemsRelated(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	af := strings.Fields(a)
	bf := strings.Fields(b)
	if len(af) == 0 || len(bf) == 0 || af[0] != bf[0] {
		return false
	}
	return len(af) > 1 && len(bf) > 1 && isBuildOrTestStem(a) && isBuildOrTestStem(b)
}

// correctedInvocation reports whether pass is fail run again with something
// added (an environment setting, a flag), every word of fail kept: the
// command itself was the fix, as `go build` failing and `CGO_ENABLED=0 go
// build` passing.
func correctedInvocation(fail, pass string) bool {
	ff := strings.Fields(unwrapShellCommand(stripToolPrefix(fail)))
	pf := strings.Fields(unwrapShellCommand(stripToolPrefix(pass)))
	if len(pf) <= len(ff) {
		return false
	}
	have := map[string]int{}
	for _, w := range pf {
		have[w]++
	}
	for _, w := range ff {
		if have[w] == 0 {
			return false
		}
		have[w]--
	}
	return true
}

func stripToolPrefix(s string) string {
	s = strings.TrimSpace(s)
	for _, p := range []string{"Bash:", "bash:", "Shell:", "shell:", "Command:", "command:", "Run:", "run:", "Run ", "run "} {
		if strings.HasPrefix(s, p) {
			s = strings.TrimSpace(strings.TrimPrefix(s, p))
		}
	}
	return s
}

func isBuildOrTestStem(stem string) bool {
	for _, kw := range []string{"test", "build", "vet", "lint", "check", "compile", "mygo", "tsc", "pytest", "jest", "vitest", "cargo", "make", "gradle", "mvn"} {
		if strings.Contains(stem, kw) {
			return true
		}
	}
	return false
}

func isEditToolTitle(title string) bool {
	low := strings.ToLower(title)
	for _, kw := range []string{"edit", "write", "patch", "apply_patch", "replace", "create", "update"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func extractKeyErrorLine(output string) string {
	output = strings.ReplaceAll(output, "\r\n", "\n")
	lines := strings.Split(output, "\n")
	priorityMarkers := []string{
		"--- fail:", "error:", "undefined:", "cannot ", "panic:", "fatal:",
		"syntaxerror", "typeerror", "assertionerror", "failed:", "err:", "build failed", "exit status",
	}
	for _, marker := range priorityMarkers {
		for idx, line := range lines {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || len(trimmed) < 6 {
				continue
			}
			if strings.Contains(strings.ToLower(trimmed), marker) {
				// For Go `--- FAIL: TestName`, attach the immediately following
				// failure detail line (file:line: reason) when present so the
				// draft explains both which test failed and why.
				if marker == "--- fail:" && idx+1 < len(lines) {
					next := strings.TrimSpace(lines[idx+1])
					if next != "" && !strings.HasPrefix(next, "FAIL") && !strings.HasPrefix(next, "===") && !strings.HasPrefix(next, "--- ") {
						return smartTruncate(trimmed+" — "+next, maxErrorLineRunes)
					}
				}
				return smartTruncate(trimmed, maxErrorLineRunes)
			}
		}
	}
	// Fallback: first non-empty meaningful line (skipping passing/header lines).
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if len(trimmed) < 8 || strings.HasPrefix(trimmed, "===") ||
			strings.HasPrefix(trimmed, "ok\t") || strings.HasPrefix(trimmed, "ok ") ||
			strings.HasPrefix(trimmed, "?\t") || strings.HasPrefix(trimmed, "? ") ||
			trimmed == "PASS" {
			continue
		}
		return smartTruncate(trimmed, maxErrorLineRunes)
	}
	return ""
}

// compactDisplayCommand removes shell wrappers and verbose boilerplate env vars
// (PATH, GOPATH, GOCACHE, GOMODCACHE, GOTELEMETRY) while preserving meaningful
// build flags like CGO_ENABLED=0, GOOS=linux, or GOTOOLCHAIN=...
func compactDisplayCommand(title string) string {
	s := unwrapShellCommand(stripToolPrefix(title))
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return s
	}
	i := 0
	if path.Base(fields[0]) == "env" {
		i = 1
		for i < len(fields) && strings.HasPrefix(fields[i], "-") {
			if fields[i] == "-u" && i+1 < len(fields) {
				i += 2
			} else {
				i++
			}
		}
	}
	var keptEnv []string
	for i < len(fields) && strings.Contains(fields[i], "=") && !strings.HasPrefix(fields[i], "-") && !strings.HasPrefix(fields[i], "=") {
		k, _, _ := strings.Cut(fields[i], "=")
		switch k {
		case "PATH", "GOPATH", "GOCACHE", "GOMODCACHE", "GOTELEMETRY", "HOME", "TMPDIR", "AGENT_DESK_LIVE":
			// boilerplate path/cache vars omitted from display
		default:
			keptEnv = append(keptEnv, fields[i])
		}
		i++
	}
	if i >= len(fields) {
		return s
	}
	return strings.Join(append(keptEnv, fields[i:]...), " ")
}

var (
	markdownLinkRE        = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	resolutionCausalCues  = []string{"fixed", "fix", "because", "caused by", "root cause", "instead", "avoid", "must", "need", "require", "prevent", "ensure", "修复", "原因", "因为", "改为", "改用", "避免", "必须", "需要", "缺少", "解决", "导致", "防止"}
	resolutionStatusNoise = []string{"completed/success", "all tests pass", "all tests passed", "tests pass", "build succeeded", "全部全绿", "已推送", "已发布", "已完成发布"}
)

func extractResolutionSummary(tail []agent.Item) string {
	fallback := ""
	for i := len(tail) - 1; i >= 0; i-- {
		if tail[i].Kind != agent.ItemAgent {
			continue
		}
		text := strings.TrimSpace(tail[i].Text)
		if text == "" {
			continue
		}
		for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
			// Strip inline markdown emphasis and links BEFORE trimming leading
			// bullets so "**Bold**: ..." never leaves a dangling "**".
			line := cleanMarkdownInline(rawLine)
			line = strings.TrimSpace(strings.TrimLeft(line, "#*-•> "))
			line = strings.TrimSpace(line)
			if len([]rune(line)) < 10 {
				continue
			}
			low := strings.ToLower(line)
			noisy := false
			for _, n := range resolutionStatusNoise {
				if strings.Contains(low, n) {
					noisy = true
					break
				}
			}
			if noisy {
				continue
			}
			for _, cue := range resolutionCausalCues {
				if strings.Contains(low, cue) {
					return smartTruncate(line, maxResolutionRunes)
				}
			}
			if fallback == "" {
				fallback = smartTruncate(line, maxResolutionRunes)
			}
		}
	}
	return fallback
}

func cleanMarkdownInline(s string) string {
	s = markdownLinkRE.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	return strings.TrimSpace(s)
}

var failTestNameRE = regexp.MustCompile(`---\s*FAIL:\s*([A-Za-z0-9_./-]+)`)

func buildFailFixTitle(stem string, touched []string, errLine string) string {
	scope := ""
	if len(touched) > 0 {
		dir := path.Dir(touched[0])
		if dir != "." && dir != "" {
			scope = " (" + dir + ")"
		} else {
			scope = " (" + touched[0] + ")"
		}
	}
	if m := failTestNameRE.FindStringSubmatch(errLine); len(m) == 2 && m[1] != "" {
		return smartTruncate(stem+": "+m[1]+scope, maxDraftTitleRunes)
	}
	if scope != "" {
		return smartTruncate("Fix "+stem+" failure"+scope, maxDraftTitleRunes)
	}
	if errLine != "" {
		return smartTruncate(stem+": "+strings.TrimRight(errLine, ":："), maxDraftTitleRunes)
	}
	return smartTruncate("Fix "+stem+" failure", maxDraftTitleRunes)
}

func extractCorrectionTitle(text string) string {
	line := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")[0]
	line = strings.TrimSpace(line)
	for _, sep := range []string{"。", "！", "!", ". ", "；", ";"} {
		if idx := strings.Index(line, sep); idx >= 8 {
			line = line[:idx]
			break
		}
	}
	return smartTruncate(line, maxDraftTitleRunes)
}

func extractPathsFromText(text string) []string {
	var out []string
	for _, raw := range strings.Fields(text) {
		for _, tok := range strings.Split(raw, ",") {
			tok = strings.Trim(tok, "`\"'(),:;!?[]{}<>")
			if strings.ContainsAny(tok, "'\"`") {
				continue
			}
			if idx := strings.Index(tok, ":"); idx > 1 && !strings.Contains(tok[:idx], " ") {
				// Strip trailing :line:col (e.g. internal/view/chat.go:42:10).
				tok = tok[:idx]
			}
			if len(tok) < 3 || len(tok) > 160 || strings.HasPrefix(tok, "http://") || strings.HasPrefix(tok, "https://") {
				continue
			}
			if strings.Contains(tok, "/") && hasSourceExtension(tok) {
				out = append(out, tok)
			}
		}
	}
	return out
}

func hasSourceExtension(p string) bool {
	ext := strings.ToLower(path.Ext(p))
	switch ext {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".swift", ".kt", ".java", ".c", ".cpp", ".h", ".md", ".json", ".yaml", ".yml", ".toml", ".sh", ".sql", ".css", ".html":
		return true
	default:
		return false
	}
}

func normalizeRepoPath(project, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if filepath.IsAbs(p) && project != "" {
		rel, err := filepath.Rel(project, filepath.Clean(p))
		if err != nil || strings.HasPrefix(rel, "..") {
			return ""
		}
		p = rel
	}
	p = strings.TrimPrefix(filepath.ToSlash(p), "./")
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "..") {
		return ""
	}
	return p
}

func inferPathGlobs(relFiles []string) []string {
	if len(relFiles) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	var out []string
	for _, f := range relFiles {
		dir := path.Dir(f)
		glob := f
		if dir != "." && dir != "" {
			glob = dir + "/**"
		}
		if _, ok := seen[glob]; !ok {
			seen[glob] = struct{}{}
			out = append(out, glob)
			if len(out) >= 3 {
				break
			}
		}
	}
	return out
}

func inferFailFixTags(stem string, touched []string) []string {
	var tags []string
	seen := map[string]struct{}{}
	addTag := func(t string) {
		t = strings.TrimSpace(strings.ToLower(t))
		if t == "" || t == "." || t == "/" {
			return
		}
		if _, ok := seen[t]; ok {
			return
		}
		seen[t] = struct{}{}
		tags = append(tags, t)
	}
	if parts := strings.Fields(stem); len(parts) > 0 {
		addTag(parts[0])
	}
	for _, f := range touched {
		addTag(path.Base(path.Dir(f)))
		if len(tags) >= 4 {
			break
		}
	}
	return tags
}

func stableDetectorFingerprint(kind, a, b string) string {
	norm := func(s string) string {
		return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
	}
	sum := sha1.Sum([]byte(kind + "\n" + norm(a) + "\n" + norm(b)))
	return hex.EncodeToString(sum[:8])
}

func truncateRunes(s string, maxLen int) string {
	return smartTruncate(s, maxLen)
}

// smartTruncate shortens s to at most maxLen runes while avoiding ugly mid-word
// cuts, unclosed inline backticks, or dangling trailing punctuation.
func smartTruncate(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	if maxLen <= 1 {
		return string(r[:maxLen])
	}

	// Prefer a natural sentence end within the latter part of the budget.
	minSentence := maxLen * 60 / 100
	for i := maxLen; i >= minSentence; i-- {
		switch r[i-1] {
		case '。', '！', '？', '；':
			return strings.TrimSpace(string(r[:i]))
		case '.', '!', '?', ';':
			if i == len(r) || r[i] == ' ' {
				return strings.TrimSpace(string(r[:i]))
			}
		}
	}

	// Otherwise prefer breaking at whitespace or a gentle delimiter so words
	// and flags are not chopped in half.
	cut := maxLen
	minBreak := maxLen * 65 / 100
	for i := maxLen; i >= minBreak; i-- {
		ch := r[i-1]
		if ch == ' ' || ch == '\t' || ch == ',' || ch == '，' || ch == '、' {
			cut = i - 1
			break
		}
	}

	out := strings.TrimRight(string(r[:cut]), " \t,:;：，、-([`")
	// Avoid leaving an unclosed inline code backtick.
	if strings.Count(out, "`")%2 == 1 {
		if idx := strings.LastIndex(out, "`"); idx >= 0 {
			out = strings.TrimRight(out[:idx], " \t,:;：，、-([")
		}
	}
	if out == "" {
		out = strings.TrimSpace(string(r[:maxLen]))
	}
	return out + "…"
}

// isEditItem reports whether a tool item changed files: a tool named for
// editing, or a file change as Codex reports one (its title the changed
// paths, its text their diff).
func isEditItem(it agent.Item) bool {
	return isEditToolTitle(it.Title) || isFileChangeItem(it)
}

// isFileChangeItem reports whether it looks like a file change with no tool
// name in its title: every part of the title a path, and the text a diff
// (hunks, or the added lines of a new file).
func isFileChangeItem(it agent.Item) bool {
	title := strings.TrimSpace(it.Title)
	text := strings.TrimSpace(it.Text)
	if title == "" || text == "" {
		return false
	}
	for _, part := range strings.Split(title, ",") {
		part = strings.TrimSpace(part)
		if part == "" || strings.ContainsAny(part, " \t") {
			return false
		}
		if !strings.Contains(part, "/") && path.Ext(part) == "" {
			return false
		}
	}
	if strings.Contains(text, "@@ ") {
		return true
	}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if line != "" && !strings.HasPrefix(line, "+") {
			return false
		}
	}
	return true
}

// invocation is a command's targets and its test filters, past its stem.
type invocation struct {
	targets []string
	filters map[string]string
}

// testFilters are flags that run only part of what the command covers.
var testFilters = map[string]string{
	"-run": "-run", "--run": "-run", "-skip": "-skip", "--skip": "-skip",
	"-k": "-k", "--grep": "--grep", "-g": "--grep", "-t": "-t",
	"--testNamePattern": "-t", "--test-name-pattern": "-t", "--filter": "--filter", "-m": "-m",
}

// valueFlags take the next word as their value.
var valueFlags = map[string]bool{
	"-timeout": true, "-count": true, "-tags": true, "-p": true, "-parallel": true,
	"-coverprofile": true, "-o": true, "-C": true, "-exec": true, "--config": true,
}

func parseInvocation(title string) invocation {
	inv := invocation{filters: map[string]string{}}
	fields := strings.Fields(unwrapShellCommand(stripToolPrefix(title)))
	i := skipLeadingEnv(fields)
	i += len(strings.Fields(commandStem(title)))
	for ; i < len(fields); i++ {
		f := fields[i]
		if f == "&&" || f == "||" || f == ";" || f == "|" {
			break // only the command itself
		}
		if !strings.HasPrefix(f, "-") {
			inv.targets = append(inv.targets, f)
			continue
		}
		name, value, hasValue := strings.Cut(f, "=")
		if canon, ok := testFilters[name]; ok {
			if !hasValue && i+1 < len(fields) {
				i++
				value = fields[i]
			}
			inv.filters[canon] = value
			continue
		}
		if valueFlags[name] && !hasValue && i+1 < len(fields) {
			i++
		}
	}
	return inv
}

// verifies reports whether the passing command checks all the failing one
// did: every target it failed on, the same or within a broader pattern
// (./...), and no test filter it did not have.
func verifies(fail, pass string) bool {
	f, p := parseInvocation(fail), parseInvocation(pass)
	for name, value := range p.filters {
		if fv, ok := f.filters[name]; !ok || fv != value {
			return false
		}
	}
	failTargets := f.targets
	if len(failTargets) == 0 {
		failTargets = []string{"."}
	}
	passTargets := p.targets
	if len(passTargets) == 0 {
		passTargets = []string{"."}
	}
	for _, t := range failTargets {
		if !slices.ContainsFunc(passTargets, func(pt string) bool { return targetCovers(pt, t) }) {
			return false
		}
	}
	return true
}

// targetCovers reports whether target p takes in target t.
func targetCovers(p, t string) bool {
	norm := func(s string) string {
		s = strings.TrimPrefix(s, "./")
		s = strings.TrimSuffix(s, "/")
		if s == "" {
			return "."
		}
		return s
	}
	np, nt := norm(p), norm(t)
	if np == nt {
		return true
	}
	if base, ok := strings.CutSuffix(np, "..."); ok {
		base = strings.TrimSuffix(base, "/")
		if base == "" || base == "." {
			return true
		}
		return nt == base || strings.HasPrefix(nt, base+"/")
	}
	// A bare directory is not taken to cover what lies under it: for Go
	// it names one package only.
	return false
}

// checksFailure reports whether pass checks the kind of failure fail was.
// A test that failed its assertions is checked only by running tests again
// (over its targets, which verifies sees to): a build, a test binary only
// compiled, tests only listed, or a run that selected no test never ran it.
// When that is not certain the success is passed over, and no "fixed"
// draft is made from it. Other failures (as a build failing to compile)
// are checked by any related build or test command that succeeds.
//
// Output that shows a failure wins over the process's success (a test run
// piped through tee exits 0 though its tests failed).
func checksFailure(fail, pass agent.Item) bool {
	if showsFailure(pass.Text) {
		return false
	}
	if !isTestAssertionFailure(fail) {
		return true
	}
	return runsTests(fail, pass)
}

var (
	// failedCount matches a summary counting failures ("1 failed", "2
	// failing", "3 errors"); a count of 0 is none.
	failedCount = regexp.MustCompile(`(?i)\b(\d+)\s+(?:tests?\s+)?(?:failed|failing|failures?|errors?)\b`)
	// passedCount matches a summary counting tests that passed ("10
	// passed", "5 passing", "10 tests passed").
	passedCount = regexp.MustCompile(`(?i)\b(\d+)\s+(?:tests?\s+)?(?:passed|passing)\b`)
)

// showsFailure reports whether a test run's output says something failed:
// a Go "--- FAIL" or "FAIL" result line, a pytest "FAILED" line, or a
// summary counting at least one failure.
func showsFailure(out string) bool {
	for _, line := range outputLines(out) {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "--- FAIL") || t == "FAIL" || strings.HasPrefix(t, "FAIL\t") ||
			strings.HasPrefix(t, "FAIL ") || strings.HasPrefix(t, "FAILED ") {
			return true
		}
	}
	return anyCount(failedCount, out)
}

// anyCount reports whether re finds a count above zero in out.
func anyCount(re *regexp.Regexp, out string) bool {
	for _, m := range re.FindAllStringSubmatch(out, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return true
		}
	}
	return false
}

func outputLines(out string) []string {
	return strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
}

// testFailureMarkers show tests that ran and failed, not a build that did.
var testFailureMarkers = []string{
	"--- fail:", "assertionerror", "assertion failed", "assert.", "expected:", "✕", "✗", " failing", "failed tests", "failures:",
}

// isTestAssertionFailure reports whether a failed test command ran its
// tests and some failed (rather than failing to build them).
func isTestAssertionFailure(it agent.Item) bool {
	if !isTestStem(commandStem(it.Title)) {
		return false
	}
	low := strings.ToLower(it.Text)
	for _, m := range testFailureMarkers {
		if strings.Contains(low, m) {
			return true
		}
	}
	return false
}

func isTestStem(stem string) bool {
	for _, kw := range []string{"test", "jest", "vitest", "mocha"} {
		if strings.Contains(stem, kw) {
			return true
		}
	}
	return false
}

// noRunFlags make a test command build, list or skip its tests, not run
// them.
var noRunFlags = map[string]bool{
	"-list": true, "--list": true, "--collect-only": true, "--co": true,
	"--listTests": true, "--list-tests": true, "--no-run": true,
}

// runsTests reports whether a successful command certainly ran the tests
// that failed in fail: a test command with no flag that only builds or
// lists them and no filter that selects none, whose output shows them run.
// For Go, that is an "ok" line for each package the failure was in that
// does not say "[no tests to run]" (packages with "[no test files]" have
// no test that could have failed, and other packages say nothing about
// it); with the package unknown, every "ok" line must have run tests. For
// other tools, a summary counting tests passed. Output not understood is
// no evidence.
func runsTests(fail, it agent.Item) bool {
	stem := commandStem(it.Title)
	if !isTestStem(stem) {
		return false
	}
	for _, f := range strings.Fields(stripToolPrefix(it.Title)) {
		name, _, _ := strings.Cut(f, "=")
		if noRunFlags[name] || name == "-c" && strings.HasPrefix(stem, "go ") { // go test -c only compiles
			return false
		}
	}
	for _, v := range parseInvocation(it.Title).filters {
		if v := strings.Trim(v, `'"`); v == "^$" || v == "" {
			return false
		}
	}
	if strings.HasPrefix(stem, "go ") {
		return goRanFailedPackages(fail.Text, it.Text)
	}
	return anyCount(passedCount, it.Text)
}

// goRanFailedPackages reads Go test output: whether every package of the
// failure has an "ok" line that ran tests.
func goRanFailedPackages(failOut, passOut string) bool {
	type result struct {
		pkg string
		ran bool
	}
	var oks []result
	for _, line := range outputLines(passOut) {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "ok" {
			oks = append(oks, result{pkg: f[1], ran: !strings.Contains(line, "[no tests to run]")})
		}
	}
	if len(oks) == 0 {
		return false
	}
	targets := goFailedPackages(failOut)
	if len(targets) == 0 {
		for _, r := range oks {
			if !r.ran {
				return false // it may be the package that failed
			}
		}
		return true
	}
	for _, target := range targets {
		if !slices.ContainsFunc(oks, func(r result) bool { return r.ran && samePackage(r.pkg, target) }) {
			return false
		}
	}
	return true
}

// goFailedPackages are the packages a Go test failure names: its "FAIL
// <package>" lines, or else the directories of the _test.go files it cites.
func goFailedPackages(out string) []string {
	var pkgs []string
	for _, line := range outputLines(out) {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "FAIL" && !strings.HasPrefix(f[1], "[") {
			pkgs = append(pkgs, f[1])
		}
	}
	if len(pkgs) > 0 {
		return pkgs
	}
	seen := map[string]bool{}
	for _, p := range extractPathsFromText(out) {
		if strings.HasSuffix(p, "_test.go") {
			dir := path.Dir(filepath.ToSlash(p))
			if !seen[dir] {
				seen[dir] = true
				pkgs = append(pkgs, dir)
			}
		}
	}
	return pkgs
}

// samePackage reports whether import path pkg is the package target names:
// the same import path, or the directory it ends in.
func samePackage(pkg, target string) bool {
	target = strings.TrimSuffix(strings.TrimPrefix(target, "./"), "/")
	return pkg == target || strings.HasSuffix(pkg, "/"+target)
}

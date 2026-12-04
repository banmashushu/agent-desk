package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"agent-desk/internal/store"
)

const (
	maxKBFiles           = 200
	maxKBFileSize        = 64 * 1024
	maxSessionCtxRunes   = 1400
	maxSessionEntryRunes = 240
)

// LoadMarkdownKB reads Markdown knowledge base notes with optional YAML
// frontmatter from rootDir (e.g. <repo>/.agent-desk/kb or ~/.agent-desk/kb).
func LoadMarkdownKB(rootDir, project string, scope MemoryScope) []MemoryEntry {
	rootDir = strings.TrimSpace(rootDir)
	if rootDir == "" {
		return nil
	}
	info, err := os.Stat(rootDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	var out []MemoryEntry
	_ = filepath.WalkDir(rootDir, func(full string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		rel, err := filepath.Rel(rootDir, full)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." {
				if strings.HasPrefix(d.Name(), ".") || strings.Count(relSlash, "/") >= 3 {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if len(out) >= maxKBFiles {
			return filepath.SkipAll
		}
		name := d.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".md") {
			return nil
		}
		upper := strings.ToUpper(name)
		if upper == "INDEX.MD" || upper == "README.MD" {
			return nil
		}
		fi, err := d.Info()
		if err != nil || fi.Size() == 0 || fi.Size() > maxKBFileSize {
			return nil
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			return nil
		}
		entry, ok := parseMarkdownKBEntry(string(raw), relSlash, full, project, scope, fi.ModTime())
		if ok {
			out = append(out, entry)
		}
		return nil
	})
	return out
}

func parseMarkdownKBEntry(raw, relSlash, fullPath, project string, scope MemoryScope, modTime time.Time) (MemoryEntry, bool) {
	fm, body := splitYAMLFrontmatter(raw)
	body = strings.TrimSpace(body)
	if body == "" {
		return MemoryEntry{}, false
	}

	title := fm.title
	if title == "" {
		// Try first markdown heading.
		lines := strings.Split(body, "\n")
		if len(lines) > 0 && strings.HasPrefix(strings.TrimSpace(lines[0]), "#") {
			title = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(lines[0]), "#"))
			body = strings.TrimSpace(strings.Join(lines[1:], "\n"))
		}
	}
	if title == "" {
		base := strings.TrimSuffix(path.Base(relSlash), path.Ext(relSlash))
		title = strings.ReplaceAll(strings.ReplaceAll(base, "-", " "), "_", " ")
	}
	if body == "" {
		body = title
	}

	cat := normalizeCategory(fm.category)
	if cat == "" {
		cat = inferCategoryFromPath(relSlash)
	}
	src := fm.source
	if src == "" {
		if scope == MemoryScopeGlobal {
			src = "kb:~/.agent-desk/kb/" + relSlash
		} else {
			src = "kb:.agent-desk/kb/" + relSlash
		}
	}
	updatedAt := modTime.UTC()
	if fm.updatedAt != "" {
		if parsed, err := time.Parse(time.RFC3339, fm.updatedAt); err == nil {
			updatedAt = parsed.UTC()
		}
	}

	e := MemoryEntry{
		ID:          "kb:" + relSlash,
		Project:     project,
		Scope:       scope,
		Status:      MemoryStatusActive,
		Category:    cat,
		Title:       strings.TrimSpace(title),
		Content:     body,
		Source:      src,
		Paths:       normalizeStringSlice(fm.paths),
		Tags:        normalizeStringSlice(fm.tags),
		Pinned:      fm.pinned,
		Fingerprint: MemoryFingerprint(cat, title, body),
		UpdatedAt:   updatedAt,
		FilePath:    fullPath,
	}
	return e, true
}

type kbFrontmatter struct {
	title     string
	category  string
	source    string
	updatedAt string
	pinned    bool
	paths     []string
	tags      []string
}

func splitYAMLFrontmatter(raw string) (kbFrontmatter, string) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(raw, "---\n") {
		return kbFrontmatter{}, raw
	}
	rest := raw[4:]
	end := strings.Index(rest, "\n---\n")
	endLen := 5
	if end < 0 {
		if strings.HasSuffix(rest, "\n---") {
			end = len(rest) - 4
			endLen = 4
		} else {
			return kbFrontmatter{}, raw
		}
	}
	header := rest[:end]
	body := rest[end+endLen:]

	var fm kbFrontmatter
	var activeList string
	for _, line := range strings.Split(header, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") && activeList != "" {
			val := trimYAMLQuotes(strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
			if val != "" {
				switch activeList {
				case "paths":
					fm.paths = append(fm.paths, val)
				case "tags":
					fm.tags = append(fm.tags, val)
				}
			}
			continue
		}
		activeList = ""
		k, v, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		switch key {
		case "title":
			fm.title = trimYAMLQuotes(val)
		case "category":
			fm.category = trimYAMLQuotes(val)
		case "source":
			fm.source = trimYAMLQuotes(val)
		case "updatedat", "updated_at", "updated":
			fm.updatedAt = trimYAMLQuotes(val)
		case "pinned", "core":
			fm.pinned = strings.EqualFold(val, "true") || val == "1" || strings.EqualFold(val, "yes")
		case "paths", "globs":
			if val == "" {
				activeList = "paths"
			} else {
				fm.paths = append(fm.paths, parseYAMLInlineList(val)...)
			}
		case "tags", "keywords":
			if val == "" {
				activeList = "tags"
			} else {
				fm.tags = append(fm.tags, parseYAMLInlineList(val)...)
			}
		}
	}
	return fm, body
}

func trimYAMLQuotes(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func parseYAMLInlineList(val string) []string {
	val = strings.TrimSpace(val)
	if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
		val = val[1 : len(val)-1]
	}
	if strings.TrimSpace(val) == "" {
		return nil
	}
	parts := strings.Split(val, ",")
	var out []string
	for _, p := range parts {
		item := trimYAMLQuotes(p)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func normalizeCategory(s string) MemoryCategory {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "architecture", "arch", "design":
		return MemoryCategoryArchitecture
	case "build", "test", "build-test", "ci":
		return MemoryCategoryBuildTest
	case "convention", "conventions", "style", "rule", "rules":
		return MemoryCategoryConvention
	case "pitfall", "pitfalls", "bug", "gotcha", "gotchas":
		return MemoryCategoryPitfall
	default:
		return ""
	}
}

func inferCategoryFromPath(relSlash string) MemoryCategory {
	dir := strings.ToLower(path.Dir(relSlash))
	for _, seg := range strings.Split(dir, "/") {
		if cat := normalizeCategory(seg); cat != "" {
			return cat
		}
	}
	return MemoryCategoryPitfall
}

// ExportProjectKB writes all active memories for projectDir into Git-friendly
// Markdown files under <projectDir>/.agent-desk/kb/<category>/<slug>.md plus
// an INDEX.md summary.
func (s *MemoryStore) ExportProjectKB(projectDir string) (int, error) {
	projectDir = cleanProjectPath(projectDir)
	if projectDir == "" {
		return 0, errors.New("memory: project directory is required")
	}
	entries := s.ListForProject(projectDir)
	kbRoot := filepath.Join(projectDir, ".agent-desk", "kb")
	if err := os.MkdirAll(kbRoot, 0o755); err != nil {
		return 0, err
	}

	written := 0
	var indexLines []string
	indexLines = append(indexLines, "# Project Knowledge Base", "", "_Managed by Agent Desk. Commit `.agent-desk/kb/` to share pitfalls, architecture notes, and conventions across your team and all AI coding agents._", "")

	usedSlugs := map[string]int{}
	for _, e := range entries {
		catDir := string(e.Category)
		if catDir == "" {
			catDir = string(MemoryCategoryPitfall)
		}
		var rel, full string
		if e.FilePath != "" {
			if existingRel, err := filepath.Rel(kbRoot, e.FilePath); err == nil && !strings.HasPrefix(existingRel, "..") {
				rel = filepath.ToSlash(existingRel)
				full = e.FilePath
			}
		}
		if rel == "" {
			slug := slugifyKBTitle(e.Title)
			key := catDir + "/" + slug
			usedSlugs[key]++
			if usedSlugs[key] > 1 {
				slug = fmt.Sprintf("%s-%d", slug, usedSlugs[key])
			}
			rel = path.Join(catDir, slug+".md")
			full = filepath.Join(kbRoot, filepath.FromSlash(rel))
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return written, err
		}
		content := renderMarkdownKBFile(e)
		if err := store.WriteFileAtomic(full, []byte(content)); err != nil {
			return written, err
		}
		written++
		pin := ""
		if e.Pinned {
			pin = " [CORE]"
		}
		indexLines = append(indexLines, fmt.Sprintf("- [%s](%s)%s — `%s`", e.Title, rel, pin, catDir))
	}
	if len(entries) == 0 {
		indexLines = append(indexLines, "_No active knowledge entries yet._")
	}
	indexContent := strings.Join(indexLines, "\n") + "\n"
	if err := store.WriteFileAtomic(filepath.Join(kbRoot, "INDEX.md"), []byte(indexContent)); err != nil {
		return written, err
	}
	return written, nil
}

func renderMarkdownKBFile(e MemoryEntry) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "title: %q\n", e.Title)
	fmt.Fprintf(&b, "category: %s\n", e.Category)
	if e.Pinned {
		b.WriteString("pinned: true\n")
	}
	if len(e.Paths) > 0 {
		b.WriteString("paths:\n")
		for _, p := range e.Paths {
			fmt.Fprintf(&b, "  - %q\n", p)
		}
	}
	if len(e.Tags) > 0 {
		b.WriteString("tags:\n")
		for _, t := range e.Tags {
			fmt.Fprintf(&b, "  - %q\n", t)
		}
	}
	if e.Source != "" {
		fmt.Fprintf(&b, "source: %q\n", e.Source)
	}
	if !e.UpdatedAt.IsZero() {
		fmt.Fprintf(&b, "updatedAt: %s\n", e.UpdatedAt.UTC().Format(time.RFC3339))
	}
	b.WriteString("---\n\n")
	b.WriteString(strings.TrimSpace(e.Content))
	b.WriteString("\n")
	return b.String()
}

func slugifyKBTitle(title string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(title)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		case unicode.Is(unicode.Han, r):
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
		if b.Len() >= 48 {
			break
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "note"
	}
	return s
}

// MatchPathGlob matches a workspace-relative path against a glob pattern that
// supports *, ?, ** (zero or more directory segments), and directory prefixes.
func MatchPathGlob(pattern, relPath string) bool {
	pattern = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(pattern)), "./")
	relPath = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(relPath)), "./")
	if pattern == "" || relPath == "" {
		return false
	}
	pattern = strings.TrimSuffix(pattern, "/")
	if !strings.ContainsAny(pattern, "*?[") {
		return relPath == pattern || strings.HasPrefix(relPath, pattern+"/")
	}
	return matchGlobSegments(strings.Split(pattern, "/"), strings.Split(relPath, "/"))
}

func matchGlobSegments(pat, segs []string) bool {
	if len(pat) == 0 {
		return len(segs) == 0
	}
	if pat[0] == "**" {
		// ** matches zero or more path segments.
		if matchGlobSegments(pat[1:], segs) {
			return true
		}
		if len(segs) > 0 {
			return matchGlobSegments(pat, segs[1:])
		}
		return false
	}
	if len(segs) == 0 {
		return false
	}
	ok, err := path.Match(pat[0], segs[0])
	if err != nil || !ok {
		return false
	}
	return matchGlobSegments(pat[1:], segs[1:])
}

// Search ranks active project and global memories by query terms (supporting
// both Latin identifiers and CJK bigrams) and active file path glob matches.
func (s *MemoryStore) Search(project, query string, activePaths []string, limit int) []MemoryEntry {
	if s == nil {
		return nil
	}
	if limit <= 0 {
		limit = 20
	}
	pool := s.activePool(project)
	if len(pool) == 0 {
		return nil
	}

	q := strings.ToLower(strings.TrimSpace(query))
	tokens := tokenizeSearchText(q)
	normPaths := make([]string, 0, len(activePaths))
	for _, p := range activePaths {
		rel := relativizeToProject(project, p)
		if rel != "" {
			normPaths = append(normPaths, rel)
		}
	}

	// No query and no active paths: return sorted active pool.
	if q == "" && len(normPaths) == 0 {
		if len(pool) > limit {
			return pool[:limit]
		}
		return pool
	}

	type scored struct {
		entry MemoryEntry
		score float64
	}
	var ranked []scored
	for _, e := range pool {
		sc := scoreMemoryEntry(e, q, tokens, normPaths)
		if sc <= 0 {
			continue
		}
		if !e.IsGlobal() {
			sc += 1.0
		}
		if e.Pinned {
			sc += 1.5
		}
		ranked = append(ranked, scored{entry: e, score: sc})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		if ranked[i].entry.Pinned != ranked[j].entry.Pinned {
			return ranked[i].entry.Pinned
		}
		return ranked[i].entry.UpdatedAt.After(ranked[j].entry.UpdatedAt)
	})
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	out := make([]MemoryEntry, len(ranked))
	for i, r := range ranked {
		out[i] = r.entry
	}
	return out
}

func (s *MemoryStore) activePool(project string) []MemoryEntry {
	var pool []MemoryEntry
	if strings.TrimSpace(project) != "" {
		pool = append(pool, s.ListForProject(project)...)
	} else {
		pool = append(pool, s.ListForProject("")...)
	}
	globals := s.ListGlobal()
	if len(globals) > 0 {
		pool = mergeKBOverlay(pool, globals)
	}
	sortMemoryEntries(pool)
	return pool
}

func scoreMemoryEntry(e MemoryEntry, q string, tokens []string, activePaths []string) float64 {
	var score float64

	// 1. Path-glob matching against attached/mentioned files.
	if len(activePaths) > 0 && len(e.Paths) > 0 {
		pathScore := 0.0
		for _, fp := range activePaths {
			for _, pat := range e.Paths {
				if MatchPathGlob(pat, fp) {
					pathScore += 10.0
					break
				}
			}
		}
		if pathScore > 20.0 {
			pathScore = 20.0
		}
		score += pathScore
	}

	// 2. Text matching across title, tags, paths, category, and content.
	if q != "" {
		titleL := strings.ToLower(e.Title)
		contentL := strings.ToLower(e.Content)
		catL := strings.ToLower(string(e.Category))
		tagsL := strings.ToLower(strings.Join(e.Tags, " "))
		pathsL := strings.ToLower(strings.Join(e.Paths, " "))

		if strings.Contains(titleL, q) {
			score += 12.0
		}
		if strings.Contains(tagsL, q) {
			score += 8.0
		}
		if strings.Contains(contentL, q) {
			score += 5.0
		}
		if strings.Contains(catL, q) {
			score += 4.0
		}

		for _, tok := range tokens {
			if strings.Contains(titleL, tok) {
				score += 4.0
			}
			if strings.Contains(tagsL, tok) {
				score += 3.0
			}
			if strings.Contains(pathsL, tok) {
				score += 3.0
			}
			if strings.Contains(contentL, tok) {
				score += 1.5
			}
		}
	}
	return score
}

// tokenizeSearchText extracts lowercase Latin/digit terms and CJK bigrams so
// both English code symbols and Chinese natural-language queries match cleanly.
func tokenizeSearchText(text string) []string {
	text = strings.ToLower(strings.TrimSpace(text))
	if text == "" {
		return nil
	}
	seen := map[string]struct{}{}
	var out []string
	add := func(tok string) {
		if tok == "" {
			return
		}
		if _, ok := seen[tok]; ok {
			return
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}

	var latinBuf []rune
	var cjkBuf []rune
	flushLatin := func() {
		if len(latinBuf) >= 2 {
			w := string(latinBuf)
			if !isSearchStopword(w) {
				add(w)
			}
		}
		latinBuf = latinBuf[:0]
	}
	flushCJK := func() {
		if len(cjkBuf) == 1 {
			add(string(cjkBuf))
		} else if len(cjkBuf) >= 2 {
			for i := 0; i < len(cjkBuf)-1; i++ {
				add(string(cjkBuf[i : i+2]))
			}
		}
		cjkBuf = cjkBuf[:0]
	}

	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r):
			flushLatin()
			cjkBuf = append(cjkBuf, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '/':
			flushCJK()
			latinBuf = append(latinBuf, r)
		default:
			flushLatin()
			flushCJK()
		}
	}
	flushLatin()
	flushCJK()
	if len(out) > 24 {
		out = out[:24]
	}
	return out
}

func isSearchStopword(w string) bool {
	switch w {
	case "the", "and", "for", "with", "that", "this", "from", "into", "have", "will", "should", "please", "help", "make", "fix":
		return true
	default:
		return false
	}
}

func relativizeToProject(project, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if project != "" && filepath.IsAbs(p) {
		if rel, err := filepath.Rel(filepath.Clean(project), filepath.Clean(p)); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return strings.TrimPrefix(filepath.ToSlash(p), "./")
}

// extractPathHints scans userText for plausible repo-relative file paths (e.g.
// internal/view/chat.go, package.json) so L1 path-glob matching works even when
// files aren't explicitly attached.
func extractPathHints(userText string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, tok := range strings.Fields(userText) {
		tok = strings.Trim(tok, "`\"'(),:;!?[]{}<>")
		if len(tok) < 3 || len(tok) > 160 || strings.HasPrefix(tok, "http://") || strings.HasPrefix(tok, "https://") {
			continue
		}
		if strings.Contains(tok, "/") || strings.Contains(tok, ".") {
			cleaned := strings.TrimPrefix(filepath.ToSlash(tok), "./")
			if strings.Contains(cleaned, "/") || isLikelyFilename(cleaned) {
				if _, ok := seen[cleaned]; !ok {
					seen[cleaned] = struct{}{}
					out = append(out, cleaned)
				}
			}
		}
	}
	return out
}

func isLikelyFilename(s string) bool {
	ext := strings.ToLower(path.Ext(s))
	switch ext {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".swift", ".kt", ".md", ".json", ".yaml", ".yml", ".toml", ".sh", ".sql", ".css", ".html":
		return true
	default:
		return false
	}
}

// BuildSessionContext constructs a compact, strictly token-budgeted progressive
// disclosure knowledge block (L0 core rules + L1 prompt/path-relevant pitfalls
// + L2 directory index pointer) for injection on Turn 1 of a new session.
// Returns "" when the project and global KB have no active entries.
func (s *MemoryStore) BuildSessionContext(project, userText string, files []string) string {
	if s == nil {
		return ""
	}
	pool := s.activePool(project)
	if len(pool) == 0 {
		return ""
	}

	var activePaths []string
	for _, f := range files {
		if rel := relativizeToProject(project, f); rel != "" {
			activePaths = append(activePaths, rel)
		}
	}
	activePaths = append(activePaths, extractPathHints(userText)...)

	var l0 []MemoryEntry
	included := map[string]struct{}{}
	for _, e := range pool {
		if e.Pinned && len(l0) < 4 {
			l0 = append(l0, e)
			included[e.ID] = struct{}{}
		}
	}

	// L1: top query/path relevant entries not already in L0.
	var l1 []MemoryEntry
	candidates := s.Search(project, userText, activePaths, 6)
	for _, e := range candidates {
		if _, dup := included[e.ID]; dup {
			continue
		}
		if len(l1) >= 3 {
			break
		}
		l1 = append(l1, e)
		included[e.ID] = struct{}{}
	}

	// Fallback: if nothing was pinned and nothing matched the query, surface up
	// to 2 top project entries so small KBs still benefit fresh sessions.
	if len(l0) == 0 && len(l1) == 0 {
		for _, e := range pool {
			if len(l0) >= 2 {
				break
			}
			l0 = append(l0, e)
			included[e.ID] = struct{}{}
		}
	}

	var b strings.Builder
	b.WriteString("<project_knowledge>\n")
	b.WriteString("Key project rules & pitfalls from Agent Desk Knowledge Base (follow automatically):\n")

	var hitIDs []string
	appendSection := func(heading string, entries []MemoryEntry) {
		if len(entries) == 0 {
			return
		}
		b.WriteString(heading + "\n")
		for _, e := range entries {
			line := formatCompactMemoryLine(e)
			if len([]rune(b.String()))+len([]rune(line)) > maxSessionCtxRunes-160 {
				return
			}
			b.WriteString(line)
			hitIDs = append(hitIDs, e.ID)
		}
	}

	appendSection("Core rules:", l0)
	appendSection("Relevant notes:", l1)

	remaining := len(pool) - len(included)
	if remaining > 0 {
		var titles []string
		for _, e := range pool {
			if _, ok := included[e.ID]; ok {
				continue
			}
			titles = append(titles, e.Title)
			if len(titles) >= 4 {
				break
			}
		}
		fmt.Fprintf(&b, "More KB notes (%d more, e.g. %s): call MCP `memory_search` if needed.\n", remaining, strings.Join(titles, ", "))
	}
	b.WriteString("</project_knowledge>")

	if len(hitIDs) > 0 {
		s.RecordHits(hitIDs)
	}
	return b.String()
}

func formatCompactMemoryLine(e MemoryEntry) string {
	body := strings.Join(strings.Fields(strings.TrimSpace(e.Content)), " ")
	runes := []rune(body)
	if len(runes) > maxSessionEntryRunes {
		body = string(runes[:maxSessionEntryRunes]) + "…"
	}
	scopeHint := ""
	if len(e.Paths) > 0 {
		scopeHint = " [" + strings.Join(e.Paths, ", ") + "]"
	}
	return fmt.Sprintf("- [%s] %s%s: %s\n", e.Category, e.Title, scopeHint, body)
}

package view

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
)

const (
	agentDeskFileScheme    = "agentdesk-file://"
	maxReplyCacheEntries   = 400
	maxToolURLCacheEntries = 600
)

type replyLinkCache struct {
	cwd         string
	text        string
	segments    []replySegment
	htmlSnippet string
}

// The caches keep the text they were made from and compare it whole: an
// output rewritten at the same length (a port 5173 becoming 4173) is new.
// The comparison is cheap for the unchanged outputs of later frames, which
// share their bytes with the cached copy.
type toolURLCacheEntry struct {
	text string
	urls []string
}

// toolGroupURLsEntry is what a folded tool burst links to, for the burst
// as it was: how many calls it had and how long their outputs were.
type toolGroupURLsEntry struct {
	ids, texts []string
	urls       []string
}

// scanToolURLs finds the links in a tool's output; tests count its calls.
var scanToolURLs = extractToolURLs

func pruneBySessionPrefix[V any](m map[string]V, live map[string]bool) {
	for k := range m {
		sid, _, ok := strings.Cut(k, "/")
		if !ok || !live[sid] {
			delete(m, k)
		}
	}
}

func (m *Model) cachedToolURLs(key, text string) []string {
	if text == "" {
		return nil
	}
	if c, ok := m.toolURLCache.get(key); ok && c.text == text {
		return c.urls
	}
	urls := scanToolURLs(text)
	m.toolURLCache.put(key, toolURLCacheEntry{text: text, urls: urls})
	return urls
}

// groupToolURLs are the first two distinct links of a tool burst's calls.
// A burst found with no links is not scanned again, call by call, each
// frame: only when one of its calls is another call or has other output.
func (m *Model) groupToolURLs(sessionID, groupKey string, tools []agent.Item) []string {
	var ids, texts []string
	for _, it := range tools {
		if it.Kind == agent.ItemTool {
			ids = append(ids, it.ID)
			texts = append(texts, it.Text)
		}
	}
	if c, ok := m.toolGroupURLs.get(groupKey); ok && slices.Equal(c.ids, ids) && slices.Equal(c.texts, texts) {
		return c.urls
	}
	var urls []string
	seen := map[string]bool{}
	for i, id := range ids {
		if len(urls) >= 2 {
			break
		}
		for _, u := range m.cachedToolURLs(rowKey(sessionID, id), texts[i]) {
			if !seen[u] {
				seen[u] = true
				urls = append(urls, u)
				if len(urls) >= 2 {
					break
				}
			}
		}
	}
	m.toolGroupURLs.put(groupKey, toolGroupURLsEntry{ids: ids, texts: texts, urls: urls})
	return urls
}

func (m *Model) cachedReplyView(key, cwd, text string, streaming bool) (segments []replySegment, htmlSnippet string) {
	if text == "" {
		return nil, ""
	}
	if streaming {
		return parseReplySegments(text, true), ""
	}
	if c, ok := m.replyCache.get(key); ok && c.cwd == cwd && c.text == text {
		return c.segments, c.htmlSnippet
	}
	segs := parseReplySegments(text, false)
	for i := range segs {
		if segs[i].visualize == nil && segs[i].markdown != "" {
			segs[i].markdown = linkifyFileRefs(cwd, segs[i].markdown)
		}
	}
	html := extractHTMLSnippet(text)
	m.replyCache.put(key, replyLinkCache{
		cwd:         cwd,
		text:        text,
		segments:    segs,
		htmlSnippet: html,
	})
	return segs, html
}

// chatWorkspaceRoots returns the ordered, deduplicated list of trusted local
// project roots for chat Markdown image loading and cross-project file links:
// the active session's cwd first, followed by registered Agent Desk projects.
func (m *Model) chatWorkspaceRoots(cwd string) []string {
	var roots []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		p = filepath.Clean(p)
		if !seen[p] {
			seen[p] = true
			roots = append(roots, p)
		}
	}
	add(cwd)
	for _, p := range m.allSidebarProjects() {
		add(p)
	}
	return roots
}

func isChatInlineImageExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".svg":
		return true
	default:
		return false
	}
}

func isLightboxImageExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		return true
	default:
		return false
	}
}

func stripOptionalAngleBrackets(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && s[0] == '<' && s[len(s)-1] == '>' {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func isAbsoluteOrFileURL(raw string) bool {
	s := stripOptionalAngleBrackets(raw)
	if s == "" {
		return false
	}
	if strings.HasPrefix(strings.ToLower(s), "file://") {
		return true
	}
	return filepath.IsAbs(s)
}

// resolveChatLocalImagePath resolves a local image reference safely confined to
// allowlisted brain/artifact roots or trusted workspace/project roots.
// Relative paths are only resolved against roots[0] (the active session cwd);
// secondary registered project roots only accept absolute paths or file:// URLs.
func resolveChatLocalImagePath(roots []string, rawURL string) (string, bool) {
	raw := stripOptionalAngleBrackets(rawURL)
	if raw == "" {
		return "", false
	}
	if imgPath, ok := resolveAllowlistedArtifactImagePath(raw); ok {
		return imgPath, true
	}
	absOrFile := isAbsoluteOrFileURL(raw)
	for i, root := range roots {
		if root == "" {
			continue
		}
		if i > 0 && !absOrFile {
			continue
		}
		full, _, ok := resolvePreviewRelativeFile(root, "", raw)
		if !ok || !isChatInlineImageExt(filepath.Ext(full)) {
			continue
		}
		return full, true
	}
	return "", false
}

// chatMarkdownImageLoader returns a goroutine-safe LoadImage callback for chat
// and artifact Markdown views, confined to allowlisted artifact roots and the
// provided workspace/project roots via previewPath + O_NOFOLLOW.
func chatMarkdownImageLoader(roots []string) func(rawURL string) (ui.ImageSource, error) {
	rootsCopy := slices.Clone(roots)
	return func(rawURL string) (ui.ImageSource, error) {
		full, ok := resolveChatLocalImagePath(rootsCopy, rawURL)
		if !ok {
			return nil, os.ErrNotExist
		}
		isSVG := strings.EqualFold(filepath.Ext(full), ".svg")
		limit := int64(maxPreviewImageBytes)
		if isSVG {
			limit = maxCodePreviewBytes
		}
		data, _, err := readPreviewFile(full, limit)
		if err != nil {
			return nil, err
		}
		if isSVG {
			return ui.ParseSVG(data)
		}
		src, _, _, _, err := decodePreviewBitmap(data, full)
		if err != nil {
			return nil, err
		}
		return src, nil
	}
}

// HandleMarkdownLink handles clicks on Markdown links in assistant replies:
//   - http://, https://, mailto:, tel:: opens embedded Web Preview (or external
//     browser/handler on Cmd+Click).
//   - Allowlisted brain/artifact images and local images inside the session cwd
//     or registered Agent Desk project roots: normal click opens the native
//     image lightbox; Cmd+Click opens externally.
//   - Workspace code files (e.g. internal/view/sidebar.go:45) and files inside
//     registered Agent Desk project roots: normal click opens built-in Code
//     Preview scrolled to the exact line; Cmd+Click opens in the configured
//     external IDE at that exact line.
//   - Allowlisted Markdown artifacts (e.g. ~/.claude/plans/*.md, brain/*.md):
//     opens built-in artifact preview modal (or IDE on Cmd+Click).
//   - Verified existing local HTML files: normal click opens embedded Web
//     Preview; Cmd+Click opens in the external browser.
//   - Out-of-workspace file:// links, non-existent relative paths, and unknown
//     schemes are ignored rather than falling through to Web Preview / external
//     openers.
func (m *Model) HandleMarkdownLink(s agent.Snapshot, rawURL string, external bool) {
	rawURL = stripOptionalAngleBrackets(rawURL)
	if rawURL == "" {
		return
	}
	lower := strings.ToLower(rawURL)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") {
		m.HandleWebTargetClick(rawURL, external)
		return
	}
	roots := m.chatWorkspaceRoots(s.Cwd)
	if imgPath, ok := resolveChatLocalImagePath(roots, rawURL); ok && isLightboxImageExt(filepath.Ext(imgPath)) {
		if external {
			m.openExternalURL((&url.URL{Scheme: "file", Path: filepath.ToSlash(imgPath)}).String())
			return
		}
		m.openImagePreview(imgPath)
		return
	}
	openWorkspaceTarget := func(root, absPath, relPath string, line int, anchor string) {
		if isHTMLFile(absPath) && line == 0 {
			m.HandleWebFileClick(absPath, external)
			return
		}
		if external {
			m.launchEditorAt(absPath, line)
			return
		}
		switch {
		case line > 0:
			m.OpenCodePreviewAtLine(s.ID, root, relPath, line)
		case anchor != "" && isMarkdownFile(absPath):
			m.OpenCodePreviewAtAnchor(s.ID, root, relPath, anchor)
		default:
			m.OpenCodePreview(s.ID, root, relPath)
		}
	}
	if absPath, relPath, line, anchor, ok := resolveMarkdownFileTarget(s.Cwd, rawURL); ok {
		openWorkspaceTarget(s.Cwd, absPath, relPath, line, anchor)
		return
	}
	if isAbsoluteOrFileURL(rawURL) {
		for _, root := range roots {
			if root == "" || root == filepath.Clean(s.Cwd) {
				continue
			}
			if absPath, relPath, line, anchor, ok := resolveMarkdownFileTarget(root, rawURL); ok {
				if _, _, err := previewPath(root, relPath); err != nil {
					continue
				}
				openWorkspaceTarget(root, absPath, relPath, line, anchor)
				return
			}
		}
	}
	if artPath, ok := resolveAllowlistedArtifactPath(rawURL); ok {
		if external {
			m.launchEditorAt(artPath, 0)
			return
		}
		m.OpenArtifactPreview(s.ID, artPath)
		return
	}
	if htmlPath, ok := resolveVerifiedLocalHTMLPath(s.Cwd, rawURL); ok {
		m.HandleWebFileClick(htmlPath, external)
		return
	}
	// Intentionally ignore out-of-workspace file:// links, missing relative
	// paths, and unknown schemes rather than falling through to Web Preview.
}

func resolveVerifiedLocalHTMLPath(cwd, raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	lower := strings.ToLower(raw)
	var p string
	switch {
	case strings.HasPrefix(lower, "file://"):
		u, err := url.Parse(raw)
		if err != nil {
			return "", false
		}
		p = u.Path
		if len(u.Host) == 2 && u.Host[1] == ':' {
			p = u.Host + p
		} else if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		p = filepath.FromSlash(p)
	case strings.Contains(raw, "://"):
		return "", false
	default:
		s := raw
		if idx := strings.IndexAny(s, "?#"); idx >= 0 {
			s = s[:idx]
		}
		if decoded, err := url.PathUnescape(s); err == nil {
			s = decoded
		}
		p = filepath.FromSlash(strings.TrimSpace(s))
	}
	p = strings.TrimSpace(p)
	if p == "" || !isHTMLFile(p) {
		return "", false
	}
	if !filepath.IsAbs(p) {
		abs, _, ok := resolveWorkspaceFile(cwd, p)
		return abs, ok
	}
	clean := filepath.Clean(p)
	info, err := os.Stat(clean)
	if err != nil || info.IsDir() {
		return "", false
	}
	return clean, true
}

func resolveMarkdownFileTarget(cwd, raw string) (absPath, relPath string, line int, anchor string, ok bool) {
	if cwd == "" || raw == "" {
		return "", "", 0, "", false
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") {
		return "", "", 0, "", false
	}

	var pathPart, parsedAnchor string
	var parsedLine int
	var valid bool
	switch {
	case strings.HasPrefix(raw, agentDeskFileScheme):
		rest := strings.TrimPrefix(raw, agentDeskFileScheme)
		if u, err := url.Parse(rest); err == nil {
			pathPart, parsedLine, parsedAnchor, valid = parseParsedURLRef(u.Path, u.Fragment)
		} else {
			pathPart, parsedLine, parsedAnchor, valid = parseFileRefWithAnchorMode(rest, true)
		}
	case strings.HasPrefix(lower, "file://"):
		u, err := url.Parse(raw)
		if err != nil {
			return "", "", 0, "", false
		}
		p := u.Path
		if len(u.Host) == 2 && u.Host[1] == ':' {
			p = u.Host + p
		} else if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		pathPart, parsedLine, parsedAnchor, valid = parseParsedURLRef(p, u.Fragment)
	default:
		pathPart, parsedLine, parsedAnchor, valid = parseFileRefWithAnchorMode(raw, true)
	}
	if !valid {
		return "", "", 0, "", false
	}
	abs, rel, exists := resolveWorkspaceFile(cwd, pathPart)
	if !exists {
		return "", "", 0, "", false
	}
	return abs, rel, parsedLine, parsedAnchor, true
}

var (
	reInlineCodeSpan = regexp.MustCompile("`([^`\n]{2,220})`")
	reBareFileLine   = regexp.MustCompile(`(^|[\s(（\[【:,，;；])((?:[A-Za-z0-9_.\-]+/)+[A-Za-z0-9_.\-]+\.[A-Za-z0-9]{1,10}(?::\d+(?:[-:]\d+)?|#L\d+(?:-L?\d+)?))`)
	reLineFrag       = regexp.MustCompile(`(?i)^#L(\d+)(?:-L?\d+)?$`)
	reColonLine      = regexp.MustCompile(`:(\d+)(?:[-:]\d+)?$`)
)

// parseFileRef splits a file reference such as "internal/view/chat.go:45",
// "internal/view/chat.go:45-60", "internal/view/chat.go:45:12", or
// "internal/view/chat.go#L45-L50" into its clean file path and starting line.
func parseFileRef(raw string) (filePath string, line int, ok bool) {
	p, ln, _, valid := parseFileRefWithAnchor(raw)
	return p, ln, valid
}

func parseParsedURLRef(decodedPath, decodedFrag string) (filePath string, line int, anchor string, ok bool) {
	s := strings.TrimSpace(decodedPath)
	if s == "" || strings.ContainsAny(s, "\r\n<>\"'") || strings.Contains(s, "://") {
		return "", 0, "", false
	}
	if decodedFrag != "" {
		if m := reLineFrag.FindStringSubmatch("#" + decodedFrag); len(m) == 2 {
			line, _ = strconv.Atoi(m[1])
		} else {
			anchor = decodedFrag
		}
	}
	if line == 0 {
		if m := reColonLine.FindStringSubmatchIndex(s); len(m) == 4 {
			line, _ = strconv.Atoi(s[m[2]:m[3]])
			s = s[:m[0]]
		}
	}
	s = strings.TrimSpace(s)
	if s == "" || strings.HasSuffix(s, "/") {
		return "", 0, "", false
	}
	if !strings.Contains(s, "/") && filepath.Ext(s) == "" {
		return "", 0, "", false
	}
	return s, line, anchor, true
}

func parseFileRefWithAnchor(raw string) (filePath string, line int, anchor string, ok bool) {
	return parseFileRefWithAnchorMode(raw, true)
}

func parseFileRefWithAnchorMode(raw string, unescape bool) (filePath string, line int, anchor string, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n<>\"'") {
		return "", 0, "", false
	}
	if strings.Contains(s, "://") {
		return "", 0, "", false
	}
	if idx := strings.IndexByte(s, '#'); idx >= 0 {
		frag := s[idx:]
		s = s[:idx]
		if m := reLineFrag.FindStringSubmatch(frag); len(m) == 2 {
			line, _ = strconv.Atoi(m[1])
		} else {
			anchor = decodeAnchorFragment(frag, !unescape)
		}
	}
	if line == 0 {
		if m := reColonLine.FindStringSubmatchIndex(s); len(m) == 4 {
			line, _ = strconv.Atoi(s[m[2]:m[3]])
			s = s[:m[0]]
		}
	}
	if unescape {
		if decoded, err := url.PathUnescape(s); err == nil {
			s = decoded
		}
	}
	s = strings.TrimSpace(s)
	if s == "" || strings.HasSuffix(s, "/") {
		return "", 0, "", false
	}
	// Require a file extension or path separator so plain words never match.
	if !strings.Contains(s, "/") && filepath.Ext(s) == "" {
		return "", 0, "", false
	}
	return s, line, anchor, true
}

func resolveWorkspaceFile(cwd, candidate string) (absPath, relPath string, ok bool) {
	if cwd == "" || candidate == "" {
		return "", "", false
	}
	cleanCwd := filepath.Clean(cwd)
	var target string
	if filepath.IsAbs(candidate) {
		cand := relCandidateForAbs(cleanCwd, candidate)
		if cand == "" {
			return "", "", false
		}
		relPath = cand
		target = filepath.Clean(filepath.Join(cleanCwd, filepath.FromSlash(cand)))
	} else {
		relClean := strings.TrimPrefix(filepath.ToSlash(candidate), "./")
		target = filepath.Clean(filepath.Join(cleanCwd, filepath.FromSlash(relClean)))
		rel, err := filepath.Rel(cleanCwd, target)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", "", false
		}
		relPath = filepath.ToSlash(rel)
	}
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		return "", "", false
	}
	return target, relPath, true
}

func formatAgentDeskFileLink(display, relPath string, line int, anchor string) string {
	u := agentDeskFileScheme + (&url.URL{Path: relPath}).EscapedPath()
	switch {
	case line > 0:
		u += fmt.Sprintf("#L%d", line)
	case anchor != "":
		u += "#" + (&url.URL{Fragment: anchor}).EscapedFragment()
	}
	return fmt.Sprintf("[%s](%s)", display, u)
}

// linkifyFileRefs turns verified workspace file references in Markdown replies
// (inline code spans like `internal/view/sidebar.go:45` and bare path:line
// tokens outside fenced code blocks) into clickable agentdesk-file:// links.
func linkifyFileRefs(cwd, md string) string {
	if cwd == "" || md == "" {
		return md
	}
	lines := strings.Split(md, "\n")
	inFence := false
	fenceChar := byte(0)
	changed := false

	for i, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			ch := trimmed[0]
			if !inFence {
				inFence = true
				fenceChar = ch
			} else if ch == fenceChar {
				inFence = false
				fenceChar = 0
			}
			continue
		}
		if inFence || trimmed == "" {
			continue
		}
		next := linkifyLine(cwd, ln)
		if next != ln {
			lines[i] = next
			changed = true
		}
	}
	if !changed {
		return md
	}
	return strings.Join(lines, "\n")
}

func linkifyLine(cwd, line string) string {
	// Skip lines that are already markdown headings or pure link definitions.
	// First rewrite inline `code` spans that are not already inside [...](...).
	var out strings.Builder
	pos := 0
	codeMatches := reInlineCodeSpan.FindAllStringSubmatchIndex(line, -1)
	for _, m := range codeMatches {
		start, end := m[0], m[1]
		token := line[m[2]:m[3]]
		// Write any text before this inline code span, linkifying bare path:line tokens.
		out.WriteString(linkifyBareSegment(cwd, line[pos:start]))
		// Avoid double-wrapping `[`code`](url)`.
		alreadyLinked := start > 0 && line[start-1] == '[' && end < len(line) && strings.HasPrefix(line[end:], "](")
		if !alreadyLinked {
			if p, ln, anchor, ok := parseFileRefWithAnchor(token); ok {
				if _, rel, exists := resolveWorkspaceFile(cwd, p); exists {
					out.WriteString(formatAgentDeskFileLink("`"+token+"`", rel, ln, anchor))
					pos = end
					continue
				}
			}
		}
		out.WriteString(line[start:end])
		pos = end
	}
	out.WriteString(linkifyBareSegment(cwd, line[pos:]))
	return out.String()
}

func linkifyBareSegment(cwd, seg string) string {
	if seg == "" || (!strings.Contains(seg, ":") && !strings.Contains(seg, "#")) {
		return seg
	}
	// Do not touch segments that already contain a markdown link or URL scheme.
	if strings.Contains(seg, "](") || strings.Contains(seg, "://") {
		return seg
	}
	return reBareFileLine.ReplaceAllStringFunc(seg, func(match string) string {
		sub := reBareFileLine.FindStringSubmatch(match)
		if len(sub) != 3 {
			return match
		}
		lead, token := sub[1], sub[2]
		p, ln, ok := parseFileRef(token)
		if !ok || ln <= 0 {
			return match
		}
		if _, rel, exists := resolveWorkspaceFile(cwd, p); exists {
			return lead + formatAgentDeskFileLink(token, rel, ln, "")
		}
		return match
	})
}

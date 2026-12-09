package view

import (
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	mmd "github.com/egoist/mygo/ui/markdown"
	"github.com/lobehub/lobe-mygo/pkg/code"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

type codePreviewKey string

type mdDocLocalState struct {
	opts mmd.Options
	dark bool
	set  bool
}

type mdDocProps struct {
	Key           string
	Cwd           string
	RelPath       string
	Anchor        string
	AnchorVersion uint64
	OnLink        func(href string)
}

var (
	reMDInlineLink = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	reMDHeadingATX = regexp.MustCompile(`^(#{1,4})\s+(.+?)\s*$`)
)

func (st *codePreviewState) ensureMarkdownParsed() ([]frontmatterField, string, []mdHeading) {
	src := st.currentText()
	if st.mdCacheValid && st.mdCacheSrc == src {
		return st.mdFrontmatter, st.mdBody, st.mdHeadings
	}
	fm, body := parseYAMLFrontmatter(src)
	headings := extractMarkdownHeadings(body)
	st.mdCacheSrc = src
	st.mdCacheValid = true
	st.mdFrontmatter = fm
	st.mdBody = body
	st.mdHeadings = headings
	return fm, body, headings
}

// parseYAMLFrontmatter splits a leading YAML frontmatter block (delimited by
// "---" on line 1 and "---" or "..." on a closing line) into displayable key /
// value rows plus the remaining Markdown body. If the block is not valid
// frontmatter (e.g. a document starting with a thematic break), it returns
// (nil, src) unchanged.
func parseYAMLFrontmatter(src string) ([]frontmatterField, string) {
	trimmed := strings.TrimPrefix(src, "\uFEFF")
	var firstLine, rest string
	if i := strings.IndexByte(trimmed, '\n'); i >= 0 {
		firstLine = strings.TrimRight(trimmed[:i], "\r")
		rest = trimmed[i+1:]
	} else {
		return nil, src
	}
	if strings.TrimSpace(firstLine) != "---" {
		return nil, src
	}

	lines := strings.Split(rest, "\n")
	closeIdx := -1
	maxScan := min(len(lines), 120)
	for i := 0; i < maxScan; i++ {
		ln := strings.TrimSpace(strings.TrimRight(lines[i], "\r"))
		if ln == "---" || ln == "..." {
			closeIdx = i
			break
		}
	}
	if closeIdx <= 0 {
		return nil, src
	}

	var fields []frontmatterField
	for _, rawLine := range lines[:closeIdx] {
		line := strings.TrimRight(rawLine, "\r")
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		// Indented list item or continuation value belonging to the previous key.
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(fields) > 0 {
			item := strings.TrimSpace(strings.TrimPrefix(trim, "- "))
			item = unquoteFrontmatterValue(item)
			if item != "" {
				prev := &fields[len(fields)-1]
				if prev.value == "" {
					prev.value = item
				} else {
					prev.value += ", " + item
				}
			}
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			return nil, src
		}
		key := strings.TrimSpace(line[:colon])
		if !isValidFrontmatterKey(key) {
			return nil, src
		}
		val := strings.TrimSpace(line[colon+1:])
		val = formatFrontmatterValue(val)
		fields = append(fields, frontmatterField{key: key, value: val})
	}
	if len(fields) == 0 {
		return nil, src
	}
	body := strings.Join(lines[closeIdx+1:], "\n")
	body = strings.TrimLeft(body, "\r\n")
	return fields, body
}

func isValidFrontmatterKey(k string) bool {
	if k == "" || len(k) > 64 {
		return false
	}
	for _, r := range k {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func formatFrontmatterValue(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || v == "|" || v == ">" || v == "|-" || v == ">-" {
		return ""
	}
	if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
		inner := strings.TrimSpace(v[1 : len(v)-1])
		if inner == "" {
			return ""
		}
		parts := strings.Split(inner, ",")
		cleaned := make([]string, 0, len(parts))
		for _, p := range parts {
			if s := unquoteFrontmatterValue(strings.TrimSpace(p)); s != "" {
				cleaned = append(cleaned, s)
			}
		}
		return strings.Join(cleaned, ", ")
	}
	return unquoteFrontmatterValue(v)
}

func unquoteFrontmatterValue(v string) string {
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}

// extractMarkdownHeadings collects ATX headings (H1-H4) outside fenced code
// blocks, generating slugs compatible with mygo/ui/markdown's Anchor lookup.
func extractMarkdownHeadings(body string) []mdHeading {
	if body == "" {
		return nil
	}
	lines := strings.Split(body, "\n")
	var out []mdHeading
	var fenceChar byte
	fenceLen := 0

	for _, rawLine := range lines {
		ln := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(ln)
		if ch, n := markdownFenceMarker(trimmed); n >= 3 {
			if fenceLen == 0 {
				fenceChar, fenceLen = ch, n
			} else if ch == fenceChar && n >= fenceLen {
				fenceChar, fenceLen = 0, 0
			}
			continue
		}
		if fenceLen > 0 {
			continue
		}
		m := reMDHeadingATX.FindStringSubmatch(trimmed)
		if len(m) != 3 {
			continue
		}
		level := len(m[1])
		text := strings.TrimSpace(m[2])
		// Strip optional closing ATX hashes (e.g. "## Title ##").
		if idx := strings.LastIndex(text, " #"); idx > 0 && strings.Trim(text[idx+1:], "# ") == "" {
			text = strings.TrimSpace(text[:idx])
		}
		plain := stripInlineMarkdown(text)
		if plain == "" {
			continue
		}
		slug := mmd.Slug(plain)
		if slug == "" {
			continue
		}
		out = append(out, mdHeading{level: level, text: plain, slug: slug})
	}
	return out
}

func markdownFenceMarker(trimmed string) (byte, int) {
	if len(trimmed) < 3 {
		return 0, 0
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	return ch, n
}

func stripInlineMarkdown(s string) string {
	s = reMDInlineLink.ReplaceAllString(s, "$1")
	repl := strings.NewReplacer("**", "", "__", "", "~~", "", "`", "", "*", "")
	return strings.TrimSpace(repl.Replace(s))
}

func markdownDocTheme(tk *theme.Tokens) *mmd.Theme {
	th := &mmd.Theme{
		FontSize:         14,
		CodeFont:         "monospace",
		LineHeight:       1.65,
		CodeLineHeight:   1.45,
		Text:             tk.Text,
		Muted:            tk.TextSecondary,
		Link:             tk.InfoText,
		Strong:           tk.Text,
		StrongWeight:     600,
		Code:             tk.Text,
		CodeBackground:   tk.FillSecondary,
		CodeSize:         0.875,
		BlockSpacing:     0.85,
		ItemSpacing:      0.35,
		ListIndent:       1.6,
		QuoteBar:         tk.Border,
		QuoteText:        tk.TextSecondary,
		QuoteBarWidth:    3,
		Alerts:           [5]ui.Color{tk.Info, tk.Success, tk.Purple, tk.Warning, tk.Error},
		Rule:             tk.BorderSecondary,
		TableBorder:      tk.BorderSecondary,
		TableHeader:      tk.FillTertiary,
		TableStripe:      tk.FillQuaternary,
		TableCellPadding: [2]float32{0.85, 0.55},
		Checkbox:         tk.Primary,
	}
	th.Headings = [6]mmd.HeadingStyle{
		{Size: 1.75, Weight: 700, Color: tk.Text, Top: 0.9, Bottom: 0.55, Rule: true},
		{Size: 1.40, Weight: 700, Color: tk.Text, Top: 1.15, Bottom: 0.45, Rule: true},
		{Size: 1.18, Weight: 650, Color: tk.Text, Top: 1.0, Bottom: 0.40},
		{Size: 1.05, Weight: 600, Color: tk.Text, Top: 0.85, Bottom: 0.30},
		{Size: 0.95, Weight: 600, Color: tk.Text, Top: 0.75, Bottom: 0.25},
		{Size: 0.90, Weight: 600, Color: tk.TextSecondary, Top: 0.70, Bottom: 0.25},
	}
	return th
}

func isSingleLineShortCode(src string) bool {
	src = strings.TrimRight(src, "\n")
	return !strings.Contains(src, "\n") && utf8.RuneCountInString(src) <= 36
}

// resolvePreviewRelativeFile resolves a link or image destination found inside
// a Markdown document at relPath under cwd. It tries resolving relative to the
// document's directory first, then relative to cwd, and enforces workspace
// confinement via previewPath so symlinks and ".." cannot escape cwd.
func resolvePreviewRelativeFile(cwd, currentRel, rawTarget string) (fullPath, relPath string, ok bool) {
	if cwd == "" {
		return "", "", false
	}
	target := strings.TrimSpace(rawTarget)
	if target == "" {
		return "", "", false
	}
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") ||
		strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "javascript:") {
		return "", "", false
	}

	if strings.HasPrefix(lower, "file://") {
		u, err := url.Parse(target)
		if err != nil {
			return "", "", false
		}
		target = u.Path
		if len(u.Host) == 2 && u.Host[1] == ':' {
			target = u.Host + target
		} else if len(target) >= 3 && target[0] == '/' && target[2] == ':' {
			target = target[1:]
		}
	}
	if i := strings.IndexAny(target, "?#"); i >= 0 {
		target = target[:i]
	}
	if decoded, err := url.PathUnescape(target); err == nil {
		target = decoded
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return "", "", false
	}

	candidates := make([]string, 0, 3)
	if filepath.IsAbs(target) {
		if rel, err := filepath.Rel(filepath.Clean(cwd), filepath.Clean(target)); err == nil {
			candidates = append(candidates, filepath.ToSlash(rel))
		}
	} else {
		slashed := filepath.ToSlash(target)
		if strings.HasPrefix(slashed, "/") {
			candidates = append(candidates, strings.TrimPrefix(slashed, "/"))
		} else {
			curDir := path.Dir(filepath.ToSlash(currentRel))
			if curDir != "" && curDir != "." {
				candidates = append(candidates, path.Clean(path.Join(curDir, slashed)))
			}
			candidates = append(candidates, path.Clean(strings.TrimPrefix(slashed, "./")))
		}
	}

	for _, cand := range candidates {
		if cand == "" || cand == "." || cand == ".." || strings.HasPrefix(cand, "../") {
			continue
		}
		full, rel, err := previewPath(cwd, cand)
		if err != nil {
			continue
		}
		info, err := os.Stat(full)
		if err != nil || info.IsDir() {
			continue
		}
		return full, rel, true
	}
	return "", "", false
}

// markdownWorkspaceImageLoader returns a goroutine-safe LoadImage callback that
// loads local workspace images (PNG, JPEG, GIF, WebP, BMP, SVG) safely confined
// within cwd via previewPath + O_NOFOLLOW.
func markdownWorkspaceImageLoader(cwd, relPath string) func(rawURL string) (ui.ImageSource, error) {
	return func(rawURL string) (ui.ImageSource, error) {
		full, _, ok := resolvePreviewRelativeFile(cwd, relPath, rawURL)
		if !ok {
			return nil, os.ErrNotExist
		}
		data, _, err := readPreviewFile(full, maxPreviewImageBytes)
		if err != nil {
			return nil, err
		}
		if strings.EqualFold(filepath.Ext(full), ".svg") {
			return ui.ParseSVG(data)
		}
		src, _, _, _, err := decodePreviewBitmap(data, full)
		if err != nil {
			return nil, err
		}
		return src, nil
	}
}

func splitLinkTargetAndFragment(raw string) (pathPart string, line int, anchor string) {
	s := strings.TrimSpace(raw)
	if i := strings.IndexByte(s, '#'); i >= 0 {
		frag := s[i:]
		s = s[:i]
		if m := reLineFrag.FindStringSubmatch(frag); len(m) == 2 {
			line, _ = strconv.Atoi(m[1])
		} else {
			anchor = strings.TrimPrefix(frag, "#")
		}
	}
	if i := strings.IndexByte(s, '?'); i >= 0 {
		s = s[:i]
	}
	if line == 0 {
		if m := reColonLine.FindStringSubmatchIndex(s); len(m) == 4 {
			line, _ = strconv.Atoi(s[m[2]:m[3]])
			s = s[:m[0]]
		}
	}
	return strings.TrimSpace(s), line, anchor
}

func (m *Model) handlePreviewMarkdownLink(href string, external bool) {
	href = strings.TrimSpace(href)
	if href == "" {
		return
	}
	// Same-document heading anchor link (#section).
	if strings.HasPrefix(href, "#") {
		slug := strings.TrimPrefix(href, "#")
		if decoded, err := url.PathUnescape(slug); err == nil {
			slug = decoded
		}
		if slug != "" {
			m.codePreview.mdAnchor = slug
			m.codePreview.mdAnchorVer++
		}
		return
	}

	lower := strings.ToLower(href)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") {
		m.HandleWebTargetClick(href, external)
		return
	}

	// Workspace file link (resolved relative to current doc, then workspace root).
	pathPart, line, anchor := splitLinkTargetAndFragment(href)
	if full, rel, ok := resolvePreviewRelativeFile(m.codePreview.cwd, m.codePreview.relPath, pathPart); ok {
		if isHTMLFile(full) && line == 0 {
			if !external {
				m.codePreview.open = false
			}
			m.HandleWebFileClick(full, external)
			return
		}
		if external {
			m.launchEditorAt(full, line)
			return
		}
		if decoded, err := url.PathUnescape(anchor); err == nil {
			anchor = decoded
		}
		m.navigateCodePreviewTo(rel, anchor, line)
		return
	}

	// Allowlisted out-of-workspace agent artifact (e.g. ~/.claude/plans/*.md).
	if artPath, ok := resolveAllowlistedArtifactPath(href); ok {
		if external {
			m.launchEditorAt(artPath, 0)
			return
		}
		m.codePreview.open = false
		m.OpenArtifactPreview(m.codePreview.sessionID, artPath)
		return
	}

	// Fallback to session link handler if available.
	if sess, ok := m.session(m.codePreview.sessionID); ok {
		m.HandleMarkdownLink(sess, href, external)
		return
	}
	m.HandleWebTargetClick(href, external)
}

func renderMarkdownDocument(c *ui.Context, tk *theme.Tokens, body string, props mdDocProps) {
	host := ui.Column(c.Key(codePreviewKey("mddoc:" + props.Key))).AlignSelf(ui.Stretch)
	st := ui.Local(host, "mddoc", func() *mdDocLocalState { return &mdDocLocalState{} })
	if !(*st).set || (*st).dark != tk.Dark {
		(*st).opts.Theme = markdownDocTheme(tk)
		(*st).dark = tk.Dark
		(*st).set = true
	}
	o := &(*st).opts
	o.Anchor = props.Anchor
	o.AnchorVersion = props.AnchorVersion
	o.OnLink = props.OnLink
	if props.Cwd != "" {
		o.LoadImage = markdownWorkspaceImageLoader(props.Cwd, props.RelPath)
	} else {
		o.LoadImage = nil
	}
	codeFontSize := o.Theme.FontSize * 0.86
	o.CodeBlock = func(c *ui.Context, b *mmd.CodeBlockView) {
		src := b.Code()
		if isSingleLineShortCode(src) {
			code.Snippet(c, src, code.SnippetProps{Language: b.Language, FontSize: codeFontSize})
			return
		}
		code.Highlighter(c, src, code.HighlighterProps{
			Language:     b.Language,
			FullFeatured: true,
			FontSize:     codeFontSize,
		})
	}
	host.Children(func() {
		mmd.View(c, body, o)
	})
}

func renderFrontmatterCard(c *ui.Context, tk *theme.Tokens, fields []frontmatterField) {
	if len(fields) == 0 {
		return
	}
	ui.Column(c).Gap(6).Padding(10, 14).Margin(0, 0, 14, 0).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.FileText()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
			ui.Text(c, locales.CodePreviewFrontmatter()).FontSize(11).FontWeight(600).TextColor(tk.TextDescription)
		})
		for i, f := range fields {
			ui.Row(c.Key(codePreviewKey("fm:"+strconv.Itoa(i)+":"+f.key))).Gap(10).AlignItems(ui.Start).Children(func() {
				ui.Text(c, f.key).Width(110).Shrink(0).Font("monospace").FontSize(11).FontWeight(600).
					TextColor(tk.TextSecondary).SingleLine()
				val := f.value
				if val == "" {
					val = "—"
				}
				ui.Text(c, val).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.Text).Selectable()
			})
		}
	})
}

func (m *Model) codePreviewMarkdownPane(c *ui.Context, tk *theme.Tokens) {
	fm, body, headings := m.codePreview.ensureMarkdownParsed()
	showOutline := m.codePreview.mdOutlineOpen && len(headings) >= 2 && m.codePreview.mode != previewModeSplit

	ui.Row(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.BgContainer).Clip().Children(func() {
		if showOutline {
			m.codePreviewMarkdownOutline(c, tk, headings)
			ui.Box(c).Width(1).FillHeight().Background(tk.BorderSecondary).Shrink(0)
		}
		ui.Scroll(c.Key(codePreviewKey("md-scroll:"+m.codePreview.fullPath))).
			TrackScroll(&m.codePreview.mdScroll).
			Grow(1).Basis(0).MinWidth(0).MinHeight(0).FillHeight().Padding(18, 24).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(860).Children(func() {
				renderFrontmatterCard(c, tk, fm)
				renderMarkdownDocument(c, tk, body, mdDocProps{
					Key:           m.codePreview.fullPath,
					Cwd:           m.codePreview.cwd,
					RelPath:       m.codePreview.relPath,
					Anchor:        m.codePreview.mdAnchor,
					AnchorVersion: m.codePreview.mdAnchorVer,
					OnLink: func(href string) {
						m.handlePreviewMarkdownLink(href, c.Modifiers()&ui.Super != 0)
					},
				})
			})
		})
	})
}

func (m *Model) codePreviewMarkdownOutline(c *ui.Context, tk *theme.Tokens, headings []mdHeading) {
	ui.Column(c).Width(210).Shrink(0).FillHeight().Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Padding(10, 12, 8, 12).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, lucide.ListTree()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
			ui.Text(c, locales.CodePreviewOutline()).FontSize(11).FontWeight(600).TextColor(tk.TextDescription)
		})
		ui.Box(c).Height(1).FillWidth().Background(tk.BorderSecondary).Shrink(0)
		ui.Scroll(c).TrackScroll(&m.codePreview.mdOutlineScroll).Grow(1).Basis(0).MinHeight(0).Padding(6).Gap(2).Children(func() {
			for i, h := range headings {
				indent := float32(6 + max(h.level-1, 0)*12)
				active := m.codePreview.mdAnchor != "" && strings.EqualFold(m.codePreview.mdAnchor, h.slug)
				row := ui.ButtonBase(c.Key(codePreviewKey("toc:"+strconv.Itoa(i)+":"+h.slug))).
					Label(h.text).Row().FillWidth().Padding(4, 8, 4, indent).
					Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if active {
					row.Background(tk.FillSecondary)
				} else if row.Hovered() {
					row.Background(tk.FillTertiary)
				}
				row.Children(func() {
					col := tk.TextSecondary
					weight := 400
					if h.level == 1 {
						col = tk.Text
						weight = 600
					}
					if active {
						col = tk.Primary
						weight = 600
					}
					ui.Text(c, h.text).Grow(1).MinWidth(0).FontSize(12).FontWeight(weight).TextColor(col).SingleLine()
				})
				if row.Clicked() {
					m.codePreview.mdAnchor = h.slug
					m.codePreview.mdAnchorVer++
				}
			}
		})
	})
}


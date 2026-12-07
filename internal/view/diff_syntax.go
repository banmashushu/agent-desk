package view

import (
	"path/filepath"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

type diffLang uint8

const (
	langNone diffLang = iota
	langGo
	langTS
	langJS
	langPy
	langRust
	langJSON
	langYAML
	langMarkdown
	langShell
	langCSS
	langHTML
	langSQL
	langSwift
	langC
	langCPP
	langJava
)

type diffTokenKind uint8

const (
	tokPlain diffTokenKind = iota
	tokKeyword
	tokString
	tokComment
	tokNumber
	tokType
	tokFunc
)

type diffToken struct {
	start int
	end   int
	kind  diffTokenKind
}

func diffLangForFile(path string) diffLang {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".go":
		return langGo
	case ".ts", ".tsx", ".mts", ".cts":
		return langTS
	case ".js", ".jsx", ".mjs", ".cjs":
		return langJS
	case ".py", ".pyi":
		return langPy
	case ".rs":
		return langRust
	case ".json", ".jsonc":
		return langJSON
	case ".yaml", ".yml":
		return langYAML
	case ".md", ".mdx", ".markdown":
		return langMarkdown
	case ".sh", ".bash", ".zsh":
		return langShell
	case ".css", ".scss", ".less":
		return langCSS
	case ".html", ".htm", ".xml", ".svg":
		return langHTML
	case ".sql":
		return langSQL
	case ".swift":
		return langSwift
	case ".c", ".h":
		return langC
	case ".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx":
		return langCPP
	case ".java":
		return langJava
	}
	base := strings.ToLower(filepath.Base(path))
	switch base {
	case "makefile", ".bashrc", ".zshrc", ".profile":
		return langShell
	}
	return langNone
}

// diffTokenColor maps a syntax token kind to a dark/light-adaptive color
// derived from the active theme tokens.
func diffTokenColor(tk *theme.Tokens, kind diffTokenKind) ui.Color {
	if tk == nil {
		return ui.Color{}
	}
	switch kind {
	case tokKeyword:
		if tk.Purple != (ui.Color{}) {
			return tk.Purple
		}
		return tk.PrimaryText
	case tokString:
		return tk.SuccessText
	case tokComment:
		return tk.TextDescription
	case tokNumber:
		return tk.WarningText
	case tokType:
		if tk.Cyan != (ui.Color{}) {
			return tk.Cyan
		}
		return tk.InfoText
	case tokFunc:
		if tk.InfoText != (ui.Color{}) {
			return tk.InfoText
		}
		return tk.PrimaryText
	default:
		return ui.Color{}
	}
}

// buildDiffSpans combines syntax-highlighted tokens for code with an optional
// leading diff prefix (+/-/space) and an optional intraline changed-span
// highlight [hlFrom, hlTo) within code. Concatenating all returned span texts
// always equals prefix + code byte-for-byte.
func buildDiffSpans(tk *theme.Tokens, lang diffLang, prefix string, prefixColor ui.Color, code string, hlFrom, hlTo int, hlBg ui.Color) []ui.Span {
	var spans []ui.Span
	appendSpan := func(sp ui.Span) {
		if sp.Text == "" {
			return
		}
		if n := len(spans); n > 0 {
			prev := &spans[n-1]
			if prev.Color == sp.Color && prev.Background == sp.Background && prev.Italic == sp.Italic && prev.Radius == sp.Radius {
				prev.Text += sp.Text
				return
			}
		}
		spans = append(spans, sp)
	}

	if prefix != "" {
		appendSpan(ui.Span{Text: prefix, Color: prefixColor})
	}
	if code == "" {
		if len(spans) == 0 {
			return []ui.Span{{Text: ""}}
		}
		return spans
	}

	hasHL := hlTo > hlFrom && hlFrom >= 0 && hlTo <= len(code) && hlBg != (ui.Color{})
	tokens := tokenizeDiffLine(lang, code)
	for _, t := range tokens {
		col := diffTokenColor(tk, t.kind)
		italic := t.kind == tokComment
		emit := func(s, e int, highlighted bool) {
			if e <= s {
				return
			}
			sp := ui.Span{
				Text:   code[s:e],
				Color:  col,
				Italic: italic,
			}
			if highlighted {
				sp.Background = hlBg
				sp.Radius = 2
				// Keep high foreground contrast on intraline highlight pills.
				if t.kind == tokComment && tk != nil {
					sp.Color = tk.Text
				}
			}
			appendSpan(sp)
		}
		if !hasHL || t.end <= hlFrom || t.start >= hlTo {
			emit(t.start, t.end, false)
			continue
		}
		cur := t.start
		if cur < hlFrom {
			emit(cur, hlFrom, false)
			cur = hlFrom
		}
		midEnd := min(t.end, hlTo)
		if cur < midEnd {
			emit(cur, midEnd, true)
			cur = midEnd
		}
		if cur < t.end {
			emit(cur, t.end, false)
		}
	}
	if len(spans) == 0 {
		return []ui.Span{{Text: ""}}
	}
	return spans
}

// tokenizeDiffLine tokenizes a single source line into contiguous,
// non-overlapping byte-range tokens covering [0, len(line)).
func tokenizeDiffLine(lang diffLang, line string) []diffToken {
	if line == "" {
		return nil
	}
	switch lang {
	case langNone:
		return []diffToken{{start: 0, end: len(line), kind: tokPlain}}
	case langJSON:
		return tokenizeJSON(line)
	case langYAML:
		return tokenizeYAML(line)
	case langMarkdown:
		return tokenizeMarkdown(line)
	case langHTML:
		return tokenizeHTML(line)
	case langCSS:
		return tokenizeCSS(line)
	case langShell:
		return tokenizeShell(line)
	case langSQL:
		return tokenizeSQL(line)
	case langPy:
		return tokenizePython(line)
	default:
		return tokenizeCFamily(lang, line)
	}
}

func appendTok(out []diffToken, start, end int, kind diffTokenKind) []diffToken {
	if end <= start {
		return out
	}
	if n := len(out); n > 0 && out[n-1].kind == kind && out[n-1].end == start {
		out[n-1].end = end
		return out
	}
	return append(out, diffToken{start: start, end: end, kind: kind})
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '$'
}

func isIdentPart(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func isDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isHexDigit(b byte) bool {
	return isDigit(b) || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func scanQuoted(s string, i int, quote byte, escape bool) int {
	n := len(s)
	i++ // skip opening quote
	for i < n {
		if escape && s[i] == '\\' && i+1 < n {
			i += 2
			continue
		}
		if s[i] == quote {
			return i + 1
		}
		i++
	}
	return n
}

func scanNumber(s string, i int) int {
	n := len(s)
	if i+1 < n && s[i] == '0' && (s[i+1] == 'x' || s[i+1] == 'X') {
		i += 2
		for i < n && (isHexDigit(s[i]) || s[i] == '_') {
			i++
		}
		return i
	}
	if i+1 < n && s[i] == '0' && (s[i+1] == 'b' || s[i+1] == 'B' || s[i+1] == 'o' || s[i+1] == 'O') {
		i += 2
		for i < n && (isDigit(s[i]) || s[i] == '_') {
			i++
		}
		return i
	}
	for i < n && (isDigit(s[i]) || s[i] == '_') {
		i++
	}
	if i+1 < n && s[i] == '.' && isDigit(s[i+1]) {
		i++
		for i < n && (isDigit(s[i]) || s[i] == '_') {
			i++
		}
	}
	if i < n && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < n && (s[j] == '+' || s[j] == '-') {
			j++
		}
		if j < n && isDigit(s[j]) {
			i = j
			for i < n && (isDigit(s[i]) || s[i] == '_') {
				i++
			}
		}
	}
	// Optional numeric type suffix (e.g. u32, f64, L, f).
	for i < n && ((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z') || isDigit(s[i])) {
		i++
	}
	return i
}

func looksPascalType(word string) bool {
	if len(word) < 2 || word[0] < 'A' || word[0] > 'Z' {
		return false
	}
	hasLower := false
	for i := 1; i < len(word); i++ {
		if word[i] >= 'a' && word[i] <= 'z' {
			hasLower = true
			break
		}
	}
	return hasLower
}

func nextNonSpace(s string, i int) byte {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i < len(s) {
		return s[i]
	}
	return 0
}

func tokenizeCFamily(lang diffLang, s string) []diffToken {
	kw := langKeywords[lang]
	types := langTypes[lang]
	var out []diffToken
	n := len(s)
	i := 0

	// C/C++ preprocessor directive at start of line.
	if lang == langC || lang == langCPP {
		j := 0
		for j < n && (s[j] == ' ' || s[j] == '\t') {
			j++
		}
		if j < n && s[j] == '#' {
			out = appendTok(out, 0, j, tokPlain)
			k := j + 1
			for k < n && (s[k] == ' ' || s[k] == '\t') {
				k++
			}
			for k < n && isIdentPart(s[k]) {
				k++
			}
			out = appendTok(out, j, k, tokKeyword)
			i = k
		}
	}

	for i < n {
		c := s[i]
		// Line comment //
		if c == '/' && i+1 < n && s[i+1] == '/' {
			out = appendTok(out, i, n, tokComment)
			return out
		}
		// Block comment /* ... */
		if c == '/' && i+1 < n && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				out = appendTok(out, i, n, tokComment)
				return out
			}
			out = appendTok(out, i, i+2+end+2, tokComment)
			i = i + 2 + end + 2
			continue
		}
		// Double-quoted string
		if c == '"' {
			end := scanQuoted(s, i, '"', true)
			out = appendTok(out, i, end, tokString)
			i = end
			continue
		}
		// Backtick string (Go raw strings, JS/TS template strings)
		if c == '`' && (lang == langGo || lang == langTS || lang == langJS) {
			end := scanQuoted(s, i, '`', lang != langGo)
			out = appendTok(out, i, end, tokString)
			i = end
			continue
		}
		// Single-quoted string/char (skip Rust lifetimes like 'a or 'static)
		if c == '\'' {
			if lang == langRust && !looksRustCharLiteral(s, i) {
				out = appendTok(out, i, i+1, tokPlain)
				i++
				continue
			}
			end := scanQuoted(s, i, '\'', true)
			out = appendTok(out, i, end, tokString)
			i = end
			continue
		}
		// Annotations / decorators (@Override, @MainActor, @Component)
		if c == '@' && i+1 < n && isIdentStart(s[i+1]) && (lang == langJava || lang == langSwift || lang == langTS || lang == langJS) {
			j := i + 1
			for j < n && isIdentPart(s[j]) {
				j++
			}
			out = appendTok(out, i, j, tokType)
			i = j
			continue
		}
		// Numbers
		if isDigit(c) && (i == 0 || !isIdentPart(s[i-1])) {
			end := scanNumber(s, i)
			out = appendTok(out, i, end, tokNumber)
			i = end
			continue
		}
		// Identifiers
		if isIdentStart(c) {
			j := i + 1
			for j < n && isIdentPart(s[j]) {
				j++
			}
			word := s[i:j]
			kind := tokPlain
			switch {
			case kw[word]:
				kind = tokKeyword
			case types[word]:
				kind = tokType
			case lang == langRust && j < n && s[j] == '!':
				j++
				kind = tokFunc
			case nextNonSpace(s, j) == '(':
				kind = tokFunc
			case looksPascalType(word):
				kind = tokType
			}
			out = appendTok(out, i, j, kind)
			i = j
			continue
		}
		out = appendTok(out, i, i+1, tokPlain)
		i++
	}
	return out
}

func looksRustCharLiteral(s string, i int) bool {
	if i+2 < len(s) && s[i+1] == '\\' {
		return true
	}
	return i+2 < len(s) && s[i+2] == '\''
}

func tokenizePython(s string) []diffToken {
	kw := langKeywords[langPy]
	types := langTypes[langPy]
	var out []diffToken
	n := len(s)
	i := 0
	for i < n {
		c := s[i]
		if c == '#' {
			out = appendTok(out, i, n, tokComment)
			return out
		}
		if c == '@' && i+1 < n && isIdentStart(s[i+1]) {
			j := i + 1
			for j < n && (isIdentPart(s[j]) || s[j] == '.') {
				j++
			}
			out = appendTok(out, i, j, tokType)
			i = j
			continue
		}
		// Prefixed strings: f"...", r'...', b"...", u'...'
		if (c == 'f' || c == 'r' || c == 'b' || c == 'u' || c == 'F' || c == 'R' || c == 'B' || c == 'U') &&
			i+1 < n && (s[i+1] == '"' || s[i+1] == '\'') && (i == 0 || !isIdentPart(s[i-1])) {
			end := scanPyString(s, i+1)
			out = appendTok(out, i, end, tokString)
			i = end
			continue
		}
		if c == '"' || c == '\'' {
			end := scanPyString(s, i)
			out = appendTok(out, i, end, tokString)
			i = end
			continue
		}
		if isDigit(c) && (i == 0 || !isIdentPart(s[i-1])) {
			end := scanNumber(s, i)
			out = appendTok(out, i, end, tokNumber)
			i = end
			continue
		}
		if isIdentStart(c) {
			j := i + 1
			for j < n && isIdentPart(s[j]) {
				j++
			}
			word := s[i:j]
			kind := tokPlain
			switch {
			case kw[word]:
				kind = tokKeyword
			case types[word]:
				kind = tokType
			case nextNonSpace(s, j) == '(':
				kind = tokFunc
			case looksPascalType(word):
				kind = tokType
			}
			out = appendTok(out, i, j, kind)
			i = j
			continue
		}
		out = appendTok(out, i, i+1, tokPlain)
		i++
	}
	return out
}

func scanPyString(s string, i int) int {
	q := s[i]
	if i+2 < len(s) && s[i+1] == q && s[i+2] == q {
		triple := s[i : i+3]
		if end := strings.Index(s[i+3:], triple); end >= 0 {
			return i + 3 + end + 3
		}
		return len(s)
	}
	return scanQuoted(s, i, q, true)
}

func tokenizeJSON(s string) []diffToken {
	var out []diffToken
	n := len(s)
	i := 0
	for i < n {
		c := s[i]
		if c == '/' && i+1 < n && s[i+1] == '/' {
			out = appendTok(out, i, n, tokComment)
			return out
		}
		if c == '"' {
			end := scanQuoted(s, i, '"', true)
			kind := tokString
			if nextNonSpace(s, end) == ':' {
				kind = tokType
			}
			out = appendTok(out, i, end, kind)
			i = end
			continue
		}
		if (c == '-' && i+1 < n && isDigit(s[i+1])) || isDigit(c) {
			start := i
			if c == '-' {
				i++
			}
			end := scanNumber(s, i)
			out = appendTok(out, start, end, tokNumber)
			i = end
			continue
		}
		if isIdentStart(c) {
			j := i + 1
			for j < n && isIdentPart(s[j]) {
				j++
			}
			word := s[i:j]
			kind := tokPlain
			if word == "true" || word == "false" || word == "null" {
				kind = tokKeyword
			}
			out = appendTok(out, i, j, kind)
			i = j
			continue
		}
		out = appendTok(out, i, i+1, tokPlain)
		i++
	}
	return out
}

func tokenizeYAML(s string) []diffToken {
	var out []diffToken
	n := len(s)
	i := 0
	for i < n && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i > 0 {
		out = appendTok(out, 0, i, tokPlain)
	}
	if i < n && s[i] == '#' {
		return appendTok(out, i, n, tokComment)
	}
	// List marker "- "
	if i+1 < n && s[i] == '-' && s[i+1] == ' ' {
		out = appendTok(out, i, i+2, tokPlain)
		i += 2
	}
	// Detect leading YAML key before ":"
	if i < n && s[i] != '"' && s[i] != '\'' && s[i] != '#' {
		colon := strings.IndexByte(s[i:], ':')
		if colon > 0 {
			after := i + colon + 1
			if after == n || s[after] == ' ' || s[after] == '\t' {
				keyText := s[i : i+colon]
				if !strings.ContainsAny(keyText, "#\"'{}[]") {
					out = appendTok(out, i, i+colon, tokType)
					out = appendTok(out, i+colon, after, tokPlain)
					i = after
				}
			}
		}
	}
	for i < n {
		c := s[i]
		if c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return appendTok(out, i, n, tokComment)
		}
		if c == '"' || c == '\'' {
			end := scanQuoted(s, i, c, c == '"')
			out = appendTok(out, i, end, tokString)
			i = end
			continue
		}
		if (c == '-' && i+1 < n && isDigit(s[i+1]) && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t')) ||
			(isDigit(c) && (i == 0 || !isIdentPart(s[i-1]))) {
			start := i
			if c == '-' {
				i++
			}
			end := scanNumber(s, i)
			out = appendTok(out, start, end, tokNumber)
			i = end
			continue
		}
		if isIdentStart(c) {
			j := i + 1
			for j < n && isIdentPart(s[j]) {
				j++
			}
			word := strings.ToLower(s[i:j])
			kind := tokPlain
			if word == "true" || word == "false" || word == "null" || word == "yes" || word == "no" {
				kind = tokKeyword
			}
			out = appendTok(out, i, j, kind)
			i = j
			continue
		}
		out = appendTok(out, i, i+1, tokPlain)
		i++
	}
	return out
}

func tokenizeShell(s string) []diffToken {
	kw := langKeywords[langShell]
	var out []diffToken
	n := len(s)
	i := 0
	for i < n {
		c := s[i]
		if c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return appendTok(out, i, n, tokComment)
		}
		if c == '"' || c == '\'' || c == '`' {
			end := scanQuoted(s, i, c, c != '\'')
			out = appendTok(out, i, end, tokString)
			i = end
			continue
		}
		if c == '$' {
			j := i + 1
			if j < n && s[j] == '{' {
				if closeIdx := strings.IndexByte(s[j+1:], '}'); closeIdx >= 0 {
					j = j + 1 + closeIdx + 1
				} else {
					j = n
				}
			} else if j < n && (isIdentStart(s[j]) || isDigit(s[j]) || s[j] == '?' || s[j] == '@' || s[j] == '*' || s[j] == '#') {
				j++
				for j < n && isIdentPart(s[j]) {
					j++
				}
			}
			out = appendTok(out, i, j, tokType)
			i = j
			continue
		}
		if isDigit(c) && (i == 0 || !isIdentPart(s[i-1])) {
			end := scanNumber(s, i)
			out = appendTok(out, i, end, tokNumber)
			i = end
			continue
		}
		if isIdentStart(c) {
			j := i + 1
			for j < n && isIdentPart(s[j]) {
				j++
			}
			word := s[i:j]
			kind := tokPlain
			if kw[word] {
				kind = tokKeyword
			}
			out = appendTok(out, i, j, kind)
			i = j
			continue
		}
		out = appendTok(out, i, i+1, tokPlain)
		i++
	}
	return out
}

func tokenizeCSS(s string) []diffToken {
	var out []diffToken
	n := len(s)
	i := 0
	for i < n {
		c := s[i]
		if c == '/' && i+1 < n && s[i+1] == '/' {
			return appendTok(out, i, n, tokComment)
		}
		if c == '/' && i+1 < n && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return appendTok(out, i, n, tokComment)
			}
			out = appendTok(out, i, i+2+end+2, tokComment)
			i = i + 2 + end + 2
			continue
		}
		if c == '"' || c == '\'' {
			end := scanQuoted(s, i, c, true)
			out = appendTok(out, i, end, tokString)
			i = end
			continue
		}
		if c == '@' && i+1 < n && isIdentStart(s[i+1]) {
			j := i + 1
			for j < n && (isIdentPart(s[j]) || s[j] == '-') {
				j++
			}
			out = appendTok(out, i, j, tokKeyword)
			i = j
			continue
		}
		if c == '#' && i+1 < n && isHexDigit(s[i+1]) {
			j := i + 1
			for j < n && isHexDigit(s[j]) {
				j++
			}
			out = appendTok(out, i, j, tokNumber)
			i = j
			continue
		}
		if isDigit(c) && (i == 0 || (!isIdentPart(s[i-1]) && s[i-1] != '-')) {
			end := scanNumber(s, i)
			if end < n && s[end] == '%' {
				end++
			}
			out = appendTok(out, i, end, tokNumber)
			i = end
			continue
		}
		if isIdentStart(c) || (c == '-' && i+1 < n && (isIdentStart(s[i+1]) || s[i+1] == '-')) {
			j := i + 1
			for j < n && (isIdentPart(s[j]) || s[j] == '-') {
				j++
			}
			kind := tokPlain
			switch nextNonSpace(s, j) {
			case ':':
				kind = tokType
			case '(':
				kind = tokFunc
			}
			out = appendTok(out, i, j, kind)
			i = j
			continue
		}
		out = appendTok(out, i, i+1, tokPlain)
		i++
	}
	return out
}

func tokenizeHTML(s string) []diffToken {
	var out []diffToken
	n := len(s)
	i := 0
	inTag := false
	for i < n {
		if strings.HasPrefix(s[i:], "<!--") {
			end := strings.Index(s[i+4:], "-->")
			if end < 0 {
				return appendTok(out, i, n, tokComment)
			}
			out = appendTok(out, i, i+4+end+3, tokComment)
			i = i + 4 + end + 3
			continue
		}
		c := s[i]
		if c == '<' {
			inTag = true
			out = appendTok(out, i, i+1, tokPlain)
			i++
			if i < n && (s[i] == '/' || s[i] == '!' || s[i] == '?') {
				out = appendTok(out, i, i+1, tokPlain)
				i++
			}
			j := i
			for j < n && (isIdentPart(s[j]) || s[j] == '-' || s[j] == ':') {
				j++
			}
			if j > i {
				out = appendTok(out, i, j, tokKeyword)
				i = j
			}
			continue
		}
		if c == '>' {
			inTag = false
			out = appendTok(out, i, i+1, tokPlain)
			i++
			continue
		}
		if inTag {
			if c == '"' || c == '\'' {
				end := scanQuoted(s, i, c, false)
				out = appendTok(out, i, end, tokString)
				i = end
				continue
			}
			if isIdentStart(c) {
				j := i + 1
				for j < n && (isIdentPart(s[j]) || s[j] == '-' || s[j] == ':') {
					j++
				}
				kind := tokPlain
				if nextNonSpace(s, j) == '=' {
					kind = tokType
				}
				out = appendTok(out, i, j, kind)
				i = j
				continue
			}
		}
		out = appendTok(out, i, i+1, tokPlain)
		i++
	}
	return out
}

func tokenizeSQL(s string) []diffToken {
	kw := langKeywords[langSQL]
	types := langTypes[langSQL]
	var out []diffToken
	n := len(s)
	i := 0
	for i < n {
		c := s[i]
		if c == '-' && i+1 < n && s[i+1] == '-' {
			return appendTok(out, i, n, tokComment)
		}
		if c == '/' && i+1 < n && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return appendTok(out, i, n, tokComment)
			}
			out = appendTok(out, i, i+2+end+2, tokComment)
			i = i + 2 + end + 2
			continue
		}
		if c == '\'' || c == '"' {
			end := scanQuoted(s, i, c, true)
			out = appendTok(out, i, end, tokString)
			i = end
			continue
		}
		if isDigit(c) && (i == 0 || !isIdentPart(s[i-1])) {
			end := scanNumber(s, i)
			out = appendTok(out, i, end, tokNumber)
			i = end
			continue
		}
		if isIdentStart(c) {
			j := i + 1
			for j < n && isIdentPart(s[j]) {
				j++
			}
			upper := strings.ToUpper(s[i:j])
			kind := tokPlain
			switch {
			case kw[upper]:
				kind = tokKeyword
			case types[upper]:
				kind = tokType
			case nextNonSpace(s, j) == '(':
				kind = tokFunc
			}
			out = appendTok(out, i, j, kind)
			i = j
			continue
		}
		out = appendTok(out, i, i+1, tokPlain)
		i++
	}
	return out
}

func tokenizeMarkdown(s string) []diffToken {
	trimmed := strings.TrimLeftFunc(s, unicode.IsSpace)
	if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
		return []diffToken{{start: 0, end: len(s), kind: tokComment}}
	}
	if strings.HasPrefix(trimmed, "#") {
		return []diffToken{{start: 0, end: len(s), kind: tokKeyword}}
	}
	var out []diffToken
	n := len(s)
	i := 0
	for i < n {
		if s[i] == '`' {
			end := scanQuoted(s, i, '`', false)
			out = appendTok(out, i, end, tokString)
			i = end
			continue
		}
		if s[i] == '[' {
			if closeBr := strings.IndexByte(s[i+1:], ']'); closeBr >= 0 {
				after := i + 1 + closeBr + 1
				if after < n && s[after] == '(' {
					if closeParen := strings.IndexByte(s[after+1:], ')'); closeParen >= 0 {
						out = appendTok(out, i, after, tokFunc)
						out = appendTok(out, after, after+1+closeParen+1, tokString)
						i = after + 1 + closeParen + 1
						continue
					}
				}
			}
		}
		out = appendTok(out, i, i+1, tokPlain)
		i++
	}
	return out
}

func wordSet(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

var langKeywords = map[diffLang]map[string]bool{
	langGo: wordSet(
		"break", "case", "chan", "const", "continue", "default", "defer", "else",
		"fallthrough", "for", "func", "go", "goto", "if", "import", "interface",
		"map", "package", "range", "return", "select", "struct", "switch", "type", "var",
		"true", "false", "nil", "iota",
	),
	langTS: wordSet(
		"abstract", "as", "async", "await", "break", "case", "catch", "class", "const",
		"continue", "debugger", "declare", "default", "delete", "do", "else", "enum",
		"export", "extends", "false", "finally", "for", "from", "function", "get", "if",
		"implements", "import", "in", "infer", "instanceof", "interface", "is", "keyof",
		"let", "module", "namespace", "new", "null", "of", "override", "private",
		"protected", "public", "readonly", "return", "satisfies", "set", "static",
		"super", "switch", "this", "throw", "true", "try", "type", "typeof", "undefined",
		"var", "void", "while", "with", "yield",
	),
	langJS: wordSet(
		"async", "await", "break", "case", "catch", "class", "const", "continue",
		"debugger", "default", "delete", "do", "else", "export", "extends", "false",
		"finally", "for", "from", "function", "get", "if", "import", "in", "instanceof",
		"let", "new", "null", "of", "return", "set", "static", "super", "switch", "this",
		"throw", "true", "try", "typeof", "undefined", "var", "void", "while", "with", "yield",
	),
	langPy: wordSet(
		"False", "None", "True", "and", "as", "assert", "async", "await", "break",
		"class", "continue", "def", "del", "elif", "else", "except", "finally", "for",
		"from", "global", "if", "import", "in", "is", "lambda", "match", "case",
		"nonlocal", "not", "or", "pass", "raise", "return", "try", "while", "with", "yield",
	),
	langRust: wordSet(
		"as", "async", "await", "break", "const", "continue", "crate", "dyn", "else",
		"enum", "extern", "false", "fn", "for", "if", "impl", "in", "let", "loop",
		"match", "mod", "move", "mut", "pub", "ref", "return", "self", "Self", "static",
		"struct", "super", "trait", "true", "type", "unsafe", "use", "where", "while",
	),
	langSwift: wordSet(
		"actor", "as", "async", "await", "break", "case", "catch", "class", "continue",
		"default", "defer", "do", "else", "enum", "extension", "fallthrough", "false",
		"fileprivate", "for", "func", "guard", "if", "import", "in", "init", "inout",
		"internal", "is", "let", "nil", "open", "operator", "private", "protocol",
		"public", "repeat", "rethrows", "return", "self", "Self", "some", "static",
		"struct", "subscript", "super", "switch", "throw", "throws", "true", "try",
		"typealias", "var", "where", "while",
	),
	langC: wordSet(
		"auto", "break", "case", "const", "continue", "default", "do", "else", "enum",
		"extern", "for", "goto", "if", "inline", "register", "restrict", "return",
		"sizeof", "static", "struct", "switch", "typedef", "union", "volatile", "while",
		"NULL", "true", "false",
	),
	langCPP: wordSet(
		"alignas", "alignof", "auto", "break", "case", "catch", "class", "co_await",
		"co_return", "co_yield", "concept", "const", "consteval", "constexpr", "constinit",
		"continue", "decltype", "default", "delete", "do", "else", "enum", "explicit",
		"export", "extern", "false", "for", "friend", "goto", "if", "inline", "mutable",
		"namespace", "new", "noexcept", "nullptr", "operator", "override", "private",
		"protected", "public", "requires", "return", "sizeof", "static", "struct",
		"switch", "template", "this", "throw", "true", "try", "typedef", "typename",
		"union", "using", "virtual", "volatile", "while",
	),
	langJava: wordSet(
		"abstract", "assert", "break", "case", "catch", "class", "continue", "default",
		"do", "else", "enum", "extends", "false", "final", "finally", "for", "if",
		"implements", "import", "instanceof", "interface", "native", "new", "null",
		"package", "private", "protected", "public", "record", "return", "sealed",
		"static", "super", "switch", "synchronized", "this", "throw", "throws",
		"transient", "true", "try", "var", "volatile", "while", "yield",
	),
	langShell: wordSet(
		"if", "then", "else", "elif", "fi", "for", "in", "do", "done", "while", "until",
		"case", "esac", "function", "return", "local", "export", "unset", "readonly",
		"shift", "exit", "set", "true", "false", "source",
	),
	langSQL: wordSet(
		"SELECT", "FROM", "WHERE", "JOIN", "LEFT", "RIGHT", "INNER", "OUTER", "FULL",
		"CROSS", "ON", "AS", "AND", "OR", "NOT", "IN", "IS", "NULL", "INSERT", "INTO",
		"VALUES", "UPDATE", "SET", "DELETE", "CREATE", "TABLE", "INDEX", "VIEW", "ALTER",
		"DROP", "ADD", "COLUMN", "ORDER", "BY", "ASC", "DESC", "GROUP", "HAVING", "LIMIT",
		"OFFSET", "DISTINCT", "UNION", "ALL", "CASE", "WHEN", "THEN", "ELSE", "END",
		"PRIMARY", "KEY", "FOREIGN", "REFERENCES", "UNIQUE", "DEFAULT", "CHECK", "TRUE",
		"FALSE", "EXISTS", "WITH", "RETURNING", "BEGIN", "COMMIT", "ROLLBACK", "LIKE",
	),
}

var langTypes = map[diffLang]map[string]bool{
	langGo: wordSet(
		"any", "bool", "byte", "comparable", "complex64", "complex128", "error",
		"float32", "float64", "int", "int8", "int16", "int32", "int64", "rune",
		"string", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
	),
	langTS: wordSet(
		"any", "bigint", "boolean", "never", "number", "object", "string", "symbol",
		"unknown", "void", "Promise", "Record", "Partial", "Required", "Readonly", "Array", "Map", "Set",
	),
	langJS: wordSet(
		"Array", "Boolean", "Date", "Error", "Map", "Number", "Object", "Promise", "RegExp", "Set", "String", "Symbol",
	),
	langPy: wordSet(
		"int", "float", "str", "bool", "bytes", "list", "dict", "set", "tuple", "object",
		"type", "Any", "Optional", "Union", "Callable", "Sequence", "Mapping", "Iterable",
	),
	langRust: wordSet(
		"bool", "char", "str", "i8", "i16", "i32", "i64", "i128", "isize",
		"u8", "u16", "u32", "u64", "u128", "usize", "f32", "f64",
		"String", "Vec", "Option", "Result", "Box", "Rc", "Arc",
	),
	langSwift: wordSet(
		"Int", "Int8", "Int16", "Int32", "Int64", "UInt", "Double", "Float", "Bool",
		"String", "Character", "Array", "Dictionary", "Set", "Optional", "Any", "AnyObject", "Void",
	),
	langC: wordSet(
		"void", "char", "short", "int", "long", "float", "double", "signed", "unsigned",
		"bool", "size_t", "ssize_t", "int8_t", "int16_t", "int32_t", "int64_t",
		"uint8_t", "uint16_t", "uint32_t", "uint64_t", "uintptr_t",
	),
	langCPP: wordSet(
		"void", "bool", "char", "wchar_t", "short", "int", "long", "float", "double",
		"signed", "unsigned", "size_t", "int32_t", "int64_t", "uint32_t", "uint64_t",
		"string", "vector", "map", "unordered_map", "set", "optional", "unique_ptr", "shared_ptr",
	),
	langJava: wordSet(
		"boolean", "byte", "char", "short", "int", "long", "float", "double", "void",
		"String", "Object", "Integer", "Long", "Double", "Boolean", "List", "Map", "Set", "Optional",
	),
	langSQL: wordSet(
		"INT", "INTEGER", "BIGINT", "SMALLINT", "TEXT", "VARCHAR", "CHAR", "BOOLEAN",
		"BOOL", "TIMESTAMP", "TIMESTAMPTZ", "DATE", "TIME", "NUMERIC", "DECIMAL",
		"FLOAT", "DOUBLE", "REAL", "JSON", "JSONB", "UUID", "BYTEA", "BLOB",
	),
}

package config

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// value scans one TOML value at pos. It reports whether the value is an
// inline table and, if so, where its last element ends.
func (s *tomlScanner) value(path []string) (bool, int, error) {
	switch s.peek() {
	case '"', '\'':
		_, err := s.stringValue()
		return false, 0, err
	case '[':
		return false, 0, s.array()
	case '{':
		return s.inlineTable(path)
	default:
		return false, 0, s.bareValue()
	}
}

func (s *tomlScanner) array() error {
	s.pos++
	s.inArray++
	defer func() { s.inArray-- }()
	for {
		s.skipBlankAndComments()
		if s.eat(']') {
			return nil
		}
		if _, _, err := s.value(nil); err != nil {
			return err
		}
		s.skipBlankAndComments()
		if s.eat(',') {
			continue
		}
		if s.eat(']') {
			return nil
		}
		return s.fail()
	}
}

func (s *tomlScanner) inlineTable(path []string) (bool, int, error) {
	s.pos++
	last := s.pos
	for {
		s.skipBlankAndComments()
		if s.eat('}') {
			return true, last, nil
		}
		if err := s.keyValue(s.pos, path, true); err != nil {
			return false, 0, err
		}
		last = s.pos
		s.skipBlankAndComments()
		if s.eat(',') {
			continue
		}
		if s.eat('}') {
			return true, last, nil
		}
		return false, 0, s.fail()
	}
}

// bareValue scans a number, boolean or date-time.
func (s *tomlScanner) bareValue() error {
	start := s.pos
	for s.pos < len(s.src) && !strings.ContainsRune(" \t\r\n,]}#", rune(s.src[s.pos])) {
		s.pos++
	}
	// A date-time may use a space between the date and the time.
	if s.pos-start == 10 && s.src[start+4] == '-' && s.peek() == ' ' &&
		s.pos+1 < len(s.src) && s.src[s.pos+1] >= '0' && s.src[s.pos+1] <= '9' {
		s.pos++
		return s.bareValue()
	}
	tok := s.src[start:s.pos]
	if tok == "" {
		return s.fail()
	}
	switch strings.TrimLeft(tok, "+-") {
	case "true", "false", "inf", "nan":
		return nil
	}
	if c := tok[0]; (c < '0' || c > '9') && c != '+' && c != '-' {
		return s.fail()
	}
	return nil
}

// stringValue scans any of the four string forms and returns its text.
func (s *tomlScanner) stringValue() (string, error) {
	rest := s.src[s.pos:]
	switch {
	case strings.HasPrefix(rest, `"""`):
		return s.multilineString(`"""`)
	case strings.HasPrefix(rest, `'''`):
		return s.multilineString(`'''`)
	case strings.HasPrefix(rest, `"`):
		return s.basicString()
	case strings.HasPrefix(rest, `'`):
		return s.literalString()
	}
	return "", s.fail()
}

func (s *tomlScanner) basicString() (string, error) {
	start := s.pos + 1
	for i := start; i < len(s.src); i++ {
		switch s.src[i] {
		case '\\':
			i++
		case '\n':
			s.pos = i
			return "", s.fail()
		case '"':
			s.pos = i + 1
			out, ok := decodeTOMLEscapes(s.src[start:i])
			if !ok {
				return "", s.fail()
			}
			return out, nil
		}
	}
	s.pos = len(s.src)
	return "", s.fail()
}

func (s *tomlScanner) literalString() (string, error) {
	start := s.pos + 1
	end := strings.IndexAny(s.src[start:], "'\n")
	if end < 0 || s.src[start+end] != '\'' {
		s.pos = len(s.src)
		return "", s.fail()
	}
	s.pos = start + end + 1
	return s.src[start : start+end], nil
}

func (s *tomlScanner) multilineString(delim string) (string, error) {
	basic := delim == `"""`
	start := s.pos + 3
	for i := start; i < len(s.src); i++ {
		if basic && s.src[i] == '\\' {
			i++
			continue
		}
		if !strings.HasPrefix(s.src[i:], delim) {
			continue
		}
		// Up to two quotes may sit right before the closing delimiter.
		end := i
		for extra := 0; extra < 2 && end+3 < len(s.src) && s.src[end+3] == delim[0]; extra++ {
			end++
		}
		s.pos = end + 3
		// A newline right after the opening delimiter is not part of the text.
		body := s.src[start:end]
		if strings.HasPrefix(body, "\r\n") {
			body = body[2:]
		} else {
			body = strings.TrimPrefix(body, "\n")
		}
		if !basic {
			return body, nil
		}
		out, ok := decodeTOMLEscapes(body)
		if !ok {
			return "", s.fail()
		}
		return out, nil
	}
	s.pos = len(s.src)
	return "", s.fail()
}

// decodeTOMLEscapes expands basic-string escapes, including the
// line-ending backslash of multi-line strings.
func decodeTOMLEscapes(body string) (string, bool) {
	if !strings.Contains(body, `\`) {
		return body, true
	}
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		if body[i] != '\\' {
			b.WriteByte(body[i])
			continue
		}
		if i+1 >= len(body) {
			return "", false
		}
		i++
		if r, n, ok := decodeTOMLEscape(body[i:]); ok {
			b.WriteString(r)
			i += n - 1
			continue
		}
		rest := strings.TrimLeft(body[i:], " \t\r")
		if !strings.HasPrefix(rest, "\n") {
			return "", false
		}
		i = len(body) - len(strings.TrimLeft(rest, " \t\r\n")) - 1
	}
	return b.String(), true
}

var (
	tomlSimpleEscapes = map[byte]string{'b': "\b", 't': "\t", 'n': "\n", 'f': "\f", 'r': "\r", 'e': "\x1b", '"': `"`, '\\': `\`}
	tomlHexEscapes    = map[byte]int{'x': 2, 'u': 4, 'U': 8}
)

// decodeTOMLEscape decodes the escape after a backslash and reports how
// many bytes it used.
func decodeTOMLEscape(s string) (string, int, bool) {
	if v, ok := tomlSimpleEscapes[s[0]]; ok {
		return v, 1, true
	}
	width := tomlHexEscapes[s[0]]
	if width == 0 || len(s) < 1+width {
		return "", 0, false
	}
	n, err := strconv.ParseUint(s[1:1+width], 16, 32)
	if err != nil || !utf8.ValidRune(rune(n)) {
		return "", 0, false
	}
	return string(rune(n)), 1 + width, true
}

// decodeTOMLString returns the text of a string value, or "" and false.
func decodeTOMLString(raw string) (string, bool) {
	s := &tomlScanner{src: raw}
	out, err := s.stringValue()
	if err != nil || strings.TrimSpace(raw[s.pos:]) != "" {
		return "", false
	}
	return out, true
}

// decodeTOMLStringArray returns the strings of an array value, skipping
// elements of other types.
func decodeTOMLStringArray(raw string) []string {
	s := &tomlScanner{src: raw}
	if !s.eat('[') {
		return nil
	}
	var out []string
	for {
		s.skipBlankAndComments()
		if s.pos >= len(s.src) || s.eat(']') {
			return out
		}
		if c := s.peek(); c == '"' || c == '\'' {
			v, err := s.stringValue()
			if err != nil {
				return out
			}
			out = append(out, v)
		} else if _, _, err := s.value(nil); err != nil {
			return out
		}
		s.skipBlankAndComments()
		if !s.eat(',') {
			return out
		}
	}
}

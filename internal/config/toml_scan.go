package config

import (
	"errors"
	"fmt"
	"strings"
)

// errTOMLSyntax reports TOML this scanner cannot follow. Callers refuse to
// edit such a file, so a config we do not understand is never rewritten.
var errTOMLSyntax = errors.New("toml: unsupported or invalid syntax")

type tomlKind int

const (
	tomlTable tomlKind = iota
	tomlArrayTable
	tomlKeyValue
)

// tomlStmt is one table header or key/value pair, located by byte offsets.
// The scanner never builds a value tree: edits splice the source text, so
// everything they do not touch stays byte-for-byte as it was.
type tomlStmt struct {
	kind  tomlKind
	path  []string // full key path from the document root
	table []string // path of the table the statement belongs to
	// inline marks a key/value nested in an inline table.
	inline bool
	// lineStart and lineEnd bound the whole lines a top-level statement
	// spans, trailing comment and newline included.
	lineStart, lineEnd int
	// valStart and valEnd bound a key/value's value.
	valStart, valEnd int
	// isInlineTable marks a `{ ... }` value; lastElemEnd is where its last
	// element ends, or just past the brace when it is empty.
	isInlineTable bool
	lastElemEnd   int
}

type tomlDoc struct {
	src   string
	stmts []tomlStmt
}

type tomlScanner struct {
	src     string
	pos     int
	table   []string
	inArray int
	stmts   []tomlStmt
}

// scanTOML locates every header and key/value in src.
func scanTOML(src string) (*tomlDoc, error) {
	s := &tomlScanner{src: src}
	// Skip a byte order mark.
	s.pos = len(src) - len(strings.TrimPrefix(src, "\uFEFF"))
	for {
		s.skipBlankAndComments()
		if s.pos >= len(s.src) {
			return &tomlDoc{src: src, stmts: s.stmts}, nil
		}
		lineStart := strings.LastIndexByte(s.src[:s.pos], '\n') + 1
		var err error
		if s.src[s.pos] == '[' {
			err = s.header(lineStart)
		} else {
			err = s.keyValue(lineStart, s.table, false)
		}
		if err != nil {
			return nil, err
		}
	}
}

func (s *tomlScanner) fail() error {
	line := strings.Count(s.src[:min(s.pos, len(s.src))], "\n") + 1
	return fmt.Errorf("%w at line %d", errTOMLSyntax, line)
}

func (s *tomlScanner) peek() byte {
	if s.pos < len(s.src) {
		return s.src[s.pos]
	}
	return 0
}

func (s *tomlScanner) eat(c byte) bool {
	if s.peek() == c && s.pos < len(s.src) {
		s.pos++
		return true
	}
	return false
}

func (s *tomlScanner) skipWS() {
	for s.pos < len(s.src) && (s.src[s.pos] == ' ' || s.src[s.pos] == '\t' || s.src[s.pos] == '\r') {
		s.pos++
	}
}

func (s *tomlScanner) skipBlankAndComments() {
	for s.pos < len(s.src) {
		switch s.src[s.pos] {
		case ' ', '\t', '\r', '\n':
			s.pos++
		case '#':
			s.skipComment()
		default:
			return
		}
	}
}

func (s *tomlScanner) skipComment() {
	if i := strings.IndexByte(s.src[s.pos:], '\n'); i >= 0 {
		s.pos += i
	} else {
		s.pos = len(s.src)
	}
}

// endOfLine accepts trailing blanks and a comment, and returns the offset
// just past the newline.
func (s *tomlScanner) endOfLine() (int, error) {
	s.skipWS()
	if s.peek() == '#' {
		s.skipComment()
	}
	if s.pos >= len(s.src) {
		return len(s.src), nil
	}
	if s.src[s.pos] != '\n' {
		return 0, s.fail()
	}
	s.pos++
	return s.pos, nil
}

func (s *tomlScanner) header(lineStart int) error {
	kind := tomlTable
	s.pos++
	if s.eat('[') {
		kind = tomlArrayTable
	}
	s.skipWS()
	path, err := s.key()
	if err != nil {
		return err
	}
	s.skipWS()
	if !s.eat(']') || (kind == tomlArrayTable && !s.eat(']')) {
		return s.fail()
	}
	end, err := s.endOfLine()
	if err != nil {
		return err
	}
	s.table = path
	s.stmts = append(s.stmts, tomlStmt{kind: kind, path: path, table: path, lineStart: lineStart, lineEnd: end})
	return nil
}

func (s *tomlScanner) key() ([]string, error) {
	var parts []string
	for {
		part, err := s.simpleKey()
		if err != nil {
			return nil, err
		}
		parts = append(parts, part)
		s.skipWS()
		if !s.eat('.') {
			return parts, nil
		}
		s.skipWS()
	}
}

func (s *tomlScanner) simpleKey() (string, error) {
	switch s.peek() {
	case '"':
		return s.basicString()
	case '\'':
		return s.literalString()
	}
	start := s.pos
	for s.pos < len(s.src) && isBareKeyChar(s.src[s.pos]) {
		s.pos++
	}
	if s.pos == start {
		return "", s.fail()
	}
	return s.src[start:s.pos], nil
}

func isBareKeyChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
}

// keyValue scans `key = value`. Pairs inside arrays are skipped, not
// recorded, since their path would need an index.
func (s *tomlScanner) keyValue(lineStart int, table []string, inline bool) error {
	key, err := s.key()
	if err != nil {
		return err
	}
	s.skipWS()
	if !s.eat('=') {
		return s.fail()
	}
	s.skipWS()
	path := append(append([]string{}, table...), key...)
	idx := -1
	if s.inArray == 0 {
		idx = len(s.stmts)
		s.stmts = append(s.stmts, tomlStmt{kind: tomlKeyValue, path: path, table: table,
			inline: inline, lineStart: lineStart, valStart: s.pos})
	}
	isTable, last, err := s.value(path)
	if err != nil {
		return err
	}
	valEnd := s.pos
	lineEnd := 0
	if !inline {
		if lineEnd, err = s.endOfLine(); err != nil {
			return err
		}
	}
	if idx >= 0 {
		// Taken only now: nested pairs appended above may move the slice.
		st := &s.stmts[idx]
		st.valEnd, st.lineEnd = valEnd, lineEnd
		st.isInlineTable = isTable
		if isTable {
			st.lastElemEnd = last
		}
	}
	return nil
}

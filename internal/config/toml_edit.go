package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// errTOMLInline reports a table written inline or under an array of tables.
// Editing it in place would mean rewriting someone else's value, so we
// refuse and leave the file alone.
var errTOMLInline = errors.New("toml: table is defined inline; edit it by hand")

func hasPathPrefix(path, prefix []string) bool {
	return len(path) >= len(prefix) && slices.Equal(path[:len(prefix)], prefix)
}

func (d *tomlDoc) indexOf(kind tomlKind, path []string) int {
	return slices.IndexFunc(d.stmts, func(st tomlStmt) bool {
		return st.kind == kind && slices.Equal(st.path, path)
	})
}

// sectionEnd is where the table opened by header i ends: just past its last
// key/value. Comments after that belong to whatever comes next.
func (d *tomlDoc) sectionEnd(i int) int {
	end := d.stmts[i].lineEnd
	for _, st := range d.stmts[i+1:] {
		if st.kind != tomlKeyValue {
			break
		}
		if !st.inline {
			end = st.lineEnd
		}
	}
	return end
}

// checkExtendable fails when table sits inside an inline table or an array
// of tables, where a new key cannot be added without rewriting them.
func (d *tomlDoc) checkExtendable(table []string) error {
	for _, st := range d.stmts {
		inlineParent := st.kind == tomlKeyValue && len(st.path) < len(table) && hasPathPrefix(table, st.path)
		arrayParent := st.kind == tomlArrayTable && hasPathPrefix(table, st.path)
		if inlineParent || arrayParent {
			return errTOMLInline
		}
	}
	return nil
}

// tomlSetValue sets table.key to the TOML literal value. An existing value
// is replaced in place; otherwise the key is added where table is defined,
// or a new table is created. The rest of src is left untouched.
func tomlSetValue(src string, table []string, key, value string) (string, error) {
	doc, err := scanTOML(src)
	if err != nil {
		return "", err
	}
	if i := doc.indexOf(tomlKeyValue, append(slices.Clone(table), key)); i >= 0 {
		st := doc.stmts[i]
		return src[:st.valStart] + value + src[st.valEnd:], nil
	}
	if err := doc.checkExtendable(table); err != nil {
		return "", err
	}
	line := formatTOMLKey(key) + " = " + value
	if i := doc.indexOf(tomlTable, table); i >= 0 {
		return insertLine(src, doc.sectionEnd(i), line), nil
	}
	if i := doc.indexOf(tomlKeyValue, table); i >= 0 {
		return doc.insertInline(i, line)
	}
	if i := doc.lastDottedIn(table); i >= 0 {
		st := doc.stmts[i]
		rel := append(slices.Clone(table[len(st.table):]), key)
		return insertLine(src, st.lineEnd, formatTOMLPath(rel)+" = "+value), nil
	}
	return doc.insertTable(table, line), nil
}

// lastDottedIn finds the last dotted key that defines part of table from a
// parent table, e.g. `env.TOKEN = "x"` under [mcp_servers.github].
func (d *tomlDoc) lastDottedIn(table []string) int {
	found := -1
	for i, st := range d.stmts {
		if st.kind == tomlKeyValue && !st.inline && len(st.table) < len(table) &&
			len(st.path) > len(table) && hasPathPrefix(st.path, table) {
			found = i
		}
	}
	return found
}

func (d *tomlDoc) insertInline(i int, entry string) (string, error) {
	st := d.stmts[i]
	if !st.isInlineTable {
		return "", errTOMLInline
	}
	if st.lastElemEnd == st.valStart+1 {
		return d.src[:st.valStart] + "{ " + entry + " }" + d.src[st.valEnd:], nil
	}
	return d.src[:st.lastElemEnd] + ", " + entry + d.src[st.lastElemEnd:], nil
}

// insertTable adds a new [table] holding one line. It goes after the last
// table under its closest parent table, so a new server lands next to the
// other servers, else at the end of the file.
func (d *tomlDoc) insertTable(table []string, line string) string {
	nl := newlineOf(d.src)
	block := "[" + formatTOMLPath(table) + "]" + nl + line + nl
	for n := len(table) - 1; n > 0; n-- {
		parent := d.indexOf(tomlTable, table[:n])
		if parent < 0 {
			continue
		}
		last := parent
		for i, st := range d.stmts[parent:] {
			if st.kind != tomlKeyValue && hasPathPrefix(st.path, table[:n]) {
				last = parent + i
			}
		}
		return insertLine(d.src, d.sectionEnd(last), strings.TrimSuffix(nl+block, nl))
	}
	src := d.src
	if strings.TrimSpace(src) == "" {
		return block
	}
	if !strings.HasSuffix(src, "\n") {
		src += nl
	}
	return src + nl + block
}

// insertLine inserts text as whole line(s) at offset at, which is a line
// start or the end of the file.
func insertLine(src string, at int, text string) string {
	nl := newlineOf(src)
	if at > 0 && src[at-1] != '\n' {
		text = nl + text
	}
	return src[:at] + text + nl + src[at:]
}

func newlineOf(src string) string {
	if strings.Contains(src, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

// tomlDeleteTree removes every table and key under prefix. It refuses when
// part of the tree sits inside an inline table it cannot cut cleanly.
func tomlDeleteTree(src string, prefix []string) (string, error) {
	for {
		doc, err := scanTOML(src)
		if err != nil {
			return "", err
		}
		start, end, isTable, err := doc.nextUnder(prefix)
		if err != nil || start < 0 {
			return src, err
		}
		src = cutLines(src, start, end, isTable)
	}
}

func (d *tomlDoc) nextUnder(prefix []string) (start, end int, isTable bool, err error) {
	for i, st := range d.stmts {
		if !hasPathPrefix(st.path, prefix) {
			continue
		}
		switch {
		case st.kind != tomlKeyValue:
			return st.lineStart, d.sectionEnd(i), true, nil
		case st.inline:
			return -1, -1, false, errTOMLInline
		default:
			return st.lineStart, st.lineEnd, false, nil
		}
	}
	return -1, -1, false, nil
}

// cutLines removes src[start:end]. A removed table also takes the blank
// lines after it, so the tables around it keep a single blank line.
func cutLines(src string, start, end int, isTable bool) string {
	rest := src[end:]
	if !isTable {
		return src[:start] + rest
	}
	trimmed := strings.TrimLeft(rest, " \t\r\n")
	if trimmed == "" {
		head := strings.TrimRight(src[:start], " \t\r\n")
		if head == "" {
			return ""
		}
		return head + newlineOf(src)
	}
	// Keep the indentation of the line that now follows.
	lineStart := len(rest) - len(trimmed)
	if i := strings.LastIndexByte(rest[:lineStart], '\n'); i >= 0 {
		lineStart = i + 1
	} else {
		lineStart = 0
	}
	return src[:start] + rest[lineStart:]
}

// formatTOMLPath renders a dotted key, quoting parts that need it.
func formatTOMLPath(path []string) string {
	parts := make([]string, len(path))
	for i, p := range path {
		parts[i] = formatTOMLKey(p)
	}
	return strings.Join(parts, ".")
}

func formatTOMLKey(k string) string {
	if k == "" || strings.IndexFunc(k, func(r rune) bool { return r > 0x7f || !isBareKeyChar(byte(r)) }) >= 0 {
		return quoteTOML(k)
	}
	return k
}

// quoteTOML renders s as a TOML basic string. Go's strconv.Quote is not
// used: it can emit escapes such as \a and \v that TOML does not accept.
func quoteTOML(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func quoteTOMLArray(items []string) string {
	quoted := make([]string, len(items))
	for i, it := range items {
		quoted[i] = quoteTOML(it)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

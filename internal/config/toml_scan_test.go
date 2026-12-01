package config

import (
	"slices"
	"strings"
	"testing"
)

func TestScanTOMLAcceptsValidSyntax(t *testing.T) {
	src := "\uFEFF# c\r\n" + `title = "a # not a comment" # real comment
when = 1979-05-27 07:32:00Z
day = 1979-05-27
n = -1_000
f = +inf
lit = 'C:\path'
ml = """
line "one" \
  two"""""
mll = '''
[not.a.table]
'''
nested = [ [1, 2], { k = "v" }, ]
[ "quoted . table" . sub ]
dotted.key = { a = 1, b = { c = [1] } }
[[array.of.tables]]
x = 1
`
	doc, err := scanTOML(src)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	var paths []string
	for _, st := range doc.stmts {
		paths = append(paths, strings.Join(st.path, "/"))
	}
	for _, want := range []string{"ml", "mll", "nested", "quoted . table/sub", "quoted . table/sub/dotted/key/b/c", "array/of/tables/x"} {
		if !slices.Contains(paths, want) {
			t.Fatalf("missing %q in %v", want, paths)
		}
	}
	if slices.Contains(paths, "not/a/table") || slices.Contains(paths, "nested/k") {
		t.Fatalf("scanned into a string or array: %v", paths)
	}
}

func TestScanTOMLRejectsBrokenSyntax(t *testing.T) {
	for _, src := range []string{
		"a = \"open\n",
		"a = '''never closed\n",
		"[table\n",
		"a = 1 b = 2\n",
		"a = [1, 2\n",
		"a = { b = 1\n",
		"a = bare\n",
		"= 1\n",
	} {
		if _, err := scanTOML(src); err == nil {
			t.Errorf("scan %q: want an error", src)
		}
	}
}

func TestDecodeTOMLStrings(t *testing.T) {
	cases := map[string]string{
		`"a\tb\u00e9\"\\"`:        "a\tb\u00e9\"\\",
		`'raw\n'`:                 `raw\n`,
		"\"\"\"\nx\\\n   y\"\"\"": "xy",
		"'''\nkeep\\n'''":         `keep\n`,
	}
	for raw, want := range cases {
		if got, ok := decodeTOMLString(raw); !ok || got != want {
			t.Errorf("decode %q = %q (%v), want %q", raw, got, ok, want)
		}
	}
	if got := decodeTOMLStringArray("[\n  \"-y\", # flag\n  'pkg',\n  3,\n]"); !slices.Equal(got, []string{"-y", "pkg"}) {
		t.Errorf("array = %q", got)
	}
}

func TestQuoteTOMLRoundTrips(t *testing.T) {
	for _, s := range []string{"plain", "q\"b\\", "tab\tnl\n", "bell\a\x7f", "ünï"} {
		if got, ok := decodeTOMLString(quoteTOML(s)); !ok || got != s {
			t.Errorf("round trip %q = %q (%v)", s, got, ok)
		}
	}
}

func TestTOMLSetValueAddsDottedKeyBesideDottedSiblings(t *testing.T) {
	src := "[mcp_servers.x]\ncommand = \"npx\"\nenv.A = \"1\"\n\n[z]\nq = true\n"
	got, err := tomlSetValue(src, []string{"mcp_servers", "x", "env"}, "B", `"2"`)
	if err != nil {
		t.Fatal(err)
	}
	want := "[mcp_servers.x]\ncommand = \"npx\"\nenv.A = \"1\"\nenv.B = \"2\"\n\n[z]\nq = true\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestTOMLEditsRefuseInlineParents(t *testing.T) {
	src := "apps = { linear = { enabled = true } }\n"
	if got, err := tomlSetValue(src, []string{"apps", "linear"}, "enabled", "false"); err != nil ||
		got != "apps = { linear = { enabled = false } }\n" {
		t.Fatalf("in-place value edit = %q, %v", got, err)
	}
	if _, err := tomlSetValue(src, []string{"apps", "linear"}, "default_tools_enabled", "false"); err == nil {
		t.Fatal("adding a key two inline levels down should be refused")
	}
	if _, err := tomlDeleteTree(src, []string{"apps", "linear"}); err == nil {
		t.Fatal("cutting part of an inline table should be refused")
	}
}

func TestTOMLEditsKeepCRLF(t *testing.T) {
	src := "[apps.a]\r\nenabled = true\r\n"
	got, err := tomlSetValue(src, []string{"apps", "a"}, "x", "1")
	if err != nil || got != "[apps.a]\r\nenabled = true\r\nx = 1\r\n" {
		t.Fatalf("got %q, %v", got, err)
	}
}

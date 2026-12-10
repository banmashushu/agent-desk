package logx

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const hexToken = "3f9a1c0b7e6d5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d9c8b7a6f5e4d3c2b1a09"

func TestRedactMasksCredentialsInText(t *testing.T) {
	cases := map[string]string{
		"Authorization: Bearer abcdefgh12345678":       "Bearer abcdefgh12345678",
		`{"access_token":"tok-1234567890"}`:            "tok-1234567890",
		"token=" + hexToken + " rest":                  hexToken,
		"key sk-ant-api03-ABCDEFGHIJKLMNOPQRSTUV here": "sk-ant-api03-ABCDEFGHIJKLMNOPQRSTUV",
		"jwt eyJhbGciOi.eyJzdWIiOiIx.c2lnbmF0dXJl ok":  "eyJhbGciOi.eyJzdWIiOiIx.c2lnbmF0dXJl",
		"password: hunter22":                           "hunter22",
		"Authorization: Basic dXNlcjpwYXNzd29yZA==":    "dXNlcjpwYXNzd29yZA==",
		"Authorization: token ghp_abc":                 "ghp_abc",
		"X-Api-Key: k-1234567":                         "k-1234567",
		"pushed with ghp_0123456789abcdefABCDEF0123":   "ghp_0123456789abcdefABCDEF0123",
		"pat github_pat_11ABCDEFG0123456789_abcdefghi": "github_pat_11ABCDEFG0123456789_abcdefghi",
		"aws AKIAIOSFODNN7EXAMPLE used":                "AKIAIOSFODNN7EXAMPLE",
		"[claude --token tk-998877 -p]":                "tk-998877",
		"--api-key=k-55667788":                         "k-55667788",
	}
	for in, secret := range cases {
		out := Redact(in)
		if strings.Contains(out, secret) || !strings.Contains(out, redacted) {
			t.Errorf("Redact(%q) = %q", in, out)
		}
	}
	for _, plain := range []string{"plain words, nothing secret", "commit 3f9a1c0b7e6d5a4f3e2d1c0b9a8f7e6d5c4b3a2f", "input_tokens=1234"} {
		if got := Redact(plain); got != plain {
			t.Errorf("plain text changed: %q", got)
		}
	}
}

type stringer struct{}

func (stringer) String() string { return "Bearer abcdefgh12345678" }

type valuer struct{}

func (valuer) LogValue() slog.Value { return slog.StringValue("token=" + hexToken) }

func TestHandlerRedactsKeysValuesAndMessages(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewHandler(&buf, slog.LevelDebug))
	log.Info("sent Bearer abcdefgh12345678",
		"token", "short",
		"http_headers", map[string]string{"X": "y"},
		"Authorization", "anything",
		"error", errors.New("failed: access_token=tok-1234567890"),
		"who", stringer{},
		"lazy", valuer{},
		"raw", []byte("password=hunter22"),
		"count", 3,
	)
	log.WithGroup("mcp").Info("issued", "apiKey", "k-123")
	log.Info("grouped", slog.Group("auth", "value", "g-secret-1"), "input_tokens", 812, "author", "ada")
	out := buf.String()
	for _, secret := range []string{"short", `X:y`, "anything", "tok-1234567890", "abcdefgh12345678", hexToken, "hunter22", "k-123", "g-secret-1"} {
		if strings.Contains(out, secret) {
			t.Errorf("log kept %q:\n%s", secret, out)
		}
	}
	if !strings.Contains(out, "count=3") || !strings.Contains(out, "issued") || !strings.Contains(out, "input_tokens=812") || !strings.Contains(out, "author=ada") {
		t.Errorf("ordinary attributes lost:\n%s", out)
	}
}

func TestHandlerKeepsTheLevel(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewHandler(&buf, slog.LevelInfo))
	log.Debug("hidden")
	if buf.Len() != 0 {
		t.Fatalf("debug written at info level: %q", buf.String())
	}
}

func TestOpenFileIsPrivateAndRotates(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	f, err := OpenFile(dir, 16)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("first run, a long line\n")); err != nil {
		t.Fatal(err)
	}
	f.Close()
	assertPerm(t, dir, 0o700)
	assertPerm(t, filepath.Join(dir, fileName), 0o600)

	f, err = OpenFile(dir, 16) // the old log is over the limit
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte("second\n"))
	f.Close()
	old, _ := os.ReadFile(filepath.Join(dir, fileName+".1"))
	cur, _ := os.ReadFile(filepath.Join(dir, fileName))
	if string(old) != "first run, a long line\n" || string(cur) != "second\n" {
		t.Fatalf("old = %q, current = %q", old, cur)
	}
	assertPerm(t, filepath.Join(dir, fileName+".1"), 0o600)
}

func TestOpenFileFailsOnABadDirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, nil, 0o600)
	if _, err := OpenFile(filepath.Join(file, "logs"), 16); err == nil {
		t.Fatal("a directory under a file opened")
	}
}

func assertPerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s mode = %o, want %o", path, got, want)
	}
}

func TestTheLogStartsAnewWhenItGrowsTooLarge(t *testing.T) {
	dir := t.TempDir()
	f, err := OpenFile(dir, 20)
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte("0123456789\n"))
	f.Write([]byte("abcdefghij\n")) // would pass 20 bytes
	f.Write([]byte("k\n"))
	f.Close()
	old, _ := os.ReadFile(filepath.Join(dir, fileName+".1"))
	cur, _ := os.ReadFile(filepath.Join(dir, fileName))
	if string(old) != "0123456789\n" || string(cur) != "abcdefghij\nk\n" {
		t.Fatalf("old = %q, current = %q", old, cur)
	}
	assertPerm(t, filepath.Join(dir, fileName), 0o600)
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestTeeKeepsWritingPastAFailure(t *testing.T) {
	var buf bytes.Buffer
	n, err := Tee(brokenWriter{}, &buf).Write([]byte("line\n"))
	if n != 5 || err != nil || buf.String() != "line\n" {
		t.Fatalf("n %d err %v buf %q", n, err, buf.String())
	}
}

func TestKeyWords(t *testing.T) {
	for key, want := range map[string]string{"X-Api-Key": "x api key", "apiKey": "api key", "http_headers": "http headers", "inputTokens": "input tokens", "ID2Name": "id2 name"} {
		if got := strings.Join(keyWords(key), " "); got != want {
			t.Errorf("keyWords(%q) = %q", key, got)
		}
	}
}

// Package logx writes agent-desk's log: credentials are masked, wherever
// they appear, before anything reaches the log file.
package logx

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
)

const (
	redacted = "[redacted]"
	fileName = "agent-desk.log"
	// DefaultMaxSize is how large the log grows before it starts anew.
	DefaultMaxSize = 8 << 20
)

// sensitiveWords are words of attribute and group names whose values are
// never written, whatever they hold; two words make one too, as api and key.
var sensitiveWords = map[string]bool{
	"token": true, "secret": true, "secrets": true, "password": true, "passwd": true,
	"authorization": true, "auth": true, "cookie": true, "cookies": true, "credential": true,
	"credentials": true, "bearer": true, "headers": true, "apikey": true, "privatekey": true,
}

// patterns find credentials inside free text, such as an error or a
// program's output. Those with a label keep it and mask the rest.
var patterns = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`(?i)(authorization["']?\s*[:=]\s*["']?)(?:[a-z]+\s+)?[^\s"',;}&]{4,}`), "${1}" + redacted},
	{regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]{8,}`), "${1}" + redacted},
	{regexp.MustCompile(`(?i)("?(?:[a-z_]*token|api[_-]?key|password|passwd|secret|cookie)"?\s*[:=]\s*"?)[^"\s,;}&]{4,}`), "${1}" + redacted},
	{regexp.MustCompile(`(?i)(--?(?:[a-z-]*token|api-?key|password|secret)(?:=|\s+))[^\s\]]+`), "${1}" + redacted},
	{regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`), redacted},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`), redacted},
	{regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`), redacted},
	{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), redacted},
	{regexp.MustCompile(`eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}`), redacted},
	{regexp.MustCompile(`\b[0-9a-fA-F]{64,}\b`), redacted},
}

// Redact masks the credentials s holds.
func Redact(s string) string {
	for _, p := range patterns {
		s = p.re.ReplaceAllString(s, p.with)
	}
	return s
}

// NewHandler is a text handler writing to w at level and above, with
// credentials masked in the message and every attribute.
func NewHandler(w io.Writer, level slog.Leveler) slog.Handler {
	return slog.NewTextHandler(w, &slog.HandlerOptions{Level: level, ReplaceAttr: replace})
}

func replace(groups []string, a slog.Attr) slog.Attr {
	if a.Value.Kind() == slog.KindGroup {
		return a
	}
	if sensitiveKey(a.Key) || slices.ContainsFunc(groups, sensitiveKey) {
		return slog.String(a.Key, redacted)
	}
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, Redact(v.String()))
	case slog.KindAny:
		return slog.String(a.Key, Redact(describe(v.Any())))
	default:
		return slog.Attr{Key: a.Key, Value: v}
	}
}

func describe(v any) string {
	switch x := v.(type) {
	case error:
		return x.Error()
	case fmt.Stringer:
		return x.String()
	case []byte:
		return string(x)
	default:
		return fmt.Sprintf("%+v", x)
	}
}

func sensitiveKey(key string) bool {
	words := keyWords(key)
	for i, w := range words {
		if sensitiveWords[w] || (i > 0 && sensitiveWords[words[i-1]+w]) {
			return true
		}
	}
	return false
}

// keyWords splits a name into its lower-case words: at anything not a
// letter or digit, and where a lower-case letter meets an upper-case one.
func keyWords(key string) []string {
	var words []string
	var cur []rune
	prevLower := false
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for _, r := range key {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
			prevLower = false
			continue
		case unicode.IsUpper(r) && prevLower:
			flush()
		}
		cur = append(cur, r)
		prevLower = unicode.IsLower(r) || unicode.IsDigit(r)
	}
	flush()
	return words
}

// Tee writes to every writer, whatever any of them fails with: the log
// file keeps going when stderr is gone, as in an app opened from the
// Finder.
func Tee(ws ...io.Writer) io.Writer { return tee(ws) }

type tee []io.Writer

func (t tee) Write(p []byte) (int, error) {
	for _, w := range t {
		_, _ = w.Write(p)
	}
	return len(p), nil
}

// File is the log file, readable only by the user. Whenever it would grow
// past its limit it starts anew, keeping the last one as the old log. It
// is safe for concurrent use.
type File struct {
	path string
	max  int64

	mu   sync.Mutex
	f    *os.File
	size int64
}

// OpenFile opens the log in dir for appending. A log over maxSize from
// earlier runs is kept as the one old log, and a new one started.
func OpenFile(dir string, maxSize int64) (*File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("logx: log folder: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("logx: log folder: %w", err)
	}
	l := &File{path: filepath.Join(dir, fileName), max: maxSize}
	if info, err := os.Stat(l.path); err == nil && info.Size() > maxSize {
		if err := os.Rename(l.path, l.path+".1"); err != nil {
			return nil, fmt.Errorf("logx: keep the old log: %w", err)
		}
	}
	f, size, err := openLog(l.path)
	if err != nil {
		return nil, err
	}
	l.f, l.size = f, size
	return l, nil
}

func openLog(path string) (*os.File, int64, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, 0, fmt.Errorf("logx: open the log: %w", err)
	}
	info, err := f.Stat()
	if err == nil {
		err = f.Chmod(0o600)
	}
	if err != nil {
		f.Close()
		return nil, 0, fmt.Errorf("logx: open the log: %w", err)
	}
	return f, info.Size(), nil
}

func (l *File) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size > 0 && l.size+int64(len(p)) > l.max {
		l.rotate()
	}
	if l.f == nil {
		return 0, os.ErrClosed
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

// rotate starts a new log, keeping this one as the old log; when it
// cannot, the log goes on in the current file.
func (l *File) rotate() {
	// Close before renaming so Windows allows replacing/moving the file.
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
	if err := os.Rename(l.path, l.path+".1"); err != nil {
		if f, size, oerr := openLog(l.path); oerr == nil {
			l.f, l.size = f, size
		}
		return
	}
	f, size, err := openLog(l.path)
	if err != nil {
		_ = os.Rename(l.path+".1", l.path)
		if rf, rsize, oerr := openLog(l.path); oerr == nil {
			l.f, l.size = rf, rsize
		}
		return
	}
	l.f, l.size = f, size
}

// Close closes the log.
func (l *File) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

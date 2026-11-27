package jsonrpc

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func readAll(t *testing.T, r *lineReader) []string {
	t.Helper()
	var lines []string
	for {
		line, err := r.next()
		if errors.Is(err, io.EOF) {
			return lines
		}
		if err != nil {
			t.Fatalf("next: %v", err)
		}
		lines = append(lines, string(line))
	}
}

func TestLineReaderSplitsOnLFOnly(t *testing.T) {
	in := "{\"a\":1}\n{\"b\":\"x y\"}\r\n{\"c\":3}"
	r := newLineReader(strings.NewReader(in), 1<<20)

	got := readAll(t, r)

	want := []string{`{"a":1}`, "{\"b\":\"x y\"}\r", `{"c":3}`}
	if len(got) != len(want) {
		t.Fatalf("got %d lines %q, want %q", len(got), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestLineReaderHandlesLinesLongerThanItsBuffer(t *testing.T) {
	long := strings.Repeat("x", 300_000)
	r := newLineReader(strings.NewReader(long+"\nshort\n"), 1<<20)

	got := readAll(t, r)

	if len(got) != 2 || got[0] != long || got[1] != "short" {
		t.Fatalf("got %d lines, first len %d", len(got), len(got[0]))
	}
}

func TestLineReaderRejectsLinesOverTheLimit(t *testing.T) {
	r := newLineReader(strings.NewReader(strings.Repeat("x", 100)+"\n"), 64)
	if _, err := r.next(); !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("err = %v, want ErrLineTooLong", err)
	}
}

func TestLineReaderLineIsACopy(t *testing.T) {
	r := newLineReader(strings.NewReader("first\nsecond\n"), 1<<20)
	first, _ := r.next()
	if _, err := r.next(); err != nil {
		t.Fatal(err)
	}
	if string(first) != "first" {
		t.Fatalf("first line changed to %q after reading the next", first)
	}
}

func FuzzLineReader(f *testing.F) {
	f.Add([]byte("{}\n{}\n"))
	f.Add([]byte("no newline"))
	f.Add([]byte("\n\n\n"))
	f.Add([]byte("a\r\nb c\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		r := newLineReader(bytes.NewReader(data), 1<<16)
		var total int
		var lines int
		for {
			line, err := r.next()
			if errors.Is(err, io.EOF) {
				break
			}
			if errors.Is(err, ErrLineTooLong) {
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if bytes.IndexByte(line, '\n') >= 0 {
				t.Fatalf("line contains LF: %q", line)
			}
			total += len(line)
			lines++
		}
		newlines := bytes.Count(data, []byte{'\n'})
		if total+newlines != len(data) {
			t.Fatalf("bytes lost: lines %d + newlines %d != %d", total, newlines, len(data))
		}
		_ = lines
	})
}

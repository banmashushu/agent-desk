package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sync"

	"agent-desk/internal/agent"
)

const (
	logVersion = 1
	// maxLogLine bounds one item's line when reading a log back.
	maxLogLine = 32 << 20
)

var errLogClosed = errors.New("store: session log closed")

// Log appends a session's finished items, one JSON line each. Lines reach
// the operating system as they are written; Sync makes them durable, which
// the session does at the end of each turn.
type Log struct {
	mu sync.Mutex
	f  *os.File
}

type logRecord struct {
	V    int      `json:"v"`
	Item *logItem `json:"item,omitempty"`
}

type logItem struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Text   string `json:"text,omitempty"`
	Title  string `json:"title,omitempty"`
	Failed bool   `json:"failed,omitempty"`
	Code   string `json:"code,omitempty"`
	Ref    string `json:"ref,omitempty"`
	// Files are a message's attached files, by path.
	Files      []string `json:"files,omitempty"`
	Checkpoint string   `json:"checkpoint,omitempty"`
	// Local marks an item only agent-desk has, not the agent's history.
	Local         bool             `json:"local,omitempty"`
	GenTokens     int64            `json:"genTokens,omitempty"`
	GenDurationMs int64            `json:"genDurationMs,omitempty"`
	Questions     []agent.Question `json:"questions,omitempty"`
}

var kindNames = map[agent.ItemKind]string{
	agent.ItemUser:     "user",
	agent.ItemAgent:    "agent",
	agent.ItemTool:     "tool",
	agent.ItemNote:     "note",
	agent.ItemThinking: "thinking",
}

// OpenLog opens the session's log for appending, creating it if needed.
func (s *Sessions) OpenLog(id string) (*Log, error) {
	path, err := s.logPath(id)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE, filePerm)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	if err := endWithNewline(f); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	return &Log{f: f}, nil
}

// endWithNewline starts a new line after a line a crash cut short, so the
// next item does not run into it.
func endWithNewline(f *os.File) error {
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return err
	}
	last := make([]byte, 1)
	if _, err := f.ReadAt(last, info.Size()-1); err != nil {
		return err
	}
	if last[0] == '\n' {
		return nil
	}
	_, err = f.Write([]byte{'\n'})
	return err
}

func recordFor(it agent.Item) logRecord {
	return logRecord{V: logVersion, Item: &logItem{
		ID: it.ID, Kind: kindNames[it.Kind], Text: it.Text, Title: it.Title, Failed: it.Failed,
		Code: string(it.Code), Ref: it.Ref, Files: it.Files, Checkpoint: it.Checkpoint,
		Local: it.Local, GenTokens: it.GenTokens, GenDurationMs: it.GenDurationMs,
		Questions: it.Questions,
	}}
}

// ReplaceItems atomically replaces a transcript when a history sync recovers
// entries between existing rows and reports whether the replacement took
// effect. The caller must close its append log first.
func (s *Sessions) ReplaceItems(id string, items []agent.Item) (bool, error) {
	path, err := s.logPath(id)
	if err != nil {
		return false, err
	}
	// Readers tolerate damaged or newer log records. Only replace a log
	// when all its saved rows can be accounted for in the same order.
	saved, skipped, err := s.Items(id)
	if err != nil {
		return false, err
	}
	if skipped > 0 {
		return false, fmt.Errorf("store: %s contains %d unreadable transcript records", id, skipped)
	}
	next := 0
	for _, old := range saved {
		for next < len(items) && items[next].ID != old.ID {
			next++
		}
		if next == len(items) {
			return false, fmt.Errorf("store: replacement for %s is missing saved item %q in order", id, old.ID)
		}
		next++
	}
	return writeFileAtomic(path, func(f *os.File) error {
		buf := bufio.NewWriter(f)
		enc := json.NewEncoder(buf)
		for _, it := range items {
			if err := enc.Encode(recordFor(it)); err != nil {
				return err
			}
		}
		return buf.Flush()
	})
}

// Append writes a finished item.
func (l *Log) Append(it agent.Item) error {
	line, err := json.Marshal(recordFor(it))
	if err != nil {
		return fmt.Errorf("store: encode item: %w", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return errLogClosed
	}
	if _, err := l.f.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("store: append to %s: %w", l.f.Name(), err)
	}
	return nil
}

// Sync makes what was appended durable.
func (l *Log) Sync() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return errLogClosed
	}
	if err := l.f.Sync(); err != nil {
		return fmt.Errorf("store: sync %s: %w", l.f.Name(), err)
	}
	return nil
}

// Close syncs and closes the log. Closing twice is fine.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	f := l.f
	l.f = nil
	syncErr := f.Sync()
	if err := f.Close(); err != nil {
		return fmt.Errorf("store: close %s: %w", f.Name(), err)
	}
	if syncErr != nil {
		return fmt.Errorf("store: sync %s: %w", f.Name(), syncErr)
	}
	return nil
}

// Items reads a session's items back, oldest first. Lines it cannot read,
// such as one a crash cut short or one from a newer agent-desk, are
// skipped and counted.
func (s *Sessions) Items(id string) ([]agent.Item, int, error) {
	path, err := s.logPath(id)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("store: open %s: %w", path, err)
	}
	defer f.Close()
	return readItems(f)
}

func readItems(r io.Reader) ([]agent.Item, int, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxLogLine)
	var items []agent.Item
	skipped := 0
	for sc.Scan() {
		if len(sc.Bytes()) == 0 {
			continue
		}
		it, ok := decodeItem(sc.Bytes())
		if !ok {
			skipped++
			continue
		}
		items = append(items, it)
	}
	if err := sc.Err(); err != nil {
		return items, skipped, fmt.Errorf("store: read session log: %w", err)
	}
	return items, skipped, nil
}

func decodeItem(line []byte) (agent.Item, bool) {
	var rec logRecord
	if json.Unmarshal(line, &rec) != nil || rec.V != logVersion || rec.Item == nil {
		return agent.Item{}, false
	}
	for kind, name := range kindNames {
		if name == rec.Item.Kind {
			it := rec.Item
			return agent.Item{
				ID: it.ID, Kind: kind, Text: it.Text, Title: it.Title, Failed: it.Failed, Code: agent.NoteCode(it.Code), Ref: it.Ref, Files: it.Files, Checkpoint: it.Checkpoint, Local: it.Local, GenTokens: it.GenTokens, GenDurationMs: it.GenDurationMs, Questions: it.Questions,
			}, true
		}
	}
	return agent.Item{}, false
}

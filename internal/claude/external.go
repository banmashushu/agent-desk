package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"agent-desk/internal/agent"
)

var _ agent.SessionLister = (*Driver)(nil)

const (
	maxExternalClaude      = 30
	maxClaudeHeaderScanLen = 128 << 10
)

// ListExternal scans ~/.claude/projects/*/*.jsonl for recent Claude Code
// sessions so the user can import and resume them in agent-desk.
func (d *Driver) ListExternal(ctx context.Context) ([]agent.ExternalSession, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, nil
	}
	return scanClaudeSessions(ctx, filepath.Join(home, ".claude", "projects"), maxExternalClaude), nil
}

func scanClaudeSessions(ctx context.Context, projectsDir string, limit int) []agent.ExternalSession {
	dirs, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil
	}
	type candidate struct {
		path  string
		id    string
		mtime time.Time
	}
	var cands []candidate
	for _, d := range dirs {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(projectsDir, d.Name()))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			id := strings.TrimSuffix(e.Name(), ".jsonl")
			if !sessionIDRE.MatchString(id) {
				continue
			}
			info, err := e.Info()
			if err != nil || info.Size() == 0 {
				continue
			}
			cands = append(cands, candidate{
				path:  filepath.Join(projectsDir, d.Name(), e.Name()),
				id:    id,
				mtime: info.ModTime(),
			})
		}
	}
	slices.SortFunc(cands, func(a, b candidate) int {
		return b.mtime.Compare(a.mtime)
	})
	if len(cands) > limit*2 {
		cands = cands[:limit*2]
	}
	out := make([]agent.ExternalSession, 0, min(len(cands), limit))
	for _, cand := range cands {
		if ctx.Err() != nil || len(out) >= limit {
			break
		}
		cwd, title := readClaudeSessionSummary(cand.path)
		if !filepath.IsAbs(cwd) {
			continue
		}
		out = append(out, agent.ExternalSession{
			Provider:   agent.Claude,
			ProviderID: cand.id,
			Title:      title,
			Cwd:        filepath.Clean(cwd),
			UpdatedAt:  cand.mtime,
		})
	}
	return out
}

func readClaudeSessionSummary(path string) (cwd, title string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 8<<10), maxClaudeHeaderScanLen)
	for lines := 0; lines < 40 && sc.Scan(); lines++ {
		var rec struct {
			Type        string `json:"type"`
			Cwd         string `json:"cwd"`
			IsMeta      bool   `json:"isMeta"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		if cwd == "" && rec.Cwd != "" {
			cwd = rec.Cwd
		}
		if title == "" && rec.Type == "user" && !rec.IsMeta && !rec.IsSidechain {
			title = extractClaudePromptTitle(rec.Message.Content)
		}
		if cwd != "" && title != "" {
			break
		}
	}
	return cwd, title
}

func extractClaudePromptTitle(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return cleanTitleLine(s)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		for _, b := range blocks {
			if b.Type == "text" {
				if t := cleanTitleLine(b.Text); t != "" {
					return t
				}
			}
		}
	}
	return ""
}

func cleanTitleLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "<") {
			continue
		}
		if r := []rune(t); len(r) > 60 {
			return string(r[:60]) + "…"
		}
		return t
	}
	return ""
}

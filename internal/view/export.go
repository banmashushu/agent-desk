package view

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// formatTranscriptMarkdown renders a session's transcript into clean Markdown
// suitable for sharing, PR descriptions, or documentation.
func formatTranscriptMarkdown(s agent.Snapshot, now time.Time) string {
	var b strings.Builder
	title := strings.TrimSpace(s.Title)
	if title == "" {
		title = "Session " + s.ID
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	if s.ID != "" {
		fmt.Fprintf(&b, "- **Session ID:** `%s`\n", s.ID)
	}
	if pid := strings.TrimSpace(s.ProviderID); pid != "" && pid != s.ID {
		fmt.Fprintf(&b, "- **Provider Session ID:** `%s`\n", pid)
	}
	fmt.Fprintf(&b, "- **Agent:** %s", providerName(s.Provider))
	if s.Model != "" {
		fmt.Fprintf(&b, " (`%s`)", s.Model)
	}
	b.WriteByte('\n')
	if s.Cwd != "" {
		fmt.Fprintf(&b, "- **Folder:** `%s`\n", s.Cwd)
	}
	if s.Branch != "" {
		fmt.Fprintf(&b, "- **Branch:** `%s`\n", s.Branch)
	}
	fmt.Fprintf(&b, "- **Exported:** %s\n\n---\n\n", now.Format(time.RFC3339))

	for _, it := range s.Items {
		switch it.Kind {
		case agent.ItemUser:
			b.WriteString("## User\n\n")
			if strings.TrimSpace(it.Text) != "" {
				b.WriteString(strings.TrimSpace(it.Text))
				b.WriteString("\n\n")
			}
			if len(it.Files) > 0 {
				b.WriteString("Attached files:\n")
				for _, f := range it.Files {
					fmt.Fprintf(&b, "- `%s`\n", f)
				}
				b.WriteByte('\n')
			}
		case agent.ItemThinking:
			if strings.TrimSpace(it.Text) == "" {
				continue
			}
			b.WriteString("<details>\n<summary>Thinking</summary>\n\n")
			b.WriteString(strings.TrimSpace(it.Text))
			b.WriteString("\n\n</details>\n\n")
		case agent.ItemTool:
			heading := strings.TrimSpace(it.Title)
			if heading == "" {
				heading = "Tool"
			}
			status := ""
			if it.Failed {
				status = " (failed)"
			}
			fmt.Fprintf(&b, "> **Tool%s:** `%s`\n\n", status, heading)
			if out := strings.TrimSpace(it.Text); out != "" {
				b.WriteString("<details>\n<summary>Output</summary>\n\n```\n")
				b.WriteString(out)
				b.WriteString("\n```\n\n</details>\n\n")
			}
		case agent.ItemAgent:
			fmt.Fprintf(&b, "## %s\n\n", providerName(s.Provider))
			b.WriteString(strings.TrimSpace(it.Text))
			b.WriteString("\n\n")
		}
	}
	return b.String()
}

func exportSlug(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(title)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "session"
	}
	return s + ".md"
}

func saveExportDialog(defaultName string) (string, error) {
	home, _ := os.UserHomeDir()
	return mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent:      activeDialogParent(),
		Title:       locales.ExportMarkdown(),
		DefaultPath: filepath.Join(home, defaultName),
		Filters:     []mygo.FileFilter{{Name: "Markdown", Extensions: []string{"md"}}},
	})
}

func (m *Model) exportTranscript(s agent.Snapshot) {
	md := formatTranscriptMarkdown(s, m.now())
	defaultName := exportSlug(s.Title)
	done := func(path string, err error) {
		if err != nil {
			slog.Warn("exporting transcript failed", "error", err)
			m.toast(feedback.ToastProps{Title: locales.ExportFailed(), Type: feedback.ToastError})
			return
		}
		if path == "" {
			return
		}
		m.toast(feedback.ToastProps{Title: locales.Exported(filepath.Base(path)), Type: feedback.ToastSuccess})
	}
	run := func() (string, error) {
		path, err := m.saveExport(defaultName)
		if err != nil || path == "" {
			return "", err
		}
		if err := os.WriteFile(path, []byte(md), 0o600); err != nil {
			return "", err
		}
		return path, nil
	}
	if m.post == nil {
		path, err := run()
		done(path, err)
		return
	}
	post := m.post
	m.background(func() {
		path, err := run()
		post(func() { done(path, err) })
	})
}

func (m *Model) copyTranscriptMarkdown(c *ui.Context, s agent.Snapshot) {
	c.WriteClipboard(formatTranscriptMarkdown(s, m.now()))
	m.toast(feedback.ToastProps{Title: locales.CopiedMarkdown(), Type: feedback.ToastSuccess})
}

func (m *Model) copySessionID(c *ui.Context, s agent.Snapshot) {
	if s.ID == "" {
		return
	}
	c.WriteClipboard(s.ID)
	m.toast(feedback.ToastProps{Title: locales.CopiedSessionID(s.ID), Type: feedback.ToastSuccess})
}

func (m *Model) copyProviderSessionID(c *ui.Context, s agent.Snapshot) {
	pid := strings.TrimSpace(s.ProviderID)
	if pid == "" {
		return
	}
	c.WriteClipboard(pid)
	m.toast(feedback.ToastProps{Title: locales.CopiedProviderSessionID(pid), Type: feedback.ToastSuccess})
}

func (m *Model) copyFolderPath(c *ui.Context, s agent.Snapshot) {
	cwd := strings.TrimSpace(s.Cwd)
	if cwd == "" {
		return
	}
	c.WriteClipboard(cwd)
	m.toast(feedback.ToastProps{Title: locales.CopiedFolderPath(), Type: feedback.ToastSuccess})
}

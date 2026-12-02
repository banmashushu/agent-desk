package view

import (
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/markdown"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// artifactExtraRoots lets tests add temporary allowlisted artifact roots
// without mutating $HOME.
var artifactExtraRoots []string

type artifactPreviewState struct {
	open      bool
	sessionID string
	path      string
	title     string
	content   string
	isPlan    bool
	problem   string
}

func artifactAllowedRoots() []string {
	var roots []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		roots = append(roots,
			filepath.Join(home, ".gemini", "antigravity-cli", "brain"),
			filepath.Join(home, ".claude", "plans"),
		)
	}
	roots = append(roots, artifactExtraRoots...)
	return roots
}

// resolveAllowlistedArtifactPath validates that candidate refers to an existing
// regular Markdown file inside one of the allowlisted agent artifact
// directories (resolving symlinks so path traversal is impossible).
func resolveAllowlistedArtifactPath(candidate string) (string, bool) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(candidate), "file://") {
		u, err := url.Parse(candidate)
		if err != nil {
			return "", false
		}
		candidate = u.Path
		if len(u.Host) == 2 && u.Host[1] == ':' {
			candidate = u.Host + candidate
		} else if len(candidate) >= 3 && candidate[0] == '/' && candidate[2] == ':' {
			candidate = candidate[1:]
		}
		candidate = filepath.FromSlash(candidate)
	}
	if idx := strings.IndexByte(candidate, '#'); idx >= 0 {
		candidate = candidate[:idx]
	}
	candidate = strings.TrimSpace(candidate)
	if !strings.HasSuffix(strings.ToLower(candidate), ".md") {
		return "", false
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		switch {
		case strings.HasPrefix(candidate, "~/"):
			candidate = filepath.Join(home, candidate[2:])
		case strings.HasPrefix(candidate, ".gemini/"), strings.HasPrefix(candidate, ".claude/"):
			candidate = filepath.Join(home, candidate)
		}
	}
	if !filepath.IsAbs(candidate) {
		return "", false
	}
	realPath, err := filepath.EvalSymlinks(filepath.Clean(candidate))
	if err != nil {
		return "", false
	}
	info, err := os.Stat(realPath)
	if err != nil || info.IsDir() {
		return "", false
	}
	for _, root := range artifactAllowedRoots() {
		realRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(realRoot, realPath)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return realPath, true
		}
	}
	return "", false
}

func isPlanArtifactPath(path string) bool {
	lower := strings.ToLower(filepath.ToSlash(path))
	base := strings.ToLower(filepath.Base(path))
	return strings.Contains(base, "plan") || strings.Contains(lower, "/.claude/plans/")
}

// extractArtifactPathFromTool checks whether a tool item wrote or updated an
// allowlisted agent Markdown artifact (such as Antigravity's
// implementation_plan.md / walkthrough.md or Claude's ~/.claude/plans/*.md).
func extractArtifactPathFromTool(it agent.Item) (string, bool) {
	if it.Kind != agent.ItemTool {
		return "", false
	}
	title := strings.TrimSpace(it.Title)
	if title == "" {
		return "", false
	}
	fields := strings.Fields(title)
	for i := len(fields) - 1; i >= 0; i-- {
		tok := strings.Trim(fields[i], "`\"'()[]")
		if path, ok := resolveAllowlistedArtifactPath(tok); ok {
			return path, true
		}
	}
	return "", false
}

func isArtifactToolItem(it agent.Item) bool {
	_, ok := extractArtifactPathFromTool(it)
	return ok
}

// OpenArtifactPreview loads an allowlisted Markdown artifact into the built-in
// read-only preview modal.
func (m *Model) OpenArtifactPreview(sessionID, path string) {
	st := artifactPreviewState{
		open:      true,
		sessionID: sessionID,
		path:      path,
		title:     filepath.Base(path),
		isPlan:    isPlanArtifactPath(path),
	}
	realPath, ok := resolveAllowlistedArtifactPath(path)
	if !ok {
		st.problem = locales.ArtifactReadFailed()
		m.artifactPreview = st
		return
	}
	st.path = realPath
	st.title = filepath.Base(realPath)
	st.isPlan = isPlanArtifactPath(realPath)
	data, _, err := readPreviewFile(realPath, maxCodePreviewBytes)
	if err != nil || looksBinary(data) {
		slog.Warn("artifact preview could not read file", "path", realPath, "error", err)
		st.problem = locales.ArtifactReadFailed()
		m.artifactPreview = st
		return
	}
	st.content = string(data)
	m.artifactPreview = st
}

func (m *Model) approvePlanArtifact(sessionID string) {
	if sessionID == "" {
		return
	}
	if err := m.core.Send(sessionID, locales.ArtifactPlanApprovedPrompt()); err != nil {
		slog.Warn("approving plan artifact failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Type: feedback.ToastError})
		return
	}
	m.artifactPreview.open = false
	m.Refresh()
}

func (m *Model) artifactToolCard(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, it agent.Item, key string, path string) {
	isPlan := isPlanArtifactPath(path)
	tagLabel := locales.ArtifactDocTag()
	tagColor := display.TagInfo
	if isPlan {
		tagLabel = locales.ArtifactPlanTag()
		tagColor = display.TagProcessing
	}
	ui.Row(c.Key(itemKey("art:"+key))).FillWidth().AlignItems(ui.Center).Gap(10).
		Padding(10, 12).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.BgElevated).
		Children(func() {
			ui.Icon(c, lucide.FileText()).FontSize(16).TextColor(tk.Primary).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					display.Tag(c, tagLabel, display.TagProps{Size: theme.Small, Color: tagColor}).Shrink(0)
					ui.Text(c, filepath.Base(path)).FontSize(13).FontWeight(500).TextColor(tk.Text).SingleLine()
				})
				ui.Text(c, shortenHomePath(path)).FontSize(11).TextColor(tk.TextDescription).SingleLine()
			})
			ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
				if action.Button(c.Key(itemKey("art-open:"+key)), locales.ArtifactOpen(), action.ButtonProps{
					Size: theme.Small,
				}).Clicked() {
					m.OpenArtifactPreview(s.ID, path)
				}
				if isPlan {
					if action.Button(c.Key(itemKey("art-approve:"+key)), locales.ArtifactApprovePlan(), action.ButtonProps{
						Variant: action.Primary, Size: theme.Small,
					}).Disabled(s.Status.Busy()).Clicked() {
						m.approvePlanArtifact(s.ID)
					}
				}
			})
		})
}

func shortenHomePath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(p, home) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

func (m *Model) artifactPreviewModal(c *ui.Context, tk *theme.Tokens) {
	if !m.artifactPreview.open {
		closedDialog(c, &m.artifactPreview.open)
		return
	}
	st := m.artifactPreview
	title := st.title
	if title == "" {
		title = locales.ArtifactDocTag()
	}
	feedback.Modal(c, &m.artifactPreview.open, feedback.ModalProps{
		Title: title, Width: 760, NoFooter: true,
	}, func() {
		ui.Column(c).Gap(10).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				tagLabel := locales.ArtifactDocTag()
				tagColor := display.TagInfo
				if st.isPlan {
					tagLabel = locales.ArtifactPlanTag()
					tagColor = display.TagProcessing
				}
				display.Tag(c, tagLabel, display.TagProps{Size: theme.Small, Color: tagColor}).Shrink(0)
				ui.Text(c, shortenHomePath(st.path)).Grow(1).MinWidth(0).FontSize(11).Font("monospace").TextColor(tk.TextDescription).SingleLine()
				if st.path != "" {
					if action.Button(c, locales.ArtifactOpenExternal(), action.ButtonProps{
						Size: theme.Small, Variant: action.Text,
					}).Clicked() {
						m.launchEditorAt(st.path, 0)
					}
				}
				if st.isPlan && st.sessionID != "" {
					busy := false
					if sess, ok := m.session(st.sessionID); ok {
						busy = sess.Status.Busy()
					}
					if action.Button(c, locales.ArtifactApprovePlan(), action.ButtonProps{
						Variant: action.Primary, Size: theme.Small,
					}).Disabled(busy).Clicked() {
						m.approvePlanArtifact(st.sessionID)
					}
				}
			})
			ui.Box(c).Height(1).Background(tk.BorderSecondary)
			if st.problem != "" {
				ui.Text(c, st.problem).FontSize(13).TextColor(tk.ErrorText)
				return
			}
			ui.Scroll(c).MaxHeight(540).Padding(4, 2).Children(func() {
				var sess agent.Snapshot
				if cur, ok := m.session(st.sessionID); ok {
					sess = cur
				}
				mdText := st.content
				if sess.Cwd != "" {
					mdText = linkifyFileRefs(sess.Cwd, mdText)
				}
				markdown.Markdown(c, mdText, markdown.MarkdownProps{
					Variant: markdown.Chat, FontSize: 13, LineHeight: 1.55,
					OnLink: func(href string) {
						m.HandleMarkdownLink(sess, href, c.Modifiers()&ui.Super != 0)
					},
				})
			})
		})
	})
}

package view

import (
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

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

const (
	artifactPathCacheMaxEntries = 512
	artifactPathCacheTTL        = 3 * time.Second
)

type artifactPathCacheKey struct {
	cleanPath  string
	home       string
	extraRoots string
}

type artifactPathCacheEntry struct {
	realPath  string
	ok        bool
	checkedAt time.Time
}

var (
	artifactPathMu       sync.RWMutex
	artifactPathCache    map[artifactPathCacheKey]artifactPathCacheEntry
	artifactEvalSymlinks = filepath.EvalSymlinks
	artifactStatFn       = os.Stat
	artifactNowFn        = time.Now
)

// invalidateArtifactPathCache clears cached artifact path resolution results.
func invalidateArtifactPathCache() {
	artifactPathMu.Lock()
	artifactPathCache = nil
	artifactPathMu.Unlock()
}

func artifactAllowedRoots() []string {
	home, _ := os.UserHomeDir()
	return artifactAllowedRootsForHome(home)
}

func artifactAllowedRootsForHome(home string) []string {
	var roots []string
	if home != "" {
		roots = append(roots,
			filepath.Join(home, ".gemini", "antigravity-cli", "brain"),
			filepath.Join(home, ".claude", "plans"),
		)
	}
	roots = append(roots, artifactExtraRoots...)
	return roots
}

func artifactExtraRootsKey() string {
	if len(artifactExtraRoots) == 0 {
		return ""
	}
	return strings.Join(artifactExtraRoots, "\x00")
}

func isAllowlistedArtifactImageExt(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	default:
		return false
	}
}

func normalizeAllowlistedCandidate(candidate string, allowExt func(string) bool) (cleanPath, home string, ok bool) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return "", "", false
	}
	if strings.HasPrefix(strings.ToLower(candidate), "file://") {
		u, err := url.Parse(candidate)
		if err != nil {
			return "", "", false
		}
		candidate = u.Path
		if len(u.Host) == 2 && u.Host[1] == ':' {
			candidate = u.Host + candidate
		} else if len(candidate) >= 3 && candidate[0] == '/' && candidate[2] == ':' {
			candidate = candidate[1:]
		}
		candidate = filepath.FromSlash(candidate)
	} else if idx := strings.IndexAny(candidate, "?#"); idx >= 0 {
		candidate = candidate[:idx]
	}
	candidate = strings.TrimSpace(candidate)
	if !allowExt(strings.ToLower(filepath.Ext(candidate))) {
		return "", "", false
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		home = h
		switch {
		case strings.HasPrefix(candidate, "~/"):
			candidate = filepath.Join(home, candidate[2:])
		case strings.HasPrefix(candidate, ".gemini/"), strings.HasPrefix(candidate, ".claude/"):
			candidate = filepath.Join(home, candidate)
		}
	}
	if !filepath.IsAbs(candidate) {
		return "", "", false
	}
	return filepath.Clean(candidate), home, true
}

func normalizeArtifactCandidate(candidate string) (cleanPath, home string, ok bool) {
	return normalizeAllowlistedCandidate(candidate, func(ext string) bool {
		return ext == ".md"
	})
}

// resolveAllowlistedArtifactImagePath validates that candidate refers to an
// existing regular image (.png, .jpg, .jpeg, .gif, .webp) inside one of the
// allowlisted agent artifact/brain directories (resolving symlinks so path
// traversal is impossible).
func resolveAllowlistedArtifactImagePath(candidate string) (string, bool) {
	cleanPath, home, ok := normalizeAllowlistedCandidate(candidate, isAllowlistedArtifactImageExt)
	if !ok {
		return "", false
	}
	return resolveAllowlistedArtifactPathUncached(cleanPath, home)
}

func resolveAllowlistedArtifactPathUncached(cleanPath, home string) (string, bool) {
	realPath, err := artifactEvalSymlinks(cleanPath)
	if err != nil {
		return "", false
	}
	info, err := artifactStatFn(realPath)
	if err != nil || info.IsDir() {
		return "", false
	}
	for _, root := range artifactAllowedRootsForHome(home) {
		realRoot, err := artifactEvalSymlinks(root)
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

func putArtifactPathCache(key artifactPathCacheKey, realPath string, ok bool, now time.Time) {
	artifactPathMu.Lock()
	if artifactPathCache == nil {
		artifactPathCache = make(map[artifactPathCacheKey]artifactPathCacheEntry)
	}
	if _, exists := artifactPathCache[key]; !exists && len(artifactPathCache) >= artifactPathCacheMaxEntries {
		for k, ent := range artifactPathCache {
			if now.Sub(ent.checkedAt) >= artifactPathCacheTTL {
				delete(artifactPathCache, k)
			}
		}
		if len(artifactPathCache) >= artifactPathCacheMaxEntries {
			var oldestKey artifactPathCacheKey
			var oldestTime time.Time
			first := true
			for k, ent := range artifactPathCache {
				if first || ent.checkedAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = ent.checkedAt
					first = false
				}
			}
			if !first {
				delete(artifactPathCache, oldestKey)
			}
		}
	}
	artifactPathCache[key] = artifactPathCacheEntry{
		realPath:  realPath,
		ok:        ok,
		checkedAt: now,
	}
	artifactPathMu.Unlock()
}

// resolveAllowlistedArtifactPath validates that candidate refers to an existing
// regular Markdown file inside one of the allowlisted agent artifact
// directories (resolving symlinks so path traversal is impossible).
// Results are cached with a bounded TTL so per-frame transcript rendering
// avoids repeated filesystem syscalls.
func resolveAllowlistedArtifactPath(candidate string) (string, bool) {
	cleanPath, home, ok := normalizeArtifactCandidate(candidate)
	if !ok {
		return "", false
	}
	key := artifactPathCacheKey{
		cleanPath:  cleanPath,
		home:       home,
		extraRoots: artifactExtraRootsKey(),
	}
	now := artifactNowFn()

	artifactPathMu.RLock()
	if ent, found := artifactPathCache[key]; found && now.Sub(ent.checkedAt) < artifactPathCacheTTL {
		artifactPathMu.RUnlock()
		return ent.realPath, ent.ok
	}
	artifactPathMu.RUnlock()

	realPath, resolved := resolveAllowlistedArtifactPathUncached(cleanPath, home)
	putArtifactPathCache(key, realPath, resolved, artifactNowFn())
	return realPath, resolved
}

// resolveAllowlistedArtifactPathFresh bypasses cached results and refreshes the
// cache entry, used when the user explicitly opens an artifact preview.
func resolveAllowlistedArtifactPathFresh(candidate string) (string, bool) {
	cleanPath, home, ok := normalizeArtifactCandidate(candidate)
	if !ok {
		return "", false
	}
	key := artifactPathCacheKey{
		cleanPath:  cleanPath,
		home:       home,
		extraRoots: artifactExtraRootsKey(),
	}
	realPath, resolved := resolveAllowlistedArtifactPathUncached(cleanPath, home)
	putArtifactPathCache(key, realPath, resolved, artifactNowFn())
	return realPath, resolved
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
	realPath, ok := resolveAllowlistedArtifactPathFresh(path)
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
		m.artifactPreview.content = ""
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
				props := markdown.MarkdownProps{
					Variant: markdown.Chat, FontSize: 13, LineHeight: 1.55,
					OnLink: func(href string) {
						m.HandleMarkdownLink(sess, href, c.Modifiers()&ui.Super != 0)
					},
				}
				if strings.Contains(mdText, "![") {
					props.LoadImage = chatMarkdownImageLoader(m.chatWorkspaceRoots(sess.Cwd))
				}
				markdown.Markdown(c, mdText, props)
			})
		})
	})
	if !m.artifactPreview.open {
		m.artifactPreview.content = ""
	}
}

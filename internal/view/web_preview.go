package view

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/egoist/mygo/native"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

const (
	defaultPreviewURL          = "http://localhost:3000"
	previewMinPanelWidth       = 500
	previewAuthModalWidth      = 580
	maxWebPreviewConsoleLogs   = 100
	maxWebPreviewErrorsToSend  = 15
	previewConsoleDrawerHeight = 180
)

type webPreviewConsoleKey int

// WebPreviewConsoleEntry represents a captured console message, uncaught JS error,
// or failed network request (fetch/XHR) from the embedded web preview.
type WebPreviewConsoleEntry struct {
	Level     string // "error", "warn", "network", "log"
	Message   string
	Source    string
	Timestamp int64
}

// WebPreviewConsoleSource is optionally implemented by a WebPreviewBrowser
// to report console and network errors captured inside the web preview.
type WebPreviewConsoleSource interface {
	SetConsoleCallback(onLog func(entry WebPreviewConsoleEntry))
}

// WebPreviewElement describes a DOM element selected inside the embedded web preview.
type WebPreviewElement struct {
	URL      string
	Selector string
	Tag      string
	ID       string
	Classes  string
	Text     string
	Width    int
	Height   int
	Styles   string
	HTML     string
	PNG      []byte
}

// WebPreviewBrowser abstracts the native WKWebView host so internal/view stays
// pure-Go testable with CGO_ENABLED=0.
type WebPreviewBrowser interface {
	View() native.View
	Navigate(rawURL string)
	Reload()
	GoBack()
	GoForward()
	SetInspecting(enabled bool)
	ApplyAuth(profile config.BrowserAuthProfile)
	ClearAuth(origin string)
	SetCallbacks(onURL func(url string), onPick func(el WebPreviewElement))
}

type webPreviewState struct {
	factory     func() (WebPreviewBrowser, error)
	browser     WebPreviewBrowser
	initErr     string
	active      bool
	savedWidth  float32
	started     bool
	urlInput    string
	currentURL  string
	inspecting  bool
	authOpen    bool
	authInput   string
	authErr     string
	lastAuthNum int
	consoleLogs []WebPreviewConsoleEntry
	consoleOpen bool
}

// SetWebPreviewFactory registers the lazy constructor for the native web preview.
func (m *Model) SetWebPreviewFactory(fn func() (WebPreviewBrowser, error)) {
	m.webPreview.factory = fn
}

// OpenWebPreview opens the right side panel on the Web Preview tab and expands
// it wide enough to browse web apps comfortably.
func (m *Model) OpenWebPreview() {
	m.showSession()
	if !m.webPreview.active && m.panelWidth > 0 && m.panelWidth < previewMinPanelWidth {
		m.webPreview.savedWidth = m.panelWidth
	}
	m.webPreview.active = true
	m.panelOpen = true
	m.fileTree.tab = panelTabPreview
	if m.panelWidth < previewMinPanelWidth {
		m.panelWidth = previewMinPanelWidth
	}
	m.ensureWebPreview()
}

// OpenWebPreviewURL pops open the embedded web preview and navigates to rawURL.
func (m *Model) OpenWebPreviewURL(rawURL string) {
	target := normalizePreviewURL(rawURL)
	wasStarted := m.webPreview.started
	m.webPreview.urlInput = target
	m.webPreview.currentURL = target
	m.OpenWebPreview()
	if wasStarted {
		m.navigateWebPreview(target)
	}
}

// OpenWebPreviewFile opens a local HTML file inside the embedded web preview.
func (m *Model) OpenWebPreviewFile(absPath string) {
	if absPath == "" {
		return
	}
	u := (&url.URL{Scheme: "file", Path: filepath.ToSlash(absPath)}).String()
	m.OpenWebPreviewURL(u)
}

// OpenWebPreviewHTML writes an HTML snippet to a private preview file and opens
// it in the embedded web preview.
func (m *Model) OpenWebPreviewHTML(html string) {
	path, err := saveTempPreviewHTML(m.home, html)
	if err != nil {
		slog.Warn("saving HTML preview snippet failed", "error", err)
		return
	}
	m.OpenWebPreviewFile(path)
}

// CloseWebPreview dismisses the on-demand preview tab, restores the panel
// width, and blanks the embedded webview so idle pages release CPU & memory.
func (m *Model) CloseWebPreview() {
	if m.webPreview.browser != nil {
		if m.webPreview.inspecting {
			m.webPreview.browser.SetInspecting(false)
		}
		m.webPreview.browser.Navigate("about:blank")
	}
	m.webPreview.inspecting = false
	m.webPreview.consoleOpen = false
	m.webPreview.consoleLogs = nil
	m.webPreview.active = false
	m.webPreview.started = false
	if m.fileTree.tab == panelTabPreview {
		m.fileTree.tab = panelTabChanges
	}
	if m.webPreview.savedWidth >= 260 && m.panelWidth == previewMinPanelWidth {
		m.panelWidth = m.webPreview.savedWidth
	}
	m.webPreview.savedWidth = 0
}

// HandleWebTargetClick opens target in the embedded preview on normal click,
// or in the system's external browser when external is true (Cmd+Click).
func (m *Model) HandleWebTargetClick(target string, external bool) {
	t := strings.TrimSpace(target)
	if t == "" {
		return
	}
	lower := strings.ToLower(t)
	if strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") {
		m.openExternalURL(t)
		return
	}
	if !strings.Contains(t, "://") {
		if resolved := m.resolveLocalHTMLTarget(t); resolved != "" {
			m.HandleWebFileClick(resolved, external)
			return
		}
	}
	norm := normalizePreviewURL(t)
	if external {
		m.openExternalURL(norm)
		return
	}
	m.OpenWebPreviewURL(norm)
}

// HandleWebFileClick opens a local HTML file in the embedded preview (normal
// click) or in the external browser (Cmd+Click).
func (m *Model) HandleWebFileClick(absPath string, external bool) {
	if absPath == "" {
		return
	}
	u := (&url.URL{Scheme: "file", Path: filepath.ToSlash(absPath)}).String()
	if external {
		m.openExternalURL(u)
		return
	}
	m.OpenWebPreviewURL(u)
}

// HandleWebHTMLClick previews an inline HTML code snippet (normal click) or
// opens it in the external browser (Cmd+Click).
func (m *Model) HandleWebHTMLClick(html string, external bool) {
	path, err := saveTempPreviewHTML(m.home, html)
	if err != nil {
		slog.Warn("saving HTML preview snippet failed", "error", err)
		return
	}
	m.HandleWebFileClick(path, external)
}

func (m *Model) resolveLocalHTMLTarget(raw string) string {
	clean := strings.SplitN(raw, "#", 2)[0]
	clean = strings.SplitN(clean, "?", 2)[0]
	if !isHTMLFile(clean) {
		return ""
	}
	if filepath.IsAbs(clean) {
		if _, err := os.Stat(clean); err == nil {
			return clean
		}
		return ""
	}
	if s, ok := m.Selected(); ok && s.Cwd != "" {
		cand := filepath.Join(s.Cwd, filepath.FromSlash(clean))
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return ""
}

func (m *Model) openExternalURL(target string) {
	if m.openExternal == nil || target == "" {
		return
	}
	if err := m.openExternal(target); err != nil {
		slog.Warn("opening URL in external browser failed", "url", target, "error", err)
	}
}

func isHTMLFile(p string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(p)))
	return ext == ".html" || ext == ".htm"
}

var (
	reFencedHTML = regexp.MustCompile("(?is)```(?:html|htm)\\s*\\n([\\s\\S]*?)\\n```")
	reToolURL    = regexp.MustCompile(`https?://[^\s"'<>()\[\]{}` + "`" + `]+`)
)

// extractHTMLSnippet returns the first fenced HTML block (or standalone HTML
// document) found in an assistant reply, or "" when none is present.
func extractHTMLSnippet(md string) string {
	if m := reFencedHTML.FindStringSubmatch(md); len(m) == 2 {
		body := strings.TrimSpace(m[1])
		if body != "" {
			return body
		}
	}
	trimmed := strings.TrimSpace(md)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html") {
		return trimmed
	}
	return ""
}

// extractToolURLs finds up to 3 distinct http(s) URLs printed by a tool
// (such as dev server startup output like http://localhost:5173), skipping
// XML/SVG namespace URIs that are not browsable web pages.
func extractToolURLs(text string) []string {
	matches := reToolURL.FindAllString(text, 8)
	if len(matches) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, raw := range matches {
		u := strings.TrimRight(raw, ".,;:!?")
		if u == "" || seen[u] || isNonPageNamespaceURL(u) {
			continue
		}
		seen[u] = true
		out = append(out, u)
		if len(out) >= 3 {
			break
		}
	}
	return out
}

func isNonPageNamespaceURL(raw string) bool {
	lower := strings.ToLower(strings.TrimRight(strings.TrimSpace(raw), "/"))
	switch lower {
	case "http://www.w3.org/2000/svg",
		"https://www.w3.org/2000/svg",
		"http://www.w3.org/1999/xhtml",
		"https://www.w3.org/1999/xhtml",
		"http://www.w3.org/1999/xlink",
		"https://www.w3.org/1999/xlink",
		"http://www.w3.org/2000/xmlns",
		"http://www.w3.org/xml/1998/namespace":
		return true
	}
	return strings.HasPrefix(lower, "http://schemas.openxmlformats.org/") ||
		strings.HasPrefix(lower, "https://schemas.openxmlformats.org/")
}

func saveTempPreviewHTML(home, html string) (string, error) {
	dir := filepath.Join(os.TempDir(), "agent-desk-preview")
	if home != "" {
		dir = filepath.Join(home, ".agent-desk", "preview")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(html))
	name := "preview-" + hex.EncodeToString(sum[:6]) + ".html"
	full := filepath.Join(dir, name)
	if err := os.WriteFile(full, []byte(html), 0o600); err != nil {
		return "", err
	}
	return full, nil
}

func (m *Model) previewAuthStore() *config.PreviewAuthStore {
	if m.settings.hooks == nil {
		return nil
	}
	return m.settings.hooks.PreviewAuth
}

func (m *Model) activePreviewURL() string {
	if u := strings.TrimSpace(m.webPreview.currentURL); u != "" {
		return u
	}
	return normalizePreviewURL(m.webPreview.urlInput)
}

func normalizePreviewURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return defaultPreviewURL
	}
	if strings.HasPrefix(s, ":") {
		return "http://localhost" + s
	}
	if !strings.Contains(s, "://") {
		return "http://" + s
	}
	return s
}

func (m *Model) ensureWebPreview() WebPreviewBrowser {
	if m.webPreview.urlInput == "" {
		m.webPreview.urlInput = defaultPreviewURL
	}
	if m.webPreview.currentURL == "" {
		m.webPreview.currentURL = normalizePreviewURL(m.webPreview.urlInput)
	}
	if m.webPreview.browser != nil {
		if !m.webPreview.started {
			m.webPreview.started = true
			m.navigateWebPreview(m.webPreview.currentURL)
		}
		return m.webPreview.browser
	}
	if m.webPreview.factory == nil || m.webPreview.initErr != "" {
		return nil
	}
	b, err := m.webPreview.factory()
	if err != nil {
		slog.Warn("creating native web preview failed", "error", err)
		m.webPreview.initErr = err.Error()
		return nil
	}
	m.webPreview.browser = b
	post := m.post
	b.SetCallbacks(
		func(u string) {
			m.toMain(post, func() {
				if u == "" || u == "about:blank" {
					return
				}
				m.webPreview.currentURL = u
				m.webPreview.urlInput = u
			})
		},
		func(el WebPreviewElement) {
			m.toMain(post, func() { m.handleWebPreviewPick(el) })
		},
	)
	if cs, ok := b.(WebPreviewConsoleSource); ok {
		cs.SetConsoleCallback(func(entry WebPreviewConsoleEntry) {
			m.toMain(post, func() { m.appendWebPreviewConsole(entry) })
		})
	}
	if !m.webPreview.started {
		m.webPreview.started = true
		m.navigateWebPreview(m.webPreview.currentURL)
	}
	return b
}

func (m *Model) navigateWebPreview(rawURL string) {
	target := normalizePreviewURL(rawURL)
	m.webPreview.urlInput = target
	m.webPreview.currentURL = target
	b := m.ensureWebPreview()
	if b == nil {
		return
	}
	if store := m.previewAuthStore(); store != nil {
		if prof, ok := store.Get(target); ok && prof.KeyCount() > 0 {
			b.ApplyAuth(prof)
		}
	}
	b.Navigate(target)
}

func (m *Model) toggleWebPreviewInspect() {
	b := m.ensureWebPreview()
	m.webPreview.inspecting = !m.webPreview.inspecting
	if b != nil {
		b.SetInspecting(m.webPreview.inspecting)
	}
}

func (m *Model) openExternalPreview() {
	target := m.activePreviewURL()
	if m.openExternal == nil {
		return
	}
	if err := m.openExternal(target); err != nil {
		slog.Warn("opening preview URL in external browser failed", "url", target, "error", err)
	}
}

func (m *Model) handleWebPreviewPick(el WebPreviewElement) {
	m.webPreview.inspecting = false
	s, ok := m.Selected()
	if !ok {
		return
	}
	block := formatPickedElementPrompt(el)
	cur := strings.TrimSpace(*m.draft(s.ID))
	next := block
	if cur != "" {
		next = cur + "\n\n" + block
	}
	m.queueDraftReplace(s.ID, next)
	m.focusComposer = true

	if len(el.PNG) > 0 && m.savePaste != nil {
		pngCopy := append([]byte(nil), el.PNG...)
		m.attachPastedImage(s.ID, pngCopy)
	}

	tag := el.Tag
	if tag == "" {
		tag = "element"
	}
	m.toast(feedback.ToastProps{
		Title:       locales.WebPreviewPicked(tag),
		Description: el.Selector,
		Type:        feedback.ToastSuccess,
	})
}

func formatPickedElementPrompt(el WebPreviewElement) string {
	var b strings.Builder
	b.WriteString("[Web Preview Element]\n")
	if el.URL != "" {
		fmt.Fprintf(&b, "- URL: %s\n", el.URL)
	}
	if el.Selector != "" {
		fmt.Fprintf(&b, "- Selector: `%s`\n", el.Selector)
	}
	if el.Width > 0 || el.Height > 0 {
		fmt.Fprintf(&b, "- Size: %d×%dpx\n", el.Width, el.Height)
	}
	if t := strings.TrimSpace(el.Text); t != "" {
		fmt.Fprintf(&b, "- Text: %q\n", t)
	}
	if st := strings.TrimSpace(el.Styles); st != "" {
		fmt.Fprintf(&b, "- Styles: %s\n", st)
	}
	if html := strings.TrimSpace(el.HTML); html != "" {
		fmt.Fprintf(&b, "- HTML:\n```html\n%s\n```", html)
	}
	return strings.TrimSpace(b.String())
}

func (m *Model) appendWebPreviewConsole(entry WebPreviewConsoleEntry) {
	entry.Level = strings.ToLower(strings.TrimSpace(entry.Level))
	if entry.Level == "" {
		entry.Level = "log"
	}
	entry.Message = strings.TrimSpace(entry.Message)
	entry.Source = strings.TrimSpace(entry.Source)
	if entry.Message == "" && entry.Source == "" {
		return
	}
	m.webPreview.consoleLogs = append(m.webPreview.consoleLogs, entry)
	if len(m.webPreview.consoleLogs) > maxWebPreviewConsoleLogs {
		excess := len(m.webPreview.consoleLogs) - maxWebPreviewConsoleLogs
		copy(m.webPreview.consoleLogs, m.webPreview.consoleLogs[excess:])
		m.webPreview.consoleLogs = m.webPreview.consoleLogs[:maxWebPreviewConsoleLogs]
	}
}

func (m *Model) clearWebPreviewConsole() {
	m.webPreview.consoleLogs = nil
}

func (m *Model) webPreviewConsoleCounts() (errNet int, warn int, total int) {
	total = len(m.webPreview.consoleLogs)
	for _, e := range m.webPreview.consoleLogs {
		switch e.Level {
		case "error", "network":
			errNet++
		case "warn":
			warn++
		}
	}
	return errNet, warn, total
}

func (m *Model) sendWebPreviewErrorsToAgent() bool {
	s, ok := m.Selected()
	if !ok {
		return false
	}
	block := formatWebPreviewConsolePrompt(m.activePreviewURL(), m.webPreview.consoleLogs)
	if block == "" {
		return false
	}
	cur := strings.TrimSpace(*m.draft(s.ID))
	next := block
	if cur != "" {
		next = cur + "\n\n" + block
	}
	m.queueDraftReplace(s.ID, next)
	m.focusComposer = true
	m.toast(feedback.ToastProps{
		Title:       locales.WebPreviewConsoleAddedToast(),
		Description: m.activePreviewURL(),
		Type:        feedback.ToastSuccess,
	})
	return true
}

func formatWebPreviewConsolePrompt(pageURL string, entries []WebPreviewConsoleEntry) string {
	if len(entries) == 0 {
		return ""
	}
	var filtered []WebPreviewConsoleEntry
	for _, e := range entries {
		if e.Level == "error" || e.Level == "network" || e.Level == "warn" {
			filtered = append(filtered, e)
		}
	}
	if len(filtered) == 0 {
		filtered = entries
	}
	if len(filtered) > maxWebPreviewErrorsToSend {
		filtered = filtered[len(filtered)-maxWebPreviewErrorsToSend:]
	}

	var b strings.Builder
	b.WriteString("[Web Preview Console & Network Errors]\n")
	if u := strings.TrimSpace(pageURL); u != "" {
		fmt.Fprintf(&b, "- URL: %s\n", u)
	}
	fmt.Fprintf(&b, "- Entries: %d\n\n", len(filtered))
	for i, e := range filtered {
		tag := consoleLevelTag(e.Level)
		msg := strings.TrimSpace(e.Message)
		if strings.Contains(msg, "\n") {
			fmt.Fprintf(&b, "%d. **[%s]**\n```\n%s\n```\n", i+1, tag, msg)
		} else {
			fmt.Fprintf(&b, "%d. **[%s]** %s\n", i+1, tag, msg)
		}
		if src := strings.TrimSpace(e.Source); src != "" && src != msg {
			fmt.Fprintf(&b, "   - Source: `%s`\n", src)
		}
	}
	b.WriteString("\nPlease investigate and fix these browser console/network errors.")
	return strings.TrimSpace(b.String())
}

func consoleLevelTag(level string) string {
	switch level {
	case "error":
		return "ERR"
	case "network":
		return "NET"
	case "warn":
		return "WARN"
	default:
		return "LOG"
	}
}

func (m *Model) openWebPreviewAuthModal() {
	m.webPreview.authOpen = true
	m.webPreview.authErr = ""
}

func (m *Model) submitWebPreviewAuth() bool {
	prof, err := config.ParseBrowserAuthImport(m.webPreview.authInput, m.activePreviewURL())
	if err != nil {
		m.webPreview.authErr = err.Error()
		return false
	}
	merged := prof
	if store := m.previewAuthStore(); store != nil {
		saved, err := store.Merge(prof)
		if err != nil {
			m.webPreview.authErr = err.Error()
			return false
		}
		merged = saved
	}
	b := m.ensureWebPreview()
	if b != nil {
		b.ApplyAuth(merged)
		curOrigin := config.NormalizeOrigin(m.activePreviewURL())
		if curOrigin != merged.Origin {
			m.navigateWebPreview(merged.Origin)
		} else {
			b.Reload()
		}
	} else if config.NormalizeOrigin(m.activePreviewURL()) != merged.Origin {
		m.webPreview.urlInput = merged.Origin
		m.webPreview.currentURL = merged.Origin
	}
	m.webPreview.authOpen = false
	m.webPreview.authInput = ""
	m.webPreview.authErr = ""
	m.webPreview.lastAuthNum = prof.KeyCount()
	m.toast(feedback.ToastProps{
		Title: locales.WebPreviewAuthImported(strconv.Itoa(prof.KeyCount()), merged.Origin),
		Type:  feedback.ToastSuccess,
	})
	return true
}

func (m *Model) clearWebPreviewAuth() {
	origin := config.NormalizeOrigin(m.activePreviewURL())
	if origin == "" {
		return
	}
	if store := m.previewAuthStore(); store != nil {
		if err := store.Delete(origin); err != nil {
			slog.Warn("clearing preview auth failed", "origin", origin, "error", err)
		}
	}
	if b := m.webPreview.browser; b != nil {
		b.ClearAuth(origin)
		b.Reload()
	}
	m.toast(feedback.ToastProps{
		Title: locales.WebPreviewAuthCleared(origin),
		Type:  feedback.ToastInfo,
	})
}

func (m *Model) webPreviewSection(c *ui.Context, tk *theme.Tokens) {
	b := m.ensureWebPreview()
	activeURL := m.activePreviewURL()
	savedCount := 0
	if store := m.previewAuthStore(); store != nil {
		if prof, ok := store.Get(activeURL); ok {
			savedCount = prof.KeyCount()
		}
	}

	ui.Column(c).Grow(1).Basis(0).MinHeight(0).Padding(8).Gap(8).Children(func() {
		// Row 1: Navigation + URL input + Open in External Browser.
		ui.Row(c).Shrink(0).Gap(4).AlignItems(ui.Center).Children(func() {
			if action.ActionIcon(c, lucide.ChevronLeft(), small(locales.WebPreviewBack())).Label(locales.WebPreviewBack()).Clicked() {
				if b != nil {
					b.GoBack()
				}
			}
			if action.ActionIcon(c, lucide.ChevronRight(), small(locales.WebPreviewForward())).Label(locales.WebPreviewForward()).Clicked() {
				if b != nil {
					b.GoForward()
				}
			}
			if action.ActionIcon(c, lucide.RefreshCw(), small(locales.WebPreviewReload())).Label(locales.WebPreviewReload()).Clicked() {
				if b != nil {
					b.Reload()
				}
			}
			field.Input(c, &m.webPreview.urlInput, field.InputProps{
				Size:        theme.Small,
				Placeholder: locales.WebPreviewURLPlaceholder(),
			}).Grow(1).MinWidth(0).Label(locales.WebPreviewURLPlaceholder()).OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					m.navigateWebPreview(k.Text())
					return true
				}
				return false
			})
			if action.ActionIcon(c, lucide.ExternalLink(), small(locales.WebPreviewOpenExternal())).Label(locales.WebPreviewOpenExternal()).Clicked() {
				m.openExternalPreview()
			}
			if action.ActionIcon(c, lucide.X(), small(locales.WebPreviewClose())).Label(locales.WebPreviewClose()).Clicked() {
				m.CloseWebPreview()
			}
		})

		// Row 2: Click-to-Inspect DOM Picker + Import External Browser Keys.
		ui.Row(c).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
			inspectLabel := locales.WebPreviewInspect()
			if m.webPreview.inspecting {
				inspectLabel = locales.WebPreviewInspecting()
			}
			inspectBtn := ui.ButtonBase(c).Label(inspectLabel).Row().Height(26).Padding(0, 10).Gap(5).
				AlignItems(ui.Center).Radius(tk.BorderRadius).Cursor(ui.CursorPointer)
			if m.webPreview.inspecting {
				inspectBtn.Background(tk.Primary).TextColor(tk.BgContainer)
			} else {
				inspectBtn.Background(tk.FillTertiary).TextColor(tk.Text)
				if inspectBtn.Hovered() {
					inspectBtn.Background(tk.FillSecondary)
				}
			}
			inspectBtn.Children(func() {
				ui.Icon(c, lucide.MousePointerClick()).FontSize(12).Shrink(0)
				ui.Text(c, inspectLabel).FontSize(12).FontWeight(500).SingleLine()
			})
			overlay.Tooltip(c, inspectBtn, locales.WebPreviewInspect(), overlay.TooltipProps{})
			if inspectBtn.Clicked() {
				m.toggleWebPreviewInspect()
			}

			authLabel := locales.WebPreviewAuthButton()
			if savedCount > 0 {
				authLabel = locales.WebPreviewAuthBadge(strconv.Itoa(savedCount))
			}
			authBtn := ui.ButtonBase(c).Label(authLabel).Row().Height(26).Padding(0, 10).Gap(5).
				AlignItems(ui.Center).Radius(tk.BorderRadius).Cursor(ui.CursorPointer)
			if savedCount > 0 {
				authBtn.Background(tk.SuccessBg).Border(1, tk.SuccessBorder).TextColor(tk.SuccessText)
			} else {
				authBtn.Background(tk.FillTertiary).TextColor(tk.Text)
				if authBtn.Hovered() {
					authBtn.Background(tk.FillSecondary)
				}
			}
			authBtn.Children(func() {
				ui.Icon(c, lucide.KeyRound()).FontSize(12).Shrink(0)
				ui.Text(c, authLabel).FontSize(12).FontWeight(500).SingleLine()
			})
			overlay.Tooltip(c, authBtn, locales.WebPreviewAuthTitle(), overlay.TooltipProps{})
			if authBtn.Clicked() {
				m.openWebPreviewAuthModal()
			}

			errNetCount, warnCount, totalCount := m.webPreviewConsoleCounts()
			consoleLabel := locales.WebPreviewConsole()
			if totalCount > 0 {
				consoleLabel = locales.WebPreviewConsoleCount(strconv.Itoa(totalCount))
			}
			consoleBtn := ui.ButtonBase(c).Label(consoleLabel).Row().Height(26).Padding(0, 10).Gap(5).
				AlignItems(ui.Center).Radius(tk.BorderRadius).Cursor(ui.CursorPointer)
			switch {
			case errNetCount > 0:
				consoleBtn.Background(tk.ErrorBg).Border(1, tk.ErrorBorder).TextColor(tk.ErrorText)
			case warnCount > 0:
				consoleBtn.Background(tk.WarningBg).Border(1, tk.WarningBorder).TextColor(tk.WarningText)
			case m.webPreview.consoleOpen:
				consoleBtn.Background(tk.FillSecondary).Border(1, tk.BorderSecondary).TextColor(tk.Text)
			default:
				consoleBtn.Background(tk.FillTertiary).TextColor(tk.Text)
				if consoleBtn.Hovered() {
					consoleBtn.Background(tk.FillSecondary)
				}
			}
			consoleBtn.Children(func() {
				ui.Icon(c, lucide.Terminal()).FontSize(12).Shrink(0)
				ui.Text(c, consoleLabel).FontSize(12).FontWeight(500).SingleLine()
			})
			overlay.Tooltip(c, consoleBtn, locales.WebPreviewConsoleTitle(), overlay.TooltipProps{})
			if consoleBtn.Clicked() {
				m.webPreview.consoleOpen = !m.webPreview.consoleOpen
			}

			ui.Spacer(c)
		})

		// Native WKWebView container (or test placeholder).
		minVPHeight := float32(200)
		if m.webPreview.consoleOpen {
			minVPHeight = 120
		}
		viewport := ui.Box(c).Grow(1).Basis(0).MinHeight(minVPHeight).
			Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.BgLayout).Clip()
		viewport.Children(func() {
			if b != nil && b.View() != nil {
				ui.NativeView(c, b.View()).Fill()
				return
			}
			ui.Column(c).Fill().Center().Padding(20).Gap(8).Children(func() {
				ui.Icon(c, lucide.Globe()).FontSize(28).TextColor(tk.TextDescription)
				ui.Text(c, activeURL).Font("monospace").FontSize(12).TextColor(tk.TextSecondary)
				msg := locales.WebPreviewUnavailable()
				if m.webPreview.initErr != "" {
					msg = m.webPreview.initErr
				}
				ui.Text(c, msg).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			})
		})

		if m.webPreview.consoleOpen {
			m.webPreviewConsoleDrawer(c, tk)
		}
	})
}

func (m *Model) webPreviewConsoleDrawer(c *ui.Context, tk *theme.Tokens) {
	errNetCount, warnCount, totalCount := m.webPreviewConsoleCounts()
	ui.Column(c).Height(previewConsoleDrawerHeight).Shrink(0).
		Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Clip().Children(func() {
		// Header bar: title + count badge + Send Errors to Agent + Clear.
		ui.Row(c).Height(32).Shrink(0).PaddingX(10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Terminal()).FontSize(12).TextColor(tk.TextSecondary).Shrink(0)
			ui.Text(c, locales.WebPreviewConsoleTitle()).FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
			if errNetCount > 0 {
				display.Tag(c, locales.WebPreviewConsoleErrTag(strconv.Itoa(errNetCount)), display.TagProps{
					Size:  theme.Small,
					Color: display.TagError,
				}).Shrink(0)
			} else if warnCount > 0 {
				display.Tag(c, locales.WebPreviewConsoleWarnTag(strconv.Itoa(warnCount)), display.TagProps{
					Size:  theme.Small,
					Color: display.TagWarning,
				}).Shrink(0)
			}
			ui.Spacer(c)
			if action.Button(c, locales.WebPreviewConsoleSend(), action.ButtonProps{
				Variant: action.Primary,
				Size:    theme.Small,
			}).Label(locales.WebPreviewConsoleSend()).Disabled(totalCount == 0).Shrink(0).Clicked() {
				m.sendWebPreviewErrorsToAgent()
			}
			if action.Button(c, locales.WebPreviewConsoleClear(), action.ButtonProps{
				Size: theme.Small,
			}).Label(locales.WebPreviewConsoleClear()).Disabled(totalCount == 0).Shrink(0).Clicked() {
				m.clearWebPreviewConsole()
			}
		})
		ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)

		// Scrollable list of captured console & network entries.
		ui.Scroll(c).Grow(1).Basis(0).Padding(6, 8).Gap(4).Children(func() {
			if totalCount == 0 {
				ui.Text(c, locales.WebPreviewConsoleEmpty()).FontSize(11).TextColor(tk.TextDescription)
				return
			}
			for i, entry := range m.webPreview.consoleLogs {
				tag := consoleLevelTag(entry.Level)
				tagColor := display.TagColor("")
				msgColor := tk.TextSecondary
				switch entry.Level {
				case "error":
					tagColor = display.TagError
					msgColor = tk.ErrorText
				case "network":
					tagColor = display.TagError
					msgColor = tk.ErrorText
				case "warn":
					tagColor = display.TagWarning
					msgColor = tk.WarningText
				}
				ui.Row(c.Key(webPreviewConsoleKey(i))).Gap(6).Padding(2, 4).Radius(tk.BorderRadiusSM).AlignItems(ui.Start).Children(func() {
					display.Tag(c, tag, display.TagProps{Size: theme.Small, Color: tagColor}).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, entry.Message).Font("monospace").FontSize(11).TextColor(msgColor).Selectable()
						if entry.Source != "" {
							ui.Text(c, entry.Source).Font("monospace").FontSize(10).TextColor(tk.TextDescription).SingleLine()
						}
					})
				})
			}
		})
	})
}

func (m *Model) webPreviewAuthModal(c *ui.Context, tk *theme.Tokens) {
	if !m.webPreview.authOpen {
		closedDialog(c, &m.webPreview.authOpen)
		return
	}
	activeURL := m.activePreviewURL()
	origin := config.NormalizeOrigin(activeURL)
	var saved config.BrowserAuthProfile
	hasSaved := false
	if store := m.previewAuthStore(); store != nil {
		saved, hasSaved = store.Get(activeURL)
	}

	feedback.Modal(c, &m.webPreview.authOpen, feedback.ModalProps{
		Title:    locales.WebPreviewAuthTitle(),
		Width:    previewAuthModalWidth,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(12).Children(func() {
			ui.Text(c, locales.WebPreviewAuthDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary)

			// Current origin & saved keys status bar.
			ui.Row(c).Padding(8, 10).Gap(8).AlignItems(ui.Center).
				Radius(tk.BorderRadius).Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
				ui.Icon(c, lucide.Globe()).FontSize(13).TextColor(tk.Primary).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, origin).Font("monospace").FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
					if hasSaved && saved.KeyCount() > 0 {
						ui.Text(c, locales.WebPreviewAuthSummary(
							strconv.Itoa(len(saved.Cookies)),
							strconv.Itoa(len(saved.LocalStorage)),
							strconv.Itoa(len(saved.SessionStorage)),
							strconv.Itoa(len(saved.Headers)),
						)).FontSize(11).TextColor(tk.SuccessText).SingleLine()
					} else {
						ui.Text(c, locales.WebPreviewAuthEmpty()).FontSize(11).TextColor(tk.TextDescription).SingleLine()
					}
				})
				if hasSaved && saved.KeyCount() > 0 {
					if action.Button(c, locales.WebPreviewAuthClear(), action.ButtonProps{
						Size: theme.Small,
					}).TextColor(tk.ErrorText).Shrink(0).Clicked() {
						m.clearWebPreviewAuth()
					}
				}
			})

			// Step 1: Copy one-liner export script or jump to external browser.
			ui.Column(c).Padding(10, 12).Gap(8).Radius(tk.BorderRadius).
				Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, lucide.Terminal()).FontSize(13).TextColor(tk.Primary).Shrink(0)
					ui.Text(c, locales.WebPreviewAuthGuideTitle()).FontSize(12).FontWeight(600).TextColor(tk.Text)
				})
				ui.Text(c, locales.WebPreviewAuthGuideBody()).FontSize(12).TextColor(tk.TextSecondary)
				ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
					if action.Button(c, locales.WebPreviewAuthCopyScript(), action.ButtonProps{
						Size: theme.Small,
					}).Shrink(0).Clicked() {
						c.WriteClipboard(config.BrowserExportSnippet)
						m.toast(feedback.ToastProps{
							Title: locales.WebPreviewAuthScriptCopied(),
							Type:  feedback.ToastSuccess,
						})
					}
					if action.Button(c, locales.WebPreviewOpenExternal(), action.ButtonProps{
						Size: theme.Small,
					}).Shrink(0).Clicked() {
						m.openExternalPreview()
					}
					display.Tag(c, "Chrome · Arc · Safari · Edge", display.TagProps{Size: theme.Small})
				})
			})

			// Step 2: Paste area for JSON / cURL / Cookie / KEY=VALUE.
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, locales.WebPreviewAuthInputLabel()).FontSize(12).FontWeight(500).TextColor(tk.Text)
				field.TextArea(c, &m.webPreview.authInput, field.TextAreaProps{
					Placeholder: locales.WebPreviewAuthInputPlaceholder(),
					MinRows:     5,
					MaxRows:     8,
				}).Label(locales.WebPreviewAuthInputLabel())
				if m.webPreview.authErr != "" {
					ui.Text(c, m.webPreview.authErr).FontSize(12).TextColor(tk.ErrorText)
				}
			})

			// Footer actions.
			ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
				if action.Button(c, locales.QuitCancel(), action.ButtonProps{}).Clicked() {
					m.webPreview.authOpen = false
					m.webPreview.authErr = ""
				}
				if action.Button(c, locales.WebPreviewAuthImport(), action.ButtonProps{
					Variant: action.Primary,
				}).Disabled(strings.TrimSpace(m.webPreview.authInput) == "").Clicked() {
					m.submitWebPreviewAuth()
				}
			})
		})
	})
}

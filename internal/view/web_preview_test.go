package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/native"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

type fakeWebPreviewBrowser struct {
	navigated  []string
	reloads    int
	backs      int
	forwards   int
	inspecting bool
	applied    []config.BrowserAuthProfile
	cleared    []string
	onURL      func(string)
	onPick     func(WebPreviewElement)
}

func (f *fakeWebPreviewBrowser) View() native.View          { return nil }
func (f *fakeWebPreviewBrowser) Navigate(rawURL string)     { f.navigated = append(f.navigated, rawURL) }
func (f *fakeWebPreviewBrowser) Reload()                    { f.reloads++ }
func (f *fakeWebPreviewBrowser) GoBack()                    { f.backs++ }
func (f *fakeWebPreviewBrowser) GoForward()                 { f.forwards++ }
func (f *fakeWebPreviewBrowser) SetInspecting(enabled bool) { f.inspecting = enabled }
func (f *fakeWebPreviewBrowser) ApplyAuth(p config.BrowserAuthProfile) {
	f.applied = append(f.applied, p)
}
func (f *fakeWebPreviewBrowser) ClearAuth(origin string) { f.cleared = append(f.cleared, origin) }
func (f *fakeWebPreviewBrowser) SetCallbacks(onURL func(string), onPick func(WebPreviewElement)) {
	f.onURL = onURL
	f.onPick = onPick
}

func TestWebPreviewNavigateAuthInspectAndExternal(t *testing.T) {
	dir := t.TempDir()
	authStore, err := config.OpenPreviewAuth(filepath.Join(dir, "preview_auth.json"))
	if err != nil {
		t.Fatalf("OpenPreviewAuth: %v", err)
	}
	settingsStore, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatalf("config.Open: %v", err)
	}
	// Pre-seed saved auth for localhost:3000 so opening preview auto-applies it.
	if _, err := authStore.Merge(config.BrowserAuthProfile{
		Origin:  "http://localhost:3000",
		Cookies: map[string]string{"sid": "preseeded"},
	}); err != nil {
		t.Fatalf("Merge preseed: %v", err)
	}

	c := &fakeCore{
		sessions: []agent.Snapshot{{
			ID:       "s1",
			Provider: agent.Claude,
			Cwd:      dir,
			Title:    "UI Polish",
		}},
	}
	m := NewModel(c)
	m.UseSettings(Settings{
		Store:       settingsStore,
		PreviewAuth: authStore,
		Locale:      func() string { return "en" },
		SetLocale:   func(string) {},
	})

	fake := &fakeWebPreviewBrowser{}
	m.SetWebPreviewFactory(func() (WebPreviewBrowser, error) { return fake, nil })

	var openedExternal []string
	m.openExternal = func(u string) error {
		openedExternal = append(openedExternal, u)
		return nil
	}
	m.savePaste = func(png []byte) (string, error) {
		p := filepath.Join(dir, "picked.png")
		return p, os.WriteFile(p, png, 0o600)
	}

	// Open Web Preview and verify auto-apply of pre-seeded auth + initial navigation.
	m.OpenWebPreview()
	if m.fileTree.tab != panelTabPreview || m.panelWidth < previewMinPanelWidth {
		t.Fatalf("expected preview tab active and panel widened, got tab=%d width=%v", m.fileTree.tab, m.panelWidth)
	}
	if len(fake.applied) != 1 || fake.applied[0].Cookies["sid"] != "preseeded" {
		t.Fatalf("expected preseeded auth applied on open, got %+v", fake.applied)
	}
	if len(fake.navigated) != 1 || fake.navigated[0] != "http://localhost:3000" {
		t.Fatalf("expected navigate to http://localhost:3000, got %+v", fake.navigated)
	}

	// Simulate SPA navigation inside WKWebView updating live URL, then click External Browser.
	fake.onURL("http://localhost:3000/dashboard?tab=billing")
	tt := newTester(t, m)
	tt.Frame()
	if err := tt.Click(locales.WebPreviewOpenExternal()); err != nil {
		t.Fatalf("click open external: %v", err)
	}
	tt.Frame()
	if len(openedExternal) != 1 || openedExternal[0] != "http://localhost:3000/dashboard?tab=billing" {
		t.Fatalf("expected external browser open for live URL, got %+v", openedExternal)
	}

	// Import external browser keys via DevTools JSON bundle.
	m.openWebPreviewAuthModal()
	m.webPreview.authInput = `{"origin":"http://localhost:3000","cookies":"token=abc123","localStorage":{"theme":"dark","jwt":"xyz"}}`
	if !m.submitWebPreviewAuth() {
		t.Fatalf("expected auth import to succeed, got err=%q", m.webPreview.authErr)
	}
	saved, ok := authStore.Get("http://localhost:3000")
	if !ok || saved.Cookies["sid"] != "preseeded" || saved.Cookies["token"] != "abc123" || saved.LocalStorage["jwt"] != "xyz" {
		t.Fatalf("expected merged auth keys persisted, got %+v (ok=%v)", saved, ok)
	}
	if fake.reloads != 1 {
		t.Fatalf("expected preview reload after same-origin auth import, got %d", fake.reloads)
	}

	// Toggle inspect mode and simulate clicking a DOM element with PNG snapshot.
	m.toggleWebPreviewInspect()
	if !fake.inspecting {
		t.Fatalf("expected browser inspect mode enabled")
	}
	fake.onPick(WebPreviewElement{
		URL:      "http://localhost:3000/dashboard",
		Selector: "button.cta-primary",
		Tag:      "button",
		Text:     "Upgrade Plan",
		Width:    140,
		Height:   40,
		Styles:   "background-color: rgb(22, 119, 255); font-size: 14px",
		HTML:     `<button class="cta-primary">Upgrade Plan</button>`,
		PNG:      []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a},
	})
	if m.webPreview.inspecting {
		t.Fatalf("expected inspect mode cleared after pick")
	}
	if len(m.attached["s1"]) != 1 || filepath.Base(m.attached["s1"][0]) != "picked.png" {
		t.Fatalf("expected picked element PNG attached, got %+v", m.attached["s1"])
	}
	draft := m.pendingDraft["s1"]
	if !strings.Contains(draft, "button.cta-primary") || !strings.Contains(draft, "Upgrade Plan") || !strings.Contains(draft, "140×40px") {
		t.Fatalf("expected formatted element details in draft, got:\n%s", draft)
	}

	// Clear saved keys for origin.
	m.clearWebPreviewAuth()
	if _, ok := authStore.Get("http://localhost:3000"); ok {
		t.Fatalf("expected auth profile deleted after clear")
	}
	if len(fake.cleared) != 1 || fake.cleared[0] != "http://localhost:3000" {
		t.Fatalf("expected ClearAuth called on browser, got %+v", fake.cleared)
	}
}

func TestNormalizePreviewURL(t *testing.T) {
	cases := map[string]string{
		"":                    "http://localhost:3000",
		":5173":               "http://localhost:5173",
		"localhost:8080/docs": "http://localhost:8080/docs",
		"https://example.com": "https://example.com",
	}
	for in, want := range cases {
		if got := normalizePreviewURL(in); got != want {
			t.Errorf("normalizePreviewURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWebPreviewOnDemandClickAndCmdClickExternal(t *testing.T) {
	dir := t.TempDir()
	htmlFile := filepath.Join(dir, "index.html")
	if err := os.WriteFile(htmlFile, []byte("<h1>Hello</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &fakeCore{
		sessions: []agent.Snapshot{{
			ID:       "s1",
			Provider: agent.Claude,
			Cwd:      dir,
			Title:    "HTML App",
		}},
	}
	m := NewModel(c)
	m.home = dir
	fake := &fakeWebPreviewBrowser{}
	m.SetWebPreviewFactory(func() (WebPreviewBrowser, error) { return fake, nil })

	var externalURLs []string
	m.openExternal = func(u string) error {
		externalURLs = append(externalURLs, u)
		return nil
	}

	// Default state: no preview tab shown, panel width stays default.
	if m.webPreview.active {
		t.Fatalf("expected web preview inactive by default")
	}

	// Cmd+Click on URL goes straight to external browser without opening embedded preview.
	m.HandleWebTargetClick("http://localhost:5173/app", true)
	if m.webPreview.active {
		t.Fatalf("expected Cmd+Click not to open embedded preview")
	}
	if len(externalURLs) != 1 || externalURLs[0] != "http://localhost:5173/app" {
		t.Fatalf("expected external browser open on Cmd+Click, got %+v", externalURLs)
	}

	// Normal click on local HTML file auto-opens embedded preview directly to file:// URL.
	m.HandleWebFileClick(htmlFile, false)
	if !m.webPreview.active || m.fileTree.tab != panelTabPreview {
		t.Fatalf("expected embedded preview auto-opened on HTML click")
	}
	if len(fake.navigated) != 1 || !strings.HasPrefix(fake.navigated[0], "file://") || !strings.HasSuffix(fake.navigated[0], "/index.html") {
		t.Fatalf("expected single navigation directly to file:// index.html, got %+v", fake.navigated)
	}

	// Cmd+Click on inline HTML snippet writes temp HTML and opens in external browser.
	m.HandleWebHTMLClick("<!doctype html><html><body>Hi</body></html>", true)
	if len(externalURLs) != 2 || !strings.HasPrefix(externalURLs[1], "file://") || !strings.HasSuffix(externalURLs[1], ".html") {
		t.Fatalf("expected external browser open for HTML snippet Cmd+Click, got %+v", externalURLs)
	}

	// Closing preview hides the tab and restores panel width.
	m.CloseWebPreview()
	if m.webPreview.active || m.fileTree.tab != panelTabChanges {
		t.Fatalf("expected preview closed and tab returned to changes, active=%v tab=%d", m.webPreview.active, m.fileTree.tab)
	}
	if m.panelWidth != defaultPanelWidth {
		t.Fatalf("expected panel width restored to %v, got %v", defaultPanelWidth, m.panelWidth)
	}
}

func TestExtractHTMLSnippetAndToolURLs(t *testing.T) {
	md := "Here is your page:\n```html\n<div class=\"card\">Hello</div>\n```\nDone."
	if got := extractHTMLSnippet(md); got != `<div class="card">Hello</div>` {
		t.Fatalf("extractHTMLSnippet got %q", got)
	}
	toolOut := "  ➜  Local:   http://localhost:5173/\n  ➜  Docs: https://vitejs.dev/guide/."
	urls := extractToolURLs(toolOut)
	if len(urls) != 2 || urls[0] != "http://localhost:5173/" || urls[1] != "https://vitejs.dev/guide/" {
		t.Fatalf("extractToolURLs got %+v", urls)
	}
}

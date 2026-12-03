package mcpserver

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeBrowser struct {
	png []byte
}

func (f *fakeBrowser) ListTabs(context.Context, string) ([]BrowserTab, error) {
	return []BrowserTab{{TargetID: "t1", Title: "App", URL: "http://localhost:3000", Current: true}}, nil
}
func (f *fakeBrowser) NewTab(context.Context, string, string) (BrowserTab, error) {
	return BrowserTab{TargetID: "t2", URL: "http://localhost:3000"}, nil
}
func (f *fakeBrowser) SelectTab(context.Context, string, string) (BrowserTab, error) {
	return BrowserTab{TargetID: "t1"}, nil
}
func (f *fakeBrowser) Navigate(context.Context, string, string) (BrowserTab, error) {
	return BrowserTab{TargetID: "t1", URL: "http://localhost:3000"}, nil
}
func (f *fakeBrowser) Snapshot(context.Context, string) (BrowserSnapshot, error) {
	return BrowserSnapshot{TargetID: "t1", Tree: "[e1] button \"Save\""}, nil
}
func (f *fakeBrowser) Screenshot(context.Context, string, bool) ([]byte, string, error) {
	return f.png, "shot", nil
}
func (f *fakeBrowser) Click(context.Context, string, string) (string, error)               { return "ok", nil }
func (f *fakeBrowser) Type(context.Context, string, string, string, bool) (string, error)  { return "ok", nil }
func (f *fakeBrowser) PressKey(context.Context, string, string) (string, error)            { return "ok", nil }
func (f *fakeBrowser) Scroll(context.Context, string, float64, float64) (string, error)    { return "ok", nil }
func (f *fakeBrowser) ConsoleAndNetwork(context.Context, string, int) (string, error)      { return "clean", nil }
func (f *fakeBrowser) EvalJS(context.Context, string, string) (string, error)              { return "42", nil }

type fakeComputer struct {
	png []byte
}

func (f *fakeComputer) ListApps(context.Context, string) ([]DesktopApp, error) {
	return []DesktopApp{{Name: "Finder", BundleID: "com.apple.finder", PID: 100}}, nil
}
func (f *fakeComputer) ListWindows(context.Context, string, string) ([]DesktopWindow, error) {
	return []DesktopWindow{{WindowID: 7, BundleID: "com.apple.finder", Title: "Home"}}, nil
}
func (f *fakeComputer) UITree(context.Context, string, string, int) (string, error) {
	return "[ax1] AXButton \"OK\"", nil
}
func (f *fakeComputer) Screenshot(context.Context, string, string, int) ([]byte, string, error) {
	return f.png, "window shot", nil
}
func (f *fakeComputer) PerformAction(context.Context, string, string, string, string) (string, error) {
	return "pressed", nil
}
func (f *fakeComputer) SetValue(context.Context, string, string, string, string) (string, error) {
	return "set", nil
}
func (f *fakeComputer) Click(context.Context, string, string, int, float64, float64, string, int, bool) (string, error) {
	return "clicked", nil
}
func (f *fakeComputer) TypeText(context.Context, string, string, string, bool) (string, error) {
	return "typed", nil
}
func (f *fakeComputer) PressKey(context.Context, string, string, string, bool) (string, error) {
	return "key", nil
}
func (f *fakeComputer) Scroll(context.Context, string, string, float64, float64, float64, float64, bool) (string, error) {
	return "scrolled", nil
}

func makeSamplePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type bearerRT struct {
	token string
	base  http.RoundTripper
}

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}

func connectMCP(t *testing.T, srv *Server, sessionID string) *mcp.ClientSession {
	t.Helper()
	cfg, revoke := srv.Issue(sessionID)
	t.Cleanup(revoke)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	httpClient := &http.Client{Transport: bearerRT{token: cfg.Token, base: http.DefaultTransport}}
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   cfg.URL,
		HTTPClient: httpClient,
	}, nil)
	if err != nil {
		t.Fatalf("connect mcp: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestAutomationToolPolicyAndImageResult(t *testing.T) {
	largePNG := makeSamplePNG(t, 2000, 1000)
	policy := SessionPolicy{}
	srv, err := Start(Options{
		Browser:       &fakeBrowser{png: largePNG},
		Computer:      &fakeComputer{png: largePNG},
		SessionPolicy: func(string) SessionPolicy { return policy },
		Version:       "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	// 1. Disabled: zero automation tools exposed.
	cs := connectMCP(t, srv, "s1")
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != 0 {
		t.Fatalf("expected 0 tools when disabled, got %d", len(list.Tools))
	}

	// 2. PlanMode: only read-only chrome & computer tools exposed.
	policy = SessionPolicy{PlanMode: true, BrowserEnabled: true, BrowserAllowEvalJS: true, ComputerEnabled: true}
	list, err = cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range list.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"chrome_list_tabs", "chrome_snapshot", "chrome_screenshot", "chrome_console_network", "computer_list_apps", "computer_list_windows", "computer_ui_tree", "computer_screenshot"} {
		if !names[want] {
			t.Errorf("PlanMode missing read-only tool %q", want)
		}
	}
	for _, forbidden := range []string{"chrome_click", "chrome_navigate", "chrome_eval_js", "computer_ax_action", "computer_click"} {
		if names[forbidden] {
			t.Errorf("PlanMode exposed mutating tool %q", forbidden)
		}
	}

	// 3. Screenshot returns ImageContent scaled down to <= 1280px.
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "chrome_screenshot"})
	if err != nil {
		t.Fatal(err)
	}
	var imgData []byte
	for _, c := range res.Content {
		if ic, ok := c.(*mcp.ImageContent); ok {
			imgData = ic.Data
		}
	}
	if len(imgData) == 0 {
		t.Fatalf("expected ImageContent in chrome_screenshot result")
	}
	decoded, err := png.Decode(bytes.NewReader(imgData))
	if err != nil {
		t.Fatalf("decode returned png: %v", err)
	}
	if decoded.Bounds().Dx() != 1280 || decoded.Bounds().Dy() != 640 {
		t.Fatalf("expected scaled 1280x640, got %dx%d", decoded.Bounds().Dx(), decoded.Bounds().Dy())
	}

	// 4. Normal mode with EvalJS disabled exposes write tools except chrome_eval_js.
	policy = SessionPolicy{PlanMode: false, BrowserEnabled: true, BrowserAllowEvalJS: false, ComputerEnabled: true}
	list, err = cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names = map[string]bool{}
	for _, tool := range list.Tools {
		names[tool.Name] = true
	}
	if !names["chrome_click"] || !names["computer_ax_action"] || !names["computer_ax_set_value"] {
		t.Fatalf("expected write tools in normal mode, got %v", names)
	}
	if names["chrome_eval_js"] {
		t.Fatalf("expected chrome_eval_js hidden when BrowserAllowEvalJS=false")
	}
}

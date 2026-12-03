package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type chromeEmptyInput struct{}

type chromeListTabsOutput struct {
	Tabs []BrowserTab `json:"tabs"`
}

type chromeURLInput struct {
	URL string `json:"url" jsonschema:"URL to open or navigate to (e.g. http://localhost:3000 or https://example.com)"`
}

type chromeSelectTabInput struct {
	TargetID string `json:"target_id" jsonschema:"CDP target ID returned by chrome_list_tabs"`
}

type chromeScreenshotInput struct {
	FullPage bool `json:"full_page,omitempty" jsonschema:"capture the entire scrollable page instead of just the viewport"`
}

type chromeScreenshotOutput struct {
	Caption string `json:"caption"`
	Bytes   int    `json:"bytes"`
}

type chromeClickInput struct {
	Ref string `json:"ref" jsonschema:"element ref from chrome_snapshot (e.g. e1, e2)"`
}

type chromeTypeInput struct {
	Ref    string `json:"ref" jsonschema:"element ref from chrome_snapshot (e.g. e4)"`
	Text   string `json:"text" jsonschema:"text to insert into the element"`
	Submit bool   `json:"submit,omitempty" jsonschema:"press Enter after typing"`
}

type chromePressKeyInput struct {
	Key string `json:"key" jsonschema:"key name such as Enter, Escape, Tab, ArrowDown, Backspace"`
}

type chromeScrollInput struct {
	DX float64 `json:"dx,omitempty" jsonschema:"horizontal scroll delta in pixels"`
	DY float64 `json:"dy" jsonschema:"vertical scroll delta in pixels (positive scrolls down)"`
}

type chromeConsoleInput struct {
	Limit int `json:"limit,omitempty" jsonschema:"maximum number of recent console/network entries to return (default 40)"`
}

type chromeEvalInput struct {
	Expression string `json:"expression" jsonschema:"JavaScript expression to evaluate in the page context"`
}

type chromeActionOutput struct {
	Result string `json:"result"`
}

func (s *Server) addBrowserTools(srv *mcp.Server, sessionID string, policy SessionPolicy) {
	// Read-only tools (available in both normal and PlanMode).
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "chrome_list_tabs",
		Description: "List open Chrome tabs managed over background CDP without focusing Chrome or disturbing the user.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ chromeEmptyInput) (*mcp.CallToolResult, chromeListTabsOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, chromeListTabsOutput{}, err
		}
		tabs, err := s.opts.Browser.ListTabs(ctx, sessionID)
		if err != nil {
			return nil, chromeListTabsOutput{}, err
		}
		lines := make([]string, 0, len(tabs))
		for _, t := range tabs {
			mark := " "
			if t.Current {
				mark = "*"
			}
			lines = append(lines, fmt.Sprintf("%s [%s] %q — %s", mark, t.TargetID, t.Title, t.URL))
		}
		if len(lines) == 0 {
			return textResult("No open Chrome tabs."), chromeListTabsOutput{Tabs: tabs}, nil
		}
		return textResult(strings.Join(lines, "\n")), chromeListTabsOutput{Tabs: tabs}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "chrome_snapshot",
		Description: "Read a compact semantic accessibility tree of the session's background Chrome tab with stable element refs (e1, e2, ...) for clicking/typing.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ chromeEmptyInput) (*mcp.CallToolResult, BrowserSnapshot, error) {
		if err := s.live(sessionID); err != nil {
			return nil, BrowserSnapshot{}, err
		}
		snap, err := s.opts.Browser.Snapshot(ctx, sessionID)
		if err != nil {
			return nil, BrowserSnapshot{}, err
		}
		summary := fmt.Sprintf("Tab [%s] %q (%s)\n%s", snap.TargetID, snap.Title, snap.URL, snap.Tree)
		return textResult(summary), snap, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "chrome_screenshot",
		Description: "Capture a PNG screenshot of the session's background Chrome tab without bringing Chrome to the foreground.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in chromeScreenshotInput) (*mcp.CallToolResult, chromeScreenshotOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, chromeScreenshotOutput{}, err
		}
		pngBytes, caption, err := s.opts.Browser.Screenshot(ctx, sessionID, in.FullPage)
		if err != nil {
			return nil, chromeScreenshotOutput{}, err
		}
		return imageResult(caption, pngBytes), chromeScreenshotOutput{Caption: caption, Bytes: len(pngBytes)}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "chrome_console_network",
		Description: "Inspect recent browser console errors, logs, and failed network responses from the session's background Chrome tab.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in chromeConsoleInput) (*mcp.CallToolResult, chromeActionOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, chromeActionOutput{}, err
		}
		out, err := s.opts.Browser.ConsoleAndNetwork(ctx, sessionID, in.Limit)
		if err != nil {
			return nil, chromeActionOutput{}, err
		}
		return textResult(out), chromeActionOutput{Result: out}, nil
	})

	if policy.PlanMode {
		return
	}

	// Mutating tools (hidden during PlanMode).
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "chrome_new_tab",
		Description: "Open a new background Chrome tab (never steals focus) and bind this session to it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in chromeURLInput) (*mcp.CallToolResult, BrowserTab, error) {
		if err := s.live(sessionID); err != nil {
			return nil, BrowserTab{}, err
		}
		tab, err := s.opts.Browser.NewTab(ctx, sessionID, in.URL)
		if err != nil {
			return nil, BrowserTab{}, err
		}
		return textResult(fmt.Sprintf("Opened background tab [%s] %s", tab.TargetID, tab.URL)), tab, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "chrome_select_tab",
		Description: "Bind this session to an existing Chrome tab in the background without bringing the tab or window to the foreground.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in chromeSelectTabInput) (*mcp.CallToolResult, BrowserTab, error) {
		if err := s.live(sessionID); err != nil {
			return nil, BrowserTab{}, err
		}
		tab, err := s.opts.Browser.SelectTab(ctx, sessionID, in.TargetID)
		if err != nil {
			return nil, BrowserTab{}, err
		}
		return textResult(fmt.Sprintf("Selected background tab [%s] %q (%s)", tab.TargetID, tab.Title, tab.URL)), tab, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "chrome_navigate",
		Description: "Navigate the session's background Chrome tab to a URL (validated against configured origin policy).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in chromeURLInput) (*mcp.CallToolResult, BrowserTab, error) {
		if err := s.live(sessionID); err != nil {
			return nil, BrowserTab{}, err
		}
		tab, err := s.opts.Browser.Navigate(ctx, sessionID, in.URL)
		if err != nil {
			return nil, BrowserTab{}, err
		}
		return textResult(fmt.Sprintf("Navigated tab [%s] to %s (%q)", tab.TargetID, tab.URL, tab.Title)), tab, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "chrome_click",
		Description: "Click an element by its chrome_snapshot ref (e.g. e3) inside the background Chrome tab without moving the OS cursor.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in chromeClickInput) (*mcp.CallToolResult, chromeActionOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, chromeActionOutput{}, err
		}
		out, err := s.opts.Browser.Click(ctx, sessionID, in.Ref)
		if err != nil {
			return nil, chromeActionOutput{}, err
		}
		return textResult(out), chromeActionOutput{Result: out}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "chrome_type",
		Description: "Focus and type text into an element by its chrome_snapshot ref inside the background Chrome tab without stealing OS keyboard focus.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in chromeTypeInput) (*mcp.CallToolResult, chromeActionOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, chromeActionOutput{}, err
		}
		out, err := s.opts.Browser.Type(ctx, sessionID, in.Ref, in.Text, in.Submit)
		if err != nil {
			return nil, chromeActionOutput{}, err
		}
		return textResult(out), chromeActionOutput{Result: out}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "chrome_press_key",
		Description: "Send a keyboard key (Enter, Escape, Tab, ArrowDown, Backspace, etc.) to the background Chrome tab.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in chromePressKeyInput) (*mcp.CallToolResult, chromeActionOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, chromeActionOutput{}, err
		}
		out, err := s.opts.Browser.PressKey(ctx, sessionID, in.Key)
		if err != nil {
			return nil, chromeActionOutput{}, err
		}
		return textResult(out), chromeActionOutput{Result: out}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "chrome_scroll",
		Description: "Scroll the background Chrome tab by (dx, dy) pixels.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in chromeScrollInput) (*mcp.CallToolResult, chromeActionOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, chromeActionOutput{}, err
		}
		out, err := s.opts.Browser.Scroll(ctx, sessionID, in.DX, in.DY)
		if err != nil {
			return nil, chromeActionOutput{}, err
		}
		return textResult(out), chromeActionOutput{Result: out}, nil
	})

	if policy.BrowserAllowEvalJS {
		mcp.AddTool(srv, &mcp.Tool{
			Name:        "chrome_eval_js",
			Description: "Evaluate a JavaScript expression in the background Chrome tab (enabled via Settings).",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, in chromeEvalInput) (*mcp.CallToolResult, chromeActionOutput, error) {
			if err := s.live(sessionID); err != nil {
				return nil, chromeActionOutput{}, err
			}
			out, err := s.opts.Browser.EvalJS(ctx, sessionID, in.Expression)
			if err != nil {
				return nil, chromeActionOutput{}, err
			}
			return textResult(out), chromeActionOutput{Result: out}, nil
		})
	}
}

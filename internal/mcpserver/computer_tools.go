package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type computerEmptyInput struct{}

type computerAppsOutput struct {
	Apps []DesktopApp `json:"apps"`
}

type computerBundleInput struct {
	BundleID string `json:"bundle_id,omitempty" jsonschema:"macOS application bundle identifier (e.g. com.apple.finder); empty lists all allowed apps"`
}

type computerWindowsOutput struct {
	Windows []DesktopWindow `json:"windows"`
}

type computerUITreeInput struct {
	BundleID string `json:"bundle_id" jsonschema:"macOS application bundle identifier to inspect in the background"`
	MaxDepth int    `json:"max_depth,omitempty" jsonschema:"maximum accessibility tree depth (default 6)"`
}

type computerScreenshotInput struct {
	BundleID string `json:"bundle_id" jsonschema:"macOS application bundle identifier whose window to capture in the background"`
	WindowID int    `json:"window_id,omitempty" jsonschema:"optional window ID from computer_list_windows (0 picks the app's main window)"`
}

type computerAXActionInput struct {
	BundleID string `json:"bundle_id" jsonschema:"target application bundle identifier"`
	Ref      string `json:"ref" jsonschema:"element ref from computer_ui_tree (e.g. ax1, ax2)"`
	Action   string `json:"action,omitempty" jsonschema:"accessibility action name (default AXPress; also AXConfirm, AXShowMenu, AXIncrement, AXDecrement)"`
}

type computerAXSetValueInput struct {
	BundleID string `json:"bundle_id" jsonschema:"target application bundle identifier"`
	Ref      string `json:"ref" jsonschema:"element ref from computer_ui_tree (e.g. ax4)"`
	Value    string `json:"value" jsonschema:"text value to write directly into the control in the background"`
}

type computerClickInput struct {
	BundleID        string  `json:"bundle_id" jsonschema:"target application bundle identifier"`
	WindowID        int     `json:"window_id,omitempty" jsonschema:"optional window ID"`
	X               float64 `json:"x" jsonschema:"screen X coordinate"`
	Y               float64 `json:"y" jsonschema:"screen Y coordinate"`
	Button          string  `json:"button,omitempty" jsonschema:"left (default), right, or middle"`
	Clicks          int     `json:"clicks,omitempty" jsonschema:"click count (default 1)"`
	AllowForeground bool    `json:"allow_foreground,omitempty" jsonschema:"only if enabled in Settings, briefly fall back to foreground click and immediately restore user focus/cursor"`
}

type computerTypeInput struct {
	BundleID        string `json:"bundle_id" jsonschema:"target application bundle identifier"`
	Text            string `json:"text" jsonschema:"Unicode text to deliver to the target app in the background"`
	AllowForeground bool   `json:"allow_foreground,omitempty" jsonschema:"only if enabled in Settings, allow brief foreground fallback with automatic focus restore"`
}

type computerKeyInput struct {
	BundleID        string `json:"bundle_id" jsonschema:"target application bundle identifier"`
	Combo           string `json:"combo" jsonschema:"key or shortcut such as return, escape, tab, cmd+s, cmd+shift+p"`
	AllowForeground bool   `json:"allow_foreground,omitempty" jsonschema:"only if enabled in Settings, allow brief foreground fallback with automatic focus restore"`
}

type computerScrollInput struct {
	BundleID        string  `json:"bundle_id" jsonschema:"target application bundle identifier"`
	X               float64 `json:"x" jsonschema:"screen X coordinate inside the target window"`
	Y               float64 `json:"y" jsonschema:"screen Y coordinate inside the target window"`
	DX              float64 `json:"dx,omitempty" jsonschema:"horizontal scroll delta"`
	DY              float64 `json:"dy" jsonschema:"vertical scroll delta"`
	AllowForeground bool    `json:"allow_foreground,omitempty" jsonschema:"only if enabled in Settings, allow brief foreground fallback with automatic focus restore"`
}

type computerTextOutput struct {
	Result string `json:"result"`
}

func (s *Server) addComputerTools(srv *mcp.Server, sessionID string, policy SessionPolicy) {
	// Read-only background observation tools.
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "computer_list_apps",
		Description: "List running desktop GUI applications (name, bundle_id, pid) without disturbing window focus.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ computerEmptyInput) (*mcp.CallToolResult, computerAppsOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, computerAppsOutput{}, err
		}
		apps, err := s.opts.Computer.ListApps(ctx, sessionID)
		if err != nil {
			return nil, computerAppsOutput{}, err
		}
		lines := make([]string, 0, len(apps))
		for _, a := range apps {
			mark := " "
			if a.Active {
				mark = "*"
			}
			lines = append(lines, fmt.Sprintf("%s %s (%s, pid=%d)", mark, a.Name, a.BundleID, a.PID))
		}
		return textResult(strings.Join(lines, "\n")), computerAppsOutput{Apps: apps}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "computer_list_windows",
		Description: "List windows of a target application (including background/occluded windows) with window_id and bounds.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in computerBundleInput) (*mcp.CallToolResult, computerWindowsOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, computerWindowsOutput{}, err
		}
		wins, err := s.opts.Computer.ListWindows(ctx, sessionID, in.BundleID)
		if err != nil {
			return nil, computerWindowsOutput{}, err
		}
		lines := make([]string, 0, len(wins))
		for _, w := range wins {
			lines = append(lines, fmt.Sprintf("[%d] %s %q (%.0f,%.0f %.0fx%.0f)", w.WindowID, w.BundleID, w.Title, w.X, w.Y, w.Width, w.Height))
		}
		if len(lines) == 0 {
			return textResult("No matching windows found."), computerWindowsOutput{Windows: wins}, nil
		}
		return textResult(strings.Join(lines, "\n")), computerWindowsOutput{Windows: wins}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "computer_ui_tree",
		Description: "Inspect an application's macOS Accessibility tree in the background and return stable refs (ax1, ax2, ...) for zero-focus-steal computer_ax_action / computer_ax_set_value.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in computerUITreeInput) (*mcp.CallToolResult, computerTextOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, computerTextOutput{}, err
		}
		tree, err := s.opts.Computer.UITree(ctx, sessionID, in.BundleID, in.MaxDepth)
		if err != nil {
			return nil, computerTextOutput{}, err
		}
		return textResult(tree), computerTextOutput{Result: tree}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "computer_screenshot",
		Description: "Capture a background window screenshot of bundle_id via ScreenCaptureKit even if occluded, without activating the window or stealing focus.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in computerScreenshotInput) (*mcp.CallToolResult, chromeScreenshotOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, chromeScreenshotOutput{}, err
		}
		pngBytes, caption, err := s.opts.Computer.Screenshot(ctx, sessionID, in.BundleID, in.WindowID)
		if err != nil {
			return nil, chromeScreenshotOutput{}, err
		}
		return imageResult(caption, pngBytes), chromeScreenshotOutput{Caption: caption, Bytes: len(pngBytes)}, nil
	})

	if policy.PlanMode {
		return
	}

	// Tier 1: Pure background AXUIElement actions (preferred: zero cursor warp, zero focus steal).
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "computer_ax_action",
		Description: "PREFERRED: Trigger an Accessibility action (default AXPress) on a ref from computer_ui_tree completely in the background without moving the user's cursor or stealing window focus.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in computerAXActionInput) (*mcp.CallToolResult, computerTextOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, computerTextOutput{}, err
		}
		out, err := s.opts.Computer.PerformAction(ctx, sessionID, in.BundleID, in.Ref, in.Action)
		if err != nil {
			return nil, computerTextOutput{}, err
		}
		return textResult(out), computerTextOutput{Result: out}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "computer_ax_set_value",
		Description: "PREFERRED: Write text directly into a control's AXValue attribute by ref completely in the background without touching keyboard focus or clipboard.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in computerAXSetValueInput) (*mcp.CallToolResult, computerTextOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, computerTextOutput{}, err
		}
		out, err := s.opts.Computer.SetValue(ctx, sessionID, in.BundleID, in.Ref, in.Value)
		if err != nil {
			return nil, computerTextOutput{}, err
		}
		return textResult(out), computerTextOutput{Result: out}, nil
	})

	// Tier 2 (PID-targeted CGEvent, zero cursor warp) + opt-in Tier 3 foreground fallback.
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "computer_click",
		Description: "Send a background PID-targeted mouse click to bundle_id at (x, y) without moving the user's cursor or activating the window. Prefer computer_ax_action for native controls.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in computerClickInput) (*mcp.CallToolResult, computerTextOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, computerTextOutput{}, err
		}
		out, err := s.opts.Computer.Click(ctx, sessionID, in.BundleID, in.WindowID, in.X, in.Y, in.Button, in.Clicks, in.AllowForeground)
		if err != nil {
			return nil, computerTextOutput{}, err
		}
		return textResult(out), computerTextOutput{Result: out}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "computer_type",
		Description: "Send Unicode text directly to bundle_id's process in the background without stealing keyboard focus. Prefer computer_ax_set_value when an AX ref exists.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in computerTypeInput) (*mcp.CallToolResult, computerTextOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, computerTextOutput{}, err
		}
		out, err := s.opts.Computer.TypeText(ctx, sessionID, in.BundleID, in.Text, in.AllowForeground)
		if err != nil {
			return nil, computerTextOutput{}, err
		}
		return textResult(out), computerTextOutput{Result: out}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "computer_press_key",
		Description: "Send a key or shortcut (e.g. return, escape, cmd+s) directly to bundle_id's process in the background without stealing focus.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in computerKeyInput) (*mcp.CallToolResult, computerTextOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, computerTextOutput{}, err
		}
		out, err := s.opts.Computer.PressKey(ctx, sessionID, in.BundleID, in.Combo, in.AllowForeground)
		if err != nil {
			return nil, computerTextOutput{}, err
		}
		return textResult(out), computerTextOutput{Result: out}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "computer_scroll",
		Description: "Send a background scroll wheel event directly to bundle_id's process without moving the user's cursor.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in computerScrollInput) (*mcp.CallToolResult, computerTextOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, computerTextOutput{}, err
		}
		out, err := s.opts.Computer.Scroll(ctx, sessionID, in.BundleID, in.X, in.Y, in.DX, in.DY, in.AllowForeground)
		if err != nil {
			return nil, computerTextOutput{}, err
		}
		return textResult(out), computerTextOutput{Result: out}, nil
	})
}

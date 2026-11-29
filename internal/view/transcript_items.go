package view

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/markdown"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

const (
	// toolPreviewLines is how much of a long tool output shows until the
	// user opens it.
	toolPreviewLines = 6
	// toolPreviewBytes bounds the preview of output in few, long lines.
	toolPreviewBytes = 800
)

// rowKey names an item of a session, for the window's per-item state.
func rowKey(sessionID, itemID string) string { return sessionID + "/" + itemID }

// agentReply is the agent's reply, with a button that copies its text.
func (m *Model) agentReply(c *ui.Context, it agent.Item, key string, streaming bool) {
	ui.Column(c).MaxWidth(760).Gap(4).Children(func() {
		markdown.Markdown(c, it.Text, markdown.MarkdownProps{Variant: markdown.Chat, Animated: streaming})
		if !streaming && strings.TrimSpace(it.Text) != "" {
			m.copyButton(c, key, it.Text)
		}
	})
}

// copyButton copies text; it shows a check once it did, until something
// else is copied.
func (m *Model) copyButton(c *ui.Context, key, text string) {
	icon, title := lucide.Copy(), locales.CopyText()
	if m.copied == key {
		icon, title = lucide.Check(), locales.CopiedText()
	}
	if action.ActionIcon(c, icon, small(title)).Clicked() {
		c.WriteClipboard(text)
		m.copied = key
	}
}

// toolCard shows a tool call and its output; a long output shows its
// first lines until the user opens it.
func (m *Model) toolCard(c *ui.Context, tk *theme.Tokens, it agent.Item, key string) {
	ui.Column(c).MaxWidth(760).Padding(8, 12).Gap(6).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			display.Tag(c, locales.ToolLabel(), display.TagProps{Size: theme.Small})
			ui.Text(c, it.Title).Grow(1).MinWidth(0).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.Text).SingleLine()
			if it.Failed {
				display.Tag(c, locales.ToolFailed(), display.TagProps{Size: theme.Small, Color: display.TagError})
			}
			if it.Text != "" {
				m.copyButton(c, key, it.Text)
			}
		})
		if it.Text == "" {
			return
		}
		preview, lines, cut := toolPreview(it.Text)
		open := m.openTools[key]
		shown := preview
		if open || !cut {
			shown = it.Text
		}
		ui.Text(c, shown).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary).Selectable()
		if !cut {
			return
		}
		label := locales.ToolShowAll(strconv.Itoa(lines))
		if open {
			label = locales.ToolCollapse()
		}
		if action.Button(c, label, action.ButtonProps{Variant: action.Link, Size: theme.Small}).Clicked() {
			m.openTools[key] = !open
		}
	})
}

// toolPreview is the start of a tool's output, how many lines it has,
// and whether the start leaves anything out.
func toolPreview(text string) (preview string, lines int, cut bool) {
	text = strings.TrimRight(text, "\n")
	lines = strings.Count(text, "\n") + 1
	preview = text
	if lines > toolPreviewLines {
		at := 0
		for range toolPreviewLines {
			at += strings.IndexByte(text[at:], '\n') + 1
		}
		preview = text[:at-1]
	}
	if len(preview) > toolPreviewBytes {
		preview = strings.ToValidUTF8(preview[:toolPreviewBytes], "")
	}
	return preview, lines, preview != text
}

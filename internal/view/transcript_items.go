package view

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/markdown"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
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

// agentReply is the agent's reply, with a copy button and on-demand HTML preview.
func (m *Model) agentReply(c *ui.Context, it agent.Item, key string, streaming bool) {
	tk := theme.TokensOf(c)
	ui.Column(c).MaxWidth(760).Gap(4).Children(func() {
		markdown.Markdown(c, it.Text, markdown.MarkdownProps{
			Variant: markdown.Chat, Animated: streaming, FontSize: m.chatSize(), LineHeight: chatLineHeight,
			OnLink: func(u string) {
				m.HandleWebTargetClick(u, c.Modifiers()&ui.Super != 0)
			},
		})
		if !streaming && strings.TrimSpace(it.Text) != "" {
			htmlSnippet := extractHTMLSnippet(it.Text)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				m.copyButton(c, key, it.Text)
				if htmlSnippet != "" {
					btn := ui.ButtonBase(c.Key(itemKey("html-preview:"+key))).Label(locales.WebPreviewHTML()).
						Row().Height(22).Padding(0, 8).Gap(4).AlignItems(ui.Center).
						Radius(tk.BorderRadiusSM).Background(tk.FillTertiary).Cursor(ui.CursorPointer)
					if btn.Hovered() {
						btn.Background(tk.FillSecondary)
					}
					btn.Children(func() {
						ui.Icon(c, lucide.Globe()).FontSize(11).TextColor(tk.Primary).Shrink(0)
						ui.Text(c, locales.WebPreviewHTML()).FontSize(11).FontWeight(500).TextColor(tk.Text).SingleLine()
					})
					overlay.Tooltip(c, btn, locales.WebPreviewHint(), overlay.TooltipProps{})
					if btn.Clicked() {
						m.HandleWebHTMLClick(htmlSnippet, btn.ClickModifiers()&ui.Super != 0)
					}
				}
			})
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

// thinkingCard shows the agent's reasoning or thinking summary: open while
// streaming so the user sees live progress, collapsed once finished until
// clicked.
func (m *Model) thinkingCard(c *ui.Context, tk *theme.Tokens, it agent.Item, key string, streaming bool) {
	if strings.TrimSpace(it.Text) == "" {
		return
	}
	open, set := m.openThinking[key]
	if !set {
		open = streaming
	}
	label := locales.ThinkingLabel()
	if streaming {
		label = locales.ThinkingActive()
	}
	ui.Column(c).MaxWidth(760).Padding(6, 10).Gap(6).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			toggle := ui.ButtonBase(c).Label(label).Row().Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			toggle.Children(func() {
				chevron := lucide.ChevronRight()
				if open {
					chevron = lucide.ChevronDown()
				}
				ui.Icon(c, chevron).FontSize(13).TextColor(tk.TextDescription).Shrink(0)
				ui.Icon(c, lucide.Brain()).FontSize(13).TextColor(tk.TextDescription).Shrink(0)
				ui.Text(c, label).FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.TextSecondary).Shrink(0)
				if !open {
					if summary := firstLine(it.Text); summary != "" {
						ui.Text(c, summary).Grow(1).MinWidth(0).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).SingleLine()
					}
				}
			})
			if toggle.Clicked() {
				m.openThinking[key] = !open
			}
			if open && !streaming {
				m.copyButton(c, key, it.Text)
			}
		})
		if open {
			ui.Text(c, it.Text).FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary).Selectable()
		}
	})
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
		if urls := extractToolURLs(it.Text); len(urls) > 0 {
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				for _, u := range urls {
					target := u
					chip := ui.ButtonBase(c.Key(itemKey("tool-url:"+key+":"+target))).Label(target).
						Row().Height(22).Padding(0, 8).Gap(4).AlignItems(ui.Center).
						Radius(tk.BorderRadiusSM).Background(tk.FillTertiary).Cursor(ui.CursorPointer)
					if chip.Hovered() {
						chip.Background(tk.FillSecondary)
					}
					chip.Children(func() {
						ui.Icon(c, lucide.Globe()).FontSize(11).TextColor(tk.Primary).Shrink(0)
						ui.Text(c, target).Font("monospace").FontSize(11).TextColor(tk.Text).SingleLine().MaxWidth(320)
					})
					overlay.Tooltip(c, chip, locales.WebPreviewHint(), overlay.TooltipProps{})
					if chip.Clicked() {
						m.HandleWebTargetClick(target, chip.ClickModifiers()&ui.Super != 0)
					}
				}
			})
		}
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

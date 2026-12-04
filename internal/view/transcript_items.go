package view

import (
	"fmt"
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

// agentReply is the agent's reply, with smart clickable file:line links, copy
// button, and on-demand HTML preview.
func (m *Model) agentReply(c *ui.Context, s agent.Snapshot, it agent.Item, key string, streaming bool) {
	tk := theme.TokensOf(c)
	renderedMD, htmlSnippet := m.cachedReplyView(key, s.Cwd, it.Text, streaming)
	replyCol := ui.Column(c).MaxWidth(760).Gap(6)
	replyCol.Children(func() {
		markdown.Markdown(c, renderedMD, markdown.MarkdownProps{
			Variant: markdown.Chat, Animated: streaming, FontSize: m.chatSize(), LineHeight: chatLineHeight,
			OnLink: func(u string) {
				m.HandleMarkdownLink(s, u, c.Modifiers()&ui.Super != 0)
			},
		})
		if streaming {
			if tps, ok := it.TokensPerSecond(); ok {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, lucide.Zap()).FontSize(11).TextColor(tk.Primary).Shrink(0)
					ui.Text(c, formatSpeed(tps)).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
				})
			}
		} else if strings.TrimSpace(it.Text) != "" {
			barOpacity := float32(0.32)
			if replyCol.Hovered() || htmlSnippet != "" || m.copied == key {
				barOpacity = 1
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Opacity(barOpacity).Children(func() {
				m.copyButton(c, key, it.Text)
				if s.ID != "" {
					if action.ActionIcon(c.Key(itemKey("quote:"+key)), lucide.CornerUpLeft(), small(locales.ReplyQuote())).
						Label(locales.ReplyQuote() + " " + it.ID).Clicked() {
						m.quoteIntoComposer(s.ID, it.Text)
					}
				}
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
				if tps, ok := it.TokensPerSecond(); ok {
					durSec := float64(it.GenDurationMs) / 1000.0
					ui.Text(c, fmt.Sprintf("%s · %.1fs", formatSpeed(tps), durSec)).
						Font("monospace").FontSize(11).TextColor(tk.TextTertiary).SingleLine()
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

func (m *Model) quoteIntoComposer(sessionID, reply string) {
	lines := strings.Split(strings.TrimSpace(reply), "\n")
	if len(lines) > 6 {
		lines = append(lines[:6], "…")
	}
	var quoted []string
	for _, ln := range lines {
		ln = strings.TrimRight(ln, "\r")
		if r := []rune(ln); len(r) > 140 {
			ln = string(r[:140]) + "…"
		}
		quoted = append(quoted, "> "+ln)
	}
	block := strings.Join(quoted, "\n") + "\n\n"
	cur := *m.draft(sessionID)
	if strings.TrimSpace(cur) == "" {
		m.queueDraftReplace(sessionID, block)
	} else {
		m.queueDraftReplace(sessionID, block+cur)
	}
	m.focusComposer = true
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

// toolCard shows a tool call collapsed to a sleek 1-line row by default so
// command bursts never flood the transcript. Clicking the row expands/collapses
// the full output.
func (m *Model) toolCard(c *ui.Context, tk *theme.Tokens, it agent.Item, key string) {
	open := m.openTools[key]
	hasOutput := strings.TrimSpace(it.Text) != ""
	lines := 0
	if hasOutput {
		lines = strings.Count(strings.TrimRight(it.Text, "\n"), "\n") + 1
	}
	urls := m.cachedToolURLs(key, it.Text)

	ui.Column(c).MaxWidth(760).Padding(5, 10).Gap(6).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			toggle := ui.ButtonBase(c).Label(it.Title).Row().Grow(1).MinWidth(0).Gap(6).
				AlignItems(ui.Center).Cursor(ui.CursorPointer)
			toggle.Children(func() {
				if hasOutput {
					chev := lucide.ChevronRight()
					if open {
						chev = lucide.ChevronDown()
					}
					ui.Icon(c, chev).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
				}
				display.Tag(c, locales.ToolLabel(), display.TagProps{Size: theme.Small}).Shrink(0)
				ui.Text(c, it.Title).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.Text).SingleLine()
				if it.Failed {
					display.Tag(c, locales.ToolFailed(), display.TagProps{Size: theme.Small, Color: display.TagError}).Shrink(0)
				}
				if hasOutput && !open {
					ui.Text(c, strconv.Itoa(lines)+"L").Font("monospace").FontSize(11).TextColor(tk.TextDescription).Shrink(0)
				}
			})
			if toggle.Clicked() && hasOutput {
				m.openTools[key] = !open
			}
			if len(urls) > 0 && !open {
				target := urls[0]
				chip := ui.ButtonBase(c.Key(itemKey("tool-url-hdr:"+key+":"+target))).Label(target).
					Row().Height(20).Padding(0, 6).Gap(4).AlignItems(ui.Center).Shrink(0).
					Radius(tk.BorderRadiusSM).Background(tk.FillTertiary).Cursor(ui.CursorPointer)
				if chip.Hovered() {
					chip.Background(tk.FillSecondary)
				}
				chip.Children(func() {
					ui.Icon(c, lucide.Globe()).FontSize(11).TextColor(tk.Primary).Shrink(0)
					ui.Text(c, target).Font("monospace").FontSize(11).TextColor(tk.Text).SingleLine().MaxWidth(180)
				})
				overlay.Tooltip(c, chip, locales.WebPreviewHint(), overlay.TooltipProps{})
				if chip.Clicked() {
					m.HandleWebTargetClick(target, chip.ClickModifiers()&ui.Super != 0)
				}
			}
			if hasOutput {
				m.copyButton(c, key, it.Text)
			}
		})
		if !hasOutput || !open {
			return
		}
		if lines > 14 {
			ui.Scroll(c).MaxHeight(320).Children(func() {
				ui.Text(c, it.Text).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary).Selectable()
			})
		} else {
			ui.Text(c, it.Text).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary).Selectable()
		}
		if len(urls) > 0 {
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
		if action.Button(c, locales.ToolCollapse(), action.ButtonProps{Variant: action.Link, Size: theme.Small}).Clicked() {
			m.openTools[key] = false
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

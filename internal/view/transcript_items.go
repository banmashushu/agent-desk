package view

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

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
	replyCol := ui.Column(c).MaxWidth(820).Gap(6)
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
			barOpacity := float32(0.18)
			if replyCol.Hovered() || htmlSnippet != "" || m.copied == key || (m.replyTranslations[key] != nil && m.replyTranslations[key].open) || m.replyAnnotateOpen[key] {
				barOpacity = 1
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Opacity(barOpacity).Children(func() {
				m.copyButton(c, key, it.Text)
				if s.ID != "" {
					if action.ActionIcon(c.Key(itemKey("quote:"+key)), lucide.CornerUpLeft(), small(locales.ReplyQuote())).
						Label(locales.ReplyQuote() + " " + it.ID).Clicked() {
						m.quoteIntoComposer(s.ID, it.Text)
					}
					if action.ActionIcon(c.Key(itemKey("translate:"+key)), lucide.Languages(), small(locales.ReplyTranslate())).
						Label(locales.ReplyTranslate() + " " + it.ID).Clicked() {
						m.toggleReplyTranslation(s, key, it.Text)
					}
					if action.ActionIcon(c.Key(itemKey("annotate:"+key)), lucide.MessageSquarePlus(), small(locales.ReplyAnnotate())).
						Label(locales.ReplyAnnotate() + " " + it.ID).Clicked() {
						if m.replyAnnotateOpen == nil {
							m.replyAnnotateOpen = map[string]bool{}
						}
						m.replyAnnotateOpen[key] = !m.replyAnnotateOpen[key]
					}
					if m.memoriesStore() != nil {
						if action.ActionIcon(c.Key(itemKey("save-kb:"+key)), lucide.Brain(), small(locales.ReplySaveToKB())).
							Label(locales.ReplySaveToKB() + " " + it.ID).Clicked() {
							m.distillReplyToMemory(s, it)
						}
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
					ui.Text(c, fmt.Sprintf("↓ %s · %s · %.1fs", formatCompactTokens(it.GenTokens), formatSpeed(tps), durSec)).
						Font("monospace").FontSize(11).TextColor(tk.TextTertiary).SingleLine()
				} else if it.GenTokens > 0 {
					ui.Text(c, "↓ "+formatCompactTokens(it.GenTokens)).
						Font("monospace").FontSize(11).TextColor(tk.TextTertiary).SingleLine()
				}
			})
			m.replyTranslationCard(c, tk, key)
			m.replyAnnotationEditor(c, tk, s, it, key)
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

// cleanThinkingSummary strips raw Markdown formatting (**, *, #, `, bullets)
// from the first non-empty line of a reasoning block so collapsed summaries
// read cleanly instead of leaking "**Checking secret field masking**".
func cleanThinkingSummary(text string) string {
	s := strings.TrimSpace(firstLine(text))
	for {
		prev := s
		s = strings.TrimSpace(s)
		s = strings.TrimLeft(s, "#>-• ")
		s = strings.Trim(s, "*_` ")
		if s == prev {
			break
		}
	}
	return s
}

// toolStepIcon picks a quiet semantic icon for a tool call based on its title.
func toolStepIcon(title string) *ui.SVG {
	low := strings.ToLower(strings.TrimSpace(title))
	switch {
	case strings.Contains(low, "bash") || strings.Contains(low, "shell") || strings.Contains(low, "exec") ||
		strings.Contains(low, "terminal") || strings.Contains(low, "node") || strings.Contains(low, "python") ||
		strings.HasPrefix(low, "go ") || strings.HasPrefix(low, "git ") || strings.HasPrefix(low, "npm ") ||
		strings.HasPrefix(low, "pnpm ") || strings.HasPrefix(low, "cargo ") || strings.HasPrefix(low, "make "):
		return lucide.SquareTerminal()
	case strings.Contains(low, "edit") || strings.Contains(low, "write") || strings.Contains(low, "patch") ||
		strings.Contains(low, "apply") || strings.Contains(low, "replace"):
		return lucide.Pencil()
	case strings.Contains(low, "read") || strings.Contains(low, "view") || strings.Contains(low, "cat ") ||
		strings.Contains(low, "file"):
		return lucide.FileText()
	case strings.Contains(low, "grep") || strings.Contains(low, "search") || strings.Contains(low, "find") ||
		strings.Contains(low, "glob") || strings.HasPrefix(low, "rg "):
		return lucide.Search()
	case strings.Contains(low, "web") || strings.Contains(low, "http") || strings.Contains(low, "fetch") ||
		strings.Contains(low, "browser") || strings.Contains(low, "chrome"):
		return lucide.Globe()
	default:
		return lucide.Wrench()
	}
}

// thinkingCard shows a standalone reasoning block in Antumi's quiet borderless
// style: expanded while streaming with an accent vertical guide rail and a
// bounded 240px scroll viewport, collapsing cleanly to a single muted line once done.
func (m *Model) thinkingCard(c *ui.Context, tk *theme.Tokens, it agent.Item, key string, streaming bool) {
	m.thinkingRow(c, tk, it, key, streaming, false)
}

func (m *Model) thinkingRow(c *ui.Context, tk *theme.Tokens, it agent.Item, key string, streaming, inTimeline bool) {
	if strings.TrimSpace(it.Text) == "" {
		return
	}
	now := m.now()
	if streaming {
		if m.thinkingStart == nil {
			m.thinkingStart = map[string]time.Time{}
		}
		if _, ok := m.thinkingStart[key]; !ok {
			m.thinkingStart[key] = now
		}
	} else if st, ok := m.thinkingStart[key]; ok {
		if m.thinkingDur == nil {
			m.thinkingDur = map[string]time.Duration{}
		}
		if _, recorded := m.thinkingDur[key]; !recorded {
			if d := now.Sub(st); d >= time.Second {
				m.thinkingDur[key] = d
			}
		}
		delete(m.thinkingStart, key)
	}
	var durLabel string
	if streaming {
		if st, ok := m.thinkingStart[key]; ok {
			if d := now.Sub(st); d >= time.Second {
				durLabel = formatWorkingElapsed(d)
			}
		}
	} else if d := m.thinkingDur[key]; d >= time.Second {
		durLabel = formatWorkingElapsed(d)
	}

	open, set := m.openThinking[key]
	if !set {
		open = streaming
	}
	label := locales.ThinkingLabel()
	if streaming {
		label = locales.ThinkingActive()
	}
	summary := cleanThinkingSummary(it.Text)

	ui.Column(c).MaxWidth(820).Gap(4).Children(func() {
		ui.Row(c).MinHeight(26).Padding(2, 6).Gap(6).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Children(func() {
			toggle := ui.ButtonBase(c).Label(label).Row().Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).
				Padding(2, 4).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
			if toggle.Hovered() {
				toggle.Background(tk.FillQuaternary)
			}
			toggle.Children(func() {
				chevron := lucide.ChevronRight()
				if open {
					chevron = lucide.ChevronDown()
				}
				ui.Icon(c, chevron).FontSize(12).TextColor(tk.TextTertiary).Shrink(0)
				if !inTimeline {
					if streaming {
						spinningStepIcon(c, lucide.LoaderCircle(), 12, tk.Primary)
					} else {
						ui.Icon(c, lucide.Sparkles()).FontSize(12).TextColor(tk.TextTertiary).Shrink(0)
					}
				}
				if inTimeline && !streaming && !open && summary != "" {
					// Inside a timeline, the left Sparkles node already identifies this as a
					// thought — lead directly with the clean reasoning heading.
					ui.Text(c, summary).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.TextSecondary).SingleLine()
				} else {
					lblColor := tk.TextSecondary
					if streaming {
						lblColor = tk.PrimaryText
					}
					ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(lblColor).SingleLine().Shrink(0)
					if durLabel != "" {
						ui.Text(c, durLabel).Font("monospace").FontSize(11).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
					}
					if !open && summary != "" {
						ui.Text(c, "· "+summary).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.TextTertiary).SingleLine()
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
		if !open {
			return
		}
		// Antumi-style quiet vertical guide rail + bounded 240px scroll Markdown body.
		railColor := tk.BorderSecondary
		if streaming {
			railColor = tk.Primary
		}
		lineCount := strings.Count(it.Text, "\n") + 1
		ui.Row(c).Margin(0, 0, 2, 10).Gap(12).AlignItems(ui.Stretch).Children(func() {
			ui.Box(c).Width(2).Radius(1).Background(railColor).Shrink(0)
			body := func() {
				markdown.Markdown(c, it.Text, markdown.MarkdownProps{
					Variant:    markdown.Chat,
					FontSize:   12,
					LineHeight: 1.55,
				})
			}
			if streaming || lineCount > 7 {
				ui.Scroll(c).Grow(1).MinWidth(0).MaxHeight(240).Padding(1, 4, 2, 0).Children(body)
			} else {
				ui.Box(c).Grow(1).MinWidth(0).Padding(1, 0, 2, 0).Children(body)
			}
		})
	})
}

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

type toolVisualKind int

const (
	toolVisualGeneric toolVisualKind = iota
	toolVisualEdit
	toolVisualBash
	toolVisualRead
)

func classifyToolVisual(title, body string) toolVisualKind {
	low := strings.ToLower(strings.TrimSpace(title))
	switch {
	case strings.Contains(low, "edit") || strings.Contains(low, "write") || strings.Contains(low, "patch") ||
		strings.Contains(low, "apply") || strings.Contains(low, "replace"):
		return toolVisualEdit
	case strings.Contains(low, "bash") || strings.Contains(low, "shell") || strings.Contains(low, "exec") ||
		strings.Contains(low, "terminal") || strings.HasPrefix(low, "go ") || strings.HasPrefix(low, "git ") ||
		strings.HasPrefix(low, "npm ") || strings.HasPrefix(low, "pnpm ") || strings.HasPrefix(low, "cargo ") ||
		strings.HasPrefix(low, "make "):
		return toolVisualBash
	case strings.Contains(low, "read") || strings.Contains(low, "view") || strings.Contains(low, "grep") ||
		strings.Contains(low, "search") || strings.Contains(low, "glob"):
		return toolVisualRead
	}
	if looksLikeDiffText(body) {
		return toolVisualEdit
	}
	return toolVisualGeneric
}

func looksLikeDiffText(text string) bool {
	if text == "" {
		return false
	}
	hasHunk := false
	added, removed := 0, 0
	for i, line := range strings.Split(text, "\n") {
		if i > 40 {
			break
		}
		if strings.HasPrefix(line, "@@ ") {
			hasHunk = true
		} else if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			added++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			removed++
		}
	}
	return hasHunk || (added > 0 && removed > 0)
}

func countInlineDiffLines(text string) (added, removed int) {
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			added++
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			removed++
		}
	}
	return added, removed
}

func stripANSICodes(s string) string {
	if !strings.ContainsRune(s, '\x1b') {
		return s
	}
	return ansiEscapeRe.ReplaceAllString(s, "")
}

// toolCard shows a standalone tool call in a quiet borderless row; expanding
// reveals its specialized diff, terminal, or monospace output block.
func (m *Model) toolCard(c *ui.Context, tk *theme.Tokens, it agent.Item, key string) {
	m.toolCallRow(c, tk, it, key, false)
}

func (m *Model) toolCallRow(c *ui.Context, tk *theme.Tokens, it agent.Item, key string, inTimeline bool) {
	open := m.openTools[key]
	cleanText := stripANSICodes(it.Text)
	hasOutput := strings.TrimSpace(cleanText) != ""
	lines := 0
	if hasOutput {
		lines = strings.Count(strings.TrimRight(cleanText, "\n"), "\n") + 1
	}
	kind := classifyToolVisual(it.Title, cleanText)
	isDiff := kind == toolVisualEdit && looksLikeDiffText(cleanText)
	var diffAdded, diffRemoved int
	if isDiff {
		diffAdded, diffRemoved = countInlineDiffLines(cleanText)
	}
	urls := m.cachedToolURLs(key, cleanText)

	ui.Column(c).MaxWidth(820).Gap(4).Children(func() {
		ui.Row(c).MinHeight(26).Padding(2, 6).Gap(6).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Children(func() {
			toggle := ui.ButtonBase(c).Label(it.Title).Row().Grow(1).MinWidth(0).Gap(6).
				Padding(2, 4).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
			if toggle.Hovered() {
				toggle.Background(tk.FillQuaternary)
			}
			toggle.Children(func() {
				if hasOutput {
					chev := lucide.ChevronRight()
					if open {
						chev = lucide.ChevronDown()
					}
					ui.Icon(c, chev).FontSize(12).TextColor(tk.TextTertiary).Shrink(0)
				}
				if !inTimeline {
					iconCol := tk.TextDescription
					if it.Failed {
						iconCol = tk.ErrorText
					} else if kind == toolVisualEdit {
						iconCol = tk.Primary
					}
					ui.Icon(c, toolStepIcon(it.Title)).FontSize(12).TextColor(iconCol).Shrink(0)
				}
				titleCol := tk.TextSecondary
				if it.Failed {
					titleCol = tk.ErrorText
				}
				ui.Text(c, it.Title).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(titleCol).SingleLine()
				if isDiff && (diffAdded > 0 || diffRemoved > 0) {
					if diffAdded > 0 {
						ui.Text(c, "+"+strconv.Itoa(diffAdded)).Font("monospace").FontSize(11).FontWeight(600).TextColor(tk.SuccessText).Shrink(0)
					}
					if diffRemoved > 0 {
						ui.Text(c, "-"+strconv.Itoa(diffRemoved)).Font("monospace").FontSize(11).FontWeight(600).TextColor(tk.ErrorText).Shrink(0)
					}
				}
				if it.Failed {
					display.Tag(c, locales.ToolFailed(), display.TagProps{Size: theme.Small, Color: display.TagError}).Shrink(0)
				}
				if hasOutput && !open && !isDiff {
					ui.Text(c, strconv.Itoa(lines)+"L").Font("monospace").FontSize(11).TextColor(tk.TextTertiary).Shrink(0)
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
				m.copyButton(c, key, cleanText)
			}
		})
		if !hasOutput || !open {
			return
		}
		cardBg := tk.FillQuaternary
		cardBorder := tk.BorderSecondary
		if kind == toolVisualBash {
			if tk.Dark {
				cardBg = ui.RGB(18, 21, 28)
			} else {
				cardBg = ui.RGB(244, 246, 250)
			}
		}
		ui.Column(c).Margin(0, 0, 2, 10).Padding(8, 10).Gap(6).Radius(tk.BorderRadius).
			Border(1, cardBorder).Background(cardBg).Children(func() {
			if kind == toolVisualBash {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(0, 0, 4, 0).Children(func() {
					ui.Icon(c, lucide.SquareTerminal()).FontSize(11).TextColor(tk.TextTertiary).Shrink(0)
					ui.Text(c, "$ "+strings.TrimSpace(it.Title)).Grow(1).MinWidth(0).Font("monospace").FontSize(11).FontWeight(500).TextColor(tk.Text).SingleLine()
					if it.Failed {
						display.Tag(c, locales.ToolFailed(), display.TagProps{Size: theme.Small, Color: display.TagError}).Shrink(0)
					} else {
						display.Tag(c, "OK", display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
					}
				})
				ui.Box(c).Height(1).Background(tk.BorderSecondary)
			}
			renderBody := func() {
				if isDiff {
					rawLines := strings.Split(strings.TrimRight(cleanText, "\n"), "\n")
					limit := min(len(rawLines), 160)
					ui.Column(c).Gap(1).Children(func() {
						for _, ln := range rawLines[:limit] {
							var rowBg ui.Color
							hasBg := false
							col := tk.TextSecondary
							switch {
							case strings.HasPrefix(ln, "@@ "):
								col = tk.PrimaryText
								rowBg = tk.PrimaryBg
								hasBg = true
							case strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++"):
								col = tk.SuccessText
								rowBg = tk.SuccessBg
								hasBg = true
							case strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---"):
								col = tk.ErrorText
								rowBg = tk.ErrorBg
								hasBg = true
							}
							row := ui.Box(c).FillWidth().Padding(1, 6).Radius(2)
							if hasBg {
								row.Background(rowBg)
							}
							row.Children(func() {
								ui.Text(c, ln).Font("monospace").FontSize(tk.FontSizeSM).TextColor(col).Selectable()
							})
						}
						if len(rawLines) > limit {
							ui.Text(c, fmt.Sprintf("… (%d more lines)", len(rawLines)-limit)).Font("monospace").FontSize(11).TextColor(tk.TextTertiary).Padding(2, 6)
						}
					})
					return
				}
				ui.Text(c, cleanText).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary).Selectable()
			}
			if lines > 14 {
				ui.Scroll(c).MaxHeight(300).Children(renderBody)
			} else {
				renderBody()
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

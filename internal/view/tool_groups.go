package view

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/textfold"
	"agent-desk/locales"
)

// transcriptEntry is one visual row in the virtualized transcript list: either
// a single transcript item or a collapsed burst of 2+ consecutive thinking and
// tool activity items between messages.
type transcriptEntry struct {
	key       string
	item      agent.Item   // set when len(tools) == 0
	streaming bool
	tools     []agent.Item // len >= 2 when grouped consecutive thinking/tool activity
	liveLast  bool         // true if tools[len(tools)-1] is s.Live
}

func isActivityItem(it agent.Item) bool {
	if it.Kind == agent.ItemTool {
		return !isArtifactToolItem(it)
	}
	return it.Kind == agent.ItemThinking && strings.TrimSpace(it.Text) != ""
}

// buildTranscriptEntries groups consecutive visible thinking & tool items (2 or
// more) into a single compact collapsible "思考与执行" activity card while
// keeping standalone items ungrouped and dropping redundant steps meta-tools.
func buildTranscriptEntries(s agent.Snapshot) []transcriptEntry {
	total := len(s.Items)
	if s.Live != nil {
		total++
	}
	if total == 0 {
		return nil
	}
	at := func(i int) (agent.Item, bool) {
		if i < len(s.Items) {
			return s.Items[i], false
		}
		return *s.Live, true
	}
	hideSteps := len(s.Steps) > 0
	out := make([]transcriptEntry, 0, total)
	for i := 0; i < total; {
		it, live := at(i)
		if live && it.Kind == agent.ItemThinking {
			if strings.TrimSpace(it.Text) != "" {
				out = append(out, transcriptEntry{key: it.ID, item: it, streaming: true})
			}
			i++
			continue
		}
		if !isActivityItem(it) {
			if it.Kind == agent.ItemThinking && strings.TrimSpace(it.Text) == "" {
				i++
				continue
			}
			out = append(out, transcriptEntry{key: it.ID, item: it, streaming: live})
			i++
			continue
		}
		if it.Kind == agent.ItemTool && hideSteps && isStepsMetaTool(it) {
			i++
			continue
		}
		var run []agent.Item
		runLive := false
		for i < total {
			cur, curLive := at(i)
			if curLive && cur.Kind == agent.ItemThinking {
				break
			}
			if cur.Kind == agent.ItemThinking && strings.TrimSpace(cur.Text) == "" {
				i++
				continue
			}
			if !isActivityItem(cur) {
				break
			}
			i++
			if cur.Kind == agent.ItemTool && hideSteps && isStepsMetaTool(cur) {
				continue
			}
			run = append(run, cur)
			if curLive {
				runLive = true
			}
		}
		if len(run) == 0 {
			continue
		}
		if len(run) == 1 {
			out = append(out, transcriptEntry{key: run[0].ID, item: run[0], streaming: runLive})
			continue
		}
		out = append(out, transcriptEntry{
			key:      "tg:" + run[0].ID,
			tools:    run,
			liveLast: runLive,
		})
	}
	return out
}

func findEntryMatches(entries []transcriptEntry, query string) []int {
	q := textfold.NewQuery(strings.TrimSpace(query))
	if q.Empty() {
		return nil
	}
	var out []int
	for i, e := range entries {
		if len(e.tools) == 0 {
			if q.Contains(e.item.Text) || q.Contains(e.item.Title) {
				out = append(out, i)
			}
			continue
		}
		for _, t := range e.tools {
			if q.Contains(t.Text) || q.Contains(t.Title) {
				out = append(out, i)
				break
			}
		}
	}
	return out
}

// entryOfItem is the entry showing the item with the given ID, alone or in
// a burst, or -1 when no entry shows it.
func entryOfItem(entries []transcriptEntry, id string) int {
	if id == "" {
		return -1
	}
	for i, e := range entries {
		if len(e.tools) == 0 {
			if e.item.ID == id {
				return i
			}
			continue
		}
		for _, t := range e.tools {
			if t.ID == id {
				return i
			}
		}
	}
	return -1
}

func activityPreview(it agent.Item) string {
	if it.Kind == agent.ItemThinking {
		return cleanThinkingSummary(it.Text)
	}
	return strings.TrimSpace(it.Title)
}

func (m *Model) toolGroupCard(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, e transcriptEntry) {
	groupKey := rowKey(s.ID, e.key)
	open := m.openToolGroups[groupKey]

	thinkCount := 0
	toolCount := 0
	failed := 0
	for _, it := range e.tools {
		switch it.Kind {
		case agent.ItemThinking:
			thinkCount++
		case agent.ItemTool:
			toolCount++
			if it.Failed {
				failed++
			}
		}
	}
	var urls []string
	if !open {
		urls = m.groupToolURLs(s.ID, groupKey, e.tools)
	}

	var summary string
	switch {
	case thinkCount > 0 && toolCount > 0 && e.liveLast:
		summary = locales.ActivityGroupWorking(strconv.Itoa(thinkCount), strconv.Itoa(toolCount))
	case thinkCount > 0 && toolCount > 0:
		summary = locales.ActivityGroupMixed(strconv.Itoa(thinkCount), strconv.Itoa(toolCount))
	case toolCount == 0:
		summary = locales.ActivityGroupThinking(strconv.Itoa(thinkCount))
	case e.liveLast:
		summary = locales.ToolGroupRunning(strconv.Itoa(toolCount))
	default:
		summary = locales.ToolGroupSummary(strconv.Itoa(toolCount))
	}

	latestPreview := activityPreview(e.tools[len(e.tools)-1])

	ui.Column(c).MaxWidth(760).Gap(4).Children(func() {
		ui.Row(c).MinHeight(28).Padding(2, 4).Gap(6).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Children(func() {
			toggle := ui.ButtonBase(c).Label(summary).Row().Grow(1).MinWidth(0).Gap(6).
				Padding(3, 6).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
			if toggle.Hovered() {
				toggle.Background(tk.FillQuaternary)
			}
			toggle.Children(func() {
				chev := lucide.ChevronRight()
				if open {
					chev = lucide.ChevronDown()
				}
				ui.Icon(c, chev).FontSize(12).TextColor(tk.TextTertiary).Shrink(0)
				if e.liveLast {
					spinningStepIcon(c, lucide.LoaderCircle(), 12, tk.Primary)
				} else if thinkCount > 0 {
					ui.Icon(c, lucide.Sparkles()).FontSize(12).TextColor(tk.TextTertiary).Shrink(0)
				} else {
					ui.Icon(c, lucide.Layers()).FontSize(12).TextColor(tk.TextTertiary).Shrink(0)
				}
				sumCol := tk.TextSecondary
				if e.liveLast {
					sumCol = tk.PrimaryText
				}
				ui.Text(c, summary).FontSize(12).FontWeight(500).TextColor(sumCol).SingleLine().Shrink(0)
				if latestPreview != "" && !open {
					ui.Text(c, "· "+latestPreview).Grow(1).MinWidth(0).FontSize(12).
						TextColor(tk.TextTertiary).SingleLine()
				} else {
					ui.Spacer(c)
				}
				if failed > 0 {
					display.Tag(c, locales.ToolGroupFailed(strconv.Itoa(failed)), display.TagProps{
						Size:  theme.Small,
						Color: display.TagError,
					}).Shrink(0)
				}
			})
			if toggle.Clicked() {
				if m.openToolGroups == nil {
					m.openToolGroups = map[string]bool{}
				}
				m.openToolGroups[groupKey] = !open
			}
			if !open && len(urls) > 0 {
				target := urls[0]
				chip := ui.ButtonBase(c.Key(itemKey("tg-url:"+groupKey+":"+target))).Label(target).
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
		})

		if !open {
			return
		}
		// Antumi-style connected vertical activity timeline: circular node +
		// hairline connector on the left, borderless thinking & tool steps on the right.
		visible := make([]agent.Item, 0, len(e.tools))
		for _, it := range e.tools {
			if it.Kind == agent.ItemThinking && strings.TrimSpace(it.Text) == "" {
				continue
			}
			visible = append(visible, it)
		}
		ui.Column(c).Padding(2, 0, 2, 6).Gap(0).Children(func() {
			for idx, it := range visible {
				isLive := e.liveLast && idx == len(visible)-1
				connected := idx < len(visible)-1
				m.activityTimelineStep(c.Key(itemKey(it.ID)), tk, s.ID, it, isLive, connected)
			}
		})
	})
}

func (m *Model) activityTimelineStep(c *ui.Context, tk *theme.Tokens, sessionID string, it agent.Item, isLive, connected bool) {
	nodeBorder := tk.Border
	nodeIconCol := tk.TextDescription
	switch {
	case isLive:
		nodeBorder = tk.Primary
		nodeIconCol = tk.Primary
	case it.Failed:
		nodeBorder = tk.Error
		nodeIconCol = tk.ErrorText
	}

	ui.Row(c).Gap(8).AlignItems(ui.Stretch).Children(func() {
		// Left rail: 20px circular icon node + optional vertical connector line.
		ui.Column(c).Width(20).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Box(c).Margin(3, 0, 0, 0).Size(20, 20).Radius(10).
				Background(tk.BgContainer).Border(1, nodeBorder).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				switch {
				case isLive:
					spinningStepIcon(c, lucide.LoaderCircle(), 11, nodeIconCol)
				case it.Kind == agent.ItemThinking:
					ui.Icon(c, lucide.Sparkles()).FontSize(11).TextColor(nodeIconCol).Shrink(0)
				default:
					ui.Icon(c, toolStepIcon(it.Title)).FontSize(11).TextColor(nodeIconCol).Shrink(0)
				}
			})
			if connected {
				ui.Box(c).Width(1).Grow(1).MinHeight(6).Background(tk.BorderSecondary)
			}
		})
		// Right content: borderless thinking or tool step row.
		ui.Box(c).Grow(1).MinWidth(0).Padding(0, 0, 4, 0).Children(func() {
			switch it.Kind {
			case agent.ItemThinking:
				m.thinkingRow(c, tk, it, rowKey(sessionID, it.ID), isLive, true)
			case agent.ItemTool:
				m.toolCallRow(c, tk, it, rowKey(sessionID, it.ID), true)
			}
		})
	})
}

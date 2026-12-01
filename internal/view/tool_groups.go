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
	"agent-desk/locales"
)

// transcriptEntry is one visual row in the virtualized transcript list: either
// a single transcript item or a collapsed burst of 2+ consecutive tool calls.
type transcriptEntry struct {
	key       string
	item      agent.Item
	streaming bool
	tools     []agent.Item
	liveLast  bool
}

// buildTranscriptEntries groups consecutive visible ItemTool rows (2 or more)
// into compact collapsible bursts while keeping standalone tool calls as
// single-line tool cards and dropping redundant steps meta-tools.
func buildTranscriptEntries(s agent.Snapshot) []transcriptEntry {
	total := len(s.Items)
	hasLive := s.Live != nil
	if hasLive {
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
		if it.Kind != agent.ItemTool {
			out = append(out, transcriptEntry{key: it.ID, item: it, streaming: live})
			i++
			continue
		}
		if hideSteps && isStepsMetaTool(it) {
			i++
			continue
		}
		var run []agent.Item
		runLive := false
		for i < total {
			cur, curLive := at(i)
			if cur.Kind != agent.ItemTool {
				break
			}
			i++
			if hideSteps && isStepsMetaTool(cur) {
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
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	var out []int
	for i, e := range entries {
		if len(e.tools) == 0 {
			if strings.Contains(strings.ToLower(e.item.Text), q) || strings.Contains(strings.ToLower(e.item.Title), q) {
				out = append(out, i)
			}
			continue
		}
		for _, t := range e.tools {
			if strings.Contains(strings.ToLower(t.Text), q) || strings.Contains(strings.ToLower(t.Title), q) {
				out = append(out, i)
				break
			}
		}
	}
	return out
}

func (m *Model) toolGroupCard(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, e transcriptEntry) {
	groupKey := rowKey(s.ID, e.key)
	open := m.openToolGroups[groupKey]

	failed := 0
	var urls []string
	seenURL := map[string]bool{}
	for _, it := range e.tools {
		if it.Failed {
			failed++
		}
		if len(urls) < 2 {
			for _, u := range m.cachedToolURLs(rowKey(s.ID, it.ID), it.Text) {
				if !seenURL[u] {
					seenURL[u] = true
					urls = append(urls, u)
					if len(urls) >= 2 {
						break
					}
				}
			}
		}
	}
	countStr := strconv.Itoa(len(e.tools))
	summary := locales.ToolGroupSummary(countStr)
	if e.liveLast {
		summary = locales.ToolGroupRunning(countStr)
	}
	latestTitle := strings.TrimSpace(e.tools[len(e.tools)-1].Title)

	ui.Column(c).MaxWidth(760).Gap(6).Children(func() {
		ui.Row(c).Padding(5, 10).Gap(6).AlignItems(ui.Center).
			Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
			toggle := ui.ButtonBase(c).Label(summary).Row().Grow(1).MinWidth(0).Gap(6).
				AlignItems(ui.Center).Cursor(ui.CursorPointer)
			toggle.Children(func() {
				chev := lucide.ChevronRight()
				if open {
					chev = lucide.ChevronDown()
				}
				ui.Icon(c, chev).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
				if e.liveLast {
					spinningStepIcon(c, lucide.LoaderCircle(), 12, tk.Primary)
				} else {
					ui.Icon(c, lucide.Layers()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
				}
				ui.Text(c, summary).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine().Shrink(0)
				if latestTitle != "" && !open {
					ui.Text(c, "· "+latestTitle).Grow(1).MinWidth(0).Font("monospace").FontSize(11).
						TextColor(tk.TextDescription).SingleLine()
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
		ui.Column(c).Padding(0, 0, 0, 12).Gap(4).Children(func() {
			for _, it := range e.tools {
				m.toolCard(c.Key(itemKey(it.ID)), tk, it, rowKey(s.ID, it.ID))
			}
		})
	})
}

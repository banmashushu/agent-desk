package view

import (
	"cmp"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

type analyticsKey string

type analyticsModalState struct {
	open      bool
	rangeDays int // 7, 30, or 0 (all)
	box       modalBoxSize
}

// OpenAnalytics opens the cross-engine Usage & Efficiency Analytics dashboard.
func (m *Model) OpenAnalytics() {
	m.analyticsDlg.open = true
	if m.analyticsDlg.rangeDays == 0 {
		m.analyticsDlg.rangeDays = 7
	}
}

type providerAnalytics struct {
	provider        agent.Provider
	sessions        int
	input           int64
	cached          int64
	output          int64
	total           int64
	costUSD         float64
	cacheSavingsUSD float64
	work            time.Duration
	streamOut       int64
	streamDur       time.Duration
}

type sessionAnalytics struct {
	id        string
	title     string
	provider  agent.Provider
	output    int64
	cached    int64
	tps       float64
	hasSpeed  bool
	updatedAt time.Time
	active    bool
}

type projectAnalytics struct {
	cwd      string
	name     string
	sessions int
	total    int64
	work     time.Duration
}

type dayAnalytics struct {
	label string
	total int64
}

type usageAnalytics struct {
	sessions        int
	input           int64
	cached          int64
	output          int64
	total           int64
	costUSD         float64
	cacheSavingsUSD float64
	cacheHitPct     int
	work            time.Duration
	streamOut       int64
	streamDur       time.Duration
	byProvider      []providerAnalytics
	byProject       []projectAnalytics
	bySession       []sessionAnalytics
	byDay           []dayAnalytics
}

func (u usageAnalytics) avgSpeed() (float64, bool) {
	return agent.Usage{StreamOutput: u.streamOut, StreamDuration: u.streamDur}.TokensPerSecond()
}

func (p providerAnalytics) avgSpeed() (float64, bool) {
	return agent.Usage{StreamOutput: p.streamOut, StreamDuration: p.streamDur}.TokensPerSecond()
}

func computeUsageAnalytics(active, archived []agent.Snapshot, rangeDays int, now time.Time) usageAnalytics {
	var res usageAnalytics
	seen := map[string]bool{}
	activeIDs := map[string]bool{}
	for _, s := range active {
		if s.ID != "" {
			activeIDs[s.ID] = true
		}
	}
	var all []agent.Snapshot
	for _, list := range [][]agent.Snapshot{active, archived} {
		for _, s := range list {
			if s.ID != "" && seen[s.ID] {
				continue
			}
			if s.ID != "" {
				seen[s.ID] = true
			}
			all = append(all, s)
		}
	}

	cutoff := time.Time{}
	if rangeDays > 0 {
		cutoff = now.AddDate(0, 0, -rangeDays)
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	firstDay := ""
	if rangeDays > 0 {
		firstDay = today.AddDate(0, 0, 1-rangeDays).Format(agent.DayLayout)
	}

	provMap := map[agent.Provider]*providerAnalytics{}
	projMap := map[string]*projectAnalytics{}

	// Prepare trailing 7-day buckets.
	dayBuckets := make([]dayAnalytics, 7)
	dayIdx := map[string]int{}
	for i := range 7 {
		d := today.AddDate(0, 0, i-6)
		key := d.Format(agent.DayLayout)
		dayBuckets[i] = dayAnalytics{label: d.Format("01/02")}
		dayIdx[key] = i
	}

	for _, s := range all {
		if !cutoff.IsZero() && !s.UpdatedAt.IsZero() && s.UpdatedAt.Before(cutoff) {
			continue
		}
		// Input already holds the cached tokens: count them once.
		u := usageSince(s.Usage, firstDay)
		tok := u.Tokens()
		cost := agent.EstimateCostUSD(s.Provider, s.Model, u)
		saved := agent.EstimateCacheSavingsUSD(s.Provider, s.Model, u)
		res.sessions++
		res.input += u.Input
		res.cached += u.Cached
		res.output += u.Output
		res.total += tok
		res.costUSD += cost
		res.cacheSavingsUSD += saved
		res.work += u.Work
		res.streamOut += u.StreamOutput
		res.streamDur += u.StreamDuration

		pa := provMap[s.Provider]
		if pa == nil {
			pa = &providerAnalytics{provider: s.Provider}
			provMap[s.Provider] = pa
		}
		pa.sessions++
		pa.input += u.Input
		pa.cached += u.Cached
		pa.output += u.Output
		pa.total += tok
		pa.costUSD += cost
		pa.cacheSavingsUSD += saved
		pa.work += u.Work
		pa.streamOut += u.StreamOutput
		pa.streamDur += u.StreamDuration

		if tok > 0 {
			tps, ok := u.TokensPerSecond()
			res.bySession = append(res.bySession, sessionAnalytics{
				id:        s.ID,
				title:     sessionTitle(s),
				provider:  s.Provider,
				output:    u.Output,
				cached:    u.Cached,
				tps:       tps,
				hasSpeed:  ok,
				updatedAt: s.UpdatedAt,
				active:    activeIDs[s.ID],
			})
		}

		if s.Cwd != "" {
			prj := projMap[s.Cwd]
			if prj == nil {
				name := filepath.Base(s.Cwd)
				if name == "" || name == "." || name == "/" {
					name = s.Cwd
				}
				prj = &projectAnalytics{cwd: s.Cwd, name: name}
				projMap[s.Cwd] = prj
			}
			prj.sessions++
			prj.total += tok
			prj.work += u.Work
		}

		// Each day gets what the session used that day. Usage kept before
		// days were (or taken whole from an agent's history) is on no day,
		// so it is left out rather than put on the day last active.
		for day, n := range s.Usage.DailyTokens() {
			if idx, ok := dayIdx[day]; ok {
				dayBuckets[idx].total += n
			}
		}
	}

	if res.input > 0 {
		res.cacheHitPct = int(min(res.cached, res.input) * 100 / res.input)
	}

	for _, pa := range provMap {
		res.byProvider = append(res.byProvider, *pa)
	}
	slices.SortFunc(res.byProvider, func(a, b providerAnalytics) int {
		if c := cmp.Compare(b.total, a.total); c != 0 {
			return c
		}
		if c := cmp.Compare(b.sessions, a.sessions); c != 0 {
			return c
		}
		return cmp.Compare(string(a.provider), string(b.provider))
	})
	for _, prj := range projMap {
		res.byProject = append(res.byProject, *prj)
	}
	slices.SortFunc(res.byProject, func(a, b projectAnalytics) int {
		if c := cmp.Compare(b.total, a.total); c != 0 {
			return c
		}
		return cmp.Compare(b.sessions, a.sessions)
	})
	if len(res.byProject) > 8 {
		res.byProject = res.byProject[:8]
	}
	slices.SortFunc(res.bySession, func(a, b sessionAnalytics) int {
		if c := b.updatedAt.Compare(a.updatedAt); c != 0 {
			return c
		}
		return cmp.Compare(b.output, a.output)
	})
	if len(res.bySession) > 15 {
		res.bySession = res.bySession[:15]
	}
	res.byDay = dayBuckets
	return res
}

// usageSince returns the part of u used on firstDay (DayLayout) or later,
// summed from its per-day tokens; "" is all of u. Usage on no day (kept
// before days were, or taken whole from an agent's history) cannot be
// placed in a range, so it is left out of every range but all time, as the
// daily trend leaves it out. Only the day totals are kept per day, so the
// token split, work time, and streaming samples use that share of the
// session's lifetime measurements.
func usageSince(u agent.Usage, firstDay string) agent.Usage {
	if firstDay == "" {
		return u
	}
	var tok int64
	for day, n := range u.DailyTokens() {
		if day >= firstDay {
			tok += n
		}
	}
	if tok <= 0 {
		return agent.Usage{}
	}
	// The range's total is its days' tokens, even where those add up to
	// more than the lifetime counts.
	share := 1.0
	if all := u.Tokens(); all > tok {
		share = float64(tok) / float64(all)
	}
	in := min(tok, int64(math.Round(float64(u.Input)*share)))
	return agent.Usage{
		Input:          in,
		Cached:         min(in, int64(math.Round(float64(u.Cached)*share))),
		Output:         tok - in,
		Work:           time.Duration(float64(u.Work) * share),
		StreamOutput:   int64(math.Round(float64(u.StreamOutput) * share)),
		StreamDuration: time.Duration(float64(u.StreamDuration) * share),
	}
}

func (m *Model) analyticsModal(c *ui.Context, tk *theme.Tokens) {
	if !m.analyticsDlg.open {
		closedDialog(c, &m.analyticsDlg.open)
		return
	}
	width, height := m.analyticsDlg.box.resolve(c, 860, 580)
	stats := computeUsageAnalytics(m.sessions, m.core.ArchivedSessions(), m.analyticsDlg.rangeDays, m.now())
	feedback.Modal(c, &m.analyticsDlg.open, feedback.ModalProps{
		Title:    locales.AnalyticsTitle(),
		Width:    width,
		NoFooter: true,
	}, func() {
		m.analyticsDlg.box.resizeChrome(c, tk, width, height, func() {
			ui.Column(c).Fill().Gap(12).Children(func() {
				// Header + range filter pills.
				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, locales.AnalyticsDesc()).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.TextDescription)
					ranges := []struct {
						days  int
						label string
					}{
						{7, locales.AnalyticsRange7d()},
						{30, locales.AnalyticsRange30d()},
						{-1, locales.AnalyticsRangeAll()},
					}
					for _, r := range ranges {
						v := action.ButtonVariant(0)
						if m.analyticsDlg.rangeDays == r.days {
							v = action.Primary
						}
						if action.Button(c.Key(analyticsKey("rng:"+r.label)), r.label, action.ButtonProps{Size: theme.Small, Variant: v}).Shrink(0).Clicked() {
							m.analyticsDlg.rangeDays = r.days
						}
					}
				})

				ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Gap(12).Children(func() {
					// 1. Top KPI summary cards.
					ui.Row(c).Gap(8).Children(func() {
						analyticsKPI(c, tk, locales.AnalyticsTotalTokens(), compactCount(stats.total), fmt.Sprintf("In %s · Out %s", compactCount(stats.input), compactCount(stats.output)))
						costSub := locales.AnalyticsSessionsCount(strconv.Itoa(stats.sessions))
						if stats.cacheSavingsUSD > 0 {
							costSub = locales.AnalyticsCacheSaved(agent.FormatCostUSD(stats.cacheSavingsUSD))
						}
						analyticsKPI(c, tk, locales.AnalyticsEstCost(), agent.FormatCostUSD(stats.costUSD), costSub)
						analyticsKPI(c, tk, locales.AnalyticsCacheHit(), strconv.Itoa(stats.cacheHitPct)+"%", compactCount(stats.cached)+" cached")
						speedStr := "—"
						if tps, ok := stats.avgSpeed(); ok {
							speedStr = formatSpeed(tps)
						}
						analyticsKPI(c, tk, locales.AnalyticsAvgSpeed(), speedStr, locales.AnalyticsWorkTime()+" "+humanDuration(stats.work))
					})

					// 2. 7-Day Daily Trend Chart.
					ui.Column(c).Padding(12, 14).Gap(8).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
						ui.Text(c, locales.AnalyticsDailyTrend()).FontSize(13).FontWeight(600).TextColor(tk.Text)
						var maxDay int64 = 1
						for _, d := range stats.byDay {
							if d.total > maxDay {
								maxDay = d.total
							}
						}
						ui.Row(c).Gap(8).Height(96).AlignItems(ui.End).Children(func() {
							for _, d := range stats.byDay {
								barH := float32(4)
								if d.total > 0 {
									barH = max(float32(6), float32(d.total)*62/float32(maxDay))
								}
								ui.Column(c.Key(analyticsKey("day:" + d.label))).Grow(1).Basis(0).Gap(4).AlignItems(ui.Center).Justify(ui.End).Children(func() {
									if d.total > 0 {
										ui.Text(c, compactCount(d.total)).Font("monospace").FontSize(10).TextColor(tk.TextDescription).SingleLine()
									}
									col := tk.FillTertiary
									if d.total > 0 {
										col = tk.Primary
									}
									ui.Box(c).FillWidth().Height(barH).Radius(4).Background(col)
									ui.Text(c, d.label).Font("monospace").FontSize(10).TextColor(tk.TextSecondary).SingleLine()
								})
							}
						})
					})

					// 3. Breakdown by Engine.
					ui.Column(c).Padding(12, 14).Gap(8).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
						ui.Text(c, locales.AnalyticsByEngine()).FontSize(13).FontWeight(600).TextColor(tk.Text)
						for _, pa := range stats.byProvider {
							pct := float32(0)
							if stats.total > 0 {
								pct = float32(pa.total*100) / float32(stats.total)
							}
							ui.Column(c.Key(analyticsKey("prov:" + string(pa.provider)))).Gap(4).Children(func() {
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									providerAvatar(c, tk, pa.provider, agent.StatusIdle, 16)
									ui.Text(c, providerName(pa.provider)).FontSize(12).FontWeight(600).TextColor(tk.Text)
									ui.Text(c, locales.AnalyticsSessionsCount(strconv.Itoa(pa.sessions))).FontSize(11).TextColor(tk.TextDescription)
									ui.Spacer(c)
									ui.Text(c, compactCount(pa.total)+" tokens").Font("monospace").FontSize(12).TextColor(tk.Text)
									if pa.costUSD > 0 {
										ui.Text(c, "· "+agent.FormatCostUSD(pa.costUSD)).Font("monospace").FontSize(11).TextColor(tk.TextSecondary)
									}
									if tps, ok := pa.avgSpeed(); ok {
										ui.Text(c, "· "+formatSpeed(tps)).Font("monospace").FontSize(11).TextColor(tk.Primary)
									}
									if pa.work > 0 {
										ui.Text(c, "· "+humanDuration(pa.work)).FontSize(11).TextColor(tk.TextDescription)
									}
								})
								feedback.Progress(c, pct, feedback.ProgressProps{Size: theme.Small})
							})
						}
					})

					// 4. Session Output & Speed Table (Output | Cache Hit | Speed).
					if len(stats.bySession) > 0 {
						ui.Column(c).Padding(12, 14).Gap(6).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
							ui.Text(c, locales.AnalyticsSessionTable()).FontSize(13).FontWeight(600).TextColor(tk.Text)
							// Table header
							ui.Row(c).FillWidth().Padding(4, 6).Gap(8).AlignItems(ui.Center).Background(tk.FillTertiary).Radius(tk.BorderRadiusSM).Children(func() {
								ui.Text(c, locales.AnalyticsColSession()).Grow(1).MinWidth(0).FontSize(11).FontWeight(500).TextColor(tk.TextSecondary)
								ui.Text(c, locales.AnalyticsColOutput()).Width(84).FontSize(11).FontWeight(500).TextColor(tk.TextSecondary)
								ui.Text(c, locales.AnalyticsColCache()).Width(84).FontSize(11).FontWeight(500).TextColor(tk.TextSecondary)
								ui.Row(c).Width(112).Gap(4).AlignItems(ui.Center).Children(func() {
									ui.Text(c, locales.AnalyticsColSpeed()).FontSize(11).FontWeight(500).TextColor(tk.TextSecondary)
									hint := ui.Box(c).Size(14, 14).Center().Children(func() {
										ui.Icon(c, lucide.CircleHelp()).FontSize(11).TextColor(tk.TextDescription)
									})
									overlay.Tooltip(c, hint, locales.AnalyticsSpeedHint(), overlay.TooltipProps{})
								})
							})
							for _, sr := range stats.bySession {
								row := ui.ButtonBase(c.Key(analyticsKey("sess:"+sr.id))).Label(sr.title).Row().FillWidth().
									Padding(5, 6).Gap(8).AlignItems(ui.Center).Radius(tk.BorderRadiusSM)
								if sr.active {
									row.Cursor(ui.CursorPointer)
									if row.Hovered() {
										row.Background(tk.FillTertiary)
									}
								}
								row.Children(func() {
									ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
										providerAvatar(c, tk, sr.provider, agent.StatusIdle, 16)
										ui.Text(c, sr.title).FontSize(12).TextColor(tk.Text).SingleLine().Grow(1).MinWidth(0)
									})
									ui.Text(c, commaCount(sr.output)).Width(84).Font("monospace").FontSize(12).TextColor(tk.Text).SingleLine()
									ui.Text(c, compactCount(sr.cached)).Width(84).Font("monospace").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
									speedVal := "—"
									speedColor := tk.TextDescription
									if sr.hasSpeed {
										speedVal = formatSpeed(sr.tps)
										speedColor = tk.Text
									}
									ui.Text(c, speedVal).Width(112).Font("monospace").FontSize(12).TextColor(speedColor).SingleLine()
								})
								if sr.active && row.Clicked() {
									m.analyticsDlg.open = false
									m.OpenSession(sr.id)
								}
							}
						})
					}

					// 5. Breakdown by Project.
					if len(stats.byProject) > 0 {
						ui.Column(c).Padding(12, 14).Gap(8).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
							ui.Text(c, locales.AnalyticsByProject()).FontSize(13).FontWeight(600).TextColor(tk.Text)
							for _, prj := range stats.byProject {
								pct := float32(0)
								if stats.total > 0 {
									pct = float32(prj.total*100) / float32(stats.total)
								}
								ui.Column(c.Key(analyticsKey("prj:" + prj.cwd))).Gap(3).Children(func() {
									ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
										ui.Icon(c, lucide.Folder()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
										ui.Text(c, prj.name).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
										ui.Text(c, locales.AnalyticsSessionsCount(strconv.Itoa(prj.sessions))).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
										ui.Spacer(c)
										ui.Text(c, compactCount(prj.total)+" tokens").Font("monospace").FontSize(11).TextColor(tk.TextSecondary).Shrink(0)
									})
									feedback.Progress(c, pct, feedback.ProgressProps{Size: theme.Small})
								})
							}
						})
					}
				})
			})
		})
	})
}

func analyticsKPI(c *ui.Context, tk *theme.Tokens, label, value, sub string) {
	ui.Column(c).Grow(1).Basis(0).Padding(10, 12).Gap(3).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(tk.TextDescription).SingleLine()
		ui.Text(c, value).Font("monospace").FontSize(18).FontWeight(600).TextColor(tk.Text).SingleLine()
		ui.Text(c, sub).FontSize(11).TextColor(tk.TextTertiary).SingleLine()
	})
}

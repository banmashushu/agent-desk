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
	provider agent.Provider
	sessions int
	input    int64
	cached   int64
	output   int64
	total    int64
	work     time.Duration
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
	sessions    int
	input       int64
	cached      int64
	output      int64
	total       int64
	cacheHitPct int
	work        time.Duration
	byProvider  []providerAnalytics
	byProject   []projectAnalytics
	byDay       []dayAnalytics
}

func computeUsageAnalytics(active, archived []agent.Snapshot, rangeDays int, now time.Time) usageAnalytics {
	var res usageAnalytics
	seen := map[string]bool{}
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

	provMap := map[agent.Provider]*providerAnalytics{
		agent.Claude:      {provider: agent.Claude},
		agent.Codex:       {provider: agent.Codex},
		agent.Antigravity: {provider: agent.Antigravity},
	}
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
		res.sessions++
		res.input += u.Input
		res.cached += u.Cached
		res.output += u.Output
		res.total += tok
		res.work += u.Work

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
		pa.work += u.Work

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

	for _, p := range []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity} {
		res.byProvider = append(res.byProvider, *provMap[p])
	}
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
	res.byDay = dayBuckets
	return res
}

// usageSince returns the part of u used on firstDay (DayLayout) or later,
// summed from its per-day tokens; "" is all of u. Usage on no day (kept
// before days were, or taken whole from an agent's history) cannot be
// placed in a range, so it is left out of every range but all time, as the
// daily trend leaves it out. Only the day totals are kept per day, so the
// in/cached/out split and the work time are taken in the same share as the
// whole history's.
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
		Input:  in,
		Cached: min(in, int64(math.Round(float64(u.Cached)*share))),
		Output: tok - in,
		Work:   time.Duration(float64(u.Work) * share),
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
					// 1. Top 4 KPI summary cards.
					ui.Row(c).Gap(8).Children(func() {
						analyticsKPI(c, tk, locales.AnalyticsTotalTokens(), compactCount(stats.total), fmt.Sprintf("In %s · Out %s", compactCount(stats.input), compactCount(stats.output)))
						analyticsKPI(c, tk, locales.AnalyticsCacheHit(), strconv.Itoa(stats.cacheHitPct)+"%", compactCount(stats.cached)+" cached")
						workStr := "0m"
						if stats.work > 0 {
							workStr = humanDuration(stats.work)
						}
						analyticsKPI(c, tk, locales.AnalyticsWorkTime(), workStr, locales.AnalyticsSessionsCount(strconv.Itoa(stats.sessions)))
						analyticsKPI(c, tk, locales.AnalyticsSessions(), strconv.Itoa(stats.sessions), "Claude · Codex · Antigravity")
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
									if pa.work > 0 {
										ui.Text(c, "· "+humanDuration(pa.work)).FontSize(11).TextColor(tk.TextDescription)
									}
								})
								feedback.Progress(c, pct, feedback.ProgressProps{Size: theme.Small})
							})
						}
					})

					// 4. Breakdown by Project.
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

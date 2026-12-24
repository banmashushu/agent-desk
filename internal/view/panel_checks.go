package view

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/checks"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

const (
	checksCacheTTL          = 30 * time.Second
	maxCheckLogLines        = 80
	maxChecksDiscoveredCwds = 16
)

type checksCardKey string
type checksToggleKey string
type checksRunAllKey string
type checksStopAllKey string
type checksItemRunKey string
type checksItemStopKey string
type checksLogToggleKey string
type checksLogKey string
type checksFixBarKey string
type checksFixBtnKey string

type checksRowKey struct {
	sessionID string
	checkID   string
}

type checksCacheEntry struct {
	at     time.Time
	envSig string
	items  []checks.CheckItem
}

type sessionChecksState struct {
	cwd          string
	collapsed    bool
	results      map[string]checks.CheckResult
	expanded     map[string]bool
	cancels      map[string]context.CancelFunc
	seq          map[string]uint64
	runningAll   bool
	runAllCancel context.CancelFunc
	batchSeq     uint64
}

type panelChecksState struct {
	discovered map[string]checksCacheEntry
	sessions   map[string]*sessionChecksState
}

func (m *Model) checksNow() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *Model) checksStateFor(sessionID, cwd string) *sessionChecksState {
	if m.checks.sessions == nil {
		m.checks.sessions = map[string]*sessionChecksState{}
	}
	st, ok := m.checks.sessions[sessionID]
	if !ok {
		st = &sessionChecksState{
			cwd:      cwd,
			results:  map[string]checks.CheckResult{},
			expanded: map[string]bool{},
			cancels:  map[string]context.CancelFunc{},
			seq:      map[string]uint64{},
		}
		m.checks.sessions[sessionID] = st
		return st
	}
	if st.cwd != cwd {
		st.cancelAll()
		st.cwd = cwd
		st.results = map[string]checks.CheckResult{}
		st.expanded = map[string]bool{}
	}
	return st
}

func (st *sessionChecksState) cancelAll() {
	st.batchSeq++
	st.runningAll = false
	if st.runAllCancel != nil {
		st.runAllCancel()
		st.runAllCancel = nil
	}
	for id, cancel := range st.cancels {
		if cancel != nil {
			cancel()
		}
		delete(st.cancels, id)
		st.seq[id]++
		if res, ok := st.results[id]; ok && res.Status == checks.StatusRunning {
			res.Status = checks.StatusIdle
			st.results[id] = res
		}
	}
	for id, res := range st.results {
		if res.Status == checks.StatusRunning {
			res.Status = checks.StatusIdle
			st.results[id] = res
		}
	}
}

func (st *sessionChecksState) anyRunning(items []checks.CheckItem) bool {
	if st.runningAll {
		return true
	}
	for _, it := range items {
		if res, ok := st.results[it.ID]; ok && res.Status == checks.StatusRunning {
			return true
		}
	}
	return false
}

func envScriptsSignature(scripts []config.ProjectScript) string {
	if len(scripts) == 0 {
		return ""
	}
	var b strings.Builder
	for i, sc := range scripts {
		if i > 0 {
			b.WriteByte('\x00')
		}
		b.WriteString(sc.Name)
		b.WriteByte('\x1f')
		b.WriteString(sc.Command)
	}
	return b.String()
}

func (m *Model) pruneChecks(live, activeCwds map[string]bool) {
	for id, st := range m.checks.sessions {
		if !live[id] {
			if st != nil {
				st.cancelAll()
			}
			delete(m.checks.sessions, id)
		}
	}
	for cwd := range m.checks.discovered {
		trimmed := strings.TrimSpace(cwd)
		if trimmed == "" || !activeCwds[filepath.Clean(trimmed)] {
			delete(m.checks.discovered, cwd)
		}
	}
}

func (m *Model) cancelAllChecks() {
	for _, st := range m.checks.sessions {
		if st != nil {
			st.cancelAll()
		}
	}
}

func (m *Model) discoverChecks(s agent.Snapshot) []checks.CheckItem {
	cwd := strings.TrimSpace(s.Cwd)
	if cwd == "" {
		return nil
	}
	var envScripts []config.ProjectScript
	if env, ok := m.environmentFor(projectOf(s)); ok {
		envScripts = env.Scripts
	}
	sig := envScriptsSignature(envScripts)
	if m.checks.discovered == nil {
		m.checks.discovered = map[string]checksCacheEntry{}
	}
	now := m.checksNow()
	if entry, ok := m.checks.discovered[cwd]; ok && entry.envSig == sig && now.Sub(entry.at) < checksCacheTTL {
		return entry.items
	}
	items := checks.Discover(cwd, envScripts)
	if _, exists := m.checks.discovered[cwd]; !exists {
		for len(m.checks.discovered) >= maxChecksDiscoveredCwds {
			var oldestKey string
			var oldestAt time.Time
			first := true
			for k, ent := range m.checks.discovered {
				if first || ent.at.Before(oldestAt) {
					oldestKey = k
					oldestAt = ent.at
					first = false
				}
			}
			if first {
				break
			}
			delete(m.checks.discovered, oldestKey)
		}
	}
	m.checks.discovered[cwd] = checksCacheEntry{
		at:     now,
		envSig: sig,
		items:  items,
	}
	return items
}

func (m *Model) checkExtraEnv(s agent.Snapshot) []string {
	if env, ok := m.environmentFor(projectOf(s)); ok {
		return env.EnvList()
	}
	return nil
}

func (m *Model) runSingleCheck(s agent.Snapshot, item checks.CheckItem) {
	st := m.checksStateFor(s.ID, s.Cwd)
	if cancel, ok := st.cancels[item.ID]; ok && cancel != nil {
		cancel()
	}
	st.seq[item.ID]++
	gen := st.seq[item.ID]
	st.results[item.ID] = checks.CheckResult{
		Item:   item,
		Status: checks.StatusRunning,
	}

	ctx, cancel := context.WithCancel(context.Background())
	st.cancels[item.ID] = cancel

	extraEnv := m.checkExtraEnv(s)
	runner := m.runShell
	cwd := s.Cwd
	sessionID := s.ID
	post := m.post

	apply := func(res checks.CheckResult) {
		cur := m.checks.sessions[sessionID]
		if cur == nil || cur.cwd != cwd || cur.seq[item.ID] != gen {
			return
		}
		if cfn, ok := cur.cancels[item.ID]; ok && cfn != nil {
			cfn()
		}
		delete(cur.cancels, item.ID)
		cur.results[item.ID] = res
	}

	if post == nil && !m.relay.isFollowed() {
		res := checks.Run(ctx, cwd, item, extraEnv, runner)
		apply(res)
		return
	}

	m.background(func() {
		res := checks.Run(ctx, cwd, item, extraEnv, runner)
		m.toMain(post, func() { apply(res) })
	})
}

func (m *Model) stopSingleCheck(sessionID, cwd, itemID string) {
	st := m.checksStateFor(sessionID, cwd)
	st.seq[itemID]++
	if cancel, ok := st.cancels[itemID]; ok && cancel != nil {
		cancel()
		delete(st.cancels, itemID)
	}
	if res, ok := st.results[itemID]; ok && res.Status == checks.StatusRunning {
		res.Status = checks.StatusIdle
		st.results[itemID] = res
	}
}

func (m *Model) runAllChecks(s agent.Snapshot, items []checks.CheckItem) {
	if len(items) == 0 {
		return
	}
	st := m.checksStateFor(s.ID, s.Cwd)
	st.cancelAll()

	st.batchSeq++
	batch := st.batchSeq
	st.runningAll = true
	ctx, cancel := context.WithCancel(context.Background())
	st.runAllCancel = cancel

	batchItems := append([]checks.CheckItem(nil), items...)
	for _, it := range batchItems {
		st.seq[it.ID]++
		st.results[it.ID] = checks.CheckResult{
			Item:   it,
			Status: checks.StatusIdle,
		}
	}

	extraEnv := m.checkExtraEnv(s)
	runner := m.runShell
	cwd := s.Cwd
	sessionID := s.ID
	post := m.post

	if post == nil && !m.relay.isFollowed() {
		for _, it := range batchItems {
			if ctx.Err() != nil {
				break
			}
			st.results[it.ID] = checks.CheckResult{Item: it, Status: checks.StatusRunning}
			res := checks.Run(ctx, cwd, it, extraEnv, runner)
			st.results[it.ID] = res
		}
		st.runningAll = false
		if st.runAllCancel != nil {
			st.runAllCancel()
			st.runAllCancel = nil
		}
		return
	}

	m.background(func() {
		for _, it := range batchItems {
			if ctx.Err() != nil {
				break
			}
			item := it
			m.toMain(post, func() {
				cur := m.checks.sessions[sessionID]
				if cur == nil || cur.cwd != cwd || cur.batchSeq != batch {
					return
				}
				cur.results[item.ID] = checks.CheckResult{Item: item, Status: checks.StatusRunning}
			})
			res := checks.Run(ctx, cwd, item, extraEnv, runner)
			m.toMain(post, func() {
				cur := m.checks.sessions[sessionID]
				if cur == nil || cur.cwd != cwd || cur.batchSeq != batch {
					return
				}
				cur.results[item.ID] = res
			})
		}
		m.toMain(post, func() {
			cur := m.checks.sessions[sessionID]
			if cur == nil || cur.cwd != cwd || cur.batchSeq != batch {
				return
			}
			cur.runningAll = false
			if cur.runAllCancel != nil {
				cur.runAllCancel()
				cur.runAllCancel = nil
			}
		})
	})
}

func (m *Model) stopAllChecks(sessionID, cwd string) {
	st := m.checksStateFor(sessionID, cwd)
	st.cancelAll()
}

func (m *Model) fixFailedChecksWithAgent(s agent.Snapshot, failed []checks.CheckResult) {
	prompt := checks.FormatFixPrompt(s.Cwd, failed)
	if prompt == "" {
		return
	}
	if err := m.core.Send(s.ID, prompt); err != nil {
		slog.Warn("sending failed checks to agent failed; inserting into draft", "session", s.ID, "error", err)
		m.queueDraftReplace(s.ID, prompt)
		m.focusComposer = true
		m.toast(feedback.ToastProps{
			Title:       locales.ChecksDraftAdded(),
			Description: locales.ChecksDraftAddedDesc(),
			Type:        feedback.ToastInfo,
		})
		return
	}
	m.toast(feedback.ToastProps{
		Title: locales.ChecksSentToAgent(),
		Type:  feedback.ToastSuccess,
	})
	m.Refresh()
}

// projectChecksSection renders the Project Checks Gate card inside the right
// Changes panel when the selected session has a working directory with
// configured or auto-detected verification checks.
func (m *Model) projectChecksSection(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if strings.TrimSpace(s.Cwd) == "" {
		return
	}
	items := m.discoverChecks(s)
	if len(items) == 0 {
		return
	}

	st := m.checksStateFor(s.ID, s.Cwd)
	anyRunning := st.anyRunning(items)
	passedCount := 0
	var failedResults []checks.CheckResult
	for _, it := range items {
		res, ok := st.results[it.ID]
		if !ok {
			continue
		}
		switch res.Status {
		case checks.StatusPassed:
			passedCount++
		case checks.StatusFailed:
			failedResults = append(failedResults, res)
		}
	}

	ui.Column(c.Key(checksCardKey(s.ID))).Padding(8, 10).Gap(6).
		Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.BgContainerSecondary).Children(func() {
		// Header row: collapsible toggle + Shield icon + title + summary badge + Run All/Stop button.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			toggle := ui.ButtonBase(c.Key(checksToggleKey(s.ID))).Label(locales.ChecksToggle()).
				Row().Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			toggle.Children(func() {
				chev := lucide.ChevronDown()
				if st.collapsed {
					chev = lucide.ChevronRight()
				}
				ui.Icon(c, chev).FontSize(12).TextColor(tk.TextDescription).Shrink(0)

				shieldColor := tk.TextSecondary
				switch {
				case anyRunning:
					shieldColor = tk.Primary
				case len(failedResults) > 0:
					shieldColor = tk.ErrorText
				case passedCount == len(items):
					shieldColor = tk.SuccessText
				}
				ui.Icon(c, lucide.ShieldCheck()).FontSize(13).TextColor(shieldColor).Shrink(0)
				ui.Text(c, locales.ChecksTitle()).FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine().Shrink(0)

				// Summary badge.
				switch {
				case anyRunning:
					checkBadge(c, tk, locales.ChecksRunning(), tk.InfoBg, tk.InfoText)
				case len(failedResults) > 0:
					checkBadge(c, tk, locales.ChecksFailedCount(strconv.Itoa(len(failedResults))), tk.ErrorBg, tk.ErrorText)
				case passedCount > 0:
					checkBadge(c, tk, locales.ChecksPassedCount(strconv.Itoa(passedCount), strconv.Itoa(len(items))), tk.SuccessBg, tk.SuccessText)
				}
			})
			if toggle.Clicked() {
				st.collapsed = !st.collapsed
			}

			if anyRunning {
				if action.Button(c.Key(checksStopAllKey(s.ID)), locales.ChecksStop(), action.ButtonProps{
					Size: theme.Small, Variant: action.Default,
				}).Shrink(0).Clicked() {
					m.stopAllChecks(s.ID, s.Cwd)
				}
			} else {
				if action.Button(c.Key(checksRunAllKey(s.ID)), locales.ChecksRunAll(), action.ButtonProps{
					Size: theme.Small, Variant: action.Default,
				}).Shrink(0).Clicked() {
					m.runAllChecks(s, items)
				}
			}
		})

		if st.collapsed {
			return
		}

		// Per-check rows.
		for _, it := range items {
			item := it
			res := st.results[item.ID]
			hasOutput := strings.TrimSpace(res.Output) != ""
			expanded := st.expanded[item.ID]

			ui.Column(c.Key(checksRowKey{sessionID: s.ID, checkID: item.ID})).Gap(4).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(2, 0).Children(func() {
					switch res.Status {
					case checks.StatusRunning:
						spinningStepIcon(c, lucide.LoaderCircle(), 13, tk.Primary)
					case checks.StatusPassed:
						ui.Icon(c, lucide.CircleCheck()).FontSize(13).TextColor(tk.SuccessText).Shrink(0)
					case checks.StatusFailed:
						ui.Icon(c, lucide.CircleX()).FontSize(13).TextColor(tk.ErrorText).Shrink(0)
					default:
						ui.Icon(c, lucide.Circle()).FontSize(13).TextColor(tk.TextDescription).Shrink(0)
					}

					nameColor := tk.Text
					if res.Status == checks.StatusFailed {
						nameColor = tk.ErrorText
					}
					ui.Text(c, item.Name).Grow(1).MinWidth(0).FontSize(12).TextColor(nameColor).SingleLine()

					if res.Status == checks.StatusPassed || res.Status == checks.StatusFailed {
						ui.Text(c, formatCheckDuration(res.Duration)).
							Font("monospace").FontSize(10).TextColor(tk.TextDescription).
							Padding(1, 5).Radius(tk.BorderRadiusXS).Background(tk.FillQuaternary).Shrink(0)
					}

					if hasOutput {
						logIcon := lucide.ChevronRight()
						tip := locales.ChecksShowLog(item.Name)
						if expanded {
							logIcon = lucide.ChevronDown()
							tip = locales.ChecksHideLog(item.Name)
						}
						if action.ActionIcon(c.Key(checksLogToggleKey(item.ID)), logIcon, small(tip)).
							Label(tip).Clicked() {
							st.expanded[item.ID] = !expanded
						}
					}

					if res.Status == checks.StatusRunning {
						stopTip := locales.ChecksStopOne(item.Name)
						if action.ActionIcon(c.Key(checksItemStopKey(item.ID)), lucide.Square(), small(stopTip)).
							Label(stopTip).Clicked() {
							m.stopSingleCheck(s.ID, s.Cwd, item.ID)
						}
					} else {
						runTip := locales.ChecksRunOne(item.Name)
						if action.ActionIcon(c.Key(checksItemRunKey(item.ID)), lucide.Play(), small(runTip)).
							Label(runTip).Clicked() {
							m.runSingleCheck(s, item)
						}
					}
				})

				if expanded && hasOutput {
					checkLogBox(c, tk, item.ID, res.Output)
				}
			})
		}

		// 1-click Fix with Agent button when one or more checks failed.
		if len(failedResults) > 0 {
			ui.Row(c.Key(checksFixBarKey(s.ID))).Padding(2, 0, 0, 0).Gap(6).AlignItems(ui.Center).Children(func() {
				if action.Button(c.Key(checksFixBtnKey(s.ID)), locales.ChecksFixWithAgent(), action.ButtonProps{
					Size: theme.Small, Variant: action.Primary,
				}).Grow(1).Clicked() {
					m.fixFailedChecksWithAgent(s, failedResults)
				}
			})
		}
	})
}

func checkBadge(c *ui.Context, tk *theme.Tokens, label string, bg, fg ui.Color) {
	ui.Text(c, label).FontSize(10).FontWeight(500).TextColor(fg).
		Padding(1, 6).Radius(tk.BorderRadiusSM).Background(bg).SingleLine().Shrink(0)
}

func checkLogBox(c *ui.Context, tk *theme.Tokens, checkID, output string) {
	lines := checkLogTailLines(output, maxCheckLogLines)
	ui.Scroll(c.Key(checksLogKey(checkID))).MaxHeight(150).Padding(6, 8).Gap(1).
		Radius(tk.BorderRadiusSM).Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
		for _, line := range lines {
			ui.Text(c, line).Font("monospace").FontSize(11).TextColor(tk.TextSecondary).Selectable()
		}
	})
}

func checkLogTailLines(output string, maxLines int) []string {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	if maxLines > 0 && len(lines) > maxLines {
		lines = append([]string{"..."}, lines[len(lines)-maxLines:]...)
	}
	return lines
}

func formatCheckDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		if d > 0 && d < time.Millisecond {
			return "<1ms"
		}
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	secs := int(d.Seconds())
	return fmt.Sprintf("%dm%02ds", secs/60, secs%60)
}

package view

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

const (
	maxCodeSearchMatches = 300
	maxSearchFileBytes   = 512 * 1024
)

type codeSearchKey string

type codeSearchHit struct {
	RelPath string
	Line    int
	Text    string
}

type codeSearchGroup struct {
	RelPath string
	Hits    []codeSearchHit
}

type codeSearchState struct {
	open       bool
	sessionID  string
	cwd        string
	query      string
	glob       string
	useRegex   bool
	matchCase  bool
	running    bool
	lastQuery  string
	lastGlob   string
	lastRegex  bool
	lastCase   bool
	groups     []codeSearchGroup
	totalHits  int
	problem    string
	focusInput bool
	input      ui.Handle
	cancel     context.CancelFunc
	// seq numbers the searches; only the latest one's results are shown,
	// as a cancelled search still comes back, with fewer hits or none.
	seq uint64
	box modalBoxSize
}

// OpenCodeSearch opens the global project full-text / regex code search modal
// (⇧⌘F) scoped to the active session's workspace.
func (m *Model) OpenCodeSearch() {
	s, ok := m.Selected()
	if !ok || s.Cwd == "" {
		return
	}
	cwd := filepath.Clean(s.Cwd)
	if m.codeSearch.cwd != cwd {
		m.stopCodeSearch()
		m.codeSearch.running = false
		m.codeSearch.groups = nil
		m.codeSearch.totalHits = 0
		m.codeSearch.lastQuery = ""
	}
	m.codeSearch.open = true
	m.codeSearch.sessionID = s.ID
	m.codeSearch.cwd = cwd
	m.codeSearch.focusInput = true
}

func (m *Model) codeSearchModal(c *ui.Context, tk *theme.Tokens) {
	if !m.codeSearch.open {
		if m.codeSearch.cancel != nil || m.codeSearch.running {
			m.stopCodeSearch()
		}
		closedDialog(c, &m.codeSearch.open)
		return
	}
	width, height := m.codeSearch.box.resolve(c, 920, 600)
	feedback.Modal(c, &m.codeSearch.open, feedback.ModalProps{
		Title:    locales.CodeSearchTitle(),
		Width:    width,
		NoFooter: true,
	}, func() {
		m.codeSearch.box.resizeChrome(c, tk, width, height, func() {
			ui.Column(c).Fill().Gap(10).Children(func() {
				// Search input + glob + Regex / Case toggles + Search button.
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					inp := field.Input(c, &m.codeSearch.query, field.InputProps{
						Placeholder: locales.CodeSearchPlaceholder(),
					}).Bind(&m.codeSearch.input).Grow(1).Label(locales.CodeSearchPlaceholder()).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Mods == 0 && k.Key == ui.KeyEnter {
								m.codeSearch.query = k.Text()
								m.runCodeSearch()
								return true
							}
							return false
						})
					if m.codeSearch.focusInput {
						m.codeSearch.focusInput = false
						m.codeSearch.input.Focus(c)
						_ = inp
					}
					field.Input(c, &m.codeSearch.glob, field.InputProps{
						Placeholder: locales.CodeSearchGlob(),
					}).Width(140).Label(locales.CodeSearchGlob())

					reVar := action.ButtonVariant(0)
					if m.codeSearch.useRegex {
						reVar = action.Primary
					}
					if action.Button(c, locales.CodeSearchRegex(), action.ButtonProps{Size: theme.Small, Variant: reVar}).Shrink(0).Clicked() {
						m.codeSearch.useRegex = !m.codeSearch.useRegex
						if strings.TrimSpace(m.codeSearch.query) != "" {
							m.runCodeSearch()
						}
					}

					caseVar := action.ButtonVariant(0)
					if m.codeSearch.matchCase {
						caseVar = action.Primary
					}
					if action.Button(c, locales.CodeSearchCase(), action.ButtonProps{Size: theme.Small, Variant: caseVar}).Shrink(0).Clicked() {
						m.codeSearch.matchCase = !m.codeSearch.matchCase
						if strings.TrimSpace(m.codeSearch.query) != "" {
							m.runCodeSearch()
						}
					}

					if action.Button(c, locales.CodeSearchOpen(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Shrink(0).Clicked() {
						m.runCodeSearch()
					}
				})

				// Trigger search automatically if query changed.
				q := strings.TrimSpace(m.codeSearch.query)
				if q != "" && (q != m.codeSearch.lastQuery || m.codeSearch.glob != m.codeSearch.lastGlob ||
					m.codeSearch.useRegex != m.codeSearch.lastRegex || m.codeSearch.matchCase != m.codeSearch.lastCase) {
					m.runCodeSearch()
				}

				// Status strip.
				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, m.codeSearch.cwd).Grow(1).MinWidth(0).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
					if m.codeSearch.running {
						display.Tag(c, locales.CodeSearchRunning(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
					} else if m.codeSearch.totalHits > 0 {
						display.Tag(c, locales.CodeSearchCount(strconv.Itoa(m.codeSearch.totalHits), strconv.Itoa(len(m.codeSearch.groups))), display.TagProps{Size: theme.Small}).Shrink(0)
					}
				})

				if m.codeSearch.problem != "" {
					ui.Text(c, m.codeSearch.problem).FontSize(12).TextColor(tk.ErrorText)
				}

				// Grouped match list.
				if q == "" {
					ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
						ui.Text(c, locales.CodeSearchEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
					})
					return
				}
				if !m.codeSearch.running && len(m.codeSearch.groups) == 0 {
					ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
						ui.Text(c, locales.CodeSearchNoMatch()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
					})
					return
				}

				ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Gap(8).Children(func() {
					for _, g := range m.codeSearch.groups {
						ui.Column(c.Key(codeSearchKey("f:"+g.RelPath))).Padding(8, 10).Gap(4).Radius(tk.BorderRadius).
							Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Icon(c, lucide.FileCode()).FontSize(12).TextColor(tk.Primary).Shrink(0)
								ui.Text(c, g.RelPath).Grow(1).MinWidth(0).Font("monospace").FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
								display.Tag(c, strconv.Itoa(len(g.Hits)), display.TagProps{Size: theme.Small}).Shrink(0)
							})
							for _, h := range g.Hits {
								row := ui.ButtonBase(c.Key(codeSearchKey("h:"+g.RelPath+":"+strconv.Itoa(h.Line)))).
									Label(g.RelPath+":"+strconv.Itoa(h.Line)).
									Row().Gap(8).Padding(3, 6).Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Cursor(ui.CursorPointer)
								if row.Hovered() {
									row.Background(tk.BgElevated)
								}
								row.Children(func() {
									ui.Text(c, strconv.Itoa(h.Line)).Width(40).Font("monospace").FontSize(11).TextColor(tk.TextDescription).Shrink(0)
									ui.Text(c, h.Text).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.TextSecondary).SingleLine()
								})
								if row.Clicked() {
									m.codeSearch.open = false
									m.stopCodeSearch()
									m.OpenCodePreviewAtLine(m.codeSearch.sessionID, m.codeSearch.cwd, h.RelPath, h.Line)
								}
							}
						})
					}
				})
			})
		})
	})
	if !m.codeSearch.open && (m.codeSearch.cancel != nil || m.codeSearch.running) {
		m.stopCodeSearch()
	}
}

func (m *Model) runCodeSearch() {
	m.stopCodeSearch()
	q := strings.TrimSpace(m.codeSearch.query)
	m.codeSearch.lastQuery = q
	m.codeSearch.lastGlob = m.codeSearch.glob
	m.codeSearch.lastRegex = m.codeSearch.useRegex
	m.codeSearch.lastCase = m.codeSearch.matchCase
	m.codeSearch.problem = ""
	if q == "" || m.codeSearch.cwd == "" {
		m.codeSearch.groups = nil
		m.codeSearch.totalHits = 0
		m.codeSearch.running = false
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.codeSearch.cancel = cancel
	m.codeSearch.running = true

	seq := m.codeSearch.seq
	cwd := m.codeSearch.cwd
	glob := strings.TrimSpace(m.codeSearch.glob)
	useRegex := m.codeSearch.useRegex
	matchCase := m.codeSearch.matchCase
	if m.post == nil {
		groups, total, err := searchProjectCode(ctx, cwd, q, glob, useRegex, matchCase)
		m.finishCodeSearch(seq, groups, total, err)
		return
	}
	post := m.post
	m.background(func() {
		groups, total, err := searchProjectCode(ctx, cwd, q, glob, useRegex, matchCase)
		m.toMain(post, func() { m.finishCodeSearch(seq, groups, total, err) })
	})
}

// stopCodeSearch cancels the running search and retires its number, so
// whatever it brings back is dropped.
func (m *Model) stopCodeSearch() {
	if m.codeSearch.cancel != nil {
		m.codeSearch.cancel()
		m.codeSearch.cancel = nil
	}
	m.codeSearch.running = false
	m.codeSearch.seq++
}

// finishCodeSearch shows the results of search seq, unless a newer search,
// or one in another folder, has replaced it since.
func (m *Model) finishCodeSearch(seq uint64, groups []codeSearchGroup, total int, err error) {
	if seq != m.codeSearch.seq {
		return
	}
	m.codeSearch.running = false
	m.codeSearch.cancel = nil
	if err != nil {
		m.codeSearch.problem = err.Error()
		m.codeSearch.groups = nil
		m.codeSearch.totalHits = 0
		return
	}
	m.codeSearch.groups = groups
	m.codeSearch.totalHits = total
}

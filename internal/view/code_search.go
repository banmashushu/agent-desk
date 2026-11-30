package view

import (
	"bufio"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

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
	box        modalBoxSize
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
									Label(g.RelPath + ":" + strconv.Itoa(h.Line)).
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
									m.OpenCodePreviewAtLine(m.codeSearch.sessionID, m.codeSearch.cwd, h.RelPath, h.Line)
								}
							}
						})
					}
				})
			})
		})
	})
}

func (m *Model) runCodeSearch() {
	if m.codeSearch.cancel != nil {
		m.codeSearch.cancel()
		m.codeSearch.cancel = nil
	}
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

	cwd := m.codeSearch.cwd
	glob := strings.TrimSpace(m.codeSearch.glob)
	useRegex := m.codeSearch.useRegex
	matchCase := m.codeSearch.matchCase

	finish := func(groups []codeSearchGroup, total int, err error) {
		if m.codeSearch.lastQuery != q {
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

	if m.post == nil {
		groups, total, err := searchProjectCode(ctx, cwd, q, glob, useRegex, matchCase)
		finish(groups, total, err)
		return
	}
	post := m.post
	m.background(func() {
		groups, total, err := searchProjectCode(ctx, cwd, q, glob, useRegex, matchCase)
		post(func() { finish(groups, total, err) })
	})
}

func searchProjectCode(ctx context.Context, cwd, query, glob string, useRegex, matchCase bool) ([]codeSearchGroup, int, error) {
	if useRegex {
		pat := query
		if !matchCase {
			pat = "(?i)" + pat
		}
		if _, err := regexp.Compile(pat); err != nil {
			return nil, 0, err
		}
	}
	if rgPath, err := exec.LookPath("rg"); err == nil && rgPath != "" {
		if groups, total, ok := searchWithRipgrep(ctx, rgPath, cwd, query, glob, useRegex, matchCase); ok {
			return groups, total, nil
		}
	}
	return searchWithGoWalk(ctx, cwd, query, glob, useRegex, matchCase)
}

func searchWithRipgrep(ctx context.Context, rgPath, cwd, query, glob string, useRegex, matchCase bool) ([]codeSearchGroup, int, bool) {
	args := []string{
		"--line-number",
		"--no-heading",
		"--color", "never",
		"--max-count", "20",
	}
	if !useRegex {
		args = append(args, "--fixed-strings")
	}
	if matchCase {
		args = append(args, "--case-sensitive")
	} else {
		args = append(args, "--ignore-case")
	}
	if glob != "" {
		args = append(args, "--glob", glob)
	}
	args = append(args, "--", query, ".")
	cmd := exec.CommandContext(ctx, rgPath, args...)
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		// Exit code 1 means zero matches, which is valid.
		var ee *exec.ExitError
		if !(err != nil && errorsAsExit1(err, &ee)) {
			return nil, 0, false
		}
	}
	var hits []codeSearchHit
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for sc.Scan() {
		line := sc.Text()
		p, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		lnStr, text, ok := strings.Cut(rest, ":")
		if !ok {
			continue
		}
		ln, err := strconv.Atoi(lnStr)
		if err != nil || ln <= 0 {
			continue
		}
		rel := strings.TrimPrefix(filepath.ToSlash(p), "./")
		hits = append(hits, codeSearchHit{
			RelPath: rel,
			Line:    ln,
			Text:    strings.TrimSpace(truncateRunes(text, 160)),
		})
		if len(hits) >= maxCodeSearchMatches {
			break
		}
	}
	groups := groupSearchHits(hits)
	return groups, len(hits), true
}

func errorsAsExit1(err error, target **exec.ExitError) bool {
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		*target = ee
		return true
	}
	return false
}

func searchWithGoWalk(ctx context.Context, cwd, query, glob string, useRegex, matchCase bool) ([]codeSearchGroup, int, error) {
	var re *regexp.Regexp
	needle := query
	if useRegex {
		pat := query
		if !matchCase {
			pat = "(?i)" + pat
		}
		var err error
		re, err = regexp.Compile(pat)
		if err != nil {
			return nil, 0, err
		}
	} else if !matchCase {
		needle = strings.ToLower(query)
	}

	var hits []codeSearchHit
	_ = filepath.WalkDir(cwd, func(p string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != cwd && (strings.HasPrefix(name, ".") || skipWorkspaceDirs[name]) {
				return filepath.SkipDir
			}
			return nil
		}
		if glob != "" {
			if ok, _ := filepath.Match(glob, name); !ok {
				return nil
			}
		}
		info, err := d.Info()
		if err != nil || info.Size() == 0 || info.Size() > maxSearchFileBytes {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || looksBinary(data) || !utf8.Valid(data) {
			return nil
		}
		rel, err := filepath.Rel(cwd, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		lines := strings.Split(string(data), "\n")
		fileHits := 0
		for i, line := range lines {
			matched := false
			if re != nil {
				matched = re.MatchString(line)
			} else if matchCase {
				matched = strings.Contains(line, needle)
			} else {
				matched = strings.Contains(strings.ToLower(line), needle)
			}
			if matched {
				hits = append(hits, codeSearchHit{
					RelPath: rel,
					Line:    i + 1,
					Text:    strings.TrimSpace(truncateRunes(line, 160)),
				})
				fileHits++
				if len(hits) >= maxCodeSearchMatches {
					return fs.SkipAll
				}
				if fileHits >= 20 {
					break
				}
			}
		}
		return nil
	})
	return groupSearchHits(hits), len(hits), nil
}

func groupSearchHits(hits []codeSearchHit) []codeSearchGroup {
	var groups []codeSearchGroup
	idx := map[string]int{}
	for _, h := range hits {
		gi, ok := idx[h.RelPath]
		if !ok {
			gi = len(groups)
			idx[h.RelPath] = gi
			groups = append(groups, codeSearchGroup{RelPath: h.RelPath})
		}
		groups[gi].Hits = append(groups[gi].Hits, h)
	}
	return groups
}

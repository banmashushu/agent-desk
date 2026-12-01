package view

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

type managedSkill struct {
	Name        string
	Description string
	Path        string
	Scope       string   // "project" or "user"
	DirLabel    string   // e.g. ".agents/skills", "~/.claude/skills"
	Engines     []string // e.g. ["Claude", "Codex", "Antigravity"]
}

type skillsModalState struct {
	open         bool
	box          modalBoxSize
	query        string
	cwd          string
	items        []managedSkill
	selectedPath string
	content      string
	origContent  string
	creating     bool
	newName      string
	newDesc      string
	newUserScope bool
}

// OpenSkillsHub opens the unified Skills Hub modal for the active session's workspace.
func (m *Model) OpenSkillsHub() {
	cwd := ""
	if s, ok := m.Selected(); ok {
		cwd = s.Cwd
	}
	m.skillsDlg.open = true
	m.skillsDlg.cwd = cwd
	m.skillsDlg.creating = false
	m.reloadSkillsHub()
}

func (m *Model) reloadSkillsHub() {
	m.skillsDlg.items = discoverManagedSkills(m.skillsDlg.cwd, m.home)
	if m.skillsDlg.selectedPath != "" {
		found := false
		for _, it := range m.skillsDlg.items {
			if it.Path == m.skillsDlg.selectedPath {
				found = true
				break
			}
		}
		if !found {
			m.skillsDlg.selectedPath = ""
			m.skillsDlg.content = ""
			m.skillsDlg.origContent = ""
		}
	}
	if m.skillsDlg.selectedPath == "" && len(m.skillsDlg.items) > 0 {
		m.selectManagedSkill(m.skillsDlg.items[0].Path)
	}
}

func (m *Model) selectManagedSkill(path string) {
	m.skillsDlg.creating = false
	m.skillsDlg.selectedPath = path
	raw, err := os.ReadFile(path)
	if err != nil {
		m.skillsDlg.content = ""
		m.skillsDlg.origContent = ""
		return
	}
	m.skillsDlg.content = string(raw)
	m.skillsDlg.origContent = string(raw)
}

func discoverManagedSkills(cwd, home string) []managedSkill {
	type dirSpec struct {
		path    string
		scope   string
		label   string
		flat    bool
		engines []string
	}
	allEngines := []string{"Claude", "Codex", "Antigravity"}
	var specs []dirSpec
	if cwd != "" {
		specs = append(specs,
			dirSpec{filepath.Join(cwd, ".agents", "skills"), "project", ".agents/skills", false, allEngines},
			dirSpec{filepath.Join(cwd, ".agent", "skills"), "project", ".agent/skills", false, allEngines},
			dirSpec{filepath.Join(cwd, ".claude", "skills"), "project", ".claude/skills", false, []string{"Claude"}},
			dirSpec{filepath.Join(cwd, ".codex", "skills"), "project", ".codex/skills", false, []string{"Codex"}},
			dirSpec{filepath.Join(cwd, ".gemini", "skills"), "project", ".gemini/skills", false, []string{"Antigravity"}},
			dirSpec{filepath.Join(cwd, ".claude", "commands"), "project", ".claude/commands", true, []string{"Claude"}},
		)
	}
	if home != "" {
		specs = append(specs,
			dirSpec{filepath.Join(home, ".agents", "skills"), "user", "~/.agents/skills", false, allEngines},
			dirSpec{filepath.Join(home, ".agent", "skills"), "user", "~/.agent/skills", false, allEngines},
			dirSpec{filepath.Join(home, ".claude", "skills"), "user", "~/.claude/skills", false, []string{"Claude"}},
			dirSpec{filepath.Join(home, ".codex", "skills"), "user", "~/.codex/skills", false, []string{"Codex"}},
			dirSpec{filepath.Join(home, ".gemini", "antigravity-cli", "skills"), "user", "~/.gemini/antigravity-cli/skills", false, []string{"Antigravity"}},
			dirSpec{filepath.Join(home, ".claude", "commands"), "user", "~/.claude/commands", true, []string{"Claude"}},
		)
	}
	seenPath := map[string]bool{}
	var out []managedSkill
	for _, sp := range specs {
		found := agent.ScanSkillDirs(agent.SkillDir{Path: sp.path, Source: sp.scope, Flat: sp.flat})
		for _, sk := range found {
			real := sk.Path
			if r, err := filepath.EvalSymlinks(sk.Path); err == nil {
				real = r
			}
			if seenPath[real] {
				continue
			}
			seenPath[real] = true
			out = append(out, managedSkill{
				Name:        sk.Name,
				Description: sk.Description,
				Path:        sk.Path,
				Scope:       sp.scope,
				DirLabel:    sp.label,
				Engines:     sp.engines,
			})
		}
	}
	slices.SortFunc(out, func(a, b managedSkill) int {
		if a.Scope != b.Scope {
			if a.Scope == "project" {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

// syncUserAgentSkillsToClaude creates symlinks in ~/.claude/skills for any
// user-level skill living in ~/.agents/skills or ~/.agent/skills so standalone
// terminal claude sessions can also load them natively.
func syncUserAgentSkillsToClaude(home string) (int, error) {
	if home == "" {
		return 0, nil
	}
	dstRoot := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return 0, err
	}
	sources := []string{
		filepath.Join(home, ".agents", "skills"),
		filepath.Join(home, ".agent", "skills"),
	}
	synced := 0
	for _, srcRoot := range sources {
		entries, err := os.ReadDir(srcRoot)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			srcSkillDir := filepath.Join(srcRoot, e.Name())
			if info, err := os.Stat(filepath.Join(srcSkillDir, "SKILL.md")); err != nil || !info.Mode().IsRegular() {
				continue
			}
			dst := filepath.Join(dstRoot, e.Name())
			if _, err := os.Lstat(dst); err == nil {
				continue // already exists (file, dir, or symlink)
			}
			target := srcSkillDir
			if rel, err := filepath.Rel(dstRoot, srcSkillDir); err == nil {
				target = rel
			}
			if err := os.Symlink(target, dst); err != nil {
				return synced, err
			}
			synced++
		}
	}
	return synced, nil
}

func (m *Model) skillsModal(c *ui.Context, tk *theme.Tokens) {
	if !m.skillsDlg.open {
		return
	}
	w, h := m.skillsDlg.box.resolve(c, 920, 620)
	open := m.skillsDlg.open
	feedback.Modal(c, &open, feedback.ModalProps{
		Title:    locales.SkillsModalTitle(),
		Width:    w,
		NoFooter: true,
	}, func() {
		m.skillsDlg.box.resizeChrome(c, tk, w, h, func() {
			m.skillsModalBody(c, tk)
		})
	})
	if !open {
		m.skillsDlg.open = false
	}
}

func (m *Model) skillsModalBody(c *ui.Context, tk *theme.Tokens) {
	// Top toolbar
	ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(0, 0, 8, 0).Shrink(0).Children(func() {
		ui.Box(c).Grow(1).MinWidth(180).Children(func() {
			field.Input(c, &m.skillsDlg.query, field.InputProps{Placeholder: locales.SkillsSearchPlaceholder()})
		})
		if action.Button(c, locales.SkillsNewButton(), action.ButtonProps{
			Variant: action.Primary, Size: theme.Small,
		}).Shrink(0).Clicked() {
			m.skillsDlg.creating = true
			m.skillsDlg.newName = ""
			m.skillsDlg.newDesc = ""
			m.skillsDlg.newUserScope = m.skillsDlg.cwd == ""
		}
		if action.Button(c, locales.SkillsSyncClaude(), action.ButtonProps{
			Size: theme.Small,
		}).Shrink(0).Clicked() {
			n, err := syncUserAgentSkillsToClaude(m.home)
			if err != nil {
				slog.Warn("syncing skills to ~/.claude/skills failed", "error", err)
				m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
			} else if n == 0 {
				m.toast(feedback.ToastProps{Title: locales.SkillsSyncUpToDate(), Type: feedback.ToastInfo})
			} else {
				m.toast(feedback.ToastProps{Title: locales.SkillsSyncedToast(strconv.Itoa(n)), Type: feedback.ToastSuccess})
				m.reloadSkillsHub()
			}
		}
		if action.ActionIcon(c, lucide.RefreshCw(), small(locales.FileTreeRefresh())).Label(locales.FileTreeRefresh()).Clicked() {
			m.reloadSkillsHub()
		}
	})

	ui.Box(c).Height(1).FillWidth().Background(tk.BorderSecondary).Shrink(0)

	// 2-column body: left list (280px), right viewer/editor.
	ui.Row(c).Grow(1).Basis(0).MinHeight(0).Gap(12).Padding(10, 0, 0, 0).AlignItems(ui.Stretch).Children(func() {
		m.skillsListColumn(c, tk)
		ui.Box(c).Width(1).FillHeight().Background(tk.BorderSecondary).Shrink(0)
		m.skillsDetailColumn(c, tk)
	})
}

func (m *Model) skillsListColumn(c *ui.Context, tk *theme.Tokens) {
	q := strings.ToLower(strings.TrimSpace(m.skillsDlg.query))
	var shown []managedSkill
	for _, it := range m.skillsDlg.items {
		if q == "" || strings.Contains(strings.ToLower(it.Name), q) || strings.Contains(strings.ToLower(it.Description), q) || strings.Contains(strings.ToLower(it.DirLabel), q) {
			shown = append(shown, it)
		}
	}
	ui.Scroll(c).Width(280).Shrink(0).FillHeight().Gap(3).Children(func() {
		if len(shown) == 0 {
			ui.Text(c, locales.SkillsEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).Padding(8, 4)
			return
		}
		for _, sk := range shown {
			active := !m.skillsDlg.creating && sk.Path == m.skillsDlg.selectedPath
			row := ui.ButtonBase(c.Key(itemKey("skill:"+sk.Path))).Label(sk.Name).
				Column().FillWidth().Padding(6, 8).Gap(2).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
			if active {
				row.Background(tk.FillSecondary)
			} else if row.Hovered() {
				row.Background(tk.FillQuaternary)
			}
			row.Children(func() {
				ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Text(c, sk.Name).FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.Text).SingleLine().Grow(1).MinWidth(0)
					color := display.TagColor("")
					if sk.Scope == "project" {
						color = display.TagProcessing
					}
					display.Tag(c, sk.Scope, display.TagProps{Size: theme.Small, Color: color}).Shrink(0)
				})
				ui.Text(c, sk.DirLabel).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
				if sk.Description != "" {
					ui.Text(c, firstLine(sk.Description)).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
				}
			})
			if row.Clicked() {
				m.selectManagedSkill(sk.Path)
			}
		}
	})
}

func (m *Model) skillsDetailColumn(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).FillHeight().Gap(8).Children(func() {
		if m.skillsDlg.creating {
			m.skillsCreateForm(c, tk)
			return
		}
		var sel managedSkill
		for _, it := range m.skillsDlg.items {
			if it.Path == m.skillsDlg.selectedPath {
				sel = it
				break
			}
		}
		if sel.Path == "" {
			ui.Text(c, locales.SkillsSelectHint()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).Padding(16)
			return
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Wrap().Children(func() {
			ui.Text(c, sel.Name).FontSize(tk.FontSizeLG).FontWeight(600).TextColor(tk.Text)
			for _, eng := range sel.Engines {
				display.Tag(c, eng, display.TagProps{Size: theme.Small}).Shrink(0)
			}
			ui.Spacer(c).MinWidth(8)
			ed := m.activeEditor()
			if action.Button(c, locales.OpenInEditor(ed.Name), action.ButtonProps{Size: theme.Small}).Clicked() {
				m.launchEditor(sel.Path)
			}
			dirty := m.skillsDlg.content != m.skillsDlg.origContent
			if action.Button(c, locales.EnvSave(), action.ButtonProps{
				Variant: action.Primary, Size: theme.Small,
			}).Disabled(!dirty).Clicked() {
				if err := os.WriteFile(sel.Path, []byte(m.skillsDlg.content), 0o644); err != nil {
					slog.Warn("saving SKILL.md failed", "path", sel.Path, "error", err)
					m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
				} else {
					m.skillsDlg.origContent = m.skillsDlg.content
					m.reloadSkillsHub()
					m.toast(feedback.ToastProps{Title: locales.SkillsSaved(), Type: feedback.ToastSuccess})
				}
			}
		})
		ui.Text(c, sel.Path).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
		ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Children(func() {
			field.TextArea(c, &m.skillsDlg.content, field.TextAreaProps{MinRows: 18, MaxRows: 30})
		})
	})
}

func (m *Model) skillsCreateForm(c *ui.Context, tk *theme.Tokens) {
	ui.Text(c, locales.SkillsCreateTitle()).FontSize(tk.FontSizeLG).FontWeight(600).TextColor(tk.Text)
	ui.Column(c).Gap(4).Children(func() {
		ui.Text(c, locales.SkillsNameLabel()).FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary)
		field.Input(c, &m.skillsDlg.newName, field.InputProps{Placeholder: "my-custom-skill"})
	})
	ui.Column(c).Gap(4).Children(func() {
		ui.Text(c, locales.SkillsDescLabel()).FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary)
		field.TextArea(c, &m.skillsDlg.newDesc, field.TextAreaProps{Placeholder: "Use when ...", MinRows: 3, MaxRows: 6})
	})
	ui.Row(c).Gap(8).Children(func() {
		if m.skillsDlg.cwd != "" {
			v := action.Default
			if !m.skillsDlg.newUserScope {
				v = action.Primary
			}
			if action.Button(c, locales.SkillsScopeProject(), action.ButtonProps{Variant: v, Size: theme.Small}).Clicked() {
				m.skillsDlg.newUserScope = false
			}
		}
		v := action.Default
		if m.skillsDlg.newUserScope {
			v = action.Primary
		}
		if action.Button(c, locales.SkillsScopeUser(), action.ButtonProps{Variant: v, Size: theme.Small}).Clicked() {
			m.skillsDlg.newUserScope = true
		}
	})
	ui.Row(c).Gap(8).Padding(8, 0, 0, 0).Children(func() {
		if action.Button(c, locales.QuitCancel(), action.ButtonProps{}).Clicked() {
			m.skillsDlg.creating = false
		}
		slug := sanitizeSkillSlug(m.skillsDlg.newName)
		if action.Button(c, locales.SkillsNewButton(), action.ButtonProps{Variant: action.Primary}).Disabled(slug == "").Clicked() {
			m.createSkillFile(slug, strings.TrimSpace(m.skillsDlg.newDesc), m.skillsDlg.newUserScope)
		}
	})
}

func sanitizeSkillSlug(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-_")
}

func (m *Model) createSkillFile(slug, desc string, userScope bool) {
	base := m.skillsDlg.cwd
	if userScope || base == "" {
		base = m.home
	}
	if base == "" {
		return
	}
	dir := filepath.Join(base, ".agents", "skills", slug)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	if desc == "" {
		desc = "Custom skill for " + slug
	}
	body := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n# %s\n\nDescribe step-by-step instructions here.\n", slug, desc, slug)
	skillPath := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(skillPath, []byte(body), 0o644); err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	m.skillsDlg.creating = false
	m.reloadSkillsHub()
	m.selectManagedSkill(skillPath)
	m.toast(feedback.ToastProps{Title: locales.SkillsCreatedToast(slug), Type: feedback.ToastSuccess})
}

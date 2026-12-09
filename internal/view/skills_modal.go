package view

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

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
	viewMode     int // 0 = rendered Markdown preview, 1 = raw source editor
	mdAnchor     string
	mdAnchorVer  uint64
	mdScroll     ui.ScrollState
	mdCacheSrc   string
	mdCacheValid bool
	mdCacheFM    []frontmatterField
	mdCacheBody  string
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
	m.skillsDlg.viewMode = 0
	m.skillsDlg.mdAnchor = ""
	m.skillsDlg.mdAnchorVer = 0
	m.skillsDlg.mdScroll = ui.ScrollState{}
	m.skillsDlg.mdCacheValid = false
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
			prevSkillMode := m.skillsDlg.viewMode
			action.Segmented(c.Key(itemKey("skill-mode:"+sel.Path)), &m.skillsDlg.viewMode, []string{
				locales.CodePreviewModePreview(),
				locales.CodePreviewModeSource(),
			}, action.SegmentedProps{Size: theme.Small}).Shrink(0)
			if m.skillsDlg.viewMode != prevSkillMode {
				m.skillsDlg.mdAnchor = ""
			}
			ed := m.activeEditor()
			if action.Button(c, locales.OpenInEditor(ed.Name), action.ButtonProps{Size: theme.Small}).Clicked() {
				m.launchEditor(sel.Path)
			}
			dirty := m.skillsDlg.content != m.skillsDlg.origContent
			if action.Button(c, locales.EnvSave(), action.ButtonProps{
				Variant: action.Primary, Size: theme.Small,
			}).Disabled(!dirty).Clicked() {
				if err := saveSkillFile(sel.Path, m.skillsDlg.origContent, m.skillsDlg.content); err != nil {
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
		if m.skillsDlg.viewMode == 0 {
			if strings.TrimSpace(m.skillsDlg.content) == "" {
				ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).Radius(tk.BorderRadius).
					Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
					ui.Text(c, locales.CodePreviewEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
				})
			} else {
				if !m.skillsDlg.mdCacheValid || m.skillsDlg.mdCacheSrc != m.skillsDlg.content {
					m.skillsDlg.mdCacheFM, m.skillsDlg.mdCacheBody = parseYAMLFrontmatter(m.skillsDlg.content)
					m.skillsDlg.mdCacheSrc = m.skillsDlg.content
					m.skillsDlg.mdCacheValid = true
				}
				skillDir := filepath.Dir(sel.Path)
				skillBase := filepath.Base(sel.Path)
				ui.Scroll(c.Key(itemKey("skill-preview:"+sel.Path))).TrackScroll(&m.skillsDlg.mdScroll).Grow(1).Basis(0).MinHeight(0).
					Padding(14, 18).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.BgContainer).Children(func() {
					renderFrontmatterCard(c, tk, m.skillsDlg.mdCacheFM)
					renderMarkdownDocument(c, tk, m.skillsDlg.mdCacheBody, mdDocProps{
						Key:           "skill:" + sel.Path,
						Cwd:           skillDir,
						RelPath:       skillBase,
						Anchor:        m.skillsDlg.mdAnchor,
						AnchorVersion: m.skillsDlg.mdAnchorVer,
						OnLink: func(href string) {
							m.handleSkillMarkdownLink(skillDir, skillBase, href, c.Modifiers()&ui.Super != 0)
						},
					})
				})
			}
		} else {
			ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Children(func() {
				field.TextArea(c, &m.skillsDlg.content, field.TextAreaProps{MinRows: 18, MaxRows: 30})
			})
		}
	})
}

func (m *Model) handleSkillMarkdownLink(skillDir, skillBase, href string, external bool) {
	href = strings.TrimSpace(href)
	if href == "" {
		return
	}
	if strings.HasPrefix(href, "#") {
		if slug := decodeAnchorFragment(href, false); slug != "" {
			m.skillsDlg.mdAnchor = slug
			m.skillsDlg.mdAnchorVer++
		}
		return
	}
	lower := strings.ToLower(href)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if !external {
			m.skillsDlg.open = false
		}
		m.HandleWebTargetClick(href, external)
		return
	}
	if strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") {
		m.HandleWebTargetClick(href, external)
		return
	}
	pathPart, line, anchor, anchorEscaped := splitLinkTargetAndFragment(href)
	if targetFull, targetRel, ok := resolvePreviewRelativeFile(skillDir, skillBase, pathPart); ok {
		if isHTMLFile(targetFull) && line == 0 {
			if !external {
				m.skillsDlg.open = false
			}
			m.HandleWebFileClick(targetFull, external)
			return
		}
		if external {
			m.launchEditorAt(targetFull, line)
			return
		}
		sid := ""
		if s, ok := m.Selected(); ok {
			sid = s.ID
		}
		m.skillsDlg.open = false
		if line > 0 {
			m.OpenCodePreviewAtLine(sid, skillDir, targetRel, line)
		} else {
			m.OpenCodePreviewAtAnchor(sid, skillDir, targetRel, decodeAnchorFragment(anchor, !anchorEscaped))
		}
	}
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

var (
	errSkillModifiedExternally = errors.New("skill file changed on disk since it was opened; reload before saving")

	skillSaveMu    sync.Mutex
	skillSaveLocks = map[string]*sync.Mutex{}
)

func lockSkillPath(target string) func() {
	clean := filepath.Clean(target)
	skillSaveMu.Lock()
	mu := skillSaveLocks[clean]
	if mu == nil {
		mu = &sync.Mutex{}
		skillSaveLocks[clean] = mu
	}
	skillSaveMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// saveSkillFile writes next to path atomically only if the exact file replaced
// on disk still matches expectedOrig, protecting both concurrent Hub saves and
// external editors performing atomic rename replacements.
func saveSkillFile(path, expectedOrig, next string) error {
	target := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
	}
	unlock := lockSkillPath(target)
	defer unlock()

	origInfo, err := os.Stat(target)
	if err != nil {
		return err
	}
	current, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	if string(current) != expectedOrig {
		return errSkillModifiedExternally
	}
	mode := origInfo.Mode().Perm()
	if mode == 0 {
		mode = 0o644
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".skill-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()
	if _, err := tmp.WriteString(next); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	newInfo, err := os.Stat(tmpPath)
	if err != nil {
		return err
	}

	if supportsAtomicFileSwap {
		if err := swapSkillFiles(tmpPath, target); err != nil {
			return err
		}
		// tmpPath now holds the exact file that was at target at the instant
		// of replacement. Verify both inode identity and exact bytes; if an
		// external editor replaced or modified target concurrently, restore it.
		replacedInfo, statErr := os.Stat(tmpPath)
		replacedBytes, readErr := os.ReadFile(tmpPath)
		if statErr == nil && readErr == nil && os.SameFile(replacedInfo, origInfo) && string(replacedBytes) == expectedOrig {
			return nil
		}
		// Restore the displaced external version back to target.
		if swapErr := swapSkillFiles(tmpPath, target); swapErr == nil {
			// If an even newer external edit landed on target between the two
			// swaps, put that newer edit back onto target so it is not lost.
			if afterInfo, err := os.Stat(tmpPath); err == nil && !os.SameFile(afterInfo, newInfo) {
				_ = swapSkillFiles(tmpPath, target)
			}
		}
		return errSkillModifiedExternally
	}

	// Fallback on platforms without atomic exchange: re-verify right before rename.
	recheckInfo, err := os.Stat(target)
	if err != nil {
		return err
	}
	recheckBytes, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	if !os.SameFile(recheckInfo, origInfo) || string(recheckBytes) != expectedOrig {
		return errSkillModifiedExternally
	}
	return os.Rename(tmpPath, target)
}

func (m *Model) createSkillFile(slug, desc string, userScope bool) {
	if slug == "" || slug == "." || slug == ".." || strings.ContainsAny(slug, `/\`) {
		return
	}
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
	f, err := os.OpenFile(skillPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			m.toast(feedback.ToastProps{Title: fmt.Sprintf("Skill %q already exists", slug), Type: feedback.ToastError})
		} else {
			m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		}
		return
	}
	if _, err := f.WriteString(body); err != nil {
		_ = f.Close()
		_ = os.Remove(skillPath)
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(skillPath)
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	m.skillsDlg.creating = false
	m.reloadSkillsHub()
	m.selectManagedSkill(skillPath)
	m.toast(feedback.ToastProps{Title: locales.SkillsCreatedToast(slug), Type: feedback.ToastSuccess})
}

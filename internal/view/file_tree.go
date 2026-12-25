package view

import (
	"cmp"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

const (
	panelTabChanges     = 0
	panelTabFiles       = 1
	panelTabPreview     = 2
	panelTabBranch      = 3
	panelTabTasks       = 4
	panelTabHelper      = 5
	panelTabPorts       = 6
	maxTreeDepth        = 12
	maxTreeVisibleRow   = 1200
	maxFileTreeDirCache = 64
)

type fileTreeKey string

type fileTreeEntry struct {
	name  string
	rel   string
	isDir bool
}

type fileTreeState struct {
	tab          int
	moreMenuOpen bool
	query        string
	showHidden  bool
	expanded    map[string]bool
	dirCache    map[string][]fileTreeEntry
	dirCacheAt  map[string]uint64
	dirCacheSeq uint64
}

func (m *Model) pruneFileTree(activeCwds map[string]bool) {
	for k := range m.fileTree.dirCache {
		cwd, _, ok := strings.Cut(k, "\x00")
		trimmed := strings.TrimSpace(cwd)
		if !ok || trimmed == "" || !activeCwds[filepath.Clean(trimmed)] {
			delete(m.fileTree.dirCache, k)
			delete(m.fileTree.dirCacheAt, k)
		}
	}
	for k := range m.fileTree.dirCacheAt {
		if _, ok := m.fileTree.dirCache[k]; !ok {
			delete(m.fileTree.dirCacheAt, k)
		}
	}
	for k := range m.fileTree.expanded {
		cwd, _, ok := strings.Cut(k, "\x00")
		trimmed := strings.TrimSpace(cwd)
		if !ok || trimmed == "" || !activeCwds[filepath.Clean(trimmed)] {
			delete(m.fileTree.expanded, k)
		}
	}
}

// InvalidateFileTree drops cached directory listings and fuzzy file index for
// cwd so newly created, renamed, or deleted files show up immediately.
func (m *Model) InvalidateFileTree(cwd string) {
	if cwd == "" {
		return
	}
	clean := filepath.Clean(cwd)
	prefix := clean + "\x00"
	for k := range m.fileTree.dirCache {
		if strings.HasPrefix(k, prefix) {
			delete(m.fileTree.dirCache, k)
			delete(m.fileTree.dirCacheAt, k)
		}
	}
	if m.fileIndex != nil {
		delete(m.fileIndex, clean)
	}
}

func (m *Model) panelTabBar(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	changeCount := 0
	if res := m.core.Changes(s); res.State == changes.Ready {
		changeCount = len(res.Changes.Files)
	}
	changesLabel := locales.PanelTabChanges()
	if changeCount > 0 {
		changesLabel += " (" + strconv.Itoa(changeCount) + ")"
	}
	taskCount := m.sessionTaskCount(s)
	tasksLabel := locales.PanelTabTasks()
	if taskCount > 0 {
		tasksLabel += " (" + strconv.Itoa(taskCount) + ")"
	}
	portCount := len(m.portsPanel.entries)
	portsLabel := locales.PanelTabPorts()
	if portCount > 0 {
		portsLabel += " (" + strconv.Itoa(portCount) + ")"
	}

	// Converged 3 primary tabs (Changes, Files, Tasks) with clear short text labels
	// plus a compact "···" overflow menu housing lower-frequency tools (Branch,
	// Helper, Ports, Preview) so the narrow right inspector never turns into a
	// crowded wall of unlabeled icons.
	ui.Row(c).Padding(3).Gap(2).Radius(tk.BorderRadiusSM + 2).Background(tk.FillQuaternary).
		AlignItems(ui.Center).Children(func() {
		type tabSpec struct {
			idx      int
			icon     *ui.SVG
			text     string
			a11yName string
			count    int
		}
		primary := []tabSpec{
			{panelTabChanges, lucide.GitCommitHorizontal(), locales.PanelTabChanges(), changesLabel, changeCount},
			{panelTabFiles, lucide.FolderTree(), locales.PanelTabFiles(), locales.PanelTabFiles(), 0},
			{panelTabTasks, lucide.ListChecks(), locales.PanelTabTasks(), tasksLabel, taskCount},
		}
		for _, tb := range primary {
			active := m.fileTree.tab == tb.idx
			btn := ui.ButtonBase(c.Key(fileTreeKey("tab:"+strconv.Itoa(tb.idx)))).Label(tb.a11yName).
				Row().Grow(1).Basis(0).MinWidth(0).Height(26).Padding(0, 6).Gap(4).
				Justify(ui.Center).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
			if active {
				btn.Background(tk.BgContainer).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.06))
			} else if btn.Hovered() {
				btn.Background(tk.FillTertiary)
			}
			btn.Children(func() {
				col := tk.TextSecondary
				if active {
					col = tk.Primary
				}
				ui.Icon(c, tb.icon).FontSize(13).TextColor(col).Shrink(0)
				txtCol := tk.TextSecondary
				if active {
					txtCol = tk.Text
				}
				ui.Text(c, tb.text).FontSize(11.5).FontWeight(500).TextColor(txtCol).SingleLine()
				if tb.count > 0 {
					cntCol := tk.TextTertiary
					if active {
						cntCol = tk.PrimaryText
					}
					ui.Text(c, strconv.Itoa(tb.count)).Font("monospace").FontSize(10).FontWeight(600).TextColor(cntCol).SingleLine().Shrink(0)
				}
			})
			overlay.Tooltip(c, btn, tb.a11yName, overlay.TooltipProps{})
			if btn.Clicked() {
				m.fileTree.tab = tb.idx
			}
		}

		// Secondary tools overflow menu: Branch, Helper, Ports, Preview (when active).
		moreItems := []overlay.MenuItem{
			{Key: strconv.Itoa(panelTabBranch), Label: locales.PanelTabBranch(), Icon: lucide.GitBranch()},
			{Key: strconv.Itoa(panelTabHelper), Label: locales.PanelTabHelper(), Icon: lucide.Sparkles()},
			{Key: strconv.Itoa(panelTabPorts), Label: portsLabel, Icon: lucide.Radio()},
		}
		if m.webPreview.active {
			moreItems = append(moreItems, overlay.MenuItem{
				Key:   strconv.Itoa(panelTabPreview),
				Label: locales.PanelTabPreview(),
				Icon:  lucide.Globe(),
			})
		}

		moreIcon := lucide.Ellipsis()
		moreActive := false
		moreTooltip := locales.PanelTabMore()
		switch m.fileTree.tab {
		case panelTabBranch:
			moreActive = true
			moreIcon = lucide.GitBranch()
			moreTooltip = locales.PanelTabBranch()
		case panelTabHelper:
			moreActive = true
			moreIcon = lucide.Sparkles()
			moreTooltip = locales.PanelTabHelper()
		case panelTabPorts:
			moreActive = true
			moreIcon = lucide.Radio()
			moreTooltip = portsLabel
		case panelTabPreview:
			moreActive = true
			moreIcon = lucide.Globe()
			moreTooltip = locales.PanelTabPreview()
		}

		open := m.fileTree.moreMenuOpen
		picked := overlay.DropdownMenu(c.Key(fileTreeKey("tab-more")), &open, overlay.DropdownMenuProps{Items: moreItems}, func(el ui.Element) {
			el.Label(locales.PanelTabMore()).Row().Height(26).Padding(0, 7).Gap(3).
				Justify(ui.Center).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer).Shrink(0)
			if moreActive {
				el.Background(tk.BgContainer).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.06))
			} else if el.Hovered() {
				el.Background(tk.FillTertiary)
			}
			el.Children(func() {
				col := tk.TextSecondary
				if moreActive {
					col = tk.Primary
				}
				ui.Icon(c, moreIcon).FontSize(13).TextColor(col).Shrink(0)
				if !moreActive && portCount > 0 {
					ui.Box(c).Size(5, 5).Radius(3).Background(tk.Primary).Shrink(0)
				}
			})
			overlay.Tooltip(c, el, moreTooltip, overlay.TooltipProps{})
		})
		m.fileTree.moreMenuOpen = open
		if picked != "" {
			if idx, err := strconv.Atoi(picked); err == nil {
				m.fileTree.tab = idx
				if idx == panelTabPreview && m.panelWidth < previewMinPanelWidth {
					m.panelWidth = previewMinPanelWidth
				}
			}
		}
	})
}

func (m *Model) fileTreeSection(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if s.Cwd == "" {
		panelSection(c, tk, locales.PanelTabFiles(), locales.FileTreeEmpty())
		return
	}
	cwd := filepath.Clean(s.Cwd)
	gitFiles, dirtyDirs := m.gitTreeOverlay(s)

	ui.Column(c).Padding(10).Gap(8).Children(func() {
		// Header: project folder name + global code search + show-hidden toggle + refresh.
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.FolderOpen()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, filepath.Base(cwd)).Grow(1).MinWidth(0).FontWeight(600).TextColor(tk.Text).SingleLine()
			if action.ActionIcon(c, lucide.Search(), small(locales.CodeSearchTitle())).Label(locales.CodeSearchOpen()).Clicked() {
				m.OpenCodeSearch()
			}
			hidIcon := lucide.EyeOff()
			if m.fileTree.showHidden {
				hidIcon = lucide.Eye()
			}
			if action.ActionIcon(c, hidIcon, small(locales.FileTreeShowHidden())).Label(locales.FileTreeShowHidden()).Clicked() {
				m.fileTree.showHidden = !m.fileTree.showHidden
			}
			if action.ActionIcon(c, lucide.RefreshCw(), small(locales.FileTreeRefresh())).Label(locales.FileTreeRefresh()).Clicked() {
				m.InvalidateFileTree(cwd)
			}
		})

		// Live fuzzy search box.
		field.Input(c, &m.fileTree.query, field.InputProps{
			Size:        theme.Small,
			Placeholder: locales.FileTreeSearch(),
		}).Label(locales.FileTreeSearch())

		q := strings.TrimSpace(m.fileTree.query)
		if q != "" {
			files := m.workspaceFiles(cwd)
			hits := matchWorkspaceFiles(files, q, 60)
			if len(hits) == 0 {
				panelNote(c, tk, locales.FileTreeNoMatch())
				return
			}
			ui.Column(c).Gap(1).Children(func() {
				for _, rel := range hits {
					m.fileTreeFileRow(c, tk, s, cwd, rel, path.Base(rel), path.Dir(rel), 0, gitFiles)
				}
			})
			return
		}

		// Hierarchical lazy-loaded directory tree.
		entries := m.cachedTreeDir(cwd, "")
		if len(entries) == 0 {
			panelNote(c, tk, locales.FileTreeEmpty())
			return
		}
		rendered := 0
		ui.Column(c).Gap(1).Children(func() {
			m.renderTreeEntries(c, tk, s, cwd, entries, 0, &rendered, gitFiles, dirtyDirs)
		})
	})
}

func (m *Model) renderTreeEntries(
	c *ui.Context,
	tk *theme.Tokens,
	s agent.Snapshot,
	cwd string,
	entries []fileTreeEntry,
	depth int,
	rendered *int,
	gitFiles map[string]gitx.FileChange,
	dirtyDirs map[string]bool,
) {
	if depth > maxTreeDepth {
		return
	}
	for _, e := range entries {
		if *rendered >= maxTreeVisibleRow {
			return
		}
		*rendered++
		if e.isDir {
			expKey := cwd + "\x00" + e.rel
			expanded := m.fileTree.expanded[expKey]
			m.fileTreeDirRow(c, tk, s, cwd, e, depth, expanded, dirtyDirs[e.rel])
			if expanded {
				children := m.cachedTreeDir(cwd, e.rel)
				m.renderTreeEntries(c, tk, s, cwd, children, depth+1, rendered, gitFiles, dirtyDirs)
			}
		} else {
			m.fileTreeFileRow(c, tk, s, cwd, e.rel, e.name, "", depth, gitFiles)
		}
	}
}

func (m *Model) fileTreeDirRow(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, cwd string, e fileTreeEntry, depth int, expanded, dirty bool) {
	fullPath := filepath.Join(cwd, filepath.FromSlash(e.rel))
	items := []overlay.MenuItem{
		{Key: "mention", Label: locales.ChangesMention(e.rel), Icon: lucide.AtSign()},
		{Key: "ide", Label: locales.OpenInEditor(m.activeEditor().Name), Icon: lucide.CodeXml()},
		{Key: "reveal", Label: locales.RevealFolder(), Icon: lucide.FolderOpen()},
		{Key: "copy", Label: locales.FileTreeCopyPath(), Icon: lucide.Copy()},
	}
	row := ui.ButtonBase(c.Key(fileTreeKey("dir:"+e.rel))).Label(e.name).Row().Gap(5).AlignItems(ui.Center).
		Padding(3, 6, 3, float32(4+depth*12)).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(tk.FillQuaternary)
	}
	row.Children(func() {
		chev, folder := lucide.ChevronRight(), lucide.Folder()
		if expanded {
			chev, folder = lucide.ChevronDown(), lucide.FolderOpen()
		}
		ui.Icon(c, chev).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
		ui.Icon(c, folder).FontSize(13).TextColor(tk.TextSecondary).Shrink(0)
		ui.Text(c, e.name).Grow(1).MinWidth(0).FontSize(tk.FontSizeSM).TextColor(tk.Text).SingleLine()
		if dirty {
			ui.Box(c).Width(6).Height(6).Radius(3).Background(tk.InfoText).Shrink(0)
		}
	})
	if row.Clicked() {
		if m.fileTree.expanded == nil {
			m.fileTree.expanded = map[string]bool{}
		}
		k := cwd + "\x00" + e.rel
		m.fileTree.expanded[k] = !m.fileTree.expanded[k]
	}
	chosen := overlay.ContextMenu(c.Key(fileTreeKey("dir-ctx:"+e.rel)), row, overlay.DropdownMenuProps{Items: items})
	m.handleFileTreeMenuAction(c, s, e.rel, fullPath, false, chosen)
}

func (m *Model) fileTreeFileRow(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, cwd, rel, name, dirHint string, depth int, gitFiles map[string]gitx.FileChange) {
	fullPath := filepath.Join(cwd, filepath.FromSlash(rel))
	fc, hasGit := gitFiles[rel]
	items := []overlay.MenuItem{
		{Key: "preview", Label: locales.CodePreviewOpen(name), Icon: lucide.Eye()},
		{Key: "mention", Label: locales.ChangesMention(name), Icon: lucide.AtSign()},
		{Divider: true},
		{Key: "ide", Label: locales.OpenInEditor(m.activeEditor().Name), Icon: lucide.CodeXml()},
		{Key: "reveal", Label: locales.RevealFolder(), Icon: lucide.FolderOpen()},
		{Key: "copy", Label: locales.FileTreeCopyPath(), Icon: lucide.Copy()},
	}
	if isHTMLFile(name) {
		items = append([]overlay.MenuItem{
			{Key: "web-preview", Label: locales.WebPreviewHTML(), Icon: lucide.Globe()},
			{Key: "web-external", Label: locales.WebPreviewOpenExternal(), Icon: lucide.ExternalLink()},
		}, items...)
	}
	line := ui.Row(c.Key(fileTreeKey("file:"+rel))).Gap(4).AlignItems(ui.Center).
		Padding(2, 4, 2, float32(16+depth*12)).Radius(tk.BorderRadiusSM)
	hovered := line.Hovered()
	if hovered {
		line.Background(tk.FillQuaternary)
	}
	line.Children(func() {
		btn := ui.ButtonBase(c).Label("tree " + rel).Row().Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		btn.Children(func() {
			nameCol := tk.Text
			icon := fileTreeIcon(name)
			if hasGit {
				nameCol = statusColor(tk, fc)
			}
			ui.Icon(c, icon).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
			ui.Text(c, name).FontSize(tk.FontSizeSM).TextColor(nameCol).SingleLine().Shrink(1).MinWidth(24)
			if dirHint != "" && dirHint != "." {
				ui.Text(c, dirHint).FontSize(11).TextColor(tk.TextQuaternary).SingleLine().Grow(1).Shrink(100).MinWidth(0)
			} else {
				ui.Spacer(c)
			}
			if hasGit {
				mark := statusMark(fc.Status)
				if fc.Untracked {
					mark = "U"
				}
				ui.Text(c, mark).Font("monospace").FontSize(10).FontWeight(600).TextColor(nameCol).Shrink(0)
			}
		})
		if btn.Clicked() {
			if isHTMLFile(name) {
				m.HandleWebFileClick(fullPath, btn.ClickModifiers()&ui.Super != 0)
			} else {
				m.OpenCodePreview(s.ID, cwd, rel)
			}
		}

		// Hover quick actions (@ mention + Open in IDE).
		ui.Box(c).Absolute().Right(0).Top(0).Bottom(0).Background(tk.BgContainer).Opacity(hoverOpacity(hovered)).Children(func() {
			ui.Row(c).Grow(1).AlignItems(ui.Center).Padding(0, 2, 0, 6).Background(tk.FillQuaternary).Children(func() {
				if action.ActionIcon(c, lucide.AtSign(), small(locales.ChangesMention(rel))).Label(locales.ChangesMention(rel)).Clicked() {
					m.insertFileMention(s.ID, rel)
					m.focusComposer = true
				}
				ed := m.activeEditor()
				if action.ActionIcon(c, lucide.CodeXml(), small(locales.OpenInEditor(ed.Name))).Label(locales.OpenInEditor(ed.Name) + " " + rel).Clicked() {
					m.launchEditor(fullPath)
				}
			})
		})
	})
	chosen := overlay.ContextMenu(c.Key(fileTreeKey("file-ctx:"+rel)), line, overlay.DropdownMenuProps{Items: items})
	m.handleFileTreeMenuAction(c, s, rel, fullPath, true, chosen)
}

func (m *Model) handleFileTreeMenuAction(c *ui.Context, s agent.Snapshot, rel, fullPath string, isFile bool, chosen string) {
	switch chosen {
	case "web-preview":
		if isFile {
			m.HandleWebFileClick(fullPath, false)
		}
	case "web-external":
		if isFile {
			m.HandleWebFileClick(fullPath, true)
		}
	case "preview":
		if isFile {
			m.OpenCodePreview(s.ID, s.Cwd, rel)
		}
	case "mention":
		m.insertFileMention(s.ID, rel)
		m.focusComposer = true
	case "ide":
		m.launchEditor(fullPath)
	case "reveal":
		if m.reveal != nil {
			go m.reveal(fullPath)
		}
	case "copy":
		c.WriteClipboard(rel)
		m.toast(feedback.ToastProps{Title: locales.FileTreePathCopied(rel), Type: feedback.ToastSuccess})
	}
}

func (m *Model) cachedTreeDir(cwd, relDir string) []fileTreeEntry {
	if m.fileTree.dirCache == nil {
		m.fileTree.dirCache = map[string][]fileTreeEntry{}
	}
	if m.fileTree.dirCacheAt == nil {
		m.fileTree.dirCacheAt = map[string]uint64{}
	}
	hid := "0"
	if m.fileTree.showHidden {
		hid = "1"
	}
	key := cwd + "\x00" + relDir + "\x00" + hid
	if cached, ok := m.fileTree.dirCache[key]; ok {
		m.fileTree.dirCacheSeq++
		m.fileTree.dirCacheAt[key] = m.fileTree.dirCacheSeq
		return cached
	}
	entries := readTreeDir(cwd, relDir, m.fileTree.showHidden)
	for len(m.fileTree.dirCache) >= maxFileTreeDirCache {
		var oldestKey string
		var oldestSeq uint64
		first := true
		for k := range m.fileTree.dirCache {
			seq := m.fileTree.dirCacheAt[k]
			if first || seq < oldestSeq {
				oldestKey = k
				oldestSeq = seq
				first = false
			}
		}
		if first {
			break
		}
		delete(m.fileTree.dirCache, oldestKey)
		delete(m.fileTree.dirCacheAt, oldestKey)
	}
	m.fileTree.dirCacheSeq++
	m.fileTree.dirCache[key] = entries
	m.fileTree.dirCacheAt[key] = m.fileTree.dirCacheSeq
	return entries
}

func readTreeDir(cwd, relDir string, showHidden bool) []fileTreeEntry {
	dirPath := cwd
	if relDir != "" {
		dirPath = filepath.Join(cwd, filepath.FromSlash(relDir))
	}
	dirEntries, err := os.ReadDir(dirPath)
	if err != nil {
		return nil
	}
	var out []fileTreeEntry
	for _, de := range dirEntries {
		name := de.Name()
		if name == ".DS_Store" {
			continue
		}
		isDir := de.IsDir()
		if !showHidden {
			if strings.HasPrefix(name, ".") {
				continue
			}
			if isDir && skipWorkspaceDirs[name] {
				continue
			}
		} else if isDir && relDir == ".git" && (name == "objects" || name == "logs") {
			continue
		}
		rel := name
		if relDir != "" {
			rel = relDir + "/" + name
		}
		out = append(out, fileTreeEntry{name: name, rel: rel, isDir: isDir})
	}
	slices.SortFunc(out, func(a, b fileTreeEntry) int {
		if a.isDir != b.isDir {
			if a.isDir {
				return -1
			}
			return 1
		}
		return cmp.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
	})
	return out
}

func (m *Model) gitTreeOverlay(s agent.Snapshot) (map[string]gitx.FileChange, map[string]bool) {
	files := map[string]gitx.FileChange{}
	dirs := map[string]bool{}
	res := m.core.Changes(s)
	if res.State != changes.Ready {
		return files, dirs
	}
	for _, f := range res.Changes.Files {
		p := filepath.ToSlash(f.Path)
		files[p] = f
		for d := path.Dir(p); d != "." && d != "/" && d != ""; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	return files, dirs
}

func fileTreeIcon(name string) *ui.SVG {
	switch previewKindForPath(name) {
	case previewKindMarkdown:
		return lucide.BookOpen()
	case previewKindSVG, previewKindImage:
		return lucide.FileImage()
	case previewKindCSV:
		return lucide.FileSpreadsheet()
	default:
		if isCodeExt(name) {
			return lucide.FileCode()
		}
		return lucide.FileText()
	}
}

func isCodeExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".java", ".kt", ".swift", ".c", ".cc", ".cpp", ".h", ".hpp",
		".json", ".yaml", ".yml", ".toml", ".sql", ".sh", ".zsh", ".css", ".scss", ".html", ".xml", ".proto":
		return true
	}
	return false
}

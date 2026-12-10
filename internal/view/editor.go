package view

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"

	"agent-desk/locales"
)

type editorInfo struct {
	ID      string
	Name    string
	AppName string
}

var knownEditors = []editorInfo{
	{ID: "goland", Name: "GoLand", AppName: "GoLand"},
	{ID: "cursor", Name: "Cursor", AppName: "Cursor"},
	{ID: "vscode", Name: "VS Code", AppName: "Visual Studio Code"},
	{ID: "zed", Name: "Zed", AppName: "Zed"},
}

func editorByID(id string) (editorInfo, bool) {
	for _, ed := range knownEditors {
		if ed.ID == id {
			return ed, true
		}
	}
	return editorInfo{}, false
}

const (
	editorDetectCacheTTL        = 30 * time.Second
	editorDetectCacheMaxEntries = 64
)

type editorDetectCacheKey struct {
	home    string
	pathEnv string
}

type editorDetectCacheEntry struct {
	editor    editorInfo
	checkedAt time.Time
}

var (
	editorDetectMu    sync.RWMutex
	editorDetectCache map[editorDetectCacheKey]editorDetectCacheEntry
	editorStatFn      = os.Stat
	editorNowFn       = time.Now
)

// invalidateEditorCache clears the cached auto-detected editor entries.
func invalidateEditorCache() {
	editorDetectMu.Lock()
	editorDetectCache = nil
	editorDetectMu.Unlock()
}

func appBundleExists(home, appName string) bool {
	bundle := appName + ".app"
	candidates := []string{
		filepath.Join("/Applications", bundle),
		filepath.Join("/System/Applications", bundle),
	}
	if home != "" {
		candidates = append(candidates,
			filepath.Join(home, "Applications", bundle),
			filepath.Join(home, "Applications", "JetBrains Toolbox", bundle),
		)
	}
	for _, p := range candidates {
		if st, err := editorStatFn(p); err == nil && st.IsDir() {
			return true
		}
	}
	return false
}

func probeEditor(home string) editorInfo {
	for _, ed := range knownEditors {
		if appBundleExists(home, ed.AppName) {
			return ed
		}
	}
	return knownEditors[0]
}

func detectEditor(home string) editorInfo {
	key := editorDetectCacheKey{home: home, pathEnv: os.Getenv("PATH")}
	now := editorNowFn()

	editorDetectMu.RLock()
	if ent, ok := editorDetectCache[key]; ok && now.Sub(ent.checkedAt) < editorDetectCacheTTL {
		editorDetectMu.RUnlock()
		return ent.editor
	}
	editorDetectMu.RUnlock()

	ed := probeEditor(home)

	editorDetectMu.Lock()
	if editorDetectCache == nil || len(editorDetectCache) >= editorDetectCacheMaxEntries {
		editorDetectCache = make(map[editorDetectCacheKey]editorDetectCacheEntry)
	}
	editorDetectCache[key] = editorDetectCacheEntry{
		editor:    ed,
		checkedAt: editorNowFn(),
	}
	editorDetectMu.Unlock()
	return ed
}

func editorOptions() []field.SelectOption {
	opts := []field.SelectOption{{Value: "", Label: locales.SettingsEditorAuto()}}
	for _, ed := range knownEditors {
		opts = append(opts, field.SelectOption{Value: ed.ID, Label: ed.Name})
	}
	return opts
}

func (m *Model) activeEditor() editorInfo {
	if m.settings.hooks != nil && m.settings.hooks.Store != nil {
		if id := m.settings.hooks.Store.Get().Editor; id != "" {
			if ed, ok := editorByID(id); ok {
				return ed
			}
		}
	}
	return detectEditor(m.home)
}

func (m *Model) launchEditor(target string) {
	if target == "" {
		return
	}
	ed := m.activeEditor()
	open, post := m.openEditor, m.post
	if open == nil {
		return
	}
	done := func(err error) {
		if err != nil {
			slog.Warn("opening in editor failed", "editor", ed.ID, "target", target, "error", err)
			m.toast(feedback.ToastProps{Title: locales.OpenInEditorFailed(ed.Name), Type: feedback.ToastError})
		}
	}
	if post == nil {
		done(open(ed.ID, target))
		return
	}
	m.background(func() {
		err := open(ed.ID, target)
		post(func() { done(err) })
	})
}

func (m *Model) launchEditorAt(target string, line int) {
	if target == "" {
		return
	}
	if line <= 0 {
		m.launchEditor(target)
		return
	}
	ed := m.activeEditor()
	openAt, post := m.openEditorAt, m.post
	if openAt == nil {
		m.launchEditor(target)
		return
	}
	done := func(err error) {
		if err != nil {
			slog.Warn("opening file at line in editor failed", "editor", ed.ID, "target", target, "line", line, "error", err)
			m.toast(feedback.ToastProps{Title: locales.OpenInEditorFailed(ed.Name), Type: feedback.ToastError})
		}
	}
	if post == nil {
		done(openAt(ed.ID, target, line))
		return
	}
	m.background(func() {
		err := openAt(ed.ID, target, line)
		post(func() { done(err) })
	})
}

// openInIDE opens a folder or file in the selected IDE across macOS, Linux,
// and Windows without invoking a shell.
func openInIDE(editorID, target string) error {
	if target == "" || strings.HasPrefix(target, "-") {
		return exec.ErrNotFound
	}
	ed, ok := editorByID(editorID)
	if !ok {
		ed = knownEditors[0]
	}
	if runtime.GOOS == "darwin" {
		return exec.Command("/usr/bin/open", "-a", ed.AppName, "--", target).Run()
	}
	for _, cli := range editorCLIs(ed.ID) {
		if path, err := exec.LookPath(cli); err == nil {
			return exec.Command(path, target).Start()
		}
	}
	if runtime.GOOS == "linux" {
		if xdg, err := exec.LookPath("xdg-open"); err == nil {
			return exec.Command(xdg, target).Start()
		}
	}
	return exec.ErrNotFound
}

func editorCLIs(id string) []string {
	switch id {
	case "goland":
		return []string{"goland", "goland64", "goland.sh"}
	case "cursor":
		return []string{"cursor"}
	case "vscode":
		return []string{"code"}
	case "zed":
		return []string{"zed", "zeditor"}
	default:
		return []string{id}
	}
}

// openInIDEAtLine opens target at a 1-based line number using the selected
// IDE's CLI when available, falling back cleanly to openInIDE.
func openInIDEAtLine(editorID, target string, line int) error {
	if target == "" || strings.HasPrefix(target, "-") {
		return exec.ErrNotFound
	}
	if line <= 0 {
		return openInIDE(editorID, target)
	}
	ed, ok := editorByID(editorID)
	if !ok {
		ed = knownEditors[0]
	}
	loc := fmt.Sprintf("%s:%d", target, line)
	if runtime.GOOS != "darwin" {
		for _, cli := range editorCLIs(ed.ID) {
			if path, err := exec.LookPath(cli); err == nil {
				switch ed.ID {
				case "goland":
					if err := exec.Command(path, "--line", strconv.Itoa(line), target).Start(); err == nil {
						return nil
					}
				case "cursor", "vscode":
					if err := exec.Command(path, "--goto", loc).Start(); err == nil {
						return nil
					}
				default:
					if err := exec.Command(path, loc).Start(); err == nil {
						return nil
					}
				}
			}
		}
		return openInIDE(editorID, target)
	}
	home, _ := os.UserHomeDir()
	switch ed.ID {
	case "goland":
		for _, bin := range []string{
			"/Applications/GoLand.app/Contents/MacOS/goland",
			filepath.Join(home, "Applications", "GoLand.app", "Contents", "MacOS", "goland"),
			filepath.Join(home, "Applications", "JetBrains Toolbox", "GoLand.app", "Contents", "MacOS", "goland"),
		} {
			if st, err := os.Stat(bin); err == nil && !st.IsDir() {
				if err := exec.Command(bin, "--line", strconv.Itoa(line), target).Run(); err == nil {
					return nil
				}
			}
		}
	case "cursor":
		for _, bin := range []string{
			"/Applications/Cursor.app/Contents/Resources/app/bin/cursor",
			filepath.Join(home, "Applications", "Cursor.app", "Contents", "Resources", "app", "bin", "cursor"),
		} {
			if st, err := os.Stat(bin); err == nil && !st.IsDir() {
				if err := exec.Command(bin, "--goto", loc).Run(); err == nil {
					return nil
				}
			}
		}
	case "vscode":
		for _, bin := range []string{
			"/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code",
			filepath.Join(home, "Applications", "Visual Studio Code.app", "Contents", "Resources", "app", "bin", "code"),
		} {
			if st, err := os.Stat(bin); err == nil && !st.IsDir() {
				if err := exec.Command(bin, "--goto", loc).Run(); err == nil {
					return nil
				}
			}
		}
	case "zed":
		for _, bin := range []string{
			"/Applications/Zed.app/Contents/MacOS/cli",
			filepath.Join(home, "Applications", "Zed.app", "Contents", "MacOS", "cli"),
		} {
			if st, err := os.Stat(bin); err == nil && !st.IsDir() {
				if err := exec.Command(bin, loc).Run(); err == nil {
					return nil
				}
			}
		}
	}
	return openInIDE(editorID, target)
}

package view

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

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
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return true
		}
	}
	return false
}

func detectEditor(home string) editorInfo {
	for _, ed := range knownEditors {
		if appBundleExists(home, ed.AppName) {
			return ed
		}
	}
	return knownEditors[0]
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

// openInIDE opens a folder or file in the selected macOS IDE without a shell.
func openInIDE(editorID, target string) error {
	if target == "" || strings.HasPrefix(target, "-") {
		return exec.ErrNotFound
	}
	ed, ok := editorByID(editorID)
	if !ok {
		ed = knownEditors[0]
	}
	return exec.Command("/usr/bin/open", "-a", ed.AppName, "--", target).Run()
}

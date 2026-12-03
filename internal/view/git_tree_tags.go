package view

import (
	"log/slog"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

type gitTagKey string

type gitMergedTag struct {
	Name    string
	Hash    string
	Subject string
	RelDate string
	Local   bool
	Remote  bool
}

// loadRemoteTags queries `git ls-remote --tags` asynchronously so the Tags
// section and Push Preview know which tags are synced, local-only, or remote-only.
func (m *Model) loadRemoteTags(sessionID string) {
	if !m.gitTree.open || m.gitTree.sessionID != sessionID || m.gitTree.notRepo {
		return
	}
	apply := func(remote string, tags map[string]string, err error) {
		if !m.gitTree.open || m.gitTree.sessionID != sessionID {
			return
		}
		if err != nil {
			slog.Debug("loading remote git tags failed", "session", sessionID, "error", err)
			return
		}
		m.gitTree.remoteName = remote
		m.gitTree.remoteTags = tags
		m.gitTree.remoteTagsLoaded = true
	}
	if m.post == nil {
		remote, tags, err := m.core.RemoteTags(sessionID)
		apply(remote, tags, err)
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		remote, tags, err := core.RemoteTags(sessionID)
		post(func() { apply(remote, tags, err) })
	})
}

func (m *Model) unpushedLocalTags() []gitx.TagInfo {
	if !m.gitTree.remoteTagsLoaded {
		return nil
	}
	var out []gitx.TagInfo
	for _, t := range m.gitTree.tree.Tags {
		if _, onRemote := m.gitTree.remoteTags[t.Name]; !onRemote {
			out = append(out, t)
		}
	}
	return out
}

func (m *Model) mergedGitTags() []gitMergedTag {
	seen := make(map[string]bool, len(m.gitTree.tree.Tags))
	out := make([]gitMergedTag, 0, len(m.gitTree.tree.Tags)+len(m.gitTree.remoteTags))
	for _, t := range m.gitTree.tree.Tags {
		seen[t.Name] = true
		_, onRemote := m.gitTree.remoteTags[t.Name]
		out = append(out, gitMergedTag{
			Name:    t.Name,
			Hash:    t.Hash,
			Subject: t.Subject,
			RelDate: t.RelDate,
			Local:   true,
			Remote:  m.gitTree.remoteTagsLoaded && onRemote,
		})
	}
	if m.gitTree.remoteTagsLoaded {
		var remoteOnly []string
		for name := range m.gitTree.remoteTags {
			if !seen[name] {
				remoteOnly = append(remoteOnly, name)
			}
		}
		sort.Slice(remoteOnly, func(i, j int) bool { return remoteOnly[i] > remoteOnly[j] })
		for _, name := range remoteOnly {
			out = append(out, gitMergedTag{
				Name:   name,
				Hash:   m.gitTree.remoteTags[name],
				Local:  false,
				Remote: true,
			})
		}
	}
	return out
}

func (m *Model) gitTreeTagsSection(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, subListMaxH float32) {
	tags := m.mergedGitTags()
	unpushed := m.unpushedLocalTags()

	ui.Column(c).Shrink(0).Padding(8).Gap(5).
		Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Tag()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
			ui.Text(c, locales.GitTreeTags()).Grow(1).FontSize(12).FontWeight(600).TextColor(tk.Text)
			if len(tags) > 0 {
				ui.Text(c, strconv.Itoa(len(tags))).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
			}
			if len(unpushed) > 0 {
				if action.ActionIcon(c, lucide.ArrowUp(), small(locales.GitTreeTagPushAll())).
					Label(locales.GitTreeTagPushAll()).Disabled(m.gitTree.busy).Clicked() {
					m.runGitTagOp(s.ID, locales.GitTreeTagPushedAll(), func() error {
						return m.core.PushAllTags(s.ID)
					})
				}
			}
			if action.ActionIcon(c, lucide.Plus(), small(locales.GitTreeTagCreate())).
				Label(locales.GitTreeTagCreate()).Disabled(m.gitTree.busy).Clicked() {
				m.gitTree.newTagOpen = !m.gitTree.newTagOpen
				if !m.gitTree.newTagOpen {
					m.gitTree.newTagTarget = ""
				}
			}
		})

		if m.gitTree.newTagOpen {
			placeholder := locales.GitTreeTagNew()
			if m.gitTree.newTagTarget != "" {
				placeholder = locales.GitTreeTagNewAt(m.gitTree.newTagTarget)
			}
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					field.Input(c, &m.gitTree.newTagName, field.InputProps{
						Placeholder: placeholder,
						Size:        theme.Small,
						Variant:     field.InputFilled,
					}).Label(locales.GitTreeTagCreate())
				})
				tagName := strings.TrimSpace(m.gitTree.newTagName)
				canCreate := tagName != "" && !m.gitTree.busy
				if action.Button(c, locales.GitTreeCreateBranch(), action.ButtonProps{
					Variant: action.Primary,
					Size:    theme.Small,
				}).Label(locales.GitTreeTagCreate()).Disabled(!canCreate).Shrink(0).Clicked() {
					target := m.gitTree.newTagTarget
					m.gitTree.newTagName = ""
					m.gitTree.newTagTarget = ""
					m.gitTree.newTagOpen = false
					m.runGitTagOp(s.ID, locales.GitTreeTagCreated(tagName), func() error {
						return m.core.CreateTag(s.ID, tagName, target, "")
					})
				}
				if action.ActionIcon(c, lucide.X(), small(locales.QuitCancel())).Clicked() {
					m.gitTree.newTagOpen = false
					m.gitTree.newTagTarget = ""
				}
			})
		}

		if len(tags) == 0 {
			ui.Text(c, locales.GitTreeTagsEmpty()).FontSize(11).TextColor(tk.TextDescription)
			return
		}

		q := strings.ToLower(strings.TrimSpace(m.gitTree.query))
		ui.Scroll(c).MaxHeight(subListMaxH).Gap(2).Children(func() {
			for _, t := range tags {
				if q != "" && !strings.Contains(strings.ToLower(t.Name), q) && !strings.Contains(strings.ToLower(t.Subject), q) {
					continue
				}
				m.gitTagRow(c, tk, s.ID, t)
			}
		})
	})
}

func (m *Model) gitTagRow(c *ui.Context, tk *theme.Tokens, sessionID string, t gitMergedTag) {
	wrapper := ui.Row(c.Key(gitTagKey(t.Name))).Padding(2, 4).Gap(4).AlignItems(ui.Center).
		Radius(tk.BorderRadiusSM).Background(tk.BgElevated)
	wrapper.Children(func() {
		btn := ui.ButtonBase(c).Label(t.Name).Row().Grow(1).MinWidth(0).Gap(5).Padding(2, 4).
			AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
		if btn.Hovered() {
			btn.Background(tk.FillTertiary)
		}
		btn.Children(func() {
			ui.Icon(c, lucide.Tag()).FontSize(11).TextColor(tk.WarningText).Shrink(0)
			ui.Text(c, t.Name).Font("monospace").FontSize(11).FontWeight(500).TextColor(tk.Text).SingleLine().Shrink(1).MinWidth(0)
			switch {
			case t.Local && !t.Remote && m.gitTree.remoteTagsLoaded:
				display.Tag(c, locales.GitTreeTagLocal(), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
			case !t.Local && t.Remote:
				display.Tag(c, locales.GitTreeTagRemoteOnly(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
			case t.Local && t.Remote:
				display.Tag(c, locales.GitTreeTagSynced(), display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
			}
			ui.Spacer(c)
			if t.Hash != "" {
				ui.Text(c, t.Hash).Font("monospace").FontSize(10).TextColor(tk.TextDescription).SingleLine().Shrink(0)
			}
		})
		if btn.Clicked() && t.Local && t.Hash != "" {
			m.selectGitCommit(sessionID, t.Hash)
		}

		if t.Local && (!t.Remote || !m.gitTree.remoteTagsLoaded) {
			if action.ActionIcon(c, lucide.ArrowUp(), small(locales.GitTreeTagPush())).
				Label(locales.GitTreeTagPush() + " " + t.Name).Disabled(m.gitTree.busy).Clicked() {
				name := t.Name
				m.runGitTagOp(sessionID, locales.GitTreeTagPushed(name), func() error {
					return m.core.PushTag(sessionID, name)
				})
			}
		} else if !t.Local && t.Remote {
			if action.ActionIcon(c, lucide.CloudDownload(), small(locales.GitTreeFetch())).
				Label(locales.GitTreeFetch() + " " + t.Name).Disabled(m.gitTree.busy).Clicked() {
				m.runGitTagOp(sessionID, locales.GitTreeFetched(), func() error {
					return m.core.FetchGit(sessionID)
				})
			}
		}
	})

	var items []overlay.MenuItem
	if t.Local {
		items = append(items, overlay.MenuItem{
			Key: "push", Label: locales.GitTreeTagPush(), Icon: lucide.ArrowUp(), Disabled: m.gitTree.busy,
		})
	} else {
		items = append(items, overlay.MenuItem{
			Key: "fetch", Label: locales.GitTreeFetch(), Icon: lucide.CloudDownload(), Disabled: m.gitTree.busy,
		})
	}
	items = append(items, overlay.MenuItem{
		Key: "copy", Label: locales.GitTreeTagCopy(t.Name), Icon: lucide.Copy(),
	})
	if t.Local || t.Remote {
		items = append(items, overlay.MenuItem{Divider: true})
	}
	if t.Local {
		items = append(items, overlay.MenuItem{
			Key: "delete-local", Label: locales.GitTreeTagDeleteLocal(), Icon: lucide.Trash2(), Danger: true, Disabled: m.gitTree.busy,
		})
	}
	if t.Remote {
		items = append(items, overlay.MenuItem{
			Key: "delete-remote", Label: locales.GitTreeTagDeleteRemote(), Icon: lucide.Trash2(), Danger: true, Disabled: m.gitTree.busy,
		})
	}

	switch overlay.ContextMenu(c.Key(gitTagKey("ctx:"+t.Name)), wrapper, overlay.DropdownMenuProps{Items: items}) {
	case "push":
		name := t.Name
		m.runGitTagOp(sessionID, locales.GitTreeTagPushed(name), func() error {
			return m.core.PushTag(sessionID, name)
		})
	case "fetch":
		m.runGitTagOp(sessionID, locales.GitTreeFetched(), func() error {
			return m.core.FetchGit(sessionID)
		})
	case "copy":
		c.WriteClipboard(t.Name)
	case "delete-local":
		name := t.Name
		m.runGitTagOp(sessionID, locales.GitTreeTagDeleted(name), func() error {
			return m.core.DeleteTag(sessionID, name, false)
		})
	case "delete-remote":
		m.gitTree.danger = gitDangerConfirm{kind: "delete-remote-tag", target: t.Name}
	}
}

func (m *Model) runGitTagOp(sessionID, successMsg string, op func() error) {
	m.runGitBranchOp(sessionID, successMsg, func() error {
		err := op()
		if err == nil {
			m.toMain(m.post, func() { m.loadRemoteTags(sessionID) })
		}
		return err
	})
}

package view

import (
	"log/slog"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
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
	gen := m.gitTree.remoteTagsGen
	apply := func(list gitx.RemoteTagList, err error) {
		if !m.gitTree.open || m.gitTree.sessionID != sessionID || m.gitTree.remoteTagsGen != gen {
			return
		}
		if err != nil {
			slog.Debug("loading remote git tags failed", "session", sessionID, "error", err)
			return
		}
		m.gitTree.remoteName = list.Remote
		m.gitTree.remoteTags = list.Tags
		m.gitTree.remoteTagsLoaded = true
	}
	if m.post == nil {
		list, err := m.core.RemoteTags(sessionID)
		apply(list, err)
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		list, err := core.RemoteTags(sessionID)
		m.toMain(post, func() { apply(list, err) })
	})
}

// invalidateRemoteTags forgets the listed remote tags, and drops any
// answer still on its way, until they are listed again.
func (m *Model) invalidateRemoteTags() {
	m.gitTree.remoteTagsGen++
	m.gitTree.remoteName = ""
	m.gitTree.remoteTags = nil
	m.gitTree.remoteTagsLoaded = false
}

// localTagRef is the local tag name as listed, for pushing it to the
// remote shown: pinned to the object the listed tag names.
func (m *Model) localTagRef(name string) gitx.TagRef {
	ref := gitx.TagRef{Remote: m.gitTree.remoteName, Name: name}
	for _, t := range m.gitTree.tree.Tags {
		if t.Name == name {
			ref.Object = t.Object
			break
		}
	}
	return ref
}

// remoteTagRef is the tag name as listed on the remote shown, pinned to
// the object the remote's tag named; Object is empty when it is not listed.
func (m *Model) remoteTagRef(name string) gitx.TagRef {
	ref := gitx.TagRef{Name: name}
	if m.gitTree.remoteTagsLoaded {
		ref.Remote = m.gitTree.remoteName
		ref.Object = m.gitTree.remoteTags[name].Object
	}
	return ref
}

func shortHash(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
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
				Hash:   shortHash(m.gitTree.remoteTags[name].Commit),
				Local:  false,
				Remote: true,
			})
		}
	}
	return out
}

func (m *Model) openCreateTag(targetHash, subject string) {
	m.gitTree.newTagOpen = true
	m.gitTree.newTagTarget = targetHash
	m.gitTree.newTagSubject = subject
	m.gitTree.newTagName = ""
	m.gitTree.newTagMsg = ""
}

func (m *Model) closeCreateTag() {
	m.gitTree.newTagOpen = false
	m.gitTree.newTagTarget = ""
	m.gitTree.newTagSubject = ""
	m.gitTree.newTagName = ""
	m.gitTree.newTagMsg = ""
}

// gitTreeCreateTagCard renders a prominent Create Tag form banner at the top of
// the Git Tree modal (opened from right-clicking any commit or the Tags "+" button).
func (m *Model) gitTreeCreateTagCard(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	targetLabel := "HEAD"
	if m.gitTree.newTagTarget != "" {
		targetLabel = m.gitTree.newTagTarget
	}
	namePlaceholder := locales.GitTreeTagNew()
	if m.gitTree.newTagTarget != "" {
		namePlaceholder = locales.GitTreeTagNewAt(m.gitTree.newTagTarget)
	}

	ui.Column(c).Padding(10, 12).Gap(8).Radius(tk.BorderRadius).
		Background(tk.BgElevated).Border(1, tk.PrimaryBorder).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Tag()).FontSize(14).TextColor(tk.WarningText).Shrink(0)
			ui.Text(c, locales.GitTreeTagCreate()+" · "+targetLabel).FontSize(12).FontWeight(600).TextColor(tk.Text).Shrink(0)
			if m.gitTree.newTagSubject != "" {
				ui.Text(c, m.gitTree.newTagSubject).Grow(1).MinWidth(0).FontSize(11).TextColor(tk.TextDescription).SingleLine()
			} else {
				ui.Spacer(c)
			}
			// Optional toggle to push immediately after creating.
			pushToggle := ui.ButtonBase(c).Label(locales.GitTreeTagPushAfterCreate()).
				Row().Gap(4).Padding(2, 8).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer).Shrink(0)
			if m.gitTree.newTagPush {
				pushToggle.Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder)
			} else {
				pushToggle.Background(tk.FillQuaternary).Border(1, tk.BorderSecondary)
			}
			pushToggle.Children(func() {
				if m.gitTree.newTagPush {
					ui.Icon(c, lucide.Check()).FontSize(11).TextColor(tk.Primary).Shrink(0)
				}
				col := tk.TextSecondary
				if m.gitTree.newTagPush {
					col = tk.Primary
				}
				ui.Text(c, locales.GitTreeTagPushAfterCreate()).FontSize(11).FontWeight(500).TextColor(col).SingleLine()
			})
			if pushToggle.Clicked() {
				m.gitTree.newTagPush = !m.gitTree.newTagPush
			}
			if action.ActionIcon(c, lucide.X(), small(locales.QuitCancel())).Clicked() {
				m.closeCreateTag()
			}
		})

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Width(200).Shrink(0).Children(func() {
				field.Input(c, &m.gitTree.newTagName, field.InputProps{
					Placeholder: namePlaceholder,
					Size:        theme.Small,
					Variant:     field.InputFilled,
				}).Label(locales.GitTreeTagNew())
			})
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				field.Input(c, &m.gitTree.newTagMsg, field.InputProps{
					Placeholder: locales.GitTreeTagMessage(),
					Size:        theme.Small,
					Variant:     field.InputFilled,
				}).Label(locales.GitTreeTagMessage())
			})
			tagName := strings.TrimSpace(m.gitTree.newTagName)
			canCreate := tagName != "" && !m.gitTree.busy
			if action.Button(c, locales.GitTreeTagCreate(), action.ButtonProps{
				Variant: action.Primary,
				Size:    theme.Small,
			}).Disabled(!canCreate).Shrink(0).Clicked() {
				target := m.gitTree.newTagTarget
				msg := strings.TrimSpace(m.gitTree.newTagMsg)
				pushAfter := m.gitTree.newTagPush
				remoteName := m.gitTree.remoteName
				m.closeCreateTag()
				toastMsg := locales.GitTreeTagCreated(tagName)
				if pushAfter {
					toastMsg = locales.GitTreeTagCreatedAndPushed(tagName)
				}
				m.runGitTagOp(s.ID, toastMsg, func() error {
					if err := m.core.CreateTag(s.ID, tagName, target, msg); err != nil {
						return err
					}
					if pushAfter {
						return m.core.PushTag(s.ID, gitx.TagRef{Remote: remoteName, Name: tagName})
					}
					return nil
				})
			}
		})
	})
}

// confirmDeleteRemoteTag asks to delete tag from the remote shown (and
// locally too when deleteBoth). The dialog, and the deletion it confirms,
// stay bound to that remote and to the objects listed now, whatever the
// checkout or the tags do meanwhile. A tag not listed on a loaded remote
// cannot be deleted from it.
func (m *Model) confirmDeleteRemoteTag(sessionID, tag string, deleteBoth bool) {
	remote := m.remoteTagRef(tag)
	if remote.Remote == "" || remote.Object == "" {
		m.toast(feedback.ToastProps{Title: locales.GitTreeActionFailed(), Description: gitx.ErrTagChanged.Error(), Type: feedback.ToastError})
		return
	}
	m.gitTree.tagDeleteConfirm = gitTagDeleteConfirm{
		open:       true,
		sessionID:  sessionID,
		tag:        tag,
		deleteBoth: deleteBoth,
		remote:     remote,
		local:      m.localTagRef(tag),
	}
}

// gitTagDeleteConfirmModal presents a dedicated confirmation modal on top of
// the Git Tree modal before deleting a remote tag (or both local & remote).
func (m *Model) gitTagDeleteConfirmModal(c *ui.Context, tk *theme.Tokens) {
	cur := linger(m, "tagDeleteConfirm", m.gitTree.tagDeleteConfirm, m.gitTree.tagDeleteConfirm.open)
	yes := feedback.Modal(c, &m.gitTree.tagDeleteConfirm.open, feedback.ModalProps{
		Title:      locales.GitTreeTagDeleteModalTitle(),
		Width:      440,
		OkText:     locales.GitTreeTagDeleteConfirmOk(),
		CancelText: locales.QuitCancel(),
	}, func() {
		ui.Column(c).Gap(10).Children(func() {
			ui.Row(c).Padding(8, 10).Gap(8).AlignItems(ui.Center).Radius(tk.BorderRadius).
				Background(tk.ErrorBg).Border(1, tk.ErrorBorder).Children(func() {
				ui.Icon(c, lucide.TriangleAlert()).FontSize(16).TextColor(tk.ErrorText).Shrink(0)
				ui.Text(c, cur.tag).Font("monospace").FontSize(12).FontWeight(600).TextColor(tk.ErrorText).SingleLine().Shrink(1).MinWidth(0)
				if cur.remote.Remote != "" {
					display.Tag(c, cur.remote.Remote, display.TagProps{Size: theme.Small}).Shrink(0)
				}
			})
			desc := locales.GitTreeTagConfirmDeleteRemote(cur.tag)
			if cur.deleteBoth {
				desc = locales.GitTreeTagConfirmDeleteBoth(cur.tag)
			}
			ui.Text(c, desc).FontSize(13).TextColor(tk.TextSecondary)
		})
	})
	if !yes || cur.tag == "" {
		return
	}
	sid, tag, both := cur.sessionID, cur.tag, cur.deleteBoth
	remote, local := cur.remote, cur.local
	if both {
		m.runGitTagOp(sid, locales.GitTreeTagDeletedBoth(tag), func() error {
			if err := m.core.DeleteTag(sid, remote, true); err != nil {
				return err
			}
			return m.core.DeleteTag(sid, local, false)
		})
		return
	}
	m.runGitTagOp(sid, locales.GitTreeTagDeleted(tag), func() error {
		return m.core.DeleteTag(sid, remote, true)
	})
}

func (m *Model) gitTreeTagsSection(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, subListMaxH float32) {
	tags := m.mergedGitTags()
	unpushed := m.unpushedLocalTags()
	q := strings.ToLower(strings.TrimSpace(m.gitTree.tagQuery))
	var filtered []gitMergedTag
	for _, t := range tags {
		if q != "" &&
			!strings.Contains(strings.ToLower(t.Name), q) &&
			!strings.Contains(strings.ToLower(t.Subject), q) &&
			!strings.Contains(strings.ToLower(t.Hash), q) {
			continue
		}
		filtered = append(filtered, t)
	}

	ui.Column(c).Shrink(0).Padding(8).Gap(5).
		Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Tag()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
			ui.Text(c, locales.GitTreeTags()).Grow(1).FontSize(12).FontWeight(600).TextColor(tk.Text)
			if len(tags) > 0 {
				countText := strconv.Itoa(len(tags))
				if q != "" {
					countText = strconv.Itoa(len(filtered)) + "/" + countText
				}
				ui.Text(c, countText).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
			}
			if len(unpushed) > 0 {
				if action.ActionIcon(c, lucide.ArrowUp(), small(locales.GitTreeTagPushAll())).
					Label(locales.GitTreeTagPushAll()).Disabled(m.gitTree.busy).Clicked() {
					refs := m.tagRefs(unpushed)
					m.runGitTagOp(s.ID, locales.GitTreeTagPushedAll(), func() error {
						return m.core.PushTags(s.ID, refs)
					})
				}
			}
			if action.ActionIcon(c, lucide.Plus(), small(locales.GitTreeTagNew())).
				Label(locales.GitTreeTagNew()).Disabled(m.gitTree.busy).Clicked() {
				if m.gitTree.newTagOpen && m.gitTree.newTagTarget == "" {
					m.closeCreateTag()
				} else {
					m.openCreateTag("", "")
				}
			}
		})

		if len(tags) == 0 {
			ui.Text(c, locales.GitTreeTagsEmpty()).FontSize(11).TextColor(tk.TextDescription)
			return
		}

		field.Input(c, &m.gitTree.tagQuery, field.InputProps{
			Placeholder: locales.GitTreeTagSearch(),
			Size:        theme.Small,
			Variant:     field.InputFilled,
		}).Label(locales.GitTreeTagSearch())

		if len(filtered) == 0 {
			ui.Text(c, locales.GitTreeTagNoMatch()).FontSize(11).TextColor(tk.TextDescription)
			return
		}

		ui.Scroll(c).MaxHeight(subListMaxH).Gap(2).Children(func() {
			for _, t := range filtered {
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
				ref := m.localTagRef(t.Name)
				m.runGitTagOp(sessionID, locales.GitTreeTagPushed(ref.Name), func() error {
					return m.core.PushTag(sessionID, ref)
				})
			}
		} else if !t.Local && t.Remote {
			if action.ActionIcon(c, lucide.CloudDownload(), small(locales.GitTreeFetch())).
				Label(locales.GitTreeFetch() + " " + t.Name).Disabled(m.gitTree.busy).Clicked() {
				ref := m.remoteTagRef(t.Name)
				m.runGitTagOp(sessionID, locales.GitTreeFetched(), func() error {
					return m.core.FetchTag(sessionID, ref)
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
	// Deleting from the remote needs the remote's own listing: the dialog
	// names that remote and the deletion is bound to the object it lists.
	canDeleteRemote := t.Remote && m.gitTree.remoteTagsLoaded
	if t.Local || canDeleteRemote {
		items = append(items, overlay.MenuItem{Divider: true})
	}
	if t.Local {
		items = append(items, overlay.MenuItem{
			Key: "delete-local", Label: locales.GitTreeTagDeleteLocal(), Icon: lucide.Trash2(), Danger: true, Disabled: m.gitTree.busy,
		})
	}
	if canDeleteRemote {
		items = append(items, overlay.MenuItem{
			Key: "delete-remote", Label: locales.GitTreeTagDeleteRemote(), Icon: lucide.Trash2(), Danger: true, Disabled: m.gitTree.busy,
		})
	}
	if t.Local && canDeleteRemote {
		items = append(items, overlay.MenuItem{
			Key: "delete-both", Label: locales.GitTreeTagDeleteBoth(), Icon: lucide.Trash2(), Danger: true, Disabled: m.gitTree.busy,
		})
	}

	switch overlay.ContextMenu(c.Key(gitTagKey("ctx:"+t.Name)), wrapper, overlay.DropdownMenuProps{Items: items}) {
	case "push":
		ref := m.localTagRef(t.Name)
		m.runGitTagOp(sessionID, locales.GitTreeTagPushed(ref.Name), func() error {
			return m.core.PushTag(sessionID, ref)
		})
	case "fetch":
		ref := m.remoteTagRef(t.Name)
		m.runGitTagOp(sessionID, locales.GitTreeFetched(), func() error {
			return m.core.FetchTag(sessionID, ref)
		})
	case "copy":
		c.WriteClipboard(t.Name)
	case "delete-local":
		ref := m.localTagRef(t.Name)
		m.runGitTagOp(sessionID, locales.GitTreeTagDeleted(ref.Name), func() error {
			return m.core.DeleteTag(sessionID, ref, false)
		})
	case "delete-remote":
		m.confirmDeleteRemoteTag(sessionID, t.Name, false)
	case "delete-both":
		m.confirmDeleteRemoteTag(sessionID, t.Name, true)
	}
}

// tagRefs is tags as listed, for pushing them to the remote shown, each
// pinned to the object it names.
func (m *Model) tagRefs(tags []gitx.TagInfo) []gitx.TagRef {
	refs := make([]gitx.TagRef, 0, len(tags))
	for _, t := range tags {
		refs = append(refs, gitx.TagRef{Remote: m.gitTree.remoteName, Name: t.Name, Object: t.Object})
	}
	return refs
}

func (m *Model) runGitTagOp(sessionID, successMsg string, op func() error) {
	post := m.post
	m.runGitBranchOp(sessionID, successMsg, func() error {
		err := op()
		if err == nil {
			m.toMain(post, func() { m.loadRemoteTags(sessionID) })
		}
		return err
	})
}

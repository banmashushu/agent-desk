package view

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/locales"
)

type helperKey string

type helperState struct {
	sessions map[string]string // project cwd -> read-only helper session ID
	draft    string
	sending  bool
}

// panelHelperSection renders a context-isolated read-only side-helper chat
// right inside the right inspector panel. Replies can be quoted into the main
// session's composer in one click without polluting the main session's history.
func (m *Model) panelHelperSection(c *ui.Context, tk *theme.Tokens, mainSnap agent.Snapshot) {
	cwd := filepath.Clean(mainSnap.Cwd)
	if mainSnap.Cwd == "" {
		cwd = m.home
	}
	helperID := m.helper.sessions[cwd]
	helperSnap, hasHelper := m.session(helperID)

	ui.Column(c).Fill().Padding(10).Gap(8).Children(func() {
		// Compact header + Reset + Explain Changes quick button.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, lucide.Sparkles()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.HelperTitle()).Grow(1).FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
			display.Tag(c, locales.DiscussionReadOnlyBadge(), display.TagProps{Size: theme.Small}).Shrink(0)
			if hasHelper {
				if action.ActionIcon(c.Key(helperKey("reset")), lucide.RotateCcw(), small(locales.HelperReset())).
					Label(locales.HelperReset()).Clicked() {
					if helperSnap.AtWork() {
						_ = m.core.Interrupt(helperID)
					}
					_ = m.core.Archive(helperID)
					delete(m.helper.sessions, cwd)
					m.Refresh()
				}
			}
		})

		// Quick action chip: "Explain changes" if the main session has modified files.
		if res := m.core.Changes(mainSnap); res.State == changes.Ready && len(res.Changes.Files) > 0 {
			if action.Button(c.Key(helperKey("explain-diff")), locales.HelperExplainDiff(), action.ButtonProps{
				Size: theme.Small,
			}).AlignSelf(ui.Start).Disabled(m.helper.sending || (hasHelper && helperSnap.AtWork())).Clicked() {
				var files []string
				for i, f := range res.Changes.Files {
					if i >= 12 {
						break
					}
					files = append(files, f.Path)
				}
				m.sendHelperPrompt(mainSnap, cwd, "Briefly explain the purpose and potential risks of the current workspace changes in: "+strings.Join(files, ", "))
			}
		}

		// Messages area.
		ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Gap(8).Children(func() {
			if !hasHelper || len(helperSnap.Items) == 0 {
				ui.Box(c).Padding(12, 8).Children(func() {
					ui.Text(c, locales.HelperEmpty()).FontSize(12).TextColor(tk.TextDescription)
				})
				return
			}
			for _, it := range helperSnap.Items {
				switch it.Kind {
				case agent.ItemUser:
					ui.Box(c.Key(helperKey("u:"+it.ID))).Padding(7, 10).Radius(tk.BorderRadius).
						Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder).Children(func() {
						ui.Text(c, it.Text).FontSize(12).TextColor(tk.Text)
					})
				case agent.ItemAgent:
					if strings.TrimSpace(it.Text) == "" {
						continue
					}
					replyText := it.Text
					ui.Column(c.Key(helperKey("a:"+it.ID))).Padding(8, 10).Gap(6).Radius(tk.BorderRadius).
						Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
						ui.Text(c, replyText).FontSize(12).LineHeight(1.5).TextColor(tk.Text).Selectable()
						if mainSnap.ID != "" {
							ui.Row(c).Justify(ui.End).Children(func() {
								if action.Button(c.Key(helperKey("qt:"+it.ID)), locales.HelperQuoteToMain(), action.ButtonProps{
									Size: theme.Small, Variant: action.Text,
								}).Clicked() {
									m.quoteIntoComposer(mainSnap.ID, replyText)
								}
							})
						}
					})
				}
			}
			if hasHelper && helperSnap.AtWork() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(2, 4).Children(func() {
					spinningStepIcon(c, lucide.LoaderCircle(), 12, tk.Primary)
					ui.Text(c, locales.WorkingPhaseProcessing()).FontSize(11).TextColor(tk.PrimaryText)
				})
			}
		})

		// Compact bottom input row.
		busy := m.helper.sending || (hasHelper && helperSnap.AtWork())
		ui.Row(c).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				field.Input(c.Key(helperKey("input")), &m.helper.draft, field.InputProps{
					Size:        theme.Small,
					Placeholder: locales.HelperPlaceholder(),
				}).Label(locales.HelperPlaceholder())
			})
			if action.Button(c.Key(helperKey("send")), locales.DiscussionSend(), action.ButtonProps{
				Size: theme.Small, Variant: action.Primary,
			}).Label(locales.HelperTitle()+" "+locales.DiscussionSend()).Disabled(busy || strings.TrimSpace(m.helper.draft) == "").Shrink(0).Clicked() {
				prompt := strings.TrimSpace(m.helper.draft)
				m.helper.draft = ""
				m.sendHelperPrompt(mainSnap, cwd, prompt)
			}
		})
	})
}

func (m *Model) sendHelperPrompt(mainSnap agent.Snapshot, cwd, prompt string) {
	if strings.TrimSpace(prompt) == "" || m.helper.sending {
		return
	}
	if m.helper.sessions == nil {
		m.helper.sessions = map[string]string{}
	}
	existingID := m.helper.sessions[cwd]
	_, exists := m.session(existingID)
	prov := mainSnap.Provider
	if prov == "" {
		if ps := m.core.Providers(); len(ps) > 0 {
			prov = ps[0]
		} else {
			prov = agent.Claude
		}
	}
	var perm agent.Permission
	if !exists || existingID == "" {
		var err error
		perm, err = strictPermissionWithin(prov, agent.PermissionPlan)
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.PermissionFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
	}
	m.helper.sending = true
	run := func() (string, error) {
		id := existingID
		if !exists || id == "" {
			var err error
			id, err = m.core.NewSession(app.NewSessionRequest{
				Provider:   prov,
				Cwd:        cwd,
				Permission: perm,
			})
			if err != nil {
				return "", err
			}
			_ = m.core.Rename(id, fmt.Sprintf("Helper · %s", filepath.Base(cwd)))
		}
		if err := m.core.Send(id, prompt); err != nil {
			return id, err
		}
		return id, nil
	}
	finish := func(id string, err error) {
		m.helper.sending = false
		if id != "" {
			m.helper.sessions[cwd] = id
		}
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		m.Refresh()
	}
	if m.post == nil {
		id, err := run()
		finish(id, err)
		return
	}
	post := m.post
	m.background(func() {
		id, err := run()
		post(func() { finish(id, err) })
	})
}

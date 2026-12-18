package view

import (
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

type squadKey string

type squadsPageState struct {
	open           bool
	tab            int // 0 = Profiles, 1 = Squads
	selectedSquad  string
	launchPrompts  map[string]string
	launchCwd      string
	pickingCwd     bool
	launching      bool
	editingProfile bool
	profileDraft   config.AgentProfile
	editingSquad   bool
	squadDraft     config.Squad
}

// SetProfilesStore attaches the persistent Agent Profiles & Squads store.
func (m *Model) SetProfilesStore(st *config.ProfilesStore) {
	m.profilesStore = st
}

func (m *Model) profiles() *config.ProfilesStore {
	if m.profilesStore == nil {
		m.profilesStore = config.NewMemoryProfilesStore()
	}
	return m.profilesStore
}

// OpenSquads opens the Agent Profiles & Feature Delivery Squads workspace page.
func (m *Model) OpenSquads() {
	m.showSession()
	cwd := m.lastCwd
	if s, ok := m.Selected(); ok && projectOf(s) != "" {
		cwd = projectOf(s)
	}
	if cwd == "" {
		cwd = m.home
	}
	m.squads.open = true
	m.squads.launchCwd = cwd
	if m.squads.selectedSquad == "" {
		if list := m.profiles().Squads(); len(list) > 0 {
			m.squads.selectedSquad = list[0].ID
		}
	}
}

func (m *Model) squadsPage(c *ui.Context, tk *theme.Tokens) {
	edge := tk.Border
	if tk.Dark {
		edge = tk.BorderSecondary
	}
	ui.Box(c).Grow(1).Basis(0).MinWidth(0).Padding(0, 8, 8, 0).Children(func() {
		ui.Column(c).Fill().Radius(tk.BorderRadiusLG).Background(tk.BgContainer).
			Border(1, edge).Clip().Children(func() {
			// Header with segmented tabs ("Agent Profiles" | "Squads").
			ui.Row(c).Shrink(0).Padding(12, 16).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, lucide.Users()).FontSize(16).TextColor(tk.Primary).Shrink(0)
				ui.Text(c, locales.SquadsTitle()).FontSize(tk.FontSizeLG).FontWeight(600).TextColor(tk.Text).SingleLine()
				ui.Row(c).Padding(3).Gap(3).Radius(tk.BorderRadiusSM + 2).Background(tk.FillQuaternary).Shrink(0).Children(func() {
					tabs := []struct {
						idx   int
						label string
					}{
						{0, locales.SquadsTabProfiles()},
						{1, locales.SquadsTabSquads()},
					}
					for _, tb := range tabs {
						active := m.squads.tab == tb.idx
						btn := ui.ButtonBase(c.Key(squadKey("tab:"+strconv.Itoa(tb.idx)))).Label(tb.label).
							Row().Height(24).Padding(0, 10).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
						if active {
							btn.Background(tk.BgContainer).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.06))
						} else if btn.Hovered() {
							btn.Background(tk.FillTertiary)
						}
						btn.Children(func() {
							col := tk.TextSecondary
							if active {
								col = tk.Text
							}
							t := ui.Text(c, tb.label).FontSize(12).TextColor(col).SingleLine()
							if active {
								t.FontWeight(600)
							}
						})
						if btn.Clicked() {
							m.squads.tab = tb.idx
						}
					}
				})
				ui.Spacer(c)
				if m.squads.tab == 0 {
					if action.Button(c.Key(squadKey("new-prof")), locales.SquadsNewProfile(), action.ButtonProps{
						Size: theme.Small, Variant: action.Primary,
					}).Shrink(0).Clicked() {
						providers := m.core.Providers()
						prov := agent.Claude
						if len(providers) > 0 {
							prov = providers[0]
						}
						m.squads.editingProfile = true
						m.squads.profileDraft = config.AgentProfile{
							Provider:   prov,
							Permission: agent.PermissionPlan,
						}
					}
				} else {
					if action.Button(c.Key(squadKey("new-sq")), locales.SquadsNewSquad(), action.ButtonProps{
						Size: theme.Small, Variant: action.Primary,
					}).Shrink(0).Clicked() {
						profs := m.profiles().Profiles()
						leadID := ""
						if len(profs) > 0 {
							leadID = profs[0].ID
						}
						m.squads.editingSquad = true
						m.squads.squadDraft = config.Squad{
							LeadProfileID: leadID,
							Worktree:      true,
						}
					}
				}
				if action.ActionIcon(c.Key(squadKey("close")), lucide.X(), small(locales.NewSessionCancel())).Clicked() {
					m.squads.open = false
				}
			})
			ui.Box(c).Height(1).Background(tk.BorderSecondary)

			ui.Scroll(c).Grow(1).Basis(0).Padding(18, 24).Children(func() {
				if m.squads.tab == 0 {
					m.squadsProfilesTab(c, tk)
				} else {
					m.squadsTeamsTab(c, tk)
				}
			})
		})
	})
}

func (m *Model) squadsProfilesTab(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).MaxWidth(780).Gap(12).Children(func() {
		if m.squads.editingProfile {
			m.profileEditorCard(c, tk)
		}
		for _, p := range m.profiles().Profiles() {
			prof := p
			ui.Column(c.Key(squadKey("prof:"+prof.ID))).Padding(12, 14).Gap(6).Radius(tk.BorderRadiusLG).
				Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					providerAvatar(c, tk, prof.Provider, agent.StatusIdle, 24)
					ui.Text(c, prof.Name).FontSize(tk.FontSize).FontWeight(600).TextColor(tk.Text).SingleLine()
					badge := locales.SquadsDevBadge()
					badgeCol := display.TagProcessing
					if prof.Permission == agent.PermissionPlan {
						badge = locales.SquadsReadOnlyBadge()
						badgeCol = display.TagWarning
					}
					display.Tag(c, badge, display.TagProps{Size: theme.Small, Color: badgeCol}).Shrink(0)
					ui.Text(c, providerName(prof.Provider)).FontSize(12).TextColor(tk.TextDescription).SingleLine()
					if strings.TrimSpace(prof.Model) != "" {
						display.Tag(c, strings.TrimSpace(prof.Model), display.TagProps{Size: theme.Small}).Shrink(0)
					}
					ui.Spacer(c)
					if action.Button(c.Key(squadKey("edit-p:"+prof.ID)), locales.SquadsEdit(), action.ButtonProps{
						Size: theme.Small, Variant: action.Text,
					}).Label(locales.SquadsEdit() + " " + prof.Name).Shrink(0).Clicked() {
						m.squads.editingProfile = true
						m.squads.profileDraft = prof
					}
					if !prof.Builtin {
						if action.ActionIcon(c.Key(squadKey("del-p:"+prof.ID)), lucide.Trash2(), small(locales.SquadsDelete())).Clicked() {
							_ = m.profiles().DeleteProfile(prof.ID)
						}
					}
				})
				if prof.Description != "" {
					ui.Text(c, prof.Description).FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary)
				}
				if prof.Instructions != "" {
					ui.Text(c, firstLine(prof.Instructions)).FontSize(11).TextColor(tk.TextTertiary).SingleLine()
				}
			})
		}
	})
}

func (m *Model) profileEditorCard(c *ui.Context, tk *theme.Tokens) {
	d := &m.squads.profileDraft
	providers := m.core.Providers()
	ui.Column(c.Key(squadKey("prof-editor"))).Padding(14).Gap(10).Radius(tk.BorderRadiusLG).
		Background(tk.FillQuaternary).Border(1, tk.PrimaryBorder).Children(func() {
		ui.Row(c).Gap(8).Children(func() {
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				formLabel(c, tk, locales.SquadsFieldName())
				field.Input(c.Key(squadKey("pe-name")), &d.Name, field.InputProps{Size: theme.Small}).Label(locales.SquadsFieldName())
			})
			ui.Column(c).Width(150).Gap(4).Children(func() {
				formLabel(c, tk, locales.SquadsFieldEngine())
				btn := ui.ButtonBase(c.Key(squadKey("pe-prov"))).Label(providerName(d.Provider)).
					Row().Height(28).Padding(0, 8).Gap(6).AlignItems(ui.Center).
					Radius(tk.BorderRadiusSM).Background(tk.BgContainer).Border(1, tk.BorderSecondary).Cursor(ui.CursorPointer)
				btn.Children(func() {
					ui.Text(c, providerName(d.Provider)).Grow(1).FontSize(12).TextColor(tk.Text).SingleLine()
					ui.Icon(c, lucide.ChevronDown()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
				})
				if btn.Clicked() && len(providers) > 0 {
					idx := 0
					for i, p := range providers {
						if p == d.Provider {
							idx = i
							break
						}
					}
					d.Provider = providers[(idx+1)%len(providers)]
				}
			})
			ui.Column(c).Width(140).Gap(4).Children(func() {
				formLabel(c, tk, locales.SquadsFieldPermission())
				perms := []agent.Permission{agent.PermissionPlan, agent.PermissionAsk, agent.PermissionEdit, agent.PermissionAuto}
				btn := ui.ButtonBase(c.Key(squadKey("pe-perm"))).Label(string(d.Permission)).
					Row().Height(28).Padding(0, 8).Gap(6).AlignItems(ui.Center).
					Radius(tk.BorderRadiusSM).Background(tk.BgContainer).Border(1, tk.BorderSecondary).Cursor(ui.CursorPointer)
				btn.Children(func() {
					ui.Text(c, string(d.Permission)).Grow(1).FontSize(12).TextColor(tk.Text).SingleLine()
					ui.Icon(c, lucide.ChevronDown()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
				})
				if btn.Clicked() {
					idx := 0
					for i, pm := range perms {
						if pm == d.Permission {
							idx = i
							break
						}
					}
					d.Permission = perms[(idx+1)%len(perms)]
				}
			})
		})
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.SquadsFieldModel())
			field.Input(c.Key(squadKey("pe-model")), &d.Model, field.InputProps{
				Size:        theme.Small,
				Placeholder: locales.SquadsModelPlaceholder(),
			}).Label("Profile model")
		})
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.SquadsFieldDesc())
			field.Input(c.Key(squadKey("pe-desc")), &d.Description, field.InputProps{Size: theme.Small}).Label(locales.SquadsFieldDesc())
		})
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.SquadsFieldInstructions())
			field.TextArea(c.Key(squadKey("pe-inst")), &d.Instructions, field.TextAreaProps{MinRows: 2, MaxRows: 6}).Label(locales.SquadsFieldInstructions())
		})
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if action.Button(c.Key(squadKey("pe-cancel")), locales.NewSessionCancel(), action.ButtonProps{Size: theme.Small}).Clicked() {
				m.squads.editingProfile = false
			}
			if action.Button(c.Key(squadKey("pe-save")), locales.SquadsSave(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
				draft := *d
				draft.Model = strings.TrimSpace(draft.Model)
				if saved, err := m.profiles().SaveProfile(draft); err == nil {
					m.squads.editingProfile = false
					m.toast(feedback.ToastProps{Title: locales.SquadsProfileSaved(saved.Name), Type: feedback.ToastSuccess})
				} else {
					m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
				}
			}
		})
	})
}

func (m *Model) squadsTeamsTab(c *ui.Context, tk *theme.Tokens) {
	squads := m.profiles().Squads()
	if strings.TrimSpace(m.squads.launchCwd) == "" {
		if s, ok := m.Selected(); ok && projectOf(s) != "" {
			m.squads.launchCwd = projectOf(s)
		} else if m.lastCwd != "" {
			m.squads.launchCwd = m.lastCwd
		} else if m.home != "" {
			m.squads.launchCwd = m.home
		}
	}
	ui.Column(c).MaxWidth(780).Gap(14).Children(func() {
		// Launch Folder selector bar so users always see and control where squads run.
		ui.Row(c.Key(squadKey("sq-launch-cwd-bar"))).Padding(10, 14).Gap(8).AlignItems(ui.Center).
			Radius(tk.BorderRadiusLG).Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
			ui.Icon(c, lucide.FolderOpen()).FontSize(14).TextColor(tk.TextSecondary).Shrink(0)
			ui.Text(c, locales.SquadsLaunchFolder()).FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).Shrink(0)
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				field.Input(c.Key(squadKey("sq-launch-cwd")), &m.squads.launchCwd, field.InputProps{
					Size:        theme.Small,
					Placeholder: m.home,
				}).Label("Squad launch folder")
			})
			if m.pickFolder != nil {
				if action.Button(c.Key(squadKey("sq-launch-cwd-pick")), locales.NewSessionChoose(), action.ButtonProps{
					Size: theme.Small,
				}).Label("Choose squad folder").Disabled(m.squads.pickingCwd).Shrink(0).Clicked() {
					m.chooseSquadLaunchFolder()
				}
			}
		})
		if m.squads.editingSquad {
			m.squadEditorCard(c, tk)
		}
		for _, sq := range squads {
			team := sq
			lead, hasLead := m.profiles().ProfileByID(team.LeadProfileID)
			ui.Column(c.Key(squadKey("sq:"+team.ID))).Padding(16).Gap(12).Radius(tk.BorderRadiusLG).
				Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, team.Name).FontSize(tk.FontSizeLG).FontWeight(600).TextColor(tk.Text).SingleLine()
						if team.Description != "" {
							ui.Text(c, team.Description).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
						}
					})
					if action.Button(c.Key(squadKey("edit-sq:"+team.ID)), locales.SquadsEdit(), action.ButtonProps{
						Size: theme.Small, Variant: action.Text,
					}).Label(locales.SquadsEdit() + " " + team.Name).Shrink(0).Clicked() {
						m.squads.editingSquad = true
						m.squads.squadDraft = team
					}
					if !team.Builtin {
						if action.ActionIcon(c.Key(squadKey("del-sq:"+team.ID)), lucide.Trash2(), small(locales.SquadsDelete())).Clicked() {
							_ = m.profiles().DeleteSquad(team.ID)
						}
					}
				})

				// Lead card (Antumi squad.png style).
				if hasLead {
					ui.Column(c).Gap(4).Children(func() {
						ui.Text(c, locales.SquadsLeadSection()).FontSize(12).FontWeight(600).TextColor(tk.TextSecondary)
						ui.Row(c).Padding(10, 12).Gap(10).AlignItems(ui.Center).Radius(tk.BorderRadius).
							Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
							providerAvatar(c, tk, lead.Provider, agent.StatusIdle, 24)
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Text(c, lead.Name).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
									display.Tag(c, locales.SquadsLeadBadge(), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
									ui.Text(c, providerName(lead.Provider)).FontSize(11).TextColor(tk.TextDescription).SingleLine()
								})
								if lead.Description != "" {
									ui.Text(c, lead.Description).FontSize(12).TextColor(tk.TextDescription).SingleLine()
								}
							})
						})
					})
				}

				// Members list.
				if len(team.MemberProfileIDs) > 0 {
					ui.Column(c).Gap(4).Children(func() {
						ui.Text(c, locales.SquadsMembersSection()+" ("+strconv.Itoa(len(team.MemberProfileIDs))+")").
							FontSize(12).FontWeight(600).TextColor(tk.TextSecondary)
						for _, mid := range team.MemberProfileIDs {
							mem, ok := m.profiles().ProfileByID(mid)
							if !ok {
								continue
							}
							ui.Row(c.Key(squadKey("sq-m:"+team.ID+":"+mid))).Padding(8, 12).Gap(10).AlignItems(ui.Center).
								Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.BgContainer).Children(func() {
								providerAvatar(c, tk, mem.Provider, agent.StatusIdle, 22)
								ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
									ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
										ui.Text(c, mem.Name).FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
										bLbl := locales.SquadsDevBadge()
										bCol := display.TagProcessing
										if mem.Permission == agent.PermissionPlan {
											bLbl = locales.SquadsReadOnlyBadge()
											bCol = display.TagWarning
										}
										display.Tag(c, bLbl, display.TagProps{Size: theme.Small, Color: bCol}).Shrink(0)
										ui.Text(c, providerName(mem.Provider)).FontSize(11).TextColor(tk.TextDescription).SingleLine()
									})
									if mem.Description != "" {
										ui.Text(c, mem.Description).FontSize(11).TextColor(tk.TextDescription).SingleLine()
									}
								})
							})
						}
					})
				}

				// Launch Squad composer bar.
				ui.Column(c).Gap(6).Padding(10, 12).Radius(tk.BorderRadius).Background(tk.FillQuaternary).
					Border(1, tk.BorderSecondary).Children(func() {
					ui.Text(c, locales.SquadsDirectiveSection()).FontSize(11).FontWeight(600).TextColor(tk.TextSecondary)
					if team.Directive != "" {
						ui.Text(c, team.Directive).FontSize(12).TextColor(tk.TextDescription)
					}
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if m.squads.launchPrompts == nil {
							m.squads.launchPrompts = map[string]string{}
						}
						promptVal := m.squads.launchPrompts[team.ID]
						ui.Box(c).Grow(1).MinWidth(0).Children(func() {
							field.Input(c.Key(squadKey("launch-in:"+team.ID)), &promptVal, field.InputProps{
								Size:        theme.Small,
								Placeholder: locales.SquadsLaunchPlaceholder(),
							}).Label(locales.SquadsLaunchPlaceholder())
						})
						m.squads.launchPrompts[team.ID] = promptVal
						if action.Button(c.Key(squadKey("launch-btn:"+team.ID)), locales.SquadsLaunch(), action.ButtonProps{
							Size: theme.Small, Variant: action.Primary,
						}).Disabled(m.squads.launching || strings.TrimSpace(promptVal) == "").Shrink(0).Clicked() {
							m.launchSquad(team)
						}
					})
				})
			})
		}
	})
}

func (m *Model) squadEditorCard(c *ui.Context, tk *theme.Tokens) {
	d := &m.squads.squadDraft
	profs := m.profiles().Profiles()
	ui.Column(c.Key(squadKey("sq-editor"))).Padding(14).Gap(10).Radius(tk.BorderRadiusLG).
		Background(tk.FillQuaternary).Border(1, tk.PrimaryBorder).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.SquadsFieldName())
			field.Input(c.Key(squadKey("se-name")), &d.Name, field.InputProps{Size: theme.Small}).Label(locales.SquadsFieldName())
		})
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.SquadsFieldDesc())
			field.Input(c.Key(squadKey("se-desc")), &d.Description, field.InputProps{Size: theme.Small}).Label(locales.SquadsFieldDesc())
		})
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.SquadsDirectiveSection())
			field.TextArea(c.Key(squadKey("se-dir")), &d.Directive, field.TextAreaProps{MinRows: 2, MaxRows: 5}).Label(locales.SquadsDirectiveSection())
		})
		// Lead Agent selector ("(None)" or any configured Agent Profile).
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.SquadsLeadSection())
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				noneVar := action.Default
				if d.LeadProfileID == "" {
					noneVar = action.Primary
				}
				if action.Button(c.Key(squadKey("se-lead:none")), locales.SquadsLeadNone(), action.ButtonProps{
					Size: theme.Small, Variant: noneVar,
				}).Label("Lead: " + locales.SquadsLeadNone()).Clicked() {
					d.LeadProfileID = ""
				}
				for _, p := range profs {
					prof := p
					v := action.Default
					if d.LeadProfileID == prof.ID {
						v = action.Primary
					}
					if action.Button(c.Key(squadKey("se-lead:"+prof.ID)), prof.Name, action.ButtonProps{
						Size: theme.Small, Variant: v,
					}).Label("Lead: " + prof.Name).Clicked() {
						d.LeadProfileID = prof.ID
					}
				}
			})
		})
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.SquadsMembersSection())
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				for _, p := range profs {
					profID := p.ID
					checked := slices.Contains(d.MemberProfileIDs, profID)
					cb := choice.Checkbox(c.Key(squadKey("se-m:"+profID)), &checked, p.Name, choice.CheckboxProps{})
					cb.OnClick(func() {
						if slices.Contains(d.MemberProfileIDs, profID) {
							d.MemberProfileIDs = slices.DeleteFunc(d.MemberProfileIDs, func(mid string) bool { return mid == profID })
						} else {
							d.MemberProfileIDs = append(d.MemberProfileIDs, profID)
						}
					})
				}
			})
		})
		choice.Checkbox(c.Key(squadKey("se-wt")), &d.Worktree, locales.ArenaIsolateWorktree(), choice.CheckboxProps{})
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if action.Button(c.Key(squadKey("se-cancel")), locales.NewSessionCancel(), action.ButtonProps{Size: theme.Small}).Clicked() {
				m.squads.editingSquad = false
			}
			if action.Button(c.Key(squadKey("se-save")), locales.SquadsSave(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
				if saved, err := m.profiles().SaveSquad(*d); err == nil {
					m.squads.editingSquad = false
					m.toast(feedback.ToastProps{Title: locales.SquadsSquadSaved(saved.Name), Type: feedback.ToastSuccess})
				} else {
					m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
				}
			}
		})
	})
}

func (m *Model) chooseSquadLaunchFolder() {
	if m.squads.pickingCwd || m.pickFolder == nil {
		return
	}
	if m.post == nil {
		path, err := m.pickFolder()
		if err != nil {
			slog.Warn("squad launch folder picker failed", "error", err)
			return
		}
		if path != "" {
			m.squads.launchCwd = path
		}
		return
	}
	m.squads.pickingCwd = true
	pick, post := m.pickFolder, m.post
	m.background(func() {
		path, err := pick()
		m.toMain(post, func() {
			m.squads.pickingCwd = false
			if err != nil {
				slog.Warn("squad launch folder picker failed", "error", err)
				return
			}
			if path != "" {
				m.squads.launchCwd = path
			}
		})
	})
}

func (m *Model) launchSquad(team config.Squad) {
	task := strings.TrimSpace(m.squads.launchPrompts[team.ID])
	if task == "" || m.squads.launching {
		return
	}
	cwd := strings.TrimSpace(m.squads.launchCwd)
	if cwd == "" {
		cwd = m.home
	}
	lead, ok := m.profiles().ProfileByID(team.LeadProfileID)
	if !ok {
		m.toast(feedback.ToastProps{
			Title:       locales.ComposerSendFailed(),
			Description: fmt.Sprintf("squad lead profile %q is missing; edit the squad to pick a valid lead", team.LeadProfileID),
			Type:        feedback.ToastError,
		})
		return
	}
	var roster strings.Builder
	for _, mid := range team.MemberProfileIDs {
		if mem, ok := m.profiles().ProfileByID(mid); ok {
			fmt.Fprintf(&roster, "- **%s** (%s, %s): %s\n", mem.Name, providerName(mem.Provider), mem.Permission, mem.Description)
		}
	}
	fullPrompt := fmt.Sprintf(
		"You are the Lead of Squad \"%s\".\n\nSquad Directive:\n%s\n\nAvailable Squad Members (delegate via create_agent when helpful):\n%s\nLead Instructions:\n%s\n\nUser Task:\n%s",
		team.Name, team.Directive, roster.String(), lead.Instructions, task,
	)

	envList, setupScript := m.projectAndAccountEnv(cwd, lead.Provider)
	m.squads.launching = true
	run := func() (string, error) {
		perm, err := strictPermissionWithin(lead.Provider, lead.Permission)
		if err != nil {
			return "", err
		}
		req := app.NewSessionRequest{
			Provider:    lead.Provider,
			Cwd:         cwd,
			Model:       lead.Model,
			Permission:  perm,
			Worktree:    team.Worktree,
			Env:         envList,
			SetupScript: setupScript,
		}
		id, err := m.core.NewSession(req)
		if err != nil && req.Worktree && isNonGitWorktreeErr(err) {
			req.Worktree = false
			id, err = m.core.NewSession(req)
		}
		if err != nil {
			return "", err
		}
		_ = m.core.Rename(id, fmt.Sprintf("Squad · %s", team.Name))
		if err := m.core.Send(id, fullPrompt); err != nil {
			slog.Warn("squad initial send failed", "squad", team.Name, "error", err)
			return id, err
		}
		return id, nil
	}
	finish := func(id string, err error) {
		m.squads.launching = false
		if err != nil {
			if id != "" {
				m.squads.open = false
				m.OpenSession(id)
			}
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		delete(m.squads.launchPrompts, team.ID)
		m.squads.open = false
		m.OpenSession(id)
		m.toast(feedback.ToastProps{Title: locales.SquadsLaunchedToast(team.Name), Type: feedback.ToastSuccess})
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

// profileCompletions returns matching custom & built-in Agent Profiles for @
// autocomplete, complete with their live engine quota badge.
func (m *Model) profileCompletions(query string) []completionItem {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []completionItem
	for _, p := range m.profiles().Profiles() {
		if q != "" &&
			!strings.Contains(strings.ToLower(p.Name), q) &&
			!strings.Contains(strings.ToLower(p.Description), q) {
			continue
		}
		qText, qHigh := m.providerQuotaBadge(p.Provider)
		desc := p.Description
		if desc == "" {
			desc = locales.DelegateTo(providerName(p.Provider))
		}
		out = append(out, completionItem{
			key:       "profile:" + p.ID,
			label:     "@" + p.Name,
			desc:      desc,
			badge:     locales.SquadsProfileTag(),
			icon:      lucide.Bot(),
			quotaText: qText,
			quotaHigh: qHigh,
			pick:      &composerTarget{profileID: p.ID},
		})
	}
	return out
}

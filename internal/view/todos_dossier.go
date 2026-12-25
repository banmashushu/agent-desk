package view

import (
	"fmt"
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

	"agent-desk/internal/config"
	"agent-desk/internal/dossier"
	"agent-desk/internal/todos"
	"agent-desk/locales"
)

type dossierKey string

const (
	dossierTabSources   = 0
	dossierTabFacts     = 1
	dossierTabArtifacts = 2
	dossierTabMemory    = 3
)

func (m *Model) todoDossierCard(c *ui.Context, tk *theme.Tokens, live todos.Item) {
	var (
		d      dossier.TaskDossier
		loaded bool
	)
	if id := strings.TrimSpace(live.DossierID); id != "" {
		if got, ok, err := m.dossiers().Get(id); err == nil && ok {
			d = got
			loaded = true
		}
	}

	activeArts := d.ActiveArtifacts()
	factCount := len(d.Facts.ConfirmedFacts) + len(d.Facts.Hypotheses) + len(d.Facts.Decisions)
	srcCount := len(d.Sources)
	memCount := len(d.MemoryCandidates)

	if m.todos.dossierOpenByID == nil {
		m.todos.dossierOpenByID = map[string]bool{}
	}
	expanded, explicit := m.todos.dossierOpenByID[live.ID]
	if !explicit && loaded && (len(activeArts) > 0 || len(d.Facts.Hypotheses) > 0 || len(d.Facts.Decisions) > 0 || memCount > 0 || srcCount > 1) {
		expanded = true
	}

	ui.Column(c.Key(dossierKey("card:"+live.ID))).Padding(10, 12).Gap(8).Radius(tk.BorderRadius).
		Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
		// Card header with live counts + expand/collapse button.
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Layers()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.TodosDossierTitle()).FontSize(12).FontWeight(600).TextColor(tk.Text).Shrink(0)
			if srcCount > 0 {
				display.Tag(c, locales.TodosDossierTabSources(strconv.Itoa(srcCount)), display.TagProps{Size: theme.Small})
			}
			if factCount > 0 {
				display.Tag(c, locales.TodosDossierTabFacts(strconv.Itoa(factCount)), display.TagProps{Size: theme.Small})
			}
			if len(activeArts) > 0 {
				display.Tag(c, locales.TodosDossierTabArtifacts(strconv.Itoa(len(activeArts))), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
			}
			if memCount > 0 {
				display.Tag(c, locales.TodosDossierTabMemory(strconv.Itoa(memCount)), display.TagProps{Size: theme.Small, Color: display.TagWarning})
			}
			ui.Spacer(c)
			toggleLabel := locales.TodosDossierExpand()
			if expanded {
				toggleLabel = locales.TodosDossierCollapse()
			}
			if action.Button(c.Key(dossierKey("toggle:"+live.ID)), toggleLabel, action.ButtonProps{
				Size: theme.Small,
			}).Clicked() {
				m.todos.dossierOpenByID[live.ID] = !expanded
			}
		})

		if !expanded {
			return
		}

		// Tab switcher: Sources | Facts & Decisions | Artifacts | Memory Candidates.
		if m.todos.dossierTabByID == nil {
			m.todos.dossierTabByID = map[string]int{}
		}
		curTab := m.todos.dossierTabByID[live.ID]
		ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
			tabs := []struct {
				idx   int
				label string
			}{
				{dossierTabSources, locales.TodosDossierTabSources(strconv.Itoa(srcCount))},
				{dossierTabFacts, locales.TodosDossierTabFacts(strconv.Itoa(factCount))},
				{dossierTabArtifacts, locales.TodosDossierTabArtifacts(strconv.Itoa(len(activeArts)))},
				{dossierTabMemory, locales.TodosDossierTabMemory(strconv.Itoa(memCount))},
			}
			for _, tb := range tabs {
				tIdx := tb.idx
				v := action.Default
				if curTab == tIdx {
					v = action.Primary
				}
				if action.Button(c.Key(dossierKey("tab:"+live.ID+":"+strconv.Itoa(tIdx))), tb.label, action.ButtonProps{
					Size:    theme.Small,
					Variant: v,
				}).Clicked() {
					m.todos.dossierTabByID[live.ID] = tIdx
				}
			}
		})

		switch curTab {
		case dossierTabSources:
			m.todoDossierSourcesTab(c, tk, live, d)
		case dossierTabFacts:
			m.todoDossierFactsTab(c, tk, live, d)
		case dossierTabArtifacts:
			m.todoDossierArtifactsTab(c, tk, live, d, activeArts)
		case dossierTabMemory:
			m.todoDossierMemoryTab(c, tk, live, d)
		}
	})
}

func (m *Model) todoDossierSourcesTab(c *ui.Context, tk *theme.Tokens, live todos.Item, d dossier.TaskDossier) {
	ui.Column(c).Gap(6).Children(func() {
		// Quick add external source URL.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				in := field.Input(c.Key(dossierKey("add-src-in:"+live.ID)), &m.todos.dossierNewSource, field.InputProps{
					Size:        theme.Small,
					Placeholder: locales.TodosDossierAddSourcePlaceholder(),
				}).Label(locales.TodosDossierAddSourcePlaceholder())
				if in.Submitted() && strings.TrimSpace(m.todos.dossierNewSource) != "" {
					m.addTodoDossierSource(live)
				}
			})
			if action.Button(c.Key(dossierKey("add-src-btn:"+live.ID)), locales.TodosDossierAddSourceBtn(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Disabled(strings.TrimSpace(m.todos.dossierNewSource) == "").Shrink(0).Clicked() {
				m.addTodoDossierSource(live)
			}
		})

		if len(d.Sources) == 0 {
			ui.Text(c, locales.TodosDossierSourcesEmpty()).FontSize(11.5).TextColor(tk.TextDescription)
			return
		}
		for _, src := range d.Sources {
			sr := src
			ui.Column(c.Key(dossierKey("src:"+live.ID+":"+sr.ID))).Padding(7, 9).Gap(4).
				Radius(tk.BorderRadiusSM).Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
				ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
					display.Tag(c, localizedDossierPlatform(sr.Platform), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
					title := strings.TrimSpace(sr.Title)
					if title == "" {
						title = sr.URI
					}
					ui.Text(c, title).Grow(1).MinWidth(0).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
					if sr.URI != "" {
						if action.Button(c.Key(dossierKey("open-src:"+sr.ID)), locales.TodosOpenLink(), action.ButtonProps{Size: theme.Small}).Clicked() {
							_ = m.openExternal(sr.URI)
						}
					}
					if m.intakeEngine != nil && len(d.Sources) > 1 {
						if action.Button(c.Key(dossierKey("split-src:"+sr.ID)), locales.TodosSplitSourceBtn(), action.ButtonProps{Size: theme.Small}).Clicked() {
							m.splitTodoSource(live.ID, sr.ID)
						}
					}
					if m.intakeEngine != nil {
						var targets []overlay.MenuItem
						for _, other := range m.todoStore().List() {
							if other.ID == live.ID || other.IsDone() {
								continue
							}
							targets = append(targets, overlay.MenuItem{Key: other.ID, Label: truncateSingleLine(other.Title, 36), Icon: lucide.Folder()})
						}
						if len(targets) > 0 {
							if m.todos.dossierMoveMenu == nil {
								m.todos.dossierMoveMenu = map[string]bool{}
							}
							open := m.todos.dossierMoveMenu[sr.ID]
							picked := overlay.DropdownMenu(c.Key(dossierKey("move-src:"+sr.ID)), &open, overlay.DropdownMenuProps{Items: targets}, func(el ui.Element) {
								el.Label(locales.TodosMoveSourceBtn()).Row().Gap(4).Padding(2, 7).Radius(tk.BorderRadiusSM).
									Border(1, tk.BorderSecondary).Background(tk.BgContainer).AlignItems(ui.Center).Cursor(ui.CursorPointer).Children(func() {
									ui.Text(c, locales.TodosMoveSourceBtn()).FontSize(11).TextColor(tk.TextSecondary)
									ui.Icon(c, lucide.ChevronDown()).FontSize(10).TextColor(tk.TextTertiary)
								})
							})
							m.todos.dossierMoveMenu[sr.ID] = open
							if picked != "" {
								m.moveTodoSource(live.ID, sr.ID, picked)
							}
						}
					}
					if action.ActionIcon(c.Key(dossierKey("rm-src:"+sr.ID)), lucide.Trash2(), small(locales.TodosDossierDismissBtn())).
						Label(locales.TodosDossierDismissBtn()).Clicked() {
						if d.ID != "" {
							_ = m.dossiers().RemoveSource(d.ID, sr.ID)
						}
					}
				})
				if sr.Summary != "" {
					ui.Text(c, sr.Summary).FontSize(11.5).TextColor(tk.TextSecondary)
				}
			})
		}
	})
}

func (m *Model) todoDossierFactsTab(c *ui.Context, tk *theme.Tokens, live todos.Item, d dossier.TaskDossier) {
	ui.Column(c).Gap(8).Children(func() {
		// Inline human decision lock input.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				in := field.Input(c.Key(dossierKey("add-dec-in:"+live.ID)), &m.todos.dossierNewDecision, field.InputProps{
					Size:        theme.Small,
					Placeholder: locales.TodosDossierAddDecisionPlaceholder(),
				}).Label(locales.TodosDossierAddDecisionPlaceholder())
				if in.Submitted() && strings.TrimSpace(m.todos.dossierNewDecision) != "" {
					m.addTodoDossierDecision(live)
				}
			})
			if action.Button(c.Key(dossierKey("add-dec-btn:"+live.ID)), locales.TodosDossierAddDecisionBtn(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Disabled(strings.TrimSpace(m.todos.dossierNewDecision) == "").Shrink(0).Clicked() {
				m.addTodoDossierDecision(live)
			}
		})

		if len(d.Facts.Decisions) == 0 && len(d.Facts.ConfirmedFacts) == 0 && len(d.Facts.Hypotheses) == 0 {
			ui.Text(c, locales.TodosDossierFactsEmpty()).FontSize(11.5).TextColor(tk.TextDescription)
			return
		}

		if len(d.Facts.Decisions) > 0 {
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, locales.TodosDossierDecisionsTitle()).FontSize(11).FontWeight(600).TextColor(tk.TextSecondary)
				for _, dec := range d.Facts.Decisions {
					ui.Row(c.Key(dossierKey("dec:"+dec.ID))).Padding(6, 8).Gap(6).AlignItems(ui.Center).
						Radius(tk.BorderRadiusSM).Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
						display.Tag(c, localizedDecisionAuthor(dec.DecidedBy), display.TagProps{Size: theme.Small, Color: display.TagSuccess})
						ui.Text(c, fmt.Sprintf("%s: %s", dec.Topic, dec.Decision)).Grow(1).MinWidth(0).FontSize(11.5).TextColor(tk.Text)
					})
				}
			})
		}

		if len(d.Facts.ConfirmedFacts) > 0 {
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, locales.TodosDossierConfirmedTitle()).FontSize(11).FontWeight(600).TextColor(tk.TextSecondary)
				for _, f := range d.Facts.ConfirmedFacts {
					ui.Row(c.Key(dossierKey("fact:"+f.ID))).Padding(6, 8).Gap(6).AlignItems(ui.Center).
						Radius(tk.BorderRadiusSM).Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
						ui.Icon(c, lucide.Check()).FontSize(12).TextColor(tk.SuccessText).Shrink(0)
						ui.Text(c, f.Statement).Grow(1).MinWidth(0).FontSize(11.5).TextColor(tk.Text)
					})
				}
			})
		}

		if len(d.Facts.Hypotheses) > 0 {
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, locales.TodosDossierHypothesesTitle()).FontSize(11).FontWeight(600).TextColor(tk.WarningText)
				for _, h := range d.Facts.Hypotheses {
					hyp := h
					ui.Column(c.Key(dossierKey("hyp:"+hyp.ID))).Padding(6, 8).Gap(5).
						Radius(tk.BorderRadiusSM).Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
						ui.Text(c, hyp.Statement).FontSize(11.5).TextColor(tk.Text)
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							if action.Button(c.Key(dossierKey("promote:"+hyp.ID)), locales.TodosDossierConfirmFactBtn(), action.ButtonProps{
								Size:    theme.Small,
								Variant: action.Primary,
							}).Clicked() {
								if d.ID != "" {
									_, _ = m.dossiers().PromoteHypothesis(d.ID, hyp.ID)
								}
							}
							if action.Button(c.Key(dossierKey("dismiss:"+hyp.ID)), locales.TodosDossierDismissBtn(), action.ButtonProps{
								Size: theme.Small,
							}).Clicked() {
								if d.ID != "" {
									_ = m.dossiers().DismissHypothesis(d.ID, hyp.ID)
								}
							}
						})
					})
				}
			})
		}
	})
}

func (m *Model) todoDossierArtifactsTab(c *ui.Context, tk *theme.Tokens, live todos.Item, d dossier.TaskDossier, activeArts []dossier.ArtifactRef) {
	if len(activeArts) == 0 {
		ui.Text(c, locales.TodosDossierArtifactsEmpty()).FontSize(11.5).TextColor(tk.TextDescription)
		return
	}
	if m.todos.dossierExpandedArt == nil {
		m.todos.dossierExpandedArt = map[string]bool{}
	}
	ui.Column(c).Gap(6).Children(func() {
		for _, art := range activeArts {
			a := art
			open := m.todos.dossierExpandedArt[a.ID]
			ui.Column(c.Key(dossierKey("art:"+live.ID+":"+a.ID))).Padding(7, 9).Gap(5).
				Radius(tk.BorderRadiusSM).Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
				ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
					display.Tag(c, localizedArtifactKind(a.Kind), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
					display.Tag(c, fmt.Sprintf("v%d", a.Revision), display.TagProps{Size: theme.Small})
					ui.Text(c, a.Title).Grow(1).MinWidth(0).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
					if (a.Kind == dossier.ArtifactReplyDraft || a.Kind == dossier.ArtifactTicketUpdate) && d.ID != "" {
						if action.Button(c.Key(dossierKey("art-reply:"+a.ID)), locales.TodosDossierUseAsReplyBtn(), action.ButtonProps{
							Size:    theme.Small,
							Variant: action.Primary,
						}).Clicked() {
							if body, _, err := m.dossiers().ReadArtifact(d.ID, a.ID); err == nil && strings.TrimSpace(body) != "" {
								if m.todos.replyDraftByID == nil {
									m.todos.replyDraftByID = map[string]string{}
								}
								m.todos.replyDraftText = strings.TrimSpace(body)
								m.todos.replyDraftByID[live.ID] = strings.TrimSpace(body)
							}
						}
					}
					if d.ID != "" {
						if action.Button(c.Key(dossierKey("art-copy:"+a.ID)), locales.TodosDossierCopyArtifactBtn(), action.ButtonProps{Size: theme.Small}).Clicked() {
							if body, _, err := m.dossiers().ReadArtifact(d.ID, a.ID); err == nil && strings.TrimSpace(body) != "" {
								c.WriteClipboard(strings.TrimSpace(body))
								m.toast(feedback.ToastProps{Title: locales.TodosCopiedReplyToast(), Type: feedback.ToastSuccess})
							}
						}
					}
					lbl := locales.TodosDossierShowFull()
					if open {
						lbl = locales.TodosDossierHideFull()
					}
					if action.Button(c.Key(dossierKey("art-toggle:"+a.ID)), lbl, action.ButtonProps{Size: theme.Small}).Clicked() {
						m.todos.dossierExpandedArt[a.ID] = !open
					}
				})
				if a.Summary != "" {
					ui.Text(c, a.Summary).FontSize(11.5).TextColor(tk.TextSecondary)
				}
				if open && d.ID != "" {
					if body, _, err := m.dossiers().ReadArtifact(d.ID, a.ID); err == nil && strings.TrimSpace(body) != "" {
						ui.Column(c).Padding(8, 10).Radius(tk.BorderRadiusSM).
							Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
							ui.Text(c, strings.TrimSpace(body)).Font("monospace").FontSize(11).TextColor(tk.Text).Selectable()
						})
					}
				}
			})
		}
	})
}

func (m *Model) todoDossierMemoryTab(c *ui.Context, tk *theme.Tokens, live todos.Item, d dossier.TaskDossier) {
	if len(d.MemoryCandidates) == 0 {
		ui.Text(c, locales.TodosDossierMemoryEmpty()).FontSize(11.5).TextColor(tk.TextDescription)
		return
	}
	ui.Column(c).Gap(6).Children(func() {
		for _, mc := range d.MemoryCandidates {
			cand := mc
			ui.Column(c.Key(dossierKey("mem:"+live.ID+":"+cand.ID))).Padding(7, 9).Gap(5).
				Radius(tk.BorderRadiusSM).Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
				ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
					display.Tag(c, string(cand.Category), display.TagProps{Size: theme.Small, Color: display.TagWarning})
					ui.Text(c, cand.Title).Grow(1).MinWidth(0).FontSize(12).FontWeight(500).TextColor(tk.Text)
					if cand.Accepted {
						display.Tag(c, locales.TodosDossierMemorySavedBadge(), display.TagProps{Size: theme.Small, Color: display.TagSuccess})
					} else {
						if action.Button(c.Key(dossierKey("accept-mem:"+cand.ID)), locales.TodosDossierAcceptMemoryBtn(), action.ButtonProps{
							Size:    theme.Small,
							Variant: action.Primary,
						}).Clicked() {
							m.acceptTodoDossierMemory(live, d, cand)
						}
					}
				})
				ui.Text(c, cand.Content).FontSize(11.5).TextColor(tk.TextSecondary)
			})
		}
	})
}

func (m *Model) addTodoDossierSource(live todos.Item) {
	raw := strings.TrimSpace(m.todos.dossierNewSource)
	if raw == "" {
		return
	}
	d, err := m.ensureTodoDossier(live)
	if err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	if _, err := m.dossiers().AddSource(d.ID, dossier.SourceRef{
		URI:      raw,
		Platform: dossier.InferSourcePlatform(raw),
	}); err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	m.todos.dossierNewSource = ""
}

func (m *Model) addTodoDossierDecision(live todos.Item) {
	text := strings.TrimSpace(m.todos.dossierNewDecision)
	if text == "" {
		return
	}
	d, err := m.ensureTodoDossier(live)
	if err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	if _, err := m.dossiers().AddDecision(d.ID, dossier.DecisionRecord{
		Topic:     "Constraint",
		Decision:  text,
		DecidedBy: "human",
	}); err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	m.todos.dossierNewDecision = ""
}

func (m *Model) acceptTodoDossierMemory(live todos.Item, d dossier.TaskDossier, cand dossier.MemoryCandidate) {
	if m.settings.hooks != nil && m.settings.hooks.Memories != nil {
		project := strings.TrimSpace(d.Workspace.ProjectDir)
		if project == "" {
			project = strings.TrimSpace(live.ProjectDir)
		}
		if project == "" {
			project = m.defaultTodoProjectDir()
		}
		if _, err := m.settings.hooks.Memories.Upsert(config.MemoryEntry{
			Project:  project,
			Category: cand.Category,
			Title:    cand.Title,
			Content:  cand.Content,
			Source:   "dossier:" + live.Title,
		}); err != nil {
			m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
			return
		}
	}
	if _, err := m.dossiers().MarkMemoryAccepted(d.ID, cand.ID); err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	m.toast(feedback.ToastProps{
		Title: locales.TodosDossierMemorySavedToast(cand.Title),
		Type:  feedback.ToastSuccess,
	})
}

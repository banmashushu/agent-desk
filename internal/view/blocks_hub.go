package view

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/blocks"
	"agent-desk/locales"
)

type blocksHubKey string

func (m *Model) blocksHubView(c *ui.Context, tk *theme.Tokens) {
	cat := m.catalog()
	playbooks := cat.Playbooks()
	blks := cat.Blocks()
	providers := m.core.Providers()

	ui.Scroll(c.Key(blocksHubKey("scroll"))).Grow(1).Basis(0).MinHeight(0).Padding(16, 20).Gap(18).Children(func() {
		// Inline Create Custom Block form when toggled open.
		if m.wfCanvas.blockFormOpen {
			m.customBlockFormCard(c, tk, providers)
		}

		// 1. Soft Playbooks section.
		ui.Column(c).Gap(8).Children(func() {
			ui.Column(c).Gap(2).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, lucide.Sparkles()).FontSize(14).TextColor(tk.Primary).Shrink(0)
					ui.Text(c, locales.BlocksHubPlaybooksTitle()).FontSize(14).FontWeight(600).TextColor(tk.Text)
				})
				ui.Text(c, locales.BlocksHubPlaybooksDesc()).FontSize(12).TextColor(tk.TextDescription)
			})

			ui.Column(c).Gap(8).Children(func() {
				for _, pb := range playbooks {
					book := pb
					ui.Column(c.Key(blocksHubKey("pb:"+book.ID))).Padding(10, 12).Gap(6).Radius(tk.BorderRadius).
						Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
						ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
							ui.Text(c, localizedPlaybookName(book)).FontSize(13).FontWeight(600).TextColor(tk.Text)
							if book.Builtin {
								display.Tag(c, locales.BlocksHubBuiltinBadge(), display.TagProps{Size: theme.Small})
							} else {
								display.Tag(c, locales.BlocksHubCustomBadge(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
							}
							if book.Worktree {
								display.Tag(c, locales.TodosSmartPlanWorktreeBadge(), display.TagProps{Size: theme.Small, Color: display.TagSuccess})
							}
							ui.Spacer(c)
							if !book.Builtin {
								if action.ActionIcon(c.Key(blocksHubKey("del-pb:"+book.ID)), lucide.Trash2(), small(locales.WfRunsDelete())).
									Label(locales.WfRunsDelete() + " " + book.Name).Clicked() {
									if err := cat.DeletePlaybook(book.ID); err != nil {
										m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
									} else {
										m.toast(feedback.ToastProps{Title: locales.BlocksHubPlaybookDeletedToast(book.Name), Type: feedback.ToastInfo})
									}
								}
							}
						})
						if desc := strings.TrimSpace(localizedPlaybookDesc(book)); desc != "" {
							ui.Text(c, desc).FontSize(11.5).TextColor(tk.TextSecondary)
						}
						ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
							for i, st := range book.RecommendedBlocks {
								if i > 0 {
									ui.Text(c, "→").FontSize(11).TextColor(tk.TextTertiary)
								}
								display.Tag(c, localizedPlaybookStepLabel(st, book.Builtin), display.TagProps{Size: theme.Small})
							}
						})
					})
				}
			})
		})

		ui.Box(c).Height(1).Background(tk.BorderSecondary)

		// 2. Capability Blocks catalog section.
		ui.Column(c).Gap(8).Children(func() {
			ui.Column(c).Gap(2).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, lucide.Layers()).FontSize(14).TextColor(tk.Primary).Shrink(0)
					ui.Text(c, locales.BlocksHubBlocksTitle()).FontSize(14).FontWeight(600).TextColor(tk.Text)
				})
				ui.Text(c, locales.BlocksHubBlocksDesc()).FontSize(12).TextColor(tk.TextDescription)
			})

			ui.Column(c).Gap(8).Children(func() {
				for _, blk := range blks {
					b := blk
					ui.Column(c.Key(blocksHubKey("blk:"+b.ID))).Padding(10, 12).Gap(6).Radius(tk.BorderRadius).
						Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
						ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
							ui.Text(c, localizedBlockName(b)).FontSize(13).FontWeight(600).TextColor(tk.Text)
							display.Tag(c, localizedBlockCategory(b.Category), display.TagProps{Size: theme.Small, Color: blockCategoryTagColor(b.Category)})
							display.Tag(c, localizedExecutorKind(b.Executor.Kind), display.TagProps{Size: theme.Small})
							display.Tag(c, localizedSideEffect(b.Boundary.SideEffect), display.TagProps{Size: theme.Small})
							if b.Builtin {
								display.Tag(c, locales.BlocksHubBuiltinBadge(), display.TagProps{Size: theme.Small})
							} else {
								display.Tag(c, locales.BlocksHubCustomBadge(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
							}
							ui.Spacer(c)
							if !b.Builtin {
								if action.ActionIcon(c.Key(blocksHubKey("del-blk:"+b.ID)), lucide.Trash2(), small(locales.WfRunsDelete())).
									Label(locales.WfRunsDelete() + " " + b.Name).Clicked() {
									if err := cat.DeleteBlock(b.ID); err != nil {
										m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
									} else {
										m.toast(feedback.ToastProps{Title: locales.BlocksHubBlockDeletedToast(b.Name), Type: feedback.ToastInfo})
									}
								}
							}
						})
						if desc := strings.TrimSpace(localizedBlockDesc(b)); desc != "" {
							ui.Text(c, desc).FontSize(11.5).TextColor(tk.TextSecondary)
						}
						if b.Executor.Kind == blocks.ExecutorShell && strings.TrimSpace(b.Executor.Command) != "" {
							ui.Text(c, "$ "+b.Executor.Command).Font("monospace").FontSize(11).TextColor(tk.TextDescription).Selectable()
						}
						if len(b.Executor.Skills) > 0 {
							ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
								for _, sk := range b.Executor.Skills {
									display.Tag(c, "$"+sk, display.TagProps{Size: theme.Small})
								}
							})
						}
					})
				}
			})
		})
	})
}

func (m *Model) customBlockFormCard(c *ui.Context, tk *theme.Tokens, providers []agent.Provider) {
	if m.wfCanvas.blockDraftCat == "" {
		m.wfCanvas.blockDraftCat = string(blocks.CategoryVerify)
	}
	if m.wfCanvas.blockDraftExec == "" {
		m.wfCanvas.blockDraftExec = string(blocks.ExecutorShell)
	}
	if m.wfCanvas.blockDraftProv == "" && len(providers) > 0 {
		m.wfCanvas.blockDraftProv = providers[0]
	}

	ui.Column(c.Key(blocksHubKey("new-form"))).Padding(12, 14).Gap(10).Radius(tk.BorderRadius).
		Background(tk.BgContainer).Border(1, tk.PrimaryBorder).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Plus()).FontSize(14).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.BlocksHubNewBlockBtn()).FontSize(13).FontWeight(600).TextColor(tk.Text).Grow(1)
			if action.ActionIcon(c.Key(blocksHubKey("close-form")), lucide.X(), small(locales.ChangesClose())).Label(locales.ChangesClose()).Clicked() {
				m.wfCanvas.blockFormOpen = false
			}
		})

		// Name
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.BlocksHubBlockName())
			field.Input(c.Key(blocksHubKey("name")), &m.wfCanvas.blockDraftName, field.InputProps{
				Size:        theme.Small,
				Placeholder: locales.BlocksHubBlockNamePlaceholder(),
			}).Label(locales.BlocksHubBlockName())
		})

		// Category pills
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.BlocksHubBlockCategory())
			ui.Row(c).Gap(4).Wrap().Children(func() {
				for _, cat := range []blocks.BlockCategory{
					blocks.CategoryGather, blocks.CategoryAnalyze, blocks.CategoryImplement,
					blocks.CategoryVerify, blocks.CategoryDeliver,
				} {
					cv := string(cat)
					v := action.Default
					if m.wfCanvas.blockDraftCat == cv {
						v = action.Primary
					}
					if action.Button(c.Key(blocksHubKey("cat:"+cv)), localizedBlockCategory(cat), action.ButtonProps{Size: theme.Small, Variant: v}).Clicked() {
						m.wfCanvas.blockDraftCat = cv
					}
				}
			})
		})

		// Executor kind pills (AI Agent | Shell Command)
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.BlocksHubBlockExecutor())
			ui.Row(c).Gap(6).Wrap().Children(func() {
				for _, opt := range []struct {
					val, label string
				}{
					{string(blocks.ExecutorShell), locales.BlocksHubBlockExecutorShell()},
					{string(blocks.ExecutorAgent), locales.BlocksHubBlockExecutorAgent()},
				} {
					ov := opt.val
					v := action.Default
					if m.wfCanvas.blockDraftExec == ov {
						v = action.Primary
					}
					if action.Button(c.Key(blocksHubKey("exec:"+ov)), opt.label, action.ButtonProps{Size: theme.Small, Variant: v}).Clicked() {
						m.wfCanvas.blockDraftExec = ov
					}
				}
			})
		})

		if m.wfCanvas.blockDraftExec == string(blocks.ExecutorShell) {
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.BlocksHubBlockCommand())
				field.Input(c.Key(blocksHubKey("cmd")), &m.wfCanvas.blockDraftCmd, field.InputProps{
					Size:        theme.Small,
					Placeholder: locales.BlocksHubBlockCommandPlaceholder(),
				}).Label(locales.BlocksHubBlockCommand())
			})
		} else {
			if len(providers) > 0 {
				ui.Row(c).Gap(4).Wrap().Children(func() {
					for _, p := range providers {
						pr := p
						v := action.Default
						if m.wfCanvas.blockDraftProv == pr {
							v = action.Primary
						}
						if action.Button(c.Key(blocksHubKey("prov:"+string(pr))), providerName(pr), action.ButtonProps{Size: theme.Small, Variant: v}).Clicked() {
							m.wfCanvas.blockDraftProv = pr
						}
					}
				})
			}
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.BlocksHubBlockSkills())
				field.Input(c.Key(blocksHubKey("skills")), &m.wfCanvas.blockDraftSkills, field.InputProps{
					Size:        theme.Small,
					Placeholder: locales.BlocksHubBlockSkillsPlaceholder(),
				}).Label(locales.BlocksHubBlockSkills())
			})
		}

		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.BlocksHubBlockGuidance())
			field.Input(c.Key(blocksHubKey("desc")), &m.wfCanvas.blockDraftDesc, field.InputProps{
				Size:        theme.Small,
				Placeholder: locales.BlocksHubBlockGuidancePlaceholder(),
			}).Label(locales.BlocksHubBlockGuidance())
		})

		canSave := strings.TrimSpace(m.wfCanvas.blockDraftName) != "" &&
			(m.wfCanvas.blockDraftExec != string(blocks.ExecutorShell) || strings.TrimSpace(m.wfCanvas.blockDraftCmd) != "")
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if action.Button(c.Key(blocksHubKey("save")), locales.BlocksHubBlockSaveBtn(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Disabled(!canSave).Clicked() {
				m.submitCustomBlockForm()
			}
		})
	})
}

func (m *Model) submitCustomBlockForm() {
	var skills []string
	for _, s := range strings.Split(m.wfCanvas.blockDraftSkills, ",") {
		if t := strings.TrimSpace(s); t != "" {
			skills = append(skills, t)
		}
	}
	blk := blocks.CapabilityBlock{
		Name:        strings.TrimSpace(m.wfCanvas.blockDraftName),
		Category:    blocks.BlockCategory(m.wfCanvas.blockDraftCat),
		Description: strings.TrimSpace(m.wfCanvas.blockDraftDesc),
		WhenToUse:   strings.TrimSpace(m.wfCanvas.blockDraftDesc),
		Executor: blocks.BlockExecutor{
			Kind:           blocks.ExecutorKind(m.wfCanvas.blockDraftExec),
			Provider:       m.wfCanvas.blockDraftProv,
			Command:        strings.TrimSpace(m.wfCanvas.blockDraftCmd),
			Skills:         skills,
			SystemGuidance: strings.TrimSpace(m.wfCanvas.blockDraftDesc),
		},
	}
	saved, err := m.catalog().SaveBlock(blk)
	if err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	m.wfCanvas.blockFormOpen = false
	m.wfCanvas.blockDraftName = ""
	m.wfCanvas.blockDraftCmd = ""
	m.wfCanvas.blockDraftSkills = ""
	m.wfCanvas.blockDraftDesc = ""
	m.toast(feedback.ToastProps{Title: locales.BlocksHubBlockSavedToast(saved.Name), Type: feedback.ToastSuccess})
}

package view

import (
	"context"
	"os"
	"path/filepath"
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
	"agent-desk/internal/blocks"
	"agent-desk/internal/config"
	"agent-desk/internal/dossier"
	"agent-desk/internal/todos"
	"agent-desk/locales"
)

type smartPlanKey string

// SetDossierStore attaches the persistent TaskDossier store.
func (m *Model) SetDossierStore(st *dossier.Store) {
	m.dossierStore = st
}

// SetBlocksCatalog attaches the persistent CapabilityBlocks & Soft Playbooks store.
func (m *Model) SetBlocksCatalog(cat *blocks.CatalogStore) {
	m.blocksCatalog = cat
}

// SetSmartPlanner attaches the AI-assisted Dynamic Task Planner.
func (m *Model) SetSmartPlanner(p *blocks.Planner) {
	m.smartPlanner = p
}

func (m *Model) dossiers() *dossier.Store {
	if m.dossierStore == nil {
		m.dossierStore = dossier.NewMemoryStore()
	}
	return m.dossierStore
}

func (m *Model) catalog() *blocks.CatalogStore {
	if m.blocksCatalog == nil {
		m.blocksCatalog = blocks.NewMemoryCatalog()
	}
	return m.blocksCatalog
}

func (m *Model) planner() *blocks.Planner {
	if m.smartPlanner == nil {
		m.smartPlanner = &blocks.Planner{Catalog: m.catalog()}
	} else if m.smartPlanner.Catalog == nil && m.blocksCatalog != nil {
		m.smartPlanner.Catalog = m.blocksCatalog
	}
	return m.smartPlanner
}

func (m *Model) blockRegistry() *blocks.Registry {
	if m.blocksCatalog != nil {
		return m.blocksCatalog.Registry()
	}
	return m.planner().EffectiveRegistry()
}

func (m *Model) ensureTodoDossier(it todos.Item) (dossier.TaskDossier, error) {
	d, err := m.dossiers().EnsureForTodo(it)
	if err != nil {
		return dossier.TaskDossier{}, err
	}
	// Keep projectDir & goal in sync with the latest todo edits.
	changed := false
	if title := strings.TrimSpace(it.Title); title != "" && d.Facts.Goal != title {
		d.Facts.Goal = title
		changed = true
	}
	if dir := strings.TrimSpace(it.ProjectDir); dir != "" && d.Workspace.ProjectDir != dir {
		d.Workspace.ProjectDir = dir
		changed = true
	}
	if changed {
		if saved, saveErr := m.dossiers().Save(d); saveErr == nil {
			d = saved
		}
	}
	if it.DossierID != d.ID {
		if updated, linkErr := m.todoStore().LinkDossier(it.ID, d.ID); linkErr == nil {
			if m.todos.editID == it.ID {
				m.todos.editDraft.DossierID = updated.DossierID
			}
		}
	}
	return d, nil
}

func (m *Model) loadTodoSmartPlan(it todos.Item) {
	if m.todos.smartPlanByID == nil {
		m.todos.smartPlanByID = map[string]*dossier.ExecutionPlan{}
	}
	if m.todos.smartPlanByID[it.ID] != nil || strings.TrimSpace(it.DossierID) == "" {
		return
	}
	if plan, ok, err := m.dossiers().LoadPlan(it.DossierID); err == nil && ok {
		cp := plan.Clone()
		m.todos.smartPlanByID[it.ID] = &cp
	}
}

func (m *Model) persistTodoSmartPlan(todoID string, plan *dossier.ExecutionPlan) {
	if plan == nil || strings.TrimSpace(plan.DossierID) == "" {
		return
	}
	if saved, err := m.dossiers().SavePlan(*plan); err == nil {
		*plan = saved
	}
	if m.todos.smartPlanByID == nil {
		m.todos.smartPlanByID = map[string]*dossier.ExecutionPlan{}
	}
	m.todos.smartPlanByID[todoID] = plan
}

func (m *Model) generateTodoSmartPlan(todoID string) {
	it, ok := m.todoStore().ByID(todoID)
	if !ok {
		return
	}
	if m.todos.planningByID == nil {
		m.todos.planningByID = map[string]bool{}
	}
	if m.todos.planningByID[todoID] {
		return
	}
	// Apply current draft edits before planning so newly typed project/notes are included.
	if m.todos.editID == todoID && strings.TrimSpace(m.todos.editDraft.Title) != "" {
		m.persistTodoDraftField(todoID)
		if refreshed, ok := m.todoStore().ByID(todoID); ok {
			it = refreshed
		}
	}
	if strings.TrimSpace(it.ProjectDir) == "" {
		it.ProjectDir = m.defaultTodoProjectDir()
	}

	d, err := m.ensureTodoDossier(it)
	if err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}

	hint := strings.TrimSpace(m.todos.smartPlanHint)
	if m.todos.smartPlanHintByID == nil {
		m.todos.smartPlanHintByID = map[string]string{}
	}
	m.todos.smartPlanHintByID[todoID] = hint

	providers := m.core.Providers()
	skills := m.collectSmartPlanSkills(it.ProjectDir)
	pctx := blocks.PolicyContext{
		ProjectDir: it.ProjectDir,
		IsGitRepo:  dirLooksLikeGitRepo(it.ProjectDir),
	}
	planner := m.planner()
	var prefPB string
	if m.todos.smartPlanPlaybookByID != nil {
		prefPB = m.todos.smartPlanPlaybookByID[todoID]
	}
	req := blocks.ProposeRequest{
		Dossier:             d,
		AvailableProviders:  providers,
		AvailableSkills:     skills,
		Playbooks:           m.catalog().Playbooks(),
		PreferredPlaybookID: prefPB,
		Policy:              pctx,
		UserHint:            hint,
	}

	m.todos.planningByID[todoID] = true
	finish := func(plan dossier.ExecutionPlan, err error) {
		delete(m.todos.planningByID, todoID)
		if err != nil {
			m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
			return
		}
		plan.DossierID = d.ID
		saved, saveErr := m.dossiers().SavePlan(plan)
		if saveErr == nil {
			plan = saved
		}
		if m.todos.smartPlanByID == nil {
			m.todos.smartPlanByID = map[string]*dossier.ExecutionPlan{}
		}
		cp := plan.Clone()
		m.todos.smartPlanByID[todoID] = &cp
	}

	if m.post == nil {
		plan, err := planner.ProposePlan(context.Background(), req)
		finish(plan, err)
		return
	}
	post := m.post
	m.background(func() {
		plan, err := planner.ProposePlan(context.Background(), req)
		m.toMain(post, func() {
			finish(plan, err)
		})
	})
}

func (m *Model) launchTodoSmartPlan(todoID string) {
	it, ok := m.todoStore().ByID(todoID)
	if !ok {
		return
	}
	if !m.hasHeadlessWorkflowEngine() {
		m.toast(feedback.ToastProps{Title: errWorkflowEngineUnavailable.Error(), Type: feedback.ToastError})
		return
	}
	if m.todos.launchingPlanByID == nil {
		m.todos.launchingPlanByID = map[string]bool{}
	}
	if m.todos.launchingPlanByID[todoID] {
		return
	}
	plan := m.todos.smartPlanByID[todoID]
	if plan == nil {
		return
	}

	if m.todos.editID == todoID && strings.TrimSpace(m.todos.editDraft.Title) != "" {
		m.persistTodoDraftField(todoID)
		if refreshed, ok := m.todoStore().ByID(todoID); ok {
			it = refreshed
		}
	}
	cwd := strings.TrimSpace(it.ProjectDir)
	if cwd == "" {
		cwd = m.defaultTodoProjectDir()
	}

	d, err := m.ensureTodoDossier(it)
	if err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}

	reg := m.blockRegistry()
	enforced := blocks.ApplyPolicies(*plan, reg, blocks.PolicyContext{
		ProjectDir: cwd,
		IsGitRepo:  dirLooksLikeGitRepo(cwd),
	})
	enforced.DossierID = d.ID

	var pinnedMem []config.MemoryEntry
	if m.settings.hooks != nil && m.settings.hooks.Memories != nil {
		for _, mem := range m.settings.hooks.Memories.ListForProject(cwd) {
			if mem.Pinned && mem.Status == config.MemoryStatusActive {
				pinnedMem = append(pinnedMem, mem)
			}
		}
	}

	dStore := m.dossiers()
	graph, err := blocks.CompileToWorkflowGraph(blocks.CompileOptions{
		Dossier:            d,
		Plan:               enforced,
		Registry:           reg,
		AvailableProviders: m.core.Providers(),
		AvailableSkills:    m.collectSmartPlanSkills(cwd),
		PinnedMemories:     pinnedMem,
		ReadArtifact: func(did, aid string) (string, error) {
			body, _, err := dStore.ReadArtifact(did, aid)
			return body, err
		},
		ReadSourceRaw: dStore.ReadSourceRaw,
	})
	if err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastWarning})
		return
	}

	m.todos.launchingPlanByID[todoID] = true
	defer delete(m.todos.launchingPlanByID, todoID)

	rec, err := m.startWorkflowRunWithDossier(graph, cwd, it.Title, it.BuildAgentPrompt(), enforced.Worktree, "smart_plan", d.ID, true)
	if err != nil {
		return
	}

	enforced.Status = dossier.PlanRunning
	enforced.LinkedRunID = rec.ID
	m.persistTodoSmartPlan(todoID, &enforced)

	if updated, linkErr := m.todoStore().LinkWorkflowRun(todoID, rec.ID); linkErr == nil {
		if m.todos.editID == todoID {
			m.todos.editDraft.LinkedWorkflowRunID = updated.LinkedWorkflowRunID
			m.todos.editDraft.Status = updated.Status
		}
	}

	enabledCount := 0
	for _, st := range enforced.Steps {
		if st.Enabled && st.Status != dossier.StepSkipped {
			enabledCount++
		}
	}
	m.toast(feedback.ToastProps{
		Title: locales.TodosSmartPlanLaunchedToast(strconv.Itoa(enabledCount), it.Title),
		Type:  feedback.ToastSuccess,
	})
	m.OpenWorkflowRun(rec.ID)
}

func (m *Model) todoSmartPlanSection(c *ui.Context, tk *theme.Tokens, live todos.Item, providers []agent.Provider, hasLiveSess, hasWFRun bool) {
	if m.todos.smartPlanByID == nil {
		m.todos.smartPlanByID = map[string]*dossier.ExecutionPlan{}
	}
	plan := m.todos.smartPlanByID[live.ID]
	planning := m.todos.planningByID[live.ID]
	launching := m.todos.launchingPlanByID[live.ID]
	reg := m.blockRegistry()

	ui.Column(c.Key(smartPlanKey("sec:"+live.ID))).Gap(8).Children(func() {
		// Option A automatic read-only pre-analysis banner (shown when prepping or ready).
		if live.PrepStatus == todos.PrepPrepping || (live.PrepStatus == todos.PrepReady && strings.TrimSpace(live.PrepSummary) != "") || (live.PrepStatus == todos.PrepFailed && strings.TrimSpace(live.PrepError) != "") {
			bg := tk.BgContainerSecondary
			bd := tk.BorderSecondary
			if live.PrepStatus == todos.PrepReady {
				bd = tk.PrimaryBorder
			}
			ui.Column(c.Key(smartPlanKey("prep:"+live.ID))).Padding(8, 10).Gap(5).Radius(tk.BorderRadiusSM).
				Background(bg).Border(1, bd).Children(func() {
				ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
					ui.Icon(c, lucide.Sparkles()).FontSize(12).TextColor(tk.Primary).Shrink(0)
					ui.Text(c, locales.TodosPreAnalysisTitle()).FontSize(11.5).FontWeight(600).TextColor(tk.Text)
					switch live.PrepStatus {
					case todos.PrepPrepping:
						display.Tag(c, locales.TodosPrepPreppingBadge(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
					case todos.PrepReady:
						display.Tag(c, locales.TodosPrepReadyBadge(), display.TagProps{Size: theme.Small, Color: display.TagSuccess})
					case todos.PrepFailed:
						display.Tag(c, locales.TodosPrepFailedBadge(), display.TagProps{Size: theme.Small, Color: display.TagError})
					}
					ui.Spacer(c)
					if m.intakeEngine != nil && live.PrepStatus != todos.PrepPrepping {
						if action.Button(c.Key(smartPlanKey("reprep:"+live.ID)), locales.TodosRePrepBtn(), action.ButtonProps{Size: theme.Small}).Clicked() {
							m.triggerCasePrepAsync(live.ID)
						}
					}
				})
				if strings.TrimSpace(live.PrepSummary) != "" {
					ui.Text(c, live.PrepSummary).FontSize(11.5).TextColor(tk.TextSecondary).Selectable()
				}
				if live.PrepStatus == todos.PrepFailed && strings.TrimSpace(live.PrepError) != "" {
					ui.Text(c, live.PrepError).FontSize(11).TextColor(tk.ErrorText)
				}
			})
		}

		// Soft Playbook starting recipe pills (non-binding guidance for AI Planner).
		if m.todos.smartPlanPlaybookByID == nil {
			m.todos.smartPlanPlaybookByID = map[string]string{}
		}
		curPB := m.todos.smartPlanPlaybookByID[live.ID]
		playbooks := m.catalog().Playbooks()
		if len(playbooks) > 0 {
			ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
				autoVar := action.Default
				if curPB == "" {
					autoVar = action.Primary
				}
				if action.Button(c.Key(smartPlanKey("pb-auto:"+live.ID)), locales.TodosSmartPlanPlaybookAuto(), action.ButtonProps{
					Size:    theme.Small,
					Variant: autoVar,
				}).Clicked() {
					m.todos.smartPlanPlaybookByID[live.ID] = ""
				}
				for _, pb := range playbooks {
					pbID := pb.ID
					v := action.Default
					if curPB == pbID {
						v = action.Primary
					}
					if action.Button(c.Key(smartPlanKey("pb:"+live.ID+":"+pbID)), localizedPlaybookName(pb), action.ButtonProps{
						Size:    theme.Small,
						Variant: v,
					}).Clicked() {
						m.todos.smartPlanPlaybookByID[live.ID] = pbID
					}
				}
			})
		}

		// Optional planner guidance input.
		hintIn := field.Input(c.Key(smartPlanKey("hint:"+live.ID)), &m.todos.smartPlanHint, field.InputProps{
			Size:        theme.Small,
			Placeholder: locales.TodosSmartPlanHintPlaceholder(),
		}).Label(locales.TodosSmartPlanHintPlaceholder())
		if m.todos.smartPlanHintByID == nil {
			m.todos.smartPlanHintByID = map[string]string{}
		}
		m.todos.smartPlanHintByID[live.ID] = m.todos.smartPlanHint
		if hintIn.Submitted() && !planning {
			m.generateTodoSmartPlan(live.ID)
		}

		if plan == nil {
			ui.Text(c, locales.TodosSmartPlanEmptyHint()).FontSize(11.5).TextColor(tk.TextDescription)
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				genLabel := locales.TodosSmartPlanGenerate()
				if planning {
					genLabel = locales.TodosSmartPlanGenerating()
				}
				if action.Button(c.Key(smartPlanKey("gen:"+live.ID)), genLabel, action.ButtonProps{
					Size:    theme.Small,
					Variant: action.Primary,
				}).Disabled(planning).Clicked() {
					m.generateTodoSmartPlan(live.ID)
				}
				if !hasLiveSess {
					launchingAgent := m.todos.startingAgent[live.ID]
					if action.Button(c.Key(smartPlanKey("quick-agent:"+live.ID)), locales.TodosStartWithAgent(), action.ButtonProps{
						Size: theme.Small,
					}).Disabled(launchingAgent).Clicked() {
						m.dispatchTodoToAgent(live.ID)
					}
				}
				if !hasWFRun && !hasLiveSess && !live.IsDone() {
					if action.Button(c.Key(smartPlanKey("ignore-empty:"+live.ID)), locales.TodosIgnore(), action.ButtonProps{
						Size: theme.Small,
					}).Clicked() {
						m.ignoreTodoCase(live.ID)
					}
				}
			})
			return
		}

		// Plan header: rationale + source badge + step counter + worktree toggle.
		enabledCount := 0
		for _, st := range plan.Steps {
			if st.Enabled && st.Status != dossier.StepSkipped {
				enabledCount++
			}
		}
		ui.Column(c).Padding(8, 10).Gap(6).Radius(tk.BorderRadiusSM).
			Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				srcLabel := locales.TodosSmartPlanSourceHeuristic()
				var srcColor display.TagColor
				if plan.PlannerSource == "ai" {
					srcLabel = locales.TodosSmartPlanSourceAI()
					srcColor = display.TagProcessing
				}
				display.Tag(c, srcLabel, display.TagProps{Size: theme.Small, Color: srcColor})
				display.Tag(c, locales.TodosSmartPlanStepCount(strconv.Itoa(enabledCount), strconv.Itoa(len(plan.Steps))), display.TagProps{Size: theme.Small})
				if plan.Worktree {
					display.Tag(c, locales.TodosSmartPlanWorktreeBadge(), display.TagProps{Size: theme.Small, Color: display.TagSuccess})
				}
				permBadge, permColor := smartPlanPermissionTag(plan.Permission)
				display.Tag(c, permBadge, display.TagProps{Size: theme.Small, Color: permColor})
			})
			if rat := localizedPlanRationale(*plan, m.catalog()); rat != "" {
				ui.Text(c, rat).FontSize(11.5).TextColor(tk.TextSecondary)
			}
		})

		// Editable step cards.
		ui.Column(c).Gap(5).Children(func() {
			for i := range plan.Steps {
				idx := i
				st := &plan.Steps[idx]
				blk, hasBlk := reg.Get(st.BlockID)

				ui.Column(c.Key(smartPlanKey("step:"+live.ID+":"+st.ID))).Padding(7, 9).Gap(5).
					Radius(tk.BorderRadiusSM).Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
					ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						choice.Checkbox(c.Key(smartPlanKey("en:"+live.ID+":"+st.ID)), &st.Enabled, localizedPlanStepTitle(*st, plan.PlannerSource), choice.CheckboxProps{}).
							OnClick(func() {
								if st.Enabled && st.Status == dossier.StepSkipped {
									st.Status = dossier.StepPending
								}
								m.persistTodoSmartPlan(live.ID, plan)
							})
						if hasBlk {
							display.Tag(c, localizedBlockCategory(blk.Category), display.TagProps{
								Size:  theme.Small,
								Color: blockCategoryTagColor(blk.Category),
							})
						}
						if st.AddedByPolicy != "" {
							display.Tag(c, locales.TodosSmartPlanPolicyBadge(), display.TagProps{
								Size:  theme.Small,
								Color: display.TagWarning,
							})
						}
						ui.Spacer(c)
						if hasBlk && blk.Executor.Kind == blocks.ExecutorAgent && len(providers) > 0 {
							curProv := st.ProviderOverride
							if curProv == "" {
								curProv = blk.Executor.Provider
							}
							if curProv == "" {
								curProv = providers[0]
							}
							if action.Button(c.Key(smartPlanKey("prov:"+live.ID+":"+st.ID)), providerName(curProv), action.ButtonProps{
								Size: theme.Small,
							}).Clicked() {
								nextIdx := 0
								if pos := slices.Index(providers, curProv); pos >= 0 {
									nextIdx = (pos + 1) % len(providers)
								}
								st.ProviderOverride = providers[nextIdx]
								m.persistTodoSmartPlan(live.ID, plan)
							}
						}
					})

					if st.Enabled {
						if goal := localizedPlanStepGoal(*st, blk, hasBlk, plan.PlannerSource); goal != "" {
							ui.Text(c, goal).FontSize(11.5).TextColor(tk.TextDescription)
						}
						if len(st.ExtraSkills) > 0 {
							ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
								for _, sk := range st.ExtraSkills {
									display.Tag(c, "$"+sk, display.TagProps{Size: theme.Small})
								}
							})
						}
					} else if st.SkipReason != "" {
						ui.Text(c, st.SkipReason).FontSize(11).TextColor(tk.TextTertiary)
					}
				})
			}
		})

		// Policy notes (e.g. auto-injected test command or graceful skip explanation).
		if len(plan.PolicyNotes) > 0 {
			ui.Column(c).Gap(2).Children(func() {
				for _, note := range plan.PolicyNotes {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, lucide.ShieldCheck()).FontSize(11).TextColor(tk.TextTertiary).Shrink(0)
						ui.Text(c, localizedPolicyNote(note)).FontSize(11).TextColor(tk.TextDescription)
					})
				}
			})
		}

		// Worktree toggle & execution permission selector.
		choice.Checkbox(c.Key(smartPlanKey("wt:"+live.ID)), &plan.Worktree, locales.TasksIsolateWorktree(), choice.CheckboxProps{}).
			OnClick(func() {
				m.persistTodoSmartPlan(live.ID, plan)
			})
		effPerm := plan.Permission
		ui.Row(c.Key(smartPlanKey("perm-row:"+live.ID))).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.ShieldCheck()).FontSize(12).TextColor(tk.TextTertiary).Shrink(0)
			ui.Text(c, locales.TodosSmartPlanPermissionLabel()).FontSize(11.5).FontWeight(500).TextColor(tk.TextSecondary)
			permOpts := []struct {
				val   agent.Permission
				key   string
				label string
			}{
				{"", "settings", locales.TodosSmartPlanPermSettings()},
				{agent.PermissionAuto, "auto", locales.TodosSmartPlanPermAuto()},
				{agent.PermissionEdit, "edit", locales.TodosSmartPlanPermEdit()},
				{agent.PermissionAsk, "ask", locales.TodosSmartPlanPermAsk()},
			}
			for _, opt := range permOpts {
				v := action.Default
				if effPerm == opt.val {
					v = action.Primary
				}
				if action.Button(c.Key(smartPlanKey("perm:"+live.ID+":"+opt.key)), opt.label, action.ButtonProps{
					Size:    theme.Small,
					Variant: v,
				}).Clicked() {
					plan.Permission = opt.val
					m.persistTodoSmartPlan(live.ID, plan)
				}
			}
		})

		// Action buttons: Approve & Run Plan (primary) + Regenerate + Save as Playbook + Quick Direct Agent bypass.
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			if !hasWFRun {
				canRun := enabledCount > 0 && !launching && !planning && m.hasHeadlessWorkflowEngine()
				runLabel := locales.TodosSmartPlanStart()
				if live.PrepStatus == todos.PrepReady {
					runLabel = locales.TodosApproveAndExecuteBtn()
				}
				if action.Button(c.Key(smartPlanKey("run:"+live.ID)), runLabel, action.ButtonProps{
					Size:    theme.Small,
					Variant: action.Primary,
				}).Disabled(!canRun).Clicked() {
					m.launchTodoSmartPlan(live.ID)
				}
			}
			regenLabel := locales.TodosSmartPlanRegenerate()
			if planning {
				regenLabel = locales.TodosSmartPlanGenerating()
			}
			if action.Button(c.Key(smartPlanKey("regen:"+live.ID)), regenLabel, action.ButtonProps{
				Size: theme.Small,
			}).Disabled(planning).Clicked() {
				m.generateTodoSmartPlan(live.ID)
			}
			if action.Button(c.Key(smartPlanKey("save-pb:"+live.ID)), locales.TodosSmartPlanSavePlaybook(), action.ButtonProps{
				Size: theme.Small,
			}).Disabled(enabledCount == 0).Clicked() {
				m.saveTodoPlanAsPlaybook(live, *plan)
			}
			if !hasLiveSess {
				launchingAgent := m.todos.startingAgent[live.ID]
				if action.Button(c.Key(smartPlanKey("quick-agent2:"+live.ID)), locales.TodosStartWithAgent(), action.ButtonProps{
					Size: theme.Small,
				}).Disabled(launchingAgent).Clicked() {
					m.dispatchTodoToAgent(live.ID)
				}
			}
			if !hasWFRun && !hasLiveSess && !live.IsDone() {
				if action.Button(c.Key(smartPlanKey("ignore:"+live.ID)), locales.TodosIgnore(), action.ButtonProps{
					Size: theme.Small,
				}).Clicked() {
					m.ignoreTodoCase(live.ID)
				}
			}
		})
	})
}

func (m *Model) saveTodoPlanAsPlaybook(live todos.Item, plan dossier.ExecutionPlan) {
	name := strings.TrimSpace(live.Title)
	if name == "" {
		name = "Custom Playbook"
	}
	var kind dossier.TaskKind
	if did := strings.TrimSpace(live.DossierID); did != "" {
		if d, ok, err := m.dossiers().Get(did); err == nil && ok {
			kind = d.Facts.TaskKind
		}
	}
	pb, err := m.catalog().SavePlaybookFromPlan(name, plan.Rationale, plan, kind)
	if err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	m.toast(feedback.ToastProps{
		Title: locales.TodosSmartPlanSavedPlaybookToast(pb.Name),
		Type:  feedback.ToastSuccess,
	})
}

func smartPlanPermissionTag(p agent.Permission) (string, display.TagColor) {
	switch p {
	case agent.PermissionAuto:
		return locales.TodosSmartPlanPermAuto(), display.TagProcessing
	case agent.PermissionEdit:
		return locales.TodosSmartPlanPermEdit(), display.TagWarning
	case agent.PermissionAsk:
		return locales.TodosSmartPlanPermAsk(), ""
	case agent.PermissionPlan:
		return locales.PermissionPlan(), ""
	default:
		return locales.TodosSmartPlanPermSettings(), display.TagProcessing
	}
}

func blockCategoryTagColor(cat blocks.BlockCategory) display.TagColor {
	switch cat {
	case blocks.CategoryGather:
		return display.TagProcessing
	case blocks.CategoryAnalyze:
		return display.TagProcessing
	case blocks.CategoryImplement:
		return display.TagSuccess
	case blocks.CategoryVerify:
		return display.TagWarning
	case blocks.CategoryGate:
		return display.TagWarning
	case blocks.CategoryDeliver:
		return ""
	default:
		return ""
	}
}

func (m *Model) collectSmartPlanSkills(projectDir string) []agent.Skill {
	var dirs []agent.SkillDir
	if dir := strings.TrimSpace(projectDir); dir != "" {
		dirs = append(dirs,
			agent.SkillDir{Path: filepath.Join(dir, ".agents", "skills"), Source: "project"},
			agent.SkillDir{Path: filepath.Join(dir, ".claude", "skills"), Source: "project"},
			agent.SkillDir{Path: filepath.Join(dir, ".claude", "commands"), Source: "project", Flat: true},
		)
	}
	if home := strings.TrimSpace(m.home); home != "" {
		dirs = append(dirs,
			agent.SkillDir{Path: filepath.Join(home, ".agents", "skills"), Source: "user"},
			agent.SkillDir{Path: filepath.Join(home, ".claude", "skills"), Source: "user"},
		)
	}
	return agent.ScanSkillDirs(dirs...)
}

func dirLooksLikeGitRepo(dir string) bool {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

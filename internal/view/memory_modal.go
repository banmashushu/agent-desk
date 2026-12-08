package view

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

type memoryModalKey string

const (
	memoryTabActive = ""
	memoryTabDrafts = "drafts"
)

type memoryModalState struct {
	open         bool
	project      string
	tab          string // "" = active KB, "drafts" = candidate draft inbox
	scope        config.MemoryScope
	query        string
	filterCat    config.MemoryCategory // "" = all
	adding       bool
	distilling   bool
	polishingID  string
	editID       string
	editingDraft bool
	// editBaseHash / editBaseSync identify the Markdown file version the form
	// was opened from (only for Markdown-backed entries). They are sent with
	// the save so a teammate's change made while the form was open surfaces
	// as a conflict instead of being overwritten by the next export.
	editBaseHash string
	editBaseSync string
	category     config.MemoryCategory
	title        string
	content      string
	pathsText    string
	tagsText     string
	pinned       bool
	formScope    config.MemoryScope
	problem      string
	syncAgents   bool
	syncClaude   bool
	syncGemini   bool
	box          modalBoxSize
}

// SetRefineMemoryDraft registers the background AI helper that polishes a raw
// auto-captured knowledge draft into a clean, structured rule.
func (m *Model) SetRefineMemoryDraft(fn func(ctx context.Context, entry config.MemoryEntry) (config.MemoryEntry, error)) {
	m.refineMemoryDraft = fn
}

func (m *Model) memoriesStore() *config.MemoryStore {
	if m.settings.hooks != nil {
		return m.settings.hooks.Memories
	}
	return nil
}

// activeProjectDraftCount returns the count of pending auto-captured drafts
// for the currently selected session's project (or all drafts if none selected).
func (m *Model) activeProjectDraftCount() int {
	st := m.memoriesStore()
	if st == nil {
		return 0
	}
	if s, ok := m.Selected(); ok && s.Cwd != "" {
		return st.DraftCountForProject(projectOf(s))
	}
	return st.DraftCountForProject("")
}

// OpenMemoryHub opens the Knowledge Base & Draft Inbox modal for the selected
// session's workspace (or home if none is selected).
func (m *Model) OpenMemoryHub() {
	m.memDlg.open = true
	m.memDlg.adding = false
	m.memDlg.editingDraft = false
	m.memDlg.problem = ""
	if !m.memDlg.syncAgents && !m.memDlg.syncClaude && !m.memDlg.syncGemini {
		m.memDlg.syncAgents = true
		m.memDlg.syncClaude = true
		m.memDlg.syncGemini = true
	}
	if m.memDlg.category == "" {
		m.memDlg.category = config.MemoryCategoryPitfall
	}
	if s, ok := m.Selected(); ok && s.Cwd != "" {
		m.memDlg.project = projectOf(s)
	} else if m.memDlg.project == "" {
		m.memDlg.project = m.home
	}
	// If the project has pending drafts and no active notes yet, land directly on Drafts.
	if st := m.memoriesStore(); st != nil {
		if st.DraftCountForProject(m.memDlg.project) > 0 && len(st.ListForProject(m.memDlg.project)) == 0 {
			m.memDlg.tab = memoryTabDrafts
		} else {
			m.memDlg.tab = memoryTabActive
		}
	}
}

func (m *Model) memoryModal(c *ui.Context, tk *theme.Tokens) {
	if !m.memDlg.open {
		m.memDlg.adding = false
		closedDialog(c, &m.memDlg.open)
		return
	}
	width, height := m.memDlg.box.resolve(c, 920, 640)
	title := locales.MemoryTitle()
	if m.memDlg.scope == config.MemoryScopeGlobal && m.memDlg.tab == memoryTabActive {
		title += " · " + locales.MemoryScopeGlobal()
	} else if m.memDlg.project != "" {
		title += " · " + filepath.Base(m.memDlg.project)
	}
	feedback.Modal(c, &m.memDlg.open, feedback.ModalProps{
		Title:    title,
		Width:    width,
		NoFooter: true,
	}, func() {
		m.memDlg.box.resizeChrome(c, tk, width, height, func() {
			ui.Column(c).Fill().Gap(10).Children(func() {
				st := m.memoriesStore()
				drafts := st.ListDraftsForProject(m.memDlg.project)

				// Row 1: Description + Export .md KB + Distill + New Note.
				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, locales.MemoryDesc()).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.TextDescription)
					if m.memDlg.project != "" && m.memDlg.scope != config.MemoryScopeGlobal {
						if action.Button(c.Key(memoryModalKey("export-kb")), locales.MemoryExportKB(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
							m.exportProjectKB()
						}
					}
					if _, hasSel := m.Selected(); hasSel {
						distillLabel := locales.MemoryDistill()
						if m.memDlg.distilling {
							distillLabel = locales.MemoryDistilling()
						}
						if action.Button(c, distillLabel, action.ButtonProps{Size: theme.Small}).Disabled(m.memDlg.distilling).Shrink(0).Clicked() {
							m.distillCurrentSessionMemory()
						}
					}
					addLabel := locales.MemoryAdd()
					addVar := action.Primary
					if m.memDlg.adding {
						addLabel = locales.McpFormCollapse()
						addVar = 0
					}
					if action.Button(c, addLabel, action.ButtonProps{Size: theme.Small, Variant: addVar}).Shrink(0).Clicked() {
						if m.memDlg.adding {
							m.resetMemoryForm()
						} else {
							m.openNewMemoryForm()
						}
					}
				})

				// Row 2: Active KB vs Draft Inbox tabs + Project/Global scope + Search.
				ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
					activeVar := action.ButtonVariant(0)
					if m.memDlg.tab == memoryTabActive {
						activeVar = action.Primary
					}
					if action.Button(c.Key(memoryModalKey("tab:active")), locales.MemoryTabActive(), action.ButtonProps{Size: theme.Small, Variant: activeVar}).Shrink(0).Clicked() {
						m.memDlg.tab = memoryTabActive
					}
					draftVar := action.ButtonVariant(0)
					if m.memDlg.tab == memoryTabDrafts {
						draftVar = action.Primary
					}
					draftLabel := locales.MemoryTabDrafts(strconv.Itoa(len(drafts)))
					if action.Button(c.Key(memoryModalKey("tab:drafts")), draftLabel, action.ButtonProps{Size: theme.Small, Variant: draftVar}).Shrink(0).Clicked() {
						m.memDlg.tab = memoryTabDrafts
					}

					if m.memDlg.tab == memoryTabActive {
						ui.Box(c).Width(1).Height(16).Margin(0, 2).Background(tk.BorderSecondary)
						projVar := action.ButtonVariant(0)
						globVar := action.ButtonVariant(0)
						if m.memDlg.scope == config.MemoryScopeGlobal {
							globVar = action.Primary
						} else {
							projVar = action.Primary
						}
						if action.Button(c.Key(memoryModalKey("scope:project")), locales.MemoryScopeProject(), action.ButtonProps{Size: theme.Small, Variant: projVar}).Shrink(0).Clicked() {
							m.memDlg.scope = config.MemoryScopeProject
						}
						if action.Button(c.Key(memoryModalKey("scope:global")), locales.MemoryScopeGlobal(), action.ButtonProps{Size: theme.Small, Variant: globVar}).Shrink(0).Clicked() {
							m.memDlg.scope = config.MemoryScopeGlobal
						}
					}

					field.Input(c.Key(memoryModalKey("search")), &m.memDlg.query, field.InputProps{
						Size:        theme.Small,
						Placeholder: locales.MemorySearchPlaceholder(),
					}).Label(locales.MemorySearchPlaceholder()).Grow(1).MinWidth(180)
				})

				// Row 3: Category filters + 3-engine rule sync bar (Active tab only).
				if m.memDlg.tab == memoryTabActive {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
						cats := []struct {
							cat   config.MemoryCategory
							label string
						}{
							{"", locales.SidebarFilterAll()},
							{config.MemoryCategoryPitfall, locales.MemoryCatPitfall()},
							{config.MemoryCategoryArchitecture, locales.MemoryCatArch()},
							{config.MemoryCategoryBuildTest, locales.MemoryCatBuild()},
							{config.MemoryCategoryConvention, locales.MemoryCatConvention()},
						}
						for _, ct := range cats {
							v := action.ButtonVariant(0)
							if m.memDlg.filterCat == ct.cat {
								v = action.Primary
							}
							if action.Button(c.Key(memoryModalKey("cat:"+ct.label)), ct.label, action.ButtonProps{Size: theme.Small, Variant: v}).Shrink(0).Clicked() {
								m.memDlg.filterCat = ct.cat
							}
						}
						ui.Spacer(c)
						if m.memDlg.scope != config.MemoryScopeGlobal {
							choice.Checkbox(c, &m.memDlg.syncAgents, "AGENTS.md", choice.CheckboxProps{})
							choice.Checkbox(c, &m.memDlg.syncClaude, "CLAUDE.md", choice.CheckboxProps{})
							choice.Checkbox(c, &m.memDlg.syncGemini, "GEMINI.md", choice.CheckboxProps{})
							if action.Button(c, locales.MemorySyncRules(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Shrink(0).Clicked() {
								m.syncMemoriesToRuleFiles()
							}
						}
					})
				}

				if m.memDlg.adding {
					m.memoryAddForm(c, tk)
				}

				if m.memDlg.tab == memoryTabDrafts {
					m.memoryDraftList(c, tk, st, drafts)
					return
				}

				visible := m.filteredActiveMemories(st)
				if len(visible) == 0 {
					ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
						ui.Text(c, locales.MemoryEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
					})
					return
				}

				ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Gap(8).Children(func() {
					for _, e := range visible {
						m.memoryCard(c, tk, st, e)
					}
				})
			})
		})
	})
}

func (m *Model) filteredActiveMemories(st *config.MemoryStore) []config.MemoryEntry {
	if st == nil {
		return nil
	}
	var base []config.MemoryEntry
	q := strings.TrimSpace(m.memDlg.query)
	if m.memDlg.scope == config.MemoryScopeGlobal {
		base = st.ListGlobal()
		if q != "" {
			ql := strings.ToLower(q)
			var filtered []config.MemoryEntry
			for _, e := range base {
				if memoryMatchesQuery(e, ql) {
					filtered = append(filtered, e)
				}
			}
			base = filtered
		}
	} else if q != "" {
		// Use ranked search for project scope and keep project-scoped entries.
		for _, e := range st.Search(m.memDlg.project, q, nil, 50) {
			if !e.IsGlobal() {
				base = append(base, e)
			}
		}
	} else {
		base = st.ListForProject(m.memDlg.project)
	}
	var visible []config.MemoryEntry
	for _, e := range base {
		if m.memDlg.filterCat != "" && e.Category != m.memDlg.filterCat {
			continue
		}
		visible = append(visible, e)
	}
	return visible
}

func memoryMatchesQuery(e config.MemoryEntry, ql string) bool {
	return strings.Contains(strings.ToLower(e.Title), ql) ||
		strings.Contains(strings.ToLower(e.Content), ql) ||
		strings.Contains(strings.ToLower(strings.Join(e.Paths, " ")), ql) ||
		strings.Contains(strings.ToLower(strings.Join(e.Tags, " ")), ql)
}

func (m *Model) memoryDraftList(c *ui.Context, tk *theme.Tokens, st *config.MemoryStore, drafts []config.MemoryEntry) {
	q := strings.ToLower(strings.TrimSpace(m.memDlg.query))
	var visible []config.MemoryEntry
	for _, d := range drafts {
		if q != "" && !memoryMatchesQuery(d, q) {
			continue
		}
		visible = append(visible, d)
	}
	if len(visible) == 0 {
		ui.Column(c).Grow(1).Basis(0).MinHeight(0).Padding(24).Justify(ui.Center).AlignItems(ui.Center).
			Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
			ui.Text(c, locales.MemoryDraftsEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		})
		return
	}
	ui.Row(c).Shrink(0).Gap(6).AlignItems(ui.Center).Justify(ui.End).Children(func() {
		if action.Button(c.Key(memoryModalKey("drafts-clear-all")), locales.MemoryDraftClearAll(), action.ButtonProps{
			Size: theme.Small,
		}).Shrink(0).Clicked() {
			cleared := 0
			for _, d := range visible {
				if err := st.DismissDraft(d.ID, true); err == nil {
					cleared++
				}
			}
			if cleared > 0 {
				if m.memDlg.editingDraft {
					m.resetMemoryForm()
				}
				m.toast(feedback.ToastProps{
					Title: locales.MemoryDraftClearedAllToast(strconv.Itoa(cleared)),
					Type:  feedback.ToastInfo,
				})
			}
		}
	})
	ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Gap(8).Children(func() {
		for _, d := range visible {
			m.memoryDraftCard(c, tk, st, d)
		}
	})
}

func (m *Model) memoryDraftCard(c *ui.Context, tk *theme.Tokens, st *config.MemoryStore, e config.MemoryEntry) {
	polishing := m.memDlg.polishingID == e.ID
	anyPolishing := m.memDlg.polishingID != ""
	ui.Column(c.Key(memoryModalKey("draft:"+e.ID))).Padding(10, 12).Gap(6).Radius(tk.BorderRadius).
		Border(1, tk.WarningBorder).Background(tk.BgElevated).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			display.Tag(c, memoryCategoryLabel(e.Category), display.TagProps{Size: theme.Small, Color: memoryCategoryColor(e.Category)}).Shrink(0)
			ui.Text(c, e.Title).FontSize(13).FontWeight(600).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
			if m.refineMemoryDraft != nil {
				polishLbl := locales.MemoryDraftPolish()
				if polishing {
					polishLbl = locales.MemoryDraftPolishing()
				}
				if action.Button(c.Key(memoryModalKey("polish:"+e.ID)), polishLbl, action.ButtonProps{Size: theme.Small}).
					Label("polish " + e.ID).Disabled(anyPolishing).Shrink(0).Clicked() {
					m.polishMemoryDraft(st, e)
				}
			}
			if action.Button(c.Key(memoryModalKey("approve:"+e.ID)), locales.MemoryDraftApprove(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Label("approve " + e.ID).Shrink(0).Clicked() {
				if _, err := st.ApproveDraft(e.ID); err == nil {
					m.toast(feedback.ToastProps{Title: locales.MemoryDraftApproved(), Type: feedback.ToastSuccess})
				}
			}
			if action.Button(c.Key(memoryModalKey("editdraft:"+e.ID)), locales.MemoryDraftEditApprove(), action.ButtonProps{Size: theme.Small}).Label("edit-approve " + e.ID).Shrink(0).Clicked() {
				m.openEditMemoryForm(e, true)
			}
			if action.Button(c.Key(memoryModalKey("ignore:"+e.ID)), locales.MemoryDraftIgnore(), action.ButtonProps{Size: theme.Small}).Label("ignore " + e.ID).Shrink(0).Clicked() {
				if err := st.DismissDraft(e.ID, true); err != nil {
					// The draft stays in the inbox so the user can retry.
					m.toast(feedback.ToastProps{Title: locales.MemorySaveFailed(), Description: err.Error(), Type: feedback.ToastError})
				} else {
					m.toast(feedback.ToastProps{Title: locales.MemoryDraftIgnored(), Type: feedback.ToastInfo})
				}
			}
		})
		ui.Text(c, e.Content).FontSize(12).TextColor(tk.TextSecondary).Selectable()
		m.memoryMetaRow(c, tk, e)
	})
}

func (m *Model) polishMemoryDraft(st *config.MemoryStore, e config.MemoryEntry) {
	if m.refineMemoryDraft == nil || m.memDlg.polishingID != "" {
		return
	}
	refine := m.refineMemoryDraft
	finish := func(polished config.MemoryEntry, err error) {
		m.memDlg.polishingID = ""
		if err != nil {
			m.toast(feedback.ToastProps{
				Title:       locales.MemoryDraftPolishFailed(),
				Description: err.Error(),
				Type:        feedback.ToastError,
			})
			return
		}
		saved := polished
		if st != nil {
			if up, uerr := st.Upsert(polished); uerr == nil {
				saved = up
			}
		}
		m.openEditMemoryForm(saved, true)
		m.toast(feedback.ToastProps{
			Title: locales.MemoryDraftPolishedToast(),
			Type:  feedback.ToastSuccess,
		})
	}
	if m.post == nil || m.background == nil {
		polished, err := refine(context.Background(), e)
		finish(polished, err)
		return
	}
	m.memDlg.polishingID = e.ID
	post := m.post
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		polished, err := refine(ctx, e)
		cancel()
		m.toMain(post, func() { finish(polished, err) })
	})
}

func (m *Model) openNewMemoryForm() {
	m.memDlg.adding = true
	m.memDlg.editingDraft = false
	m.memDlg.editID = ""
	m.memDlg.editBaseHash = ""
	m.memDlg.editBaseSync = ""
	m.memDlg.title = ""
	m.memDlg.content = ""
	m.memDlg.pathsText = ""
	m.memDlg.tagsText = ""
	m.memDlg.pinned = false
	m.memDlg.formScope = m.memDlg.scope
	m.memDlg.problem = ""
}

func (m *Model) openEditMemoryForm(e config.MemoryEntry, fromDraft bool) {
	m.memDlg.adding = true
	m.memDlg.editingDraft = fromDraft
	m.memDlg.editID = e.ID
	m.memDlg.editBaseHash, m.memDlg.editBaseSync = "", ""
	if e.FilePath != "" {
		m.memDlg.editBaseHash = e.KBFileHash
		m.memDlg.editBaseSync = e.KBSyncFingerprint
	}
	m.memDlg.category = e.Category
	m.memDlg.title = e.Title
	m.memDlg.content = e.Content
	m.memDlg.pathsText = strings.Join(e.Paths, ", ")
	m.memDlg.tagsText = strings.Join(e.Tags, ", ")
	m.memDlg.pinned = e.Pinned
	m.memDlg.formScope = e.Scope
	m.memDlg.problem = ""
}

func (m *Model) resetMemoryForm() {
	m.memDlg.adding = false
	m.memDlg.editingDraft = false
	m.memDlg.editID = ""
	m.memDlg.editBaseHash = ""
	m.memDlg.editBaseSync = ""
	m.memDlg.title = ""
	m.memDlg.content = ""
	m.memDlg.pathsText = ""
	m.memDlg.tagsText = ""
	m.memDlg.pinned = false
	m.memDlg.problem = ""
}

func (m *Model) memoryAddForm(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).Padding(10, 12).Gap(8).Shrink(0).Radius(tk.BorderRadius).Border(1, tk.Primary).Background(tk.BgElevated).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Brain()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			heading := locales.MemoryAdd()
			if m.memDlg.editingDraft {
				heading = locales.MemoryDraftEditApprove()
			}
			ui.Text(c, heading).FontSize(12).FontWeight(600).TextColor(tk.Text)
			ui.Spacer(c)
			for _, ct := range []struct {
				cat   config.MemoryCategory
				label string
			}{
				{config.MemoryCategoryPitfall, locales.MemoryCatPitfall()},
				{config.MemoryCategoryArchitecture, locales.MemoryCatArch()},
				{config.MemoryCategoryBuildTest, locales.MemoryCatBuild()},
				{config.MemoryCategoryConvention, locales.MemoryCatConvention()},
			} {
				v := action.ButtonVariant(0)
				if m.memDlg.category == ct.cat {
					v = action.Primary
				}
				if action.Button(c.Key(memoryModalKey("fcat:"+string(ct.cat))), ct.label, action.ButtonProps{Size: theme.Small, Variant: v}).Clicked() {
					m.memDlg.category = ct.cat
				}
			}
			if action.ActionIcon(c, lucide.X(), small(locales.ChangesClose())).Clicked() {
				m.resetMemoryForm()
			}
		})

		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.WorkflowName())
			field.Input(c, &m.memDlg.title, field.InputProps{Size: theme.Small, Placeholder: locales.MemoryTitlePlaceholder()}).Label(locales.WorkflowName())
		})
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.MemoryContentLabel())
			field.TextArea(c, &m.memDlg.content, field.TextAreaProps{
				Placeholder: locales.MemoryContentPlaceholder(),
				MinRows:     3,
				MaxRows:     6,
			}).Label(locales.MemoryContentLabel())
		})
		ui.Row(c).Gap(8).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				formLabel(c, tk, locales.MemoryPathsLabel())
				field.Input(c.Key(memoryModalKey("paths")), &m.memDlg.pathsText, field.InputProps{Size: theme.Small, Placeholder: locales.MemoryPathsPlaceholder()}).Label(locales.MemoryPathsLabel())
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				formLabel(c, tk, locales.MemoryTagsLabel())
				field.Input(c.Key(memoryModalKey("tags")), &m.memDlg.tagsText, field.InputProps{Size: theme.Small, Placeholder: locales.MemoryTagsPlaceholder()}).Label(locales.MemoryTagsLabel())
			})
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			choice.Checkbox(c, &m.memDlg.pinned, locales.MemoryPinnedLabel(), choice.CheckboxProps{})
			ui.Spacer(c)
			if action.Button(c, locales.ConfirmCancel(), action.ButtonProps{Size: theme.Small}).Clicked() {
				m.resetMemoryForm()
			}
			saveLabel := locales.MemorySave()
			if m.memDlg.editingDraft {
				saveLabel = locales.MemoryDraftApprove()
			}
			if action.Button(c, saveLabel, action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
				m.saveMemoryEntry()
			}
		})
		if m.memDlg.problem != "" {
			ui.Text(c, m.memDlg.problem).FontSize(12).TextColor(tk.ErrorText)
		}
	})
}

func splitCommaList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	raw = strings.ReplaceAll(raw, "，", ",")
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func (m *Model) saveMemoryEntry() {
	st := m.memoriesStore()
	if st == nil {
		m.memDlg.problem = locales.MemorySaveFailed()
		return
	}
	src := "manual"
	if s, ok := m.Selected(); ok {
		src = sessionTitle(s)
	}
	scope := m.memDlg.formScope
	if m.memDlg.editingDraft {
		scope = config.MemoryScopeProject
	}
	_, err := st.Upsert(config.MemoryEntry{
		ID:       m.memDlg.editID,
		Project:  m.memDlg.project,
		Scope:    scope,
		Status:   config.MemoryStatusActive,
		Category: m.memDlg.category,
		Title:    m.memDlg.title,
		Content:  m.memDlg.content,
		Paths:    splitCommaList(m.memDlg.pathsText),
		Tags:     splitCommaList(m.memDlg.tagsText),
		Pinned:   m.memDlg.pinned,
		Source:   src,
		// Only meaningful for Markdown-backed entries; the store keeps its
		// own link fields for JSON entries.
		KBFileHash:        m.memDlg.editBaseHash,
		KBSyncFingerprint: m.memDlg.editBaseSync,
	})
	if err != nil {
		m.memDlg.problem = err.Error()
		return
	}
	wasDraft := m.memDlg.editingDraft
	m.resetMemoryForm()
	if wasDraft {
		m.toast(feedback.ToastProps{Title: locales.MemoryDraftApproved(), Type: feedback.ToastSuccess})
	} else {
		m.toast(feedback.ToastProps{Title: locales.MemorySaved(), Type: feedback.ToastSuccess})
	}
}

func (m *Model) exportProjectKB() {
	st := m.memoriesStore()
	if st == nil {
		return
	}
	n, err := st.ExportProjectKB(m.memDlg.project)
	if err != nil {
		m.toast(feedback.ToastProps{Title: locales.MemoryExportKBFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	m.toast(feedback.ToastProps{Title: locales.MemoryExportedKB(strconv.Itoa(n)), Type: feedback.ToastSuccess})
}

func (m *Model) syncMemoriesToRuleFiles() {
	st := m.memoriesStore()
	if st == nil {
		return
	}
	var targets []string
	if m.memDlg.syncAgents {
		targets = append(targets, "AGENTS.md")
	}
	if m.memDlg.syncClaude {
		targets = append(targets, "CLAUDE.md")
	}
	if m.memDlg.syncGemini {
		targets = append(targets, filepath.Join(".gemini", "GEMINI.md"))
	}
	if len(targets) == 0 {
		return
	}
	n, err := st.SyncProjectRules(m.memDlg.project, targets)
	if err != nil {
		m.toast(feedback.ToastProps{Title: locales.MemorySyncFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	m.toast(feedback.ToastProps{Title: locales.MemorySynced(strconv.Itoa(n)), Type: feedback.ToastSuccess})
}

func (m *Model) memoryCard(c *ui.Context, tk *theme.Tokens, st *config.MemoryStore, e config.MemoryEntry) {
	border := tk.BorderSecondary
	if e.Pinned {
		border = tk.PrimaryBorder
	}
	ui.Column(c.Key(memoryModalKey("mem:"+e.ID))).Padding(10, 12).Gap(5).Radius(tk.BorderRadius).
		Border(1, border).Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			display.Tag(c, memoryCategoryLabel(e.Category), display.TagProps{Size: theme.Small, Color: memoryCategoryColor(e.Category)}).Shrink(0)
			if e.Pinned {
				display.Tag(c, locales.MemoryPinnedTag(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
			}
			if e.FilePath != "" {
				display.Tag(c, locales.MemoryKBReadOnlyBadge(), display.TagProps{Size: theme.Small}).Shrink(0)
			}
			ui.Text(c, e.Title).FontSize(13).FontWeight(600).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
			if e.FilePath == "" {
				pinIcon := lucide.Pin()
				if e.Pinned {
					pinIcon = lucide.PinOff()
				}
				if action.ActionIcon(c, pinIcon, small(locales.MemoryPinnedLabel())).Label("pin " + e.ID).Clicked() {
					updated := e
					updated.Pinned = !e.Pinned
					_, _ = st.Upsert(updated)
				}
			}
			if action.ActionIcon(c, lucide.Pencil(), small(locales.ReviewEditComment())).Label("edit " + e.ID).Clicked() {
				m.openEditMemoryForm(e, false)
			}
			if e.FilePath == "" {
				if action.ActionIcon(c, lucide.Trash2(), small(locales.SnippetsDelete())).Label("delete " + e.ID).Clicked() {
					_ = st.Delete(e.ID)
				}
			}
		})
		ui.Text(c, e.Content).FontSize(12).TextColor(tk.TextSecondary).Selectable()
		m.memoryMetaRow(c, tk, e)
	})
}

func (m *Model) memoryMetaRow(c *ui.Context, tk *theme.Tokens, e config.MemoryEntry) {
	if len(e.Paths) == 0 && len(e.Tags) == 0 && e.Hits == 0 && e.Source == "" {
		return
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
		for _, p := range e.Paths {
			ui.Text(c, p).Font("monospace").FontSize(10).TextColor(tk.TextTertiary).
				Padding(1, 5).Radius(tk.BorderRadiusXS).Background(tk.FillTertiary)
		}
		for _, tag := range e.Tags {
			ui.Text(c, "#"+tag).FontSize(10).TextColor(tk.TextDescription)
		}
		if e.Hits > 0 {
			ui.Text(c, locales.MemoryHitsCount(strconv.Itoa(e.Hits))).FontSize(10).TextColor(tk.Primary)
		}
		if e.Source != "" {
			ui.Text(c, e.Source).FontSize(11).TextColor(tk.TextQuaternary).SingleLine()
		}
	})
}

func memoryCategoryLabel(cat config.MemoryCategory) string {
	switch cat {
	case config.MemoryCategoryArchitecture:
		return locales.MemoryCatArch()
	case config.MemoryCategoryBuildTest:
		return locales.MemoryCatBuild()
	case config.MemoryCategoryConvention:
		return locales.MemoryCatConvention()
	default:
		return locales.MemoryCatPitfall()
	}
}

func memoryCategoryColor(cat config.MemoryCategory) display.TagColor {
	switch cat {
	case config.MemoryCategoryArchitecture:
		return display.TagProcessing
	case config.MemoryCategoryBuildTest:
		return display.TagSuccess
	case config.MemoryCategoryConvention:
		return display.TagColor("")
	default:
		return display.TagWarning
	}
}

// distillCurrentSessionMemory extracts reusable pitfalls, build commands, and
// conventions from the active session into the memory form (using the session's
// AI predictor when available, with a deterministic local fallback).
func (m *Model) distillCurrentSessionMemory() {
	s, ok := m.Selected()
	if !ok {
		return
	}
	fallbackTitle, fallbackBody := heuristicDistillSession(s)
	pred := m.predictors[s.Provider]
	if pred == nil {
		m.openNewMemoryForm()
		m.memDlg.category = config.MemoryCategoryPitfall
		m.memDlg.title = fallbackTitle
		m.memDlg.content = fallbackBody
		return
	}
	prompt := buildDistillPrompt(s)
	m.memDlg.distilling = true
	finish := func(raw string, err error) {
		m.memDlg.distilling = false
		m.openNewMemoryForm()
		m.memDlg.category = config.MemoryCategoryPitfall
		if err != nil || strings.TrimSpace(raw) == "" {
			m.memDlg.title = fallbackTitle
			m.memDlg.content = fallbackBody
			return
		}
		lines := strings.Split(strings.TrimSpace(raw), "\n")
		title := strings.TrimSpace(strings.TrimLeft(lines[0], "#*- "))
		body := strings.TrimSpace(strings.Join(lines[1:], "\n"))
		if body == "" {
			body = title
			title = fallbackTitle
		}
		m.memDlg.title = title
		m.memDlg.content = body
	}
	if m.post == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		out, err := pred(ctx, prompt, nil)
		finish(out, err)
		return
	}
	post := m.post
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		out, err := pred(ctx, prompt, nil)
		post(func() { finish(out, err) })
	})
}

func buildDistillPrompt(s agent.Snapshot) string {
	var b strings.Builder
	b.WriteString("Distill ONE reusable engineering lesson, pitfall, or project convention from this coding session so future AI agents avoid repeating mistakes.\n")
	b.WriteString("Output format: Line 1 = short title (max 10 words). Remaining lines = concise actionable rule (2-4 sentences).\n\n")
	start := max(0, len(s.Items)-8)
	for _, it := range s.Items[start:] {
		if strings.TrimSpace(it.Text) == "" {
			continue
		}
		text := it.Text
		if len(text) > 400 {
			text = text[:400] + "…"
		}
		role := "event"
		switch it.Kind {
		case agent.ItemUser:
			role = "user"
		case agent.ItemAgent:
			role = "agent"
		case agent.ItemTool:
			role = "tool"
		}
		fmt.Fprintf(&b, "[%s] %s\n", role, text)
	}
	return b.String()
}

func heuristicDistillSession(s agent.Snapshot) (title, body string) {
	title = sessionTitle(s)
	if title == "" {
		title = "Session takeaway"
	}
	var lastAgent string
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Items[i].Kind == agent.ItemAgent && strings.TrimSpace(s.Items[i].Text) != "" {
			lastAgent = strings.TrimSpace(s.Items[i].Text)
			break
		}
	}
	if len(lastAgent) > 280 {
		lastAgent = string([]rune(lastAgent)[:280]) + "…"
	}
	if lastAgent == "" {
		lastAgent = "Key conventions and fixes learned during " + title
	}
	return title, lastAgent
}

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

type memoryModalState struct {
	open       bool
	project    string
	filterCat  config.MemoryCategory // "" = all
	adding     bool
	distilling bool
	editID     string
	category   config.MemoryCategory
	title      string
	content    string
	problem    string
	syncAgents bool
	syncClaude bool
	syncGemini bool
	box        modalBoxSize
}

func (m *Model) memoriesStore() *config.MemoryStore {
	if m.settings.hooks != nil {
		return m.settings.hooks.Memories
	}
	return nil
}

// OpenMemoryHub opens the Shared Project Memory & Rule Sync Hub for the
// selected session's workspace (or home if none is selected).
func (m *Model) OpenMemoryHub() {
	m.memDlg.open = true
	m.memDlg.adding = false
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
}

func (m *Model) memoryModal(c *ui.Context, tk *theme.Tokens) {
	if !m.memDlg.open {
		m.memDlg.adding = false
		closedDialog(c, &m.memDlg.open)
		return
	}
	width, height := m.memDlg.box.resolve(c, 880, 600)
	title := locales.MemoryTitle()
	if m.memDlg.project != "" {
		title += " · " + filepath.Base(m.memDlg.project)
	}
	feedback.Modal(c, &m.memDlg.open, feedback.ModalProps{
		Title:    title,
		Width:    width,
		NoFooter: true,
	}, func() {
		m.memDlg.box.resizeChrome(c, tk, width, height, func() {
			ui.Column(c).Fill().Gap(10).Children(func() {
				// Header + Distill from session + New Memory.
				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, locales.MemoryDesc()).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.TextDescription)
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
							m.memDlg.adding = false
							m.memDlg.editID = ""
							m.memDlg.problem = ""
						} else {
							m.memDlg.adding = true
							m.memDlg.editID = ""
							m.memDlg.title = ""
							m.memDlg.content = ""
							m.memDlg.problem = ""
						}
					}
				})

				// Category filters + 3-engine sync bar.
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
					choice.Checkbox(c, &m.memDlg.syncAgents, "AGENTS.md", choice.CheckboxProps{})
					choice.Checkbox(c, &m.memDlg.syncClaude, "CLAUDE.md", choice.CheckboxProps{})
					choice.Checkbox(c, &m.memDlg.syncGemini, "GEMINI.md", choice.CheckboxProps{})
					if action.Button(c, locales.MemorySyncRules(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Shrink(0).Clicked() {
						m.syncMemoriesToRuleFiles()
					}
				})

				if m.memDlg.adding {
					m.memoryAddForm(c, tk)
				}

				st := m.memoriesStore()
				all := st.ListForProject(m.memDlg.project)
				var visible []config.MemoryEntry
				for _, e := range all {
					if m.memDlg.filterCat != "" && e.Category != m.memDlg.filterCat {
						continue
					}
					visible = append(visible, e)
				}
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

func (m *Model) memoryAddForm(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).Padding(10, 12).Gap(8).Shrink(0).Radius(tk.BorderRadius).Border(1, tk.Primary).Background(tk.BgElevated).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Brain()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.MemoryAdd()).FontSize(12).FontWeight(600).TextColor(tk.Text)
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
				m.memDlg.adding = false
				m.memDlg.editID = ""
				m.memDlg.problem = ""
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
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if action.Button(c, locales.ConfirmCancel(), action.ButtonProps{Size: theme.Small}).Clicked() {
				m.memDlg.adding = false
				m.memDlg.editID = ""
				m.memDlg.problem = ""
			}
			if action.Button(c, locales.MemorySave(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
				m.saveMemoryEntry()
			}
		})
		if m.memDlg.problem != "" {
			ui.Text(c, m.memDlg.problem).FontSize(12).TextColor(tk.ErrorText)
		}
	})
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
	_, err := st.Upsert(config.MemoryEntry{
		ID:       m.memDlg.editID,
		Project:  m.memDlg.project,
		Category: m.memDlg.category,
		Title:    m.memDlg.title,
		Content:  m.memDlg.content,
		Source:   src,
	})
	if err != nil {
		m.memDlg.problem = err.Error()
		return
	}
	m.memDlg.adding = false
	m.memDlg.editID = ""
	m.memDlg.title = ""
	m.memDlg.content = ""
	m.memDlg.problem = ""
	m.toast(feedback.ToastProps{Title: locales.MemorySaved(), Type: feedback.ToastSuccess})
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
	ui.Column(c.Key(memoryModalKey("mem:"+e.ID))).Padding(10, 12).Gap(5).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			display.Tag(c, memoryCategoryLabel(e.Category), display.TagProps{Size: theme.Small, Color: memoryCategoryColor(e.Category)}).Shrink(0)
			ui.Text(c, e.Title).FontSize(13).FontWeight(600).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
			if action.ActionIcon(c, lucide.Pencil(), small(locales.ReviewEditComment())).Label("edit " + e.ID).Clicked() {
				m.memDlg.adding = true
				m.memDlg.editID = e.ID
				m.memDlg.category = e.Category
				m.memDlg.title = e.Title
				m.memDlg.content = e.Content
				m.memDlg.problem = ""
			}
			if action.ActionIcon(c, lucide.Trash2(), small(locales.SnippetsDelete())).Label("delete " + e.ID).Clicked() {
				_ = st.Delete(e.ID)
			}
		})
		ui.Text(c, e.Content).FontSize(12).TextColor(tk.TextSecondary).Selectable()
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
		m.memDlg.adding = true
		m.memDlg.editID = ""
		m.memDlg.category = config.MemoryCategoryPitfall
		m.memDlg.title = fallbackTitle
		m.memDlg.content = fallbackBody
		return
	}
	prompt := buildDistillPrompt(s)
	m.memDlg.distilling = true
	finish := func(raw string, err error) {
		m.memDlg.distilling = false
		m.memDlg.adding = true
		m.memDlg.editID = ""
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

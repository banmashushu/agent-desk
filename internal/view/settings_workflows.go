package view

import (
	"errors"
	"log/slog"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

type templateKey int

// workflowSettings lists the workflow templates, built in and the user's,
// and adds and deletes the user's.
func (m *Model) workflowSettings(c *ui.Context, tk *theme.Tokens) {
	h := m.settings.hooks
	if h == nil || h.Templates == nil {
		return
	}
	settingsSection(c, tk, locales.WorkflowsTitle(), func() {
		ui.Text(c, locales.WorkflowsDesc("{task}")).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		ui.Row(c).Gap(6).Wrap().Children(func() {
			for _, w := range builtInWorkflows(m.core.Providers()) {
				display.Tag(c, w.name, display.TagProps{})
			}
		})
		formLabel(c, tk, locales.WorkflowsMine())
		if h.Templates.Broken() {
			ui.Text(c, locales.WorkflowsCorrupt()).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
			return
		}
		list := h.Templates.List()
		if len(list) == 0 {
			ui.Text(c, locales.WorkflowsEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		}
		for i, t := range list {
			m.templateRow(c.Key(templateKey(i)), tk, i, t)
		}
		m.templateForm(c, tk)
	})
}

func (m *Model) templateRow(c *ui.Context, tk *theme.Tokens, i int, t config.Template) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, t.Name).TextColor(tk.Text).SingleLine()
			ui.Text(c, firstLine(t.Text)).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).SingleLine()
		})
		del := action.ActionIcon(c, lucide.Trash2(), small(locales.WorkflowDelete())).Label(locales.WorkflowDelete() + " " + t.Name + " " + strconv.Itoa(i))
		if del.Clicked() {
			m.saveTemplate(m.settings.hooks.Templates.Delete(i))
		}
	})
}

// templateForm adds a template of the user's.
func (m *Model) templateForm(c *ui.Context, tk *theme.Tokens) {
	f := &m.settings.newTemplate
	ui.Column(c).Gap(6).Children(func() {
		field.Input(c, &f.Name, field.InputProps{Placeholder: locales.WorkflowName()}).Label(locales.WorkflowName())
		field.TextArea(c, &f.Text, field.TextAreaProps{Placeholder: locales.WorkflowText("{task}"), MinRows: 3, MaxRows: 8}).Label(locales.WorkflowText("{task}"))
		add := action.Button(c, locales.WorkflowAdd(), action.ButtonProps{}).AlignSelf(ui.Start)
		if add.Clicked() {
			if err := m.saveTemplate(m.settings.hooks.Templates.Add(*f)); err == nil {
				*f = config.Template{}
			}
		}
	})
}

// saveTemplate says when a template change was not kept.
func (m *Model) saveTemplate(err error) error {
	if err == nil {
		return nil
	}
	if !errors.Is(err, config.ErrBadTemplate) {
		slog.Warn("saving a template failed", "error", err)
	}
	m.settings.failure = locales.WorkflowSaveFailed()
	return err
}

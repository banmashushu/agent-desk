package view

import (
	"context"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/ports"
	"agent-desk/locales"
)

type portsKey string

type portsPanelState struct {
	loaded         bool
	loading        bool
	entries        []ports.Entry
	err            string
	confirmStopPID int
}

func (m *Model) refreshPorts() {
	if m.portsPanel.loading {
		return
	}
	m.portsPanel.loading = true
	listFn := m.listPorts
	if listFn == nil {
		listFn = ports.List
	}
	apply := func(entries []ports.Entry, err error) {
		m.portsPanel.loading = false
		m.portsPanel.loaded = true
		if err != nil {
			m.portsPanel.err = err.Error()
			return
		}
		m.portsPanel.err = ""
		m.portsPanel.entries = entries
	}
	if m.post == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		entries, err := listFn(ctx)
		cancel()
		apply(entries, err)
		return
	}
	post := m.post
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		entries, err := listFn(ctx)
		cancel()
		post(func() { apply(entries, err) })
	})
}

// panelPortsSection lists locally listening TCP dev-server ports with 1-click
// Web Preview, external browser open, and process stop actions.
func (m *Model) panelPortsSection(c *ui.Context, tk *theme.Tokens) {
	if !m.portsPanel.loaded && !m.portsPanel.loading {
		m.refreshPorts()
	}

	ui.Column(c).Padding(10).Gap(8).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Radio()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.PortsTitle()).Grow(1).FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
			if action.ActionIcon(c.Key(portsKey("refresh")), lucide.RefreshCw(), small(locales.ChangesRefresh())).
				Label(locales.ChangesRefresh()).Disabled(m.portsPanel.loading).Clicked() {
				m.refreshPorts()
			}
		})

		if m.portsPanel.err != "" {
			ui.Text(c, m.portsPanel.err).FontSize(11).TextColor(tk.ErrorText)
		}

		if len(m.portsPanel.entries) == 0 {
			if m.portsPanel.err == "" {
				ui.Text(c, locales.PortsEmpty()).FontSize(12).TextColor(tk.TextDescription)
			}
			return
		}

		for _, e := range m.portsPanel.entries {
			ent := e
			portStr := strconv.Itoa(ent.Port)
			ui.Row(c.Key(portsKey(portStr+":"+strconv.Itoa(ent.PID)))).Padding(7, 9).Gap(8).
				AlignItems(ui.Center).Radius(tk.BorderRadius).Background(tk.FillQuaternary).
				Border(1, tk.BorderSecondary).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(tk.Success).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, ":"+portStr).Font("monospace").FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
					ui.Text(c, ent.Command+" · PID "+strconv.Itoa(ent.PID)).FontSize(11).TextColor(tk.TextDescription).SingleLine()
				})
				if action.Button(c.Key(portsKey("prev:"+portStr)), locales.PortsPreview(), action.ButtonProps{
					Size: theme.Small, Variant: action.Text,
				}).Shrink(0).Clicked() {
					m.HandleWebTargetClick(ent.URL(), false)
				}
				if action.ActionIcon(c.Key(portsKey("ext:"+portStr)), lucide.ExternalLink(), small(locales.WebPreviewOpenExternal())).
					Label(locales.WebPreviewOpenExternal() + " " + portStr).Clicked() {
					m.HandleWebTargetClick(ent.URL(), true)
				}
				if m.portsPanel.confirmStopPID == ent.PID {
					if action.Button(c.Key(portsKey("kill-confirm:"+portStr)), locales.PortsStop(), action.ButtonProps{
						Size: theme.Small, Variant: action.Primary,
					}).Label(locales.PortsStop() + " " + portStr).Shrink(0).Clicked() {
						m.portsPanel.confirmStopPID = 0
						killFn := m.killPortPID
						if killFn == nil {
							daemonPID := m.daemonStatus.PID
							killFn = func(pid int) error {
								return ports.KillProtected(pid, daemonPID)
							}
						}
						if err := killFn(ent.PID); err != nil {
							m.toast(feedback.ToastProps{Title: locales.PortsStopFailed(), Description: err.Error(), Type: feedback.ToastError})
						} else {
							m.toast(feedback.ToastProps{Title: locales.PortsStoppedToast(portStr), Type: feedback.ToastSuccess})
							m.refreshPorts()
						}
					}
					if action.ActionIcon(c.Key(portsKey("kill-cancel:"+portStr)), lucide.X(), small(locales.NewSessionCancel())).Clicked() {
						m.portsPanel.confirmStopPID = 0
					}
				} else if action.ActionIcon(c.Key(portsKey("kill:"+portStr)), lucide.Square(), small(locales.PortsStop())).
					Label(locales.PortsStop() + " " + portStr).Clicked() {
					m.portsPanel.confirmStopPID = ent.PID
				}
			})
		}
	})
}

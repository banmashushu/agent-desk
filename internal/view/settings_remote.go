package view

import (
	"context"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/theme"
	"rsc.io/qr"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

func (m *Model) applyRemoteSettings(next config.Settings) {
	if next.Remote.Enabled {
		next.Remote.EnsureToken()
	}
	m.saveChoices(next)
	h := m.settings.hooks
	if h != nil && h.Remote.Apply != nil {
		if err := h.Remote.Apply(next.Remote); err != nil {
			m.settings.remoteStatusErr = true
			m.settings.remoteStatusMsg = err.Error()
			return
		}
	}
	m.settings.remoteStatusErr = false
	m.settings.remoteStatusMsg = ""
	m.toasts = append(m.toasts, feedback.ToastProps{Title: locales.SettingsRemoteSaved(), Type: feedback.ToastSuccess})
}

func (m *Model) cachedRemoteQR(url string) *qr.Code {
	if url == "" {
		return nil
	}
	if m.settings.remoteQRURL == url && m.settings.remoteQRCode != nil {
		return m.settings.remoteQRCode
	}
	code, err := qr.Encode(url, qr.M)
	if err != nil {
		return nil
	}
	m.settings.remoteQRURL = url
	m.settings.remoteQRCode = code
	return code
}

func drawQRCodeCanvas(c *ui.Context, code *qr.Code, size float32) {
	ui.Box(c).Size(size, size).Shrink(0).Radius(8).Background(ui.RGB(255, 255, 255)).Clip().Draw(func(p *ui.Painter, r ui.Rect) {
		white := ui.RGB(255, 255, 255)
		black := ui.RGB(16, 16, 16)
		p.Fill(r, white, 0)
		if code == nil || code.Size <= 0 {
			return
		}
		const quiet = 3
		totalModules := code.Size + quiet*2
		cell := float32(math.Floor(float64(min(r.W, r.H)) / float64(totalModules)))
		if cell < 1 {
			cell = min(r.W, r.H) / float32(totalModules)
		}
		gridPx := cell * float32(totalModules)
		ox := r.X + (r.W-gridPx)/2 + float32(quiet)*cell
		oy := r.Y + (r.H-gridPx)/2 + float32(quiet)*cell
		for y := 0; y < code.Size; y++ {
			for x := 0; x < code.Size; x++ {
				if code.Black(x, y) {
					p.Fill(ui.Rect{
						X: ox + float32(x)*cell,
						Y: oy + float32(y)*cell,
						W: cell,
						H: cell,
					}, black, 0)
				}
			}
		}
	})
}

func (m *Model) remoteSettings(c *ui.Context, tk *theme.Tokens) {
	h := m.settings.hooks
	if h == nil || h.Remote.Apply == nil {
		return
	}
	cur := h.Store.Get()
	next := cur

	settingsSection(c, tk, locales.SettingsRemoteTitle(), func() {
		ui.Text(c, locales.SettingsRemoteDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)

		switchRow(c, tk, &next.Remote.Enabled, locales.SettingsRemoteEnable(), locales.SettingsRemoteEnableDesc())
		switchRow(c, tk, &next.Remote.BindLAN, locales.SettingsRemoteBindLAN(), locales.SettingsRemoteBindLANDesc())
		switchRow(c, tk, &next.Remote.NotifyAsk, locales.SettingsRemoteNotifyAsk(), "")
		switchRow(c, tk, &next.Remote.NotifyDone, locales.SettingsRemoteNotifyDone(), "")

		if !reflect.DeepEqual(next.Remote, cur.Remote) {
			m.applyRemoteSettings(next)
			cur = next
		}

		// Live bridge status & offline scannable QR code card.
		if h.Remote.Status != nil {
			running, bridgeURL := h.Remote.Status()
			if running && bridgeURL != "" {
				qrCode := m.cachedRemoteQR(bridgeURL)
				ui.Row(c).Padding(12).Gap(14).AlignItems(ui.Center).Radius(tk.BorderRadius).
					Background(tk.BgElevated).Border(1, tk.BorderSecondary).Children(func() {
					if qrCode != nil {
						drawQRCodeCanvas(c, qrCode, 148)
					}
					ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(8).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
							ui.Text(c, locales.SettingsRemoteQRTitle()).FontSize(13).FontWeight(600).TextColor(tk.Text)
							display.Tag(c, locales.ConnectorsEnabled(), display.TagProps{
								Size:  theme.Small,
								Color: display.TagSuccess,
							}).Shrink(0)
						})
						if cur.Remote.BindLAN {
							ui.Text(c, locales.SettingsRemoteQRLANHint()).FontSize(12).TextColor(tk.TextSecondary)
						} else {
							ui.Text(c, locales.SettingsRemoteQRLocalHint()).FontSize(12).TextColor(tk.WarningText)
						}
						ui.Text(c, bridgeURL).Font("monospace").FontSize(11).TextColor(tk.TextDescription).Selectable()
						ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
							if action.Button(c, locales.SettingsRemoteCopyURL(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Shrink(0).Clicked() {
								c.WriteClipboard(bridgeURL)
								m.toasts = append(m.toasts, feedback.ToastProps{Title: locales.SettingsRemoteURLCopied(), Type: feedback.ToastSuccess})
							}
							if action.Button(c, locales.SettingsRemoteRegenToken(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
								updated := h.Store.Get()
								updated.Remote.Token = config.GenerateRemoteToken()
								m.applyRemoteSettings(updated)
							}
						})
					})
				})
			} else {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					display.Tag(c, locales.SettingsRemoteStopped(), display.TagProps{Size: theme.Small}).Shrink(0)
					if action.Button(c, locales.SettingsRemoteRegenToken(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
						updated := h.Store.Get()
						updated.Remote.Token = config.GenerateRemoteToken()
						m.applyRemoteSettings(updated)
					}
				})
			}
		}

		ui.Row(c).Gap(10).AlignItems(ui.End).Children(func() {
			ui.Column(c).Width(130).Gap(4).Children(func() {
				formLabel(c, tk, locales.SettingsRemotePort())
				field.Input(c, &m.settings.remotePortText, field.InputProps{Placeholder: "19333"}).Label(locales.SettingsRemotePort())
			})
			ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
				formLabel(c, tk, locales.SettingsRemoteWebhook())
				field.Input(c, &m.settings.remoteWebhookURL, field.InputProps{Placeholder: "https://hooks.slack.com/... or https://open.feishu.cn/..."}).Label(locales.SettingsRemoteWebhook())
			})
		})

		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if action.Button(c, locales.SettingsRemoteSave(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
				updated := h.Store.Get()
				if p, err := strconv.Atoi(strings.TrimSpace(m.settings.remotePortText)); err == nil && p >= 1024 && p <= 65535 {
					updated.Remote.Port = p
				} else {
					m.settings.remotePortText = strconv.Itoa(updated.Remote.EffectivePort())
				}
				updated.Remote.WebhookURL = strings.TrimSpace(m.settings.remoteWebhookURL)
				m.applyRemoteSettings(updated)
			}
			if h.Remote.TestWebhook != nil && strings.TrimSpace(m.settings.remoteWebhookURL) != "" {
				if action.Button(c, locales.SettingsRemoteTestWebhook(), action.ButtonProps{Size: theme.Small}).
					Disabled(m.settings.remoteTesting).Clicked() {
					url := strings.TrimSpace(m.settings.remoteWebhookURL)
					testFn := h.Remote.TestWebhook
					m.settings.remoteTesting = true
					m.runAgentOp(func() func() {
						ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
						defer cancel()
						err := testFn(ctx, url)
						return func() {
							m.settings.remoteTesting = false
							if err != nil {
								m.settings.remoteStatusErr = true
								m.settings.remoteStatusMsg = err.Error()
								return
							}
							m.settings.remoteStatusErr = false
							m.settings.remoteStatusMsg = locales.SettingsRemoteWebhookOk()
						}
					})
				}
			}
		})

		if m.settings.remoteStatusMsg != "" {
			col := tk.SuccessText
			if m.settings.remoteStatusErr {
				col = tk.ErrorText
			}
			ui.Text(c, m.settings.remoteStatusMsg).FontSize(tk.FontSizeSM).TextColor(col)
		}
	})
}

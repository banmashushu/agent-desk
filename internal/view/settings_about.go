package view

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/markdown"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/buildinfo"
	"agent-desk/locales"
)

type updateCheckState struct {
	checking      bool
	done          bool
	quiet         bool
	autoStarted   bool
	hasUpdate     bool
	latest        string
	releaseURL    string
	releaseNotes  string
	assetName     string
	assetURL      string
	checksumURL   string
	downloading   bool
	installing    bool
	dlDone        int64
	dlTotal       int64
	installed     bool
	needsRelaunch bool
	err           string
	// seq numbers the checks started: only the latest one's result shows.
	seq int
}

// aboutSettings shows Agent Desk's version, embedded git commit/build time,
// runtime info, release notes, update check / in-app download, and diagnostics.
func (m *Model) aboutSettings(c *ui.Context, tk *theme.Tokens) {
	info := buildinfo.Current()
	settingsSection(c, tk, locales.SettingsAbout(), func() {
		aboutRow(c, tk, locales.AboutVersion(), "v"+info.Version)
		if info.Commit != "" {
			commit := info.ShortCommit
			if info.Dirty {
				commit += " (modified)"
			}
			aboutRow(c, tk, locales.AboutCommit(), commit)
		}
		aboutRow(c, tk, locales.AboutBuildTime(), info.ShortBuildTime())
		aboutRow(c, tk, locales.AboutGoVersion(), info.GoVersion+" · "+info.OS+"/"+info.Arch)
		ui.Row(c).Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Children(func() {
			if action.Button(c, locales.AboutCopyDiag(), action.ButtonProps{Size: theme.Small}).Clicked() {
				var claude, codex, agy, git string
				if m.settings.hooks != nil {
					t := m.settings.hooks.InUse
					claude, codex, agy, git = t.Claude, t.Codex, t.Antigravity, t.Git
				}
				c.WriteClipboard(info.Diagnostics(claude, codex, agy, git))
				feedback.ShowToast(c, feedback.ToastProps{Title: locales.AboutCopiedDiag(), Type: feedback.ToastSuccess})
			}
			if buildinfo.Changelog() != "" {
				if action.Button(c, locales.AboutChangelog(), action.ButtonProps{Size: theme.Small}).Clicked() {
					m.changelogOpen = true
				}
			}
			if action.Button(c, locales.OnboardingOpen(), action.ButtonProps{Size: theme.Small}).Clicked() {
				m.OpenOnboarding()
			}
			checkLabel := locales.AboutCheckUpdates()
			if m.updateCheck.checking {
				checkLabel = locales.AboutCheckingUpdates()
			}
			// The quiet check at launch may be running: the user's click shows
			// its answer rather than asking GitHub a second time. A download
			// or install in progress keeps the result it acts on.
			busy := (m.updateCheck.checking && !m.updateCheck.quiet) || m.updateCheck.downloading || m.updateCheck.installing
			if action.Button(c, checkLabel, action.ButtonProps{Size: theme.Small}).Disabled(busy).Clicked() {
				m.startUpdateCheck(info.Version)
			}
		})
		if m.updateCheck.done {
			switch {
			case m.updateCheck.err != "" && !m.updateCheck.quiet:
				ui.Text(c, locales.AboutUpdateFailed(m.updateCheck.err)).FontSize(12).TextColor(tk.ErrorText)
			case m.updateCheck.installed:
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					msg := locales.AboutUpdateInstallerStarted(m.updateCheck.latest)
					if m.updateCheck.needsRelaunch {
						msg = locales.AboutUpdateInstalled(m.updateCheck.latest)
					}
					ui.Text(c, msg).FontSize(12).FontWeight(500).TextColor(tk.SuccessText)
					if m.updateCheck.needsRelaunch && m.settings.hooks != nil && m.settings.hooks.Relaunch != nil {
						if action.Button(c, locales.AppRelaunch(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
							m.settings.hooks.Relaunch()
						}
					}
				})
			case m.updateCheck.hasUpdate:
				ui.Column(c).Gap(6).FillWidth().Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, locales.AboutUpdateAvailable(m.updateCheck.latest, "v"+info.Version)).FontSize(12).FontWeight(500).TextColor(tk.Primary)
						if m.updateCheck.assetURL != "" {
							btnLabel := locales.AboutDownloadUpdate()
							busy := m.updateCheck.downloading || m.updateCheck.installing
							if m.updateCheck.installing {
								btnLabel = locales.AboutInstallingUpdate()
							} else if m.updateCheck.downloading {
								btnLabel = locales.AboutDownloadingUpdate(formatBytesProgress(m.updateCheck.dlDone, m.updateCheck.dlTotal))
							}
							if action.Button(c, btnLabel, action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Disabled(busy).Clicked() {
								m.startDownloadUpdate()
							}
						}
						if m.updateCheck.releaseURL != "" {
							variant := action.Link
							if m.updateCheck.assetURL == "" {
								variant = action.Primary
							}
							if action.Button(c, locales.AboutOpenRelease(), action.ButtonProps{Size: theme.Small, Variant: variant}).Clicked() {
								m.HandleWebTargetClick(m.updateCheck.releaseURL, true)
							}
						}
					})
					if m.updateCheck.releaseNotes != "" {
						ui.Scroll(c).MaxHeight(160).FillWidth().Padding(8, 10).Radius(tk.BorderRadius).
							Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
							markdown.Markdown(c, m.updateCheck.releaseNotes, markdown.MarkdownProps{
								Variant: markdown.Chat, FontSize: 12, LineHeight: 1.5,
							})
						})
					}
				})
			case !m.updateCheck.quiet:
				ui.Text(c, locales.AboutUpToDate(m.updateCheck.latest)).FontSize(12).TextColor(tk.SuccessText)
			}
		}
	})
}

func formatBytesProgress(done, total int64) string {
	mb := func(b int64) string { return fmt.Sprintf("%.1f MB", float64(b)/(1024*1024)) }
	if total > 0 {
		return fmt.Sprintf("%s / %s", mb(done), mb(total))
	}
	return mb(done)
}

// ScheduleAutoUpdateCheck runs a single quiet background release check shortly
// after the window opens, lighting up the sidebar update pill if a newer
// GitHub Release exists.
func (m *Model) ScheduleAutoUpdateCheck() {
	if m.updateCheck.autoStarted || m.post == nil {
		return
	}
	m.updateCheck.autoStarted = true
	post := m.post
	ver := buildinfo.Current().Version
	m.after(3*time.Second, func() {
		post(func() {
			if m.updateCheck.checking || m.updateCheck.done {
				return
			}
			m.startUpdateCheckMode(ver, true)
		})
	})
}

// startUpdateCheck is the user's check from Settings. One asked while the
// quiet check at launch runs takes that check over: its result, error or
// "up to date" included, shows; no second request is made, also for a
// click seen again in another build pass.
func (m *Model) startUpdateCheck(currentVersion string) {
	if m.updateCheck.downloading || m.updateCheck.installing {
		return // the update being fetched is the one checked
	}
	if m.updateCheck.checking {
		// Already asking: shown from now on, never asked twice.
		m.updateCheck.quiet = false
		return
	}
	m.startUpdateCheckMode(currentVersion, false)
}

// startUpdateCheckMode checks for updates: quietly at launch, where only an
// update shows (the sidebar's version pill), or for the user. Both go
// through buildinfo.CheckForUpdates, with its release repository and
// channel.
func (m *Model) startUpdateCheckMode(currentVersion string, quiet bool) {
	seq := m.updateCheck.seq + 1
	m.updateCheck = updateCheckState{
		checking:    true,
		quiet:       quiet,
		autoStarted: m.updateCheck.autoStarted,
		seq:         seq,
	}
	repoDir, _ := os.Getwd()
	if m.post == nil {
		res, err := buildinfo.CheckForUpdates(context.Background(), currentVersion, repoDir)
		m.finishUpdateCheck(res, err)
		return
	}
	post := m.post
	m.background(func() {
		res, err := buildinfo.CheckForUpdates(context.Background(), currentVersion, repoDir)
		post(func() {
			if m.updateCheck.seq != seq {
				return // a later check replaced this one
			}
			m.finishUpdateCheck(res, err)
		})
	})
}

func (m *Model) finishUpdateCheck(res buildinfo.UpdateResult, err error) {
	m.updateCheck.checking = false
	m.updateCheck.done = true
	if err != nil {
		m.updateCheck.err = err.Error()
		return
	}
	m.updateCheck.hasUpdate = res.HasUpdate
	m.updateCheck.latest = res.Latest
	m.updateCheck.releaseURL = res.ReleaseURL
	m.updateCheck.releaseNotes = res.ReleaseNotes
	m.updateCheck.assetName = res.AssetName
	m.updateCheck.assetURL = res.AssetURL
	m.updateCheck.checksumURL = res.ChecksumURL
}

func (m *Model) startDownloadUpdate() {
	if m.updateCheck.downloading || m.updateCheck.installing || m.updateCheck.assetURL == "" {
		return
	}
	res := buildinfo.UpdateResult{
		Latest:      m.updateCheck.latest,
		AssetName:   m.updateCheck.assetName,
		AssetURL:    m.updateCheck.assetURL,
		ChecksumURL: m.updateCheck.checksumURL,
	}
	m.updateCheck.downloading = true
	m.updateCheck.installing = false
	m.updateCheck.dlDone = 0
	m.updateCheck.dlTotal = 0
	m.updateCheck.err = ""
	m.updateCheck.quiet = false

	post := m.post
	if post == nil {
		relaunch, err := buildinfo.DownloadAndApplyUpdate(context.Background(), res, nil)
		m.finishDownloadUpdate(relaunch, err)
		return
	}
	m.background(func() {
		relaunch, err := buildinfo.DownloadAndApplyUpdate(context.Background(), res, func(done, total int64) {
			post(func() {
				m.updateCheck.dlDone = done
				m.updateCheck.dlTotal = total
				if total > 0 && done >= total {
					m.updateCheck.downloading = false
					m.updateCheck.installing = true
				}
			})
		})
		post(func() { m.finishDownloadUpdate(relaunch, err) })
	})
}

func (m *Model) finishDownloadUpdate(needsRelaunch bool, err error) {
	m.updateCheck.downloading = false
	m.updateCheck.installing = false
	if err != nil {
		m.updateCheck.err = err.Error()
		m.toast(feedback.ToastProps{Title: locales.AboutUpdateFailed(err.Error()), Type: feedback.ToastError})
		return
	}
	m.updateCheck.installed = true
	m.updateCheck.needsRelaunch = needsRelaunch
	msg := locales.AboutUpdateInstallerStarted(m.updateCheck.latest)
	if needsRelaunch {
		msg = locales.AboutUpdateInstalled(m.updateCheck.latest)
	}
	m.toast(feedback.ToastProps{Title: msg, Type: feedback.ToastSuccess})
}

func (m *Model) changelogModal(c *ui.Context, tk *theme.Tokens) {
	if !m.changelogOpen {
		closedDialog(c, &m.changelogOpen)
		return
	}
	notes := buildinfo.Changelog()
	if notes == "" {
		notes = "Agent Desk " + buildinfo.Current().Label()
	}
	feedback.Modal(c, &m.changelogOpen, feedback.ModalProps{
		Title: locales.AboutChangelogTitle(), Width: 680, NoFooter: true,
	}, func() {
		ui.Scroll(c).MaxHeight(520).Padding(4, 2).Children(func() {
			markdown.Markdown(c, notes, markdown.MarkdownProps{
				Variant: markdown.Chat, FontSize: 13, LineHeight: 1.55,
			})
		})
	})
	_ = tk
}

func aboutRow(c *ui.Context, tk *theme.Tokens, label, val string) {
	ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).Width(100).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).Shrink(0)
		ui.Text(c, val).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.Text).Selectable()
	})
}

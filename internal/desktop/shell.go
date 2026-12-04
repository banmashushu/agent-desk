package desktop

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"time"

	"github.com/egoist/mygo"

	"agent-desk/internal/agent"
	"agent-desk/internal/chromeuse"
	"agent-desk/internal/computeruse"
	"agent-desk/internal/config"
	"agent-desk/internal/remote"
	"agent-desk/internal/view"
	"agent-desk/internal/workflow"
	"agent-desk/locales"
)

// shell is agent-desk's place in the system: its window, menu bar, Dock
// badge, notifications and quitting. Its fields are used on the main
// thread only.
type shell struct {
	eng         *engine
	model       *view.Model
	alerter     *alerter
	automations *automationScheduler
	guard       *quitGuard
	tray        *trayController
	quickAsk    *quickAskController
	sleep       *sleepGuard
	watcher     *workspaceWatcher
	win         *mygo.Window
	unfollow    func()
	// Chrome status updates may arrive out of order: hudGate orders the
	// floating HUD (callback goroutines), uiGate the window state (main
	// thread).
	chromeHUDGate chromeSeqGate
	chromeUIGate  chromeSeqGate
}

func newShell(eng *engine, settings *config.Store, templates *config.Templates, envs *config.Environments, snippets *config.Snippets, workflows *config.Workflows, automations *config.Automations, memories *config.MemoryStore, previewAuth *config.PreviewAuthStore, suggestions *config.Suggestions) *shell {
	s := &shell{eng: eng, model: view.NewModel(eng.desk)}
	s.guard = &quitGuard{
		busy:     func() int { return busySessions(eng.desk.Sessions()) },
		ask:      askToQuit,
		quit:     mygo.App.Quit,
		relaunch: func() { mygo.App.Relaunch() },
	}
	s.model.UseSettings(view.Settings{
		Store:        settings,
		Templates:    templates,
		Environments: envs,
		Snippets:     snippets,
		Workflows:    workflows,
		Automations:  automations,
		Memories:     memories,
		PreviewAuth:  previewAuth,
		InUse:        eng.tools,
		Relaunch:     s.guard.restart,
		Locale:       mygo.App.ChosenLocale,
		SetLocale: func(tag string) {
			mygo.App.SetLocale(tag)
			mygo.App.SetMenu(s.menu())
		},
		Automation: view.AutomationHooks{
			CheckChrome: func(ctx context.Context) (string, error) {
				if eng.chrome == nil {
					return "", errors.New("chromeuse unavailable")
				}
				info, err := eng.chrome.CheckConnection(ctx)
				return info.Browser, err
			},
			OpenChromeLogin: func() error {
				if eng.chrome == nil {
					return errors.New("chromeuse unavailable")
				}
				return eng.chrome.OpenVisibleForLogin()
			},
			OpenChromeRemoteDebug: chromeuse.OpenRemoteDebuggingPage,
			BridgeStatus: func() (bool, int) {
				if eng.chrome == nil {
					return false, chromeuse.DefaultBridgePort
				}
				port := eng.chrome.BridgePort()
				if port == 0 {
					port = chromeuse.DefaultBridgePort
				}
				return eng.chrome.BridgeConnected(), port
			},
			BridgePaired: func() bool {
				return eng.chrome != nil && eng.chrome.BridgePaired()
			},
			PairChromeExtension: func() (string, error) {
				if eng.chrome == nil {
					return "", errors.New("chromeuse unavailable")
				}
				code, _, err := eng.chrome.BeginBridgePairing()
				return code, err
			},
			UnpairChromeExtension: func() error {
				if eng.chrome == nil {
					return nil
				}
				return eng.chrome.UnpairBridge()
			},
			OpenExtensionDir: openChromeExtensionDir,
			FocusChromeTab: func(sessionID string) error {
				if eng.chrome == nil {
					return errors.New("chromeuse unavailable")
				}
				// Focus the tab of the session the preview belongs to; never
				// the most recently active (possibly other) session's tab.
				return eng.chrome.FocusSessionTab(context.Background(), sessionID)
			},
			CheckPermissions: func() view.ComputerPerms {
				if eng.computer == nil {
					return view.ComputerPerms{}
				}
				st, err := eng.computer.CheckPermissions()
				if err != nil {
					return view.ComputerPerms{Supported: false, Err: err.Error()}
				}
				return view.ComputerPerms{Supported: true, ScreenRecording: st.ScreenRecording, Accessibility: st.Accessibility}
			},
			RequestPermissions: func(screen, accessibility bool) view.ComputerPerms {
				if eng.computer == nil {
					return view.ComputerPerms{}
				}
				st, err := eng.computer.RequestPermissions(screen, accessibility)
				if err != nil {
					return view.ComputerPerms{Supported: false, Err: err.Error()}
				}
				return view.ComputerPerms{Supported: true, ScreenRecording: st.ScreenRecording, Accessibility: st.Accessibility}
			},
			EmergencyStop: func() {
				var sid string
				if eng.computer != nil {
					if s := eng.computer.EmergencyStop(); s != "" {
						sid = s
					}
				}
				if eng.chrome != nil {
					if s := eng.chrome.EmergencyStop(); s != "" {
						sid = s
					}
				}
				if sid != "" {
					_ = eng.desk.Interrupt(sid)
				}
			},
		},
		Agents: view.AgentsHooks{
			List:   eng.discoveredAgents,
			Rescan: eng.syncDiscoveredAgents,
			Toggle: eng.setAgentEnabled,
			Save:   eng.saveCustomAgent,
			Delete: eng.deleteCustomAgent,
			Test:   eng.testDiscoveredAgent,
		},
		WorkflowsRun: view.WorkflowsHook{
			Start: func(ctx context.Context, req workflow.RunRequest) (workflow.RunRecord, error) {
				if eng.workflows == nil {
					return workflow.RunRecord{}, errors.New("workflow engine unavailable")
				}
				return eng.workflows.Start(ctx, req)
			},
			ApproveGate: func(runID, nodeID, note string) error {
				if eng.workflows == nil {
					return errors.New("workflow engine unavailable")
				}
				return eng.workflows.ApproveGate(runID, nodeID, note)
			},
			Stop: func(runID string) {
				if eng.workflows != nil {
					eng.workflows.Stop(runID)
				}
			},
			TriggerCIFix: func(ctx context.Context, dir, branch string, runID int64, provider agent.Provider) (workflow.RunRecord, error) {
				rec, _, err := eng.triggerCIFix(ctx, CIFixRequest{
					Dir:      dir,
					Branch:   branch,
					RunID:    runID,
					Provider: provider,
					Worktree: true,
					Trigger:  "github_ci_failure",
				})
				return rec, err
			},
			Subscribe: func(fn func(workflow.RunRecord)) func() {
				if eng.workflows == nil {
					return func() {}
				}
				return eng.workflows.Subscribe(fn)
			},
		},
		Remote: view.RemoteHooks{
			Apply: func(cfg config.RemoteSettings) error {
				if eng.remote == nil {
					return errors.New("remote bridge unavailable")
				}
				return eng.remote.Apply(cfg)
			},
			Status: func() (bool, string) {
				if eng.remote == nil {
					return false, ""
				}
				return eng.remote.Status()
			},
			TestWebhook: func(ctx context.Context, webhookURL string) error {
				return remote.SendWebhook(ctx, webhookURL, "[Agent Desk] Remote approval webhook test succeeded.")
			},
		},
	})
	emergencyStopAll := func() {
		var sid string
		if eng.computer != nil {
			if id := eng.computer.EmergencyStop(); id != "" {
				sid = id
			}
		}
		if eng.chrome != nil {
			if id := eng.chrome.EmergencyStop(); id != "" {
				sid = id
			}
		}
		if sid != "" {
			_ = eng.desk.Interrupt(sid)
		}
		if s.win != nil {
			s.win.Update(func() {
				s.model.SetComputerControlActive(false, "")
				s.model.UpdateChromePreview(view.ChromeLiveFrame{Active: false, Released: true})
			})
		}
	}
	if eng.computer != nil {
		eng.computer.SetStopHandler(emergencyStopAll)
	}
	compHandler := func(u computeruse.StatusUpdate) {
		if s.win != nil {
			s.win.Update(func() { s.model.SetComputerControlActive(u.Active, u.BundleID) })
		}
	}
	eng.onCompUse.Store(&compHandler)
	if eng.chrome != nil {
		// Called once per session that owned the tab the user canceled in
		// Chrome's debugger bar: interrupt exactly that session, and leave the
		// HUD and live preview alone while another session still drives Chrome.
		eng.chrome.SetOnUserCancel(func(sid string) {
			if sid != "" {
				_ = eng.desk.Interrupt(sid)
			}
			stillActive := ""
			if eng.chrome.IsActive() {
				stillActive = "chrome"
			}
			s.applyChromeIdle(sid, true, stillActive, 0)
		})
		eng.chrome.SetOnStatus(func(u chromeuse.StatusUpdate) {
			if u.Active {
				sub := u.Action
				if u.Host != "" {
					sub = u.Host + " · " + u.Action
				}
				s.chromeHUDGate.apply(u.Seq, u.SessionID, func(global, _ bool) {
					if global && eng.computer != nil {
						eng.computer.ShowHUD("Agent 正在后台操作 Chrome", sub)
					}
				})
				if s.win != nil {
					frame := view.ChromeLiveFrame{
						Active:    true,
						SessionID: u.SessionID,
						Title:     u.Title,
						Host:      u.Host,
						Action:    u.Action,
						ViaBridge: u.ViaBridge,
						PNG:       u.PreviewPNG,
					}
					seq, sid := u.Seq, u.SessionID
					s.win.Update(func() {
						s.chromeUIGate.apply(seq, sid, func(global, session bool) {
							if global {
								s.model.SetComputerControlActive(true, "Chrome")
							}
							if session {
								s.model.UpdateChromePreview(frame)
							}
						})
					})
				}
				return
			}
			s.applyChromeIdle(u.SessionID, u.Released, u.ActiveSession, u.Seq)
		})
	}
	s.automations = newAutomationScheduler(automations, eng.desk, eng.logger, settings, envs)
	if eng.worktrees != nil {
		s.automations.withWorkflows(workflows, eng.workflows, eng.worktrees)
	} else {
		s.automations.withWorkflows(workflows, eng.workflows, nil)
	}
	s.model.SetAutomationRunner(s.automations.RunJob)
	s.model.SetVoiceRecognizer(newNativeVoice())
	s.model.SetWebPreviewFactory(newNativeWebPreview)
	s.alerter = newAlerter(eng.desk.Sessions, settings.Get)
	s.alerter.quotas = eng.desk.Quotas
	s.alerter.active = mygo.App.IsActive
	s.alerter.badge = mygo.App.SetBadgeCount
	s.alerter.show = showNotice
	s.tray = newTrayController(s)
	s.quickAsk = newQuickAskController(s)
	s.sleep = newSleepGuard(func() int { return busySessions(eng.desk.Sessions()) })
	s.watcher = newWorkspaceWatcher(func(snap agent.Snapshot) {
		eng.desk.RefreshChanges(snap)
		if s.win != nil {
			s.win.Update(func() { s.model.InvalidateFileTree(snap.Cwd) })
		}
	})
	s.model.SetOnSelect(s.watcher.Watch)
	if eng.lazy != nil {
		s.model.SetConnectorLoader(eng.lazy.Connectors)
	}
	s.model.SetMCPOAuthRunner(newMCPOAuthRunner(eng.tools, eng.env))
	if suggestions != nil {
		s.model.SetSuggestionCache(suggestions)
	}
	return s
}

// install sets the shell up before the app runs.
func (s *shell) install() {
	mygo.App.SetMenu(s.menu())
	if err := mygo.App.RegisterURLScheme(deepLinkScheme); err != nil {
		slog.Debug("URL scheme registration skipped", "scheme", deepLinkScheme, "error", err)
	}
	mygo.App.OnOpenURL(func(rawURL string) {
		if link, ok := parseNewSessionLink(rawURL); ok {
			mygo.App.WhenReady(func() {
				s.do(func() {
					s.model.OpenNewSessionDraft(link.Path, link.Prompt)
				})
			})
			return
		}
		if wfLink, ok := parseWorkflowLink(rawURL); ok {
			mygo.App.WhenReady(func() {
				s.do(func() {
					s.model.OpenWorkflowByID(wfLink.ID, wfLink.Path, wfLink.Task)
				})
			})
			return
		}
	})
	mygo.App.WhenReady(func() {
		s.tray.start()
		s.quickAsk.start()
		s.openWindow()
		go s.eng.start()
		go s.alerter.run(s.eng.ctx)
		go s.automations.run(s.eng.ctx)
		go s.watchBinaryRebuild(s.eng.ctx)
		s.eng.desk.Subscribe(s.alerter.poke)
		s.eng.desk.Subscribe(s.sleep.sync)
		s.eng.desk.Subscribe(s.syncChromeSessions)
	})
	// The agents keep working with the window closed; the Dock icon opens
	// it again.
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnActivate(func(visible bool) {
		if !visible {
			s.openWindow()
		}
	})
	// A click on a notice can launch agent-desk: the window waits for the
	// app to be ready.
	mygo.App.OnSecondInstance(func(args []string, _ string) {
		// Deep link launches forward their URL to OnOpenURL; let that handler
		// decide whether to open/focus the window so unknown paths stay ignored.
		if hasDeepLinkArg(args) {
			return
		}
		mygo.App.WhenReady(func() { s.do(func() {}) })
	})
	mygo.App.OnNotificationClick(func(id string) {
		mygo.App.WhenReady(func() { s.do(func() { s.model.OpenSession(noticeSession(id)) }) })
	})
	// What the user sees in the window does not wait in Notification Center.
	mygo.App.OnDidBecomeActive(mygo.ClearNotifications)
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) { s.guard.before(e, e.SessionEnding) })
	mygo.App.OnQuitCanceled(s.guard.canceled)
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		if s.unfollow != nil {
			s.unfollow()
			s.unfollow = nil
		}
		s.watcher.Close()
		s.quickAsk.destroy()
		s.sleep.close()
		s.tray.destroy()
		s.model.StopVoice()
		s.model.CloseWebPreview()
		s.model.CloseTerminals()
	})
	mygo.App.OnQuit(s.eng.shutdown)
}

func (s *shell) menu() *mygo.Menu {
	return mygo.NewMenu(s.model.Menu(view.MenuHooks{Do: s.do, Dev: mygo.IsDev()}))
}

// do runs fn with the window open and in front, then draws it.
func (s *shell) do(fn func()) {
	s.openWindow()
	s.win.Update(fn)
	mygo.App.Focus()
}

// openWindow opens the main window, or brings it to the front.
func (s *shell) openWindow() {
	if s.win != nil {
		s.win.Restore()
		s.win.Focus()
		return
	}
	win := mygo.NewWindow(view.WindowOptions(s.model))
	s.win = win
	// Changes pushed by the engine reach the window through Update, which
	// runs on the main thread and never blocks the engine's goroutines.
	s.unfollow = s.model.Follow(win.Update)
	// Install background prompt predictors only after Follow sets m.post so
	// the initial frame during NewWindow never runs CLI predictors synchronously.
	s.model.SetPredictors(newPromptPredictors(s.eng.tools, s.eng.env))
	// What changed while no window followed shows at once.
	s.model.Refresh()
	s.model.MaybeOpenOnboarding()
	s.model.ScheduleAutoUpdateCheck()
	win.OnFileDrop(func(e *mygo.FileDropEvent) {
		if e == nil || len(e.Paths) == 0 {
			return
		}
		win.Update(func() { s.model.AttachDroppedFiles(e.Paths) })
	})
	win.OnClosed(func() {
		if s.win == win {
			s.unfollow()
			s.win = nil
		}
	})
}

// showNotice shows a notification without waiting for the system, which
// asks the user the first time.
func showNotice(n notice) {
	if !mygo.NotificationsSupported() {
		return
	}
	go func() {
		err := mygo.NewNotification(mygo.NotificationOptions{
			ID: n.ID, Title: n.Title, Body: n.Body, Group: noticeSession(n.ID),
		}).Show()
		if err != nil && !errors.Is(err, mygo.ErrNotificationsDenied) {
			slog.Warn("a notification was not shown", "error", err)
		}
	}()
}

// askToQuit asks whether to quit, or restart, with sessions at work, and
// waits.
func askToQuit(busy int, restart bool) bool {
	title, confirm := locales.QuitTitle(), locales.QuitConfirm()
	if restart {
		title, confirm = locales.RestartTitle(), locales.SettingsRestart()
	}
	res, err := mygo.Dialog.Message(mygo.MessageOptions{
		Type:          mygo.MessageWarning,
		Message:       title,
		Detail:        locales.QuitDetail(strconv.Itoa(busy)),
		Buttons:       []string{confirm, locales.QuitCancel()},
		DefaultButton: 1,
		CancelButton:  1,
	})
	if err != nil {
		slog.Warn("the quit question failed; quitting", "error", err)
		return true
	}
	return res.Button == 0
}

// watchBinaryRebuild polls our own executable's mtime every 4 seconds and
// lights up a 1-click "New build · Restart" pill in the title bar whenever a
// fresh `mygo build` replaces the app bundle on disk.
func (s *shell) watchBinaryRebuild(ctx context.Context) {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return
	}
	info, err := os.Stat(exe)
	if err != nil {
		return
	}
	bootMod := info.ModTime()
	bootSize := info.Size()
	t := time.NewTicker(4 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cur, err := os.Stat(exe)
			if err != nil {
				continue
			}
			if cur.ModTime().After(bootMod) || cur.Size() != bootSize {
				if s.win != nil {
					s.win.Update(func() { s.model.SetNewBuildReady(true) })
				}
				return
			}
		}
	}
}

// syncChromeSessions releases Chrome debugger control and dismisses the live
// browser preview as soon as a session's turn finishes (Done / Interrupted /
// Failed / removed) so Chrome's debugging bar and PiP overlay never linger
// after an agent finishes work.
func (s *shell) syncChromeSessions() {
	if s.eng == nil || s.eng.chrome == nil || s.eng.desk == nil {
		return
	}
	// Chrome's snapshot first, then the sessions': a turn that starts and
	// uses Chrome after the first snapshot changes the session's generation,
	// so the conditional release below skips it. Sessions that were removed
	// are not busy and are still released (the fallback for closed ones).
	bound := s.eng.chrome.BoundSessionGens()
	if len(bound) == 0 {
		return
	}
	snaps := s.eng.desk.Sessions()
	busy := make(map[string]bool, len(snaps))
	for _, snap := range snaps {
		if snap.Status.Busy() {
			busy[snap.ID] = true
		}
	}
	for _, b := range chromeReleasePlan(bound, busy) {
		s.eng.chrome.ReleaseSessionIfUnchanged(b.SessionID, b.Gen)
	}
}

// applyChromeIdle handles a non-active Chrome update for sessionID: its own
// preview is always updated, while the shared HUD and titlebar emergency-stop
// pill are cleared only when no other session is still driving Chrome
// (stillActive) and Computer Use is idle.
// seq orders the update (0 = unordered, e.g. a user cancel decided from the
// live state).
func (s *shell) applyChromeIdle(sessionID string, released bool, stillActive string, seq uint64) {
	computerActive := s.eng.computer != nil && s.eng.computer.IsActive()
	fx := chromeIdleEffectsFor(stillActive, computerActive)
	s.chromeHUDGate.apply(seq, sessionID, func(global, _ bool) {
		if global && fx.hideHUD && s.eng.computer != nil {
			s.eng.computer.HideHUD()
		}
	})
	if s.win == nil {
		return
	}
	frame := view.ChromeLiveFrame{Active: false, Released: released, SessionID: sessionID}
	s.win.Update(func() {
		s.chromeUIGate.apply(seq, sessionID, func(global, session bool) {
			if global && fx.clearControl {
				s.model.SetComputerControlActive(false, "")
			}
			if session {
				s.model.UpdateChromePreview(frame)
			}
		})
	})
}

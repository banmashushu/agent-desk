package desktop

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/blocks"
	"agent-desk/internal/chromeuse"
	"agent-desk/internal/computeruse"
	"agent-desk/internal/config"
	"agent-desk/internal/daemon"
	"agent-desk/internal/dossier"
	"agent-desk/internal/gitx"
	"agent-desk/internal/intake"
	"agent-desk/internal/remote"
	"agent-desk/internal/router"
	"agent-desk/internal/schedule"
	"agent-desk/internal/todos"
	"agent-desk/internal/view"
	"agent-desk/internal/workflow"
	"agent-desk/locales"
)

// shell is agent-desk's place in the system: its window, menu bar, Dock
// badge, notifications and quitting. Its fields are used on the main
// thread only.
type shell struct {
	eng               *engine
	model             *view.Model
	alerter           *alerter
	automations       *automationScheduler
	schedules         *schedule.Runner
	todosStore        *todos.Store
	guard             *quitGuard
	tray              *trayController
	quickAsk          *quickAskController
	sleep             *sleepGuard
	watcher           *workspaceWatcher
	win               atomic.Pointer[mygo.Window]
	pendingBuildReady atomic.Bool
	unfollow          func()
	// Chrome status updates may arrive out of order: hudGate orders the
	// floating HUD (callback goroutines), uiGate the window state (main
	// thread).
	chromeHUDGate chromeSeqGate
	chromeUIGate  chromeSeqGate
}

func newShell(eng *engine, core app.Core, settings *config.Store, envs *config.Environments, snippets *config.Snippets, workflows *config.Workflows, automations *config.Automations, memories *config.MemoryStore, previewAuth *config.PreviewAuthStore, suggestions *config.Suggestions) *shell {
	if core == nil {
		core = eng.desk
	}
	s := &shell{eng: eng, model: view.NewModel(core)}
	s.guard = &quitGuard{
		busy:     func() int { return busySessions(eng.desk.Sessions()) },
		ask:      askToQuit,
		quit:     mygo.App.Quit,
		relaunch: func() { mygo.App.Relaunch() },
	}
	s.model.UseSettings(view.Settings{
		Store:        settings,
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
			List: func(limit int) []workflow.RunRecord {
				if eng.workflows == nil {
					return nil
				}
				return eng.workflows.List(limit)
			},
			ApproveGate: func(runID, nodeID, note string) error {
				if eng.workflows == nil {
					return errors.New("workflow engine unavailable")
				}
				return eng.workflows.ApproveGate(runID, nodeID, note)
			},
			ApproveReplan: func(runID, note string) (workflow.RunRecord, error) {
				if eng.workspace == nil {
					return workflow.RunRecord{}, errors.New("workspace control plane unavailable")
				}
				return eng.workspace.approveRunReplan(runID, note)
			},
			DismissReplan: func(runID string) (workflow.RunRecord, error) {
				if eng.workspace == nil {
					return workflow.RunRecord{}, errors.New("workspace control plane unavailable")
				}
				return eng.workspace.dismissRunReplan(runID)
			},
			Stop: func(runID string) {
				if eng.workflows != nil {
					eng.workflows.Stop(runID)
				}
			},
			Rename: func(runID, title string) (workflow.RunRecord, error) {
				if eng.workflows == nil {
					return workflow.RunRecord{}, errors.New("workflow engine unavailable")
				}
				return eng.workflows.RenameRun(runID, title)
			},
			Delete: func(runID string) error {
				if eng.workflows == nil {
					return nil
				}
				return eng.workflows.DeleteRun(runID)
			},
			ClearFinished: func() (int, error) {
				if eng.workflows == nil {
					return 0, nil
				}
				return eng.workflows.ClearFinishedRuns()
			},
			RetryFailed: func(ctx context.Context, runID, fromNodeID string, env []string) (workflow.RunRecord, error) {
				if eng.workflows == nil {
					return workflow.RunRecord{}, errors.New("workflow engine unavailable")
				}
				return eng.workflows.RetryFromFailed(ctx, runID, fromNodeID, env)
			},
			RerunFromNode: func(ctx context.Context, req workflow.RerunRequest) (workflow.RunRecord, error) {
				if eng.workflows == nil {
					return workflow.RunRecord{}, errors.New("workflow engine unavailable")
				}
				return eng.workflows.RerunFromNode(ctx, req)
			},
			Changes: func(ctx context.Context, runID string) (gitx.Changes, error) {
				if eng.workflows == nil {
					return gitx.Changes{}, errors.New("workflow engine unavailable")
				}
				return eng.workflows.RunChanges(ctx, runID)
			},
			Merge: func(ctx context.Context, runID string) (int, error) {
				if eng.workflows == nil {
					return 0, errors.New("workflow engine unavailable")
				}
				return eng.workflows.MergeRun(ctx, runID)
			},
			CreatePR: func(ctx context.Context, runID string, req gitx.CreatePRRequest) (string, error) {
				if eng.workflows == nil {
					return "", errors.New("workflow engine unavailable")
				}
				return eng.workflows.CreateRunPR(ctx, runID, req)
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
		s.updateWindow(func() {
			s.model.SetComputerControlActive(false, "")
			s.model.UpdateChromePreview(view.ChromeLiveFrame{Active: false, Released: true})
		})
	}
	if eng.computer != nil {
		eng.computer.SetStopHandler(emergencyStopAll)
	}
	compHandler := func(u computeruse.StatusUpdate) {
		s.updateWindow(func() { s.model.SetComputerControlActive(u.Active, u.BundleID) })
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
			// The canceled session's preview and the shared indicators follow
			// the manager's sequenced status updates (sent before this call),
			// so a late cancel cannot remove a newer frame of the same session.
		})
		eng.chrome.SetOnStatus(func(u chromeuse.StatusUpdate) {
			computerActive := eng.computer != nil && eng.computer.IsActive()
			if eng.computer != nil {
				consumeChromeHUD(&s.chromeHUDGate, eng.computer, u, computerActive)
			}
			s.updateWindow(func() { consumeChromeUI(&s.chromeUIGate, s.model, u, computerActive) })
		})
	}
	s.automations = newAutomationScheduler(automations, eng.desk, eng.logger, settings, envs).withRouter(
		func(preferred agent.Provider, background bool) (router.Decision, error) {
			return eng.routeProvider(preferred, true, background, nil)
		},
	)
	if eng.worktrees != nil {
		s.automations.withWorkflows(workflows, eng.workflows, eng.worktrees)
	} else {
		s.automations.withWorkflows(workflows, eng.workflows, nil)
	}
	s.model.SetAutomationRunner(s.automations.RunJob)
	if eng.workspace != nil {
		eng.workspace.attachAutomations(automations, s.automations.RunNow, func() {
			s.updateWindow(func() { s.model.Refresh() })
		})
	}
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
		s.updateWindow(func() { s.model.InvalidateFileTree(snap.Cwd) })
	})
	s.model.SetOnSelect(s.watcher.Watch)
	if eng.lazy != nil {
		s.model.SetConnectorLoader(eng.lazy.Connectors)
	}
	s.model.SetMCPOAuthRunner(newMCPOAuthRunner(eng.tools, eng.env))
	s.model.SetMCPAuthStatusLoader(newMCPAuthStatusLoader(eng.tools, eng.env))
	if suggestions != nil {
		s.model.SetSuggestionCache(suggestions)
	}
	return s
}

func (s *shell) attachSchedules(st *schedule.Store) {
	if st == nil {
		return
	}
	s.model.SetScheduleStore(st)
	st.OnChange(func() {
		s.updateWindow(func() { s.model.Refresh() })
	})
	s.schedules = schedule.NewRunner(st, func(e schedule.Entry) (bool, error) {
		for _, snap := range s.eng.desk.Sessions() {
			if snap.ID == e.SessionID && snap.AtWork() {
				return true, nil
			}
		}
		err := s.eng.desk.Send(e.SessionID, e.Prompt)
		s.updateWindow(func() { s.model.Refresh() })
		return false, err
	}, s.eng.logger)
}

func (s *shell) attachDaemon(dir string) {
	if dir == "" {
		return
	}
	client := daemon.NewClient(dir)
	s.model.SetDaemonHooks(view.DaemonHooks{
		Start: func() (daemon.Status, error) {
			exe, err := os.Executable()
			if err != nil {
				return daemon.Status{}, err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			return daemon.SpawnDetached(ctx, dir, exe)
		},
		Stop: func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			return client.Shutdown(ctx)
		},
	})
	go func() {
		poll := func() {
			ctx, cancel := context.WithTimeout(s.eng.ctx, 600*time.Millisecond)
			st, err := client.Ping(ctx)
			cancel()
			if err != nil {
				st = daemon.Status{Running: false}
			}
			s.updateWindow(func() { s.model.SetDaemonStatus(st) })
		}
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		poll()
		for {
			select {
			case <-s.eng.ctx.Done():
				return
			case <-ticker.C:
				poll()
			}
		}
	}()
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
		if s.schedules != nil {
			s.schedules.Start(s.eng.ctx)
		}
		go s.watchBinaryRebuild(s.eng.ctx)
		go s.runTodoAutoSync(s.eng.ctx)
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
		mygo.App.WhenReady(func() {
			s.do(func() {
				if todoID, ok := strings.CutPrefix(id, "todo/"); ok && todoID != "" {
					s.model.OpenTodoByID(todoID)
					return
				}
				s.model.OpenSession(noticeSession(id))
			})
		})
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
		if s.schedules != nil {
			s.schedules.Stop()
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

func (s *shell) attachTodos(st *todos.Store) {
	s.todosStore = st
	s.model.SetTodosStore(st)
	if s.eng != nil && s.eng.todoSync != nil {
		s.model.SetTodoSlackSyncer(s.eng.todoSync.SyncSlack, s.eng.todoSync.DiscoverSlackChannels)
		s.model.SetTodoPasteExtractor(s.eng.todoSync.ExtractFromPaste)
		s.model.SetTodoReplyDrafter(s.eng.todoSync.DraftReply)
		s.model.SetTodoLinkResolver(s.eng.todoSync.ResolveFromLink)
	}
}

func (s *shell) attachDossier(st *dossier.Store, catalog *blocks.CatalogStore, planner *blocks.Planner, intakeEng *intake.Engine) {
	s.model.SetDossierStore(st)
	s.model.SetBlocksCatalog(catalog)
	s.model.SetSmartPlanner(planner)
	s.model.SetIntakeEngine(intakeEng)
}

const todoDueReminderLead = 15 * time.Minute

func checkTodoDueReminders(st *todos.Store, now time.Time, emit func(notice)) {
	if st == nil || emit == nil {
		return
	}
	claimed := st.ClaimDueReminders(now, todoDueReminderLead)
	for _, it := range claimed {
		title := locales.TodosNotifyDueTitle(it.Title)
		if it.DueAt != nil && !it.DueAt.After(now) {
			title = locales.TodosNotifyOverdueTitle(it.Title)
		}
		dueStr := ""
		if it.DueAt != nil {
			dueStr = it.DueAt.In(time.Local).Format("2006-01-02 15:04")
		}
		emit(notice{
			ID:    "todo/" + it.ID,
			Title: title,
			Body:  locales.TodosNotifyDueBody(dueStr),
		})
	}
}

func (s *shell) runTodoAutoSync(ctx context.Context) {
	if s.todosStore == nil {
		return
	}
	checkTodoDueReminders(s.todosStore, time.Now(), showNotice)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			checkTodoDueReminders(s.todosStore, now, showNotice)
			if s.eng == nil || s.eng.todoSync == nil {
				continue
			}
			cfg := s.todosStore.SlackConfig()
			if cfg.AutoSyncMinutes <= 0 {
				continue
			}
			if !cfg.LastSyncedAt.IsZero() && now.Sub(cfg.LastSyncedAt) < time.Duration(cfg.AutoSyncMinutes)*time.Minute {
				continue
			}
			if _, err := s.eng.routeProvider(agent.Claude, false, true, nil); err != nil {
				continue
			}
			s.updateWindow(func() {
				s.model.TriggerSlackTodoSync(true)
			})
		}
	}
}

// updateWindow schedules fn on the active main window if one is open,
// reporting whether a window was present to receive it. Safe from any goroutine.
func (s *shell) updateWindow(fn func()) bool {
	win := s.win.Load()
	if win == nil {
		return false
	}
	win.Update(fn)
	return true
}

// do runs fn with the window open and in front, then draws it.
func (s *shell) do(fn func()) {
	s.openWindow()
	s.updateWindow(fn)
	mygo.App.Focus()
}

// openWindow opens the main window, or brings it to the front.
func (s *shell) openWindow() {
	if win := s.win.Load(); win != nil {
		win.Restore()
		win.Focus()
		return
	}
	win := mygo.NewWindow(view.WindowOptions(s.model))
	s.win.Store(win)
	// Changes pushed by the engine reach the window through Update, which
	// runs on the main thread and never blocks the engine's goroutines.
	s.unfollow = s.model.Follow(win.Update)
	// Install background prompt predictors only after Follow sets m.post so
	// the initial frame during NewWindow never runs CLI predictors synchronously.
	s.model.SetPredictors(newPromptPredictors(s.eng.tools, s.eng.env))
	if s.pendingBuildReady.Load() {
		s.model.SetNewBuildReady(true)
	}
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
		if s.win.CompareAndSwap(win, nil) {
			if s.unfollow != nil {
				s.unfollow()
				s.unfollow = nil
			}
			s.model.OnWindowClosed()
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
	parent := mygo.FocusedWindow()
	if parent == nil {
		if ws := mygo.Windows(); len(ws) > 0 {
			parent = ws[0]
		}
	}
	res, err := mygo.Dialog.Message(mygo.MessageOptions{
		Parent:        parent,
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
				s.pendingBuildReady.Store(true)
				s.updateWindow(func() { s.model.SetNewBuildReady(true) })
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

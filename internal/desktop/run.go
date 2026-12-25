// Package desktop wires the Agent Desk desktop runtime: single-instance
// locking, session engine, system tray, file watcher, automations, and window
// lifecycle.
package desktop

import (
	"context"
	"errors"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"

	"agent-desk/internal/app"
	"agent-desk/internal/blocks"
	"agent-desk/internal/config"
	"agent-desk/internal/daemon"
	"agent-desk/internal/dossier"
	"agent-desk/internal/intake"
	"agent-desk/internal/logx"
	"agent-desk/internal/schedule"
	"agent-desk/internal/store"
	"agent-desk/internal/todos"
	// The catalogs make the app's languages English and Simplified Chinese.
	"agent-desk/locales"
)

// Run starts the Agent Desk desktop application and blocks until it quits.
func Run() {
	// A second start brings the running agent-desk to the front instead.
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	logger, closeLog := newLogger()
	defer closeLog()
	slog.SetDefault(logger)

	dir, err := dataDir()
	if err != nil {
		log.Fatal(err)
	}
	// Builds named apart, such as a development one, take their own
	// single-instance lock: this one keeps them off the same state.
	release, err := store.LockDir(dir)
	if err != nil {
		logger.Error("agent-desk cannot use its data folder", "error", err)
		tellAndQuit(err)
		return
	}
	defer release()

	settings := openSettings(dir, logger)
	eng, err := newEngine(logger, settings)
	if err != nil {
		log.Fatal(err)
	}
	eng.setCustomAgents(openCustomAgents(dir, logger))
	workflows := openWorkflows(dir, logger)
	if migrated, err := config.MigrateLegacyTemplates(filepath.Join(dir, "templates.json"), workflows); err != nil {
		logger.Warn("migrating legacy templates.json failed", "error", err)
	} else if migrated > 0 {
		logger.Info("migrated legacy workflow templates into workflows.json", "count", migrated)
	}
	memories := openMemories(dir, logger)
	envs := openEnvironments(dir, logger)
	dossiers := dossier.Open(filepath.Join(dir, "dossiers"))
	blockCatalog, catErr := blocks.OpenCatalog(filepath.Join(dir, "blocks.json"), filepath.Join(dir, "playbooks.json"))
	if catErr != nil {
		logger.Warn("opening blocks/playbooks catalog failed; keeping built-in defaults", "error", catErr)
	}
	if eng.workspace != nil {
		eng.workspace.attachStores(memories, workflows)
		eng.workspace.attachDossier(dossiers, blocks.NewRegistry())
		eng.workspace.attachBlockCatalog(blockCatalog)
		if err := eng.workspace.attachBlackboard(filepath.Join(dir, "blackboard.json")); err != nil {
			logger.Warn("the shared blackboard file is kept as it is and not written until it reads", "error", err)
		}
	}
	if eng.remote != nil {
		eng.remote.AttachStores(settings, envs)
	}
	schedules, err := schedule.Open(filepath.Join(dir, "scheduled-resumes.json"))
	if err != nil {
		logger.Warn("opening scheduled-resumes.json failed; using in-memory store", "error", err)
		schedules = schedule.NewMemoryStore()
	}
	daemonDir := filepath.Join(dir, "daemon")
	var uiCore app.Core = eng.desk
	daemonAttached := false
	if shouldAttachDaemon() {
		if proxy, err := daemon.NewCoreProxy(eng.desk, daemonDir); err == nil {
			defer proxy.Close()
			uiCore = proxy
			daemonAttached = true
			logger.Info("desktop UI attached to independent Agent Host Daemon", "dir", daemonDir)
		} else {
			logger.Warn("attach-daemon requested but daemon unavailable; continuing in local mode", "error", err)
		}
	}
	sh := newShell(
		eng,
		uiCore,
		settings,
		envs,
		openSnippets(dir, logger),
		workflows,
		openAutomations(dir, logger),
		memories,
		openPreviewAuth(dir, logger),
		openSuggestions(dir, logger),
	)
	sh.attachSchedules(schedules)
	sh.attachDaemon(daemonDir)
	if daemonAttached {
		sh.model.SetDaemonAttached(true)
	}
	sh.model.SetProfilesStore(openProfiles(dir, logger))
	sh.model.SetTasksStore(openTasks(dir, logger))
	todoSt := openTodos(dir, logger)
	sh.attachTodos(todoSt)
	smartPlanner := newSmartPlanner(settings, blockCatalog, eng.env)
	var resolveLink func(context.Context, string, string) (todos.Item, error)
	if eng.todoSync != nil {
		resolveLink = eng.todoSync.ResolveFromLink
	}
	intakeEng := intake.New(intake.Options{
		Todos:       todoSt,
		Dossiers:    dossiers,
		Catalog:     blockCatalog,
		Planner:     smartPlanner,
		Providers:   eng.desk.Providers,
		ResolveLink: resolveLink,
		RunReadOnlyAI: func(ctx context.Context, prompt string) (string, error) {
			return runPlannerPrompt(ctx, settings.Get(), eng.env, prompt)
		},
		OnChanged: func(caseID string) {
			sh.updateWindow(func() {
				sh.model.OnIntakeCaseUpdated(caseID)
			})
		},
	})
	sh.attachDossier(dossiers, blockCatalog, smartPlanner, intakeEng)
	sh.model.SetAccountsStore(openAccounts(dir, logger))
	sh.model.SetRefineMemoryDraft(eng.refineMemoryDraft)
	if eng.titler != nil {
		sh.model.SetRetitleSession(eng.titler.RetitleSession)
	}
	sh.install()
	if err := mygo.App.Run(); err != nil {
		eng.shutdown()
		log.Fatal(err)
	}
}

// newLogger writes the log, credentials masked, to the app's log folder and
// to stderr; AGENT_DESK_DEBUG=1 adds the debug lines.
func newLogger() (*slog.Logger, func()) {
	level := slog.LevelInfo
	if os.Getenv("AGENT_DESK_DEBUG") == "1" {
		level = slog.LevelDebug
	}
	var out io.Writer = os.Stderr
	closeLog := func() {}
	if dir, err := mygo.App.Path(mygo.PathLogs); err == nil {
		if f, err := logx.OpenFile(dir, logx.DefaultMaxSize); err == nil {
			out, closeLog = logx.Tee(f, os.Stderr), func() { f.Close() }
		}
	}
	return slog.New(logx.NewHandler(out, level)), closeLog
}

// tellAndQuit says why agent-desk cannot run, then quits.
func tellAndQuit(err error) {
	title, detail := locales.DataFolderUnusable(), err.Error()
	if errors.Is(err, store.ErrLocked) {
		title, detail = locales.AlreadyRunning(), locales.AlreadyRunningDetail()
	}
	mygo.App.WhenReady(func() {
		go func() {
			_, _ = mygo.Dialog.Message(mygo.MessageOptions{
				Type: mygo.MessageWarning, Message: title, Detail: detail,
			})
			mygo.App.Quit()
		}()
	})
	if err := mygo.App.Run(); err != nil {
		log.Print(err)
	}
}

func shouldAttachDaemon() bool {
	if os.Getenv("AGENT_DESK_ATTACH_DAEMON") == "1" {
		return true
	}
	for _, arg := range os.Args[1:] {
		if arg == "--attach-daemon" {
			return true
		}
	}
	return false
}

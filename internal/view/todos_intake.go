package view

import (
	"context"
	"strconv"
	"strings"

	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/internal/dossier"
	"agent-desk/internal/intake"
	"agent-desk/internal/todos"
	"agent-desk/locales"
)

// SetIntakeEngine attaches the Option A automatic signal clustering & read-only
// pre-analysis engine.
func (m *Model) SetIntakeEngine(eng *intake.Engine) {
	m.intakeEngine = eng
}

// OnIntakeCaseUpdated refreshes cached plan & edit draft state when background
// Option A auto-prep updates a Case on disk.
func (m *Model) OnIntakeCaseUpdated(caseID string) {
	it, ok := m.todoStore().ByID(caseID)
	if !ok {
		return
	}
	m.reloadTodoSmartPlan(it)
	if m.todos.editID == caseID {
		m.todos.editDraft.DossierID = it.DossierID
		m.todos.editDraft.PrepStatus = it.PrepStatus
		m.todos.editDraft.PrepSummary = it.PrepSummary
		m.todos.editDraft.PrepError = it.PrepError
		m.todos.editDraft.UnreadSignals = it.UnreadSignals
		m.todos.editDraft.LastSignalAt = it.LastSignalAt
	}
}

func (m *Model) reloadTodoSmartPlan(it todos.Item) {
	if m.todos.smartPlanByID == nil {
		m.todos.smartPlanByID = map[string]*dossier.ExecutionPlan{}
	}
	if strings.TrimSpace(it.DossierID) == "" {
		return
	}
	if plan, ok, err := m.dossiers().LoadPlan(it.DossierID); err == nil && ok {
		cp := plan.Clone()
		m.todos.smartPlanByID[it.ID] = &cp
	}
}

func (m *Model) readyForApprovalCount() int {
	n := 0
	for _, it := range m.todoStore().List() {
		if !it.IsDone() && it.PrepStatus == todos.PrepReady && it.LinkedWorkflowRunID == "" && it.LinkedSessionID == "" {
			n++
		}
	}
	return n
}

func (m *Model) dossierSourceCount(it todos.Item) int {
	if strings.TrimSpace(it.DossierID) == "" {
		return 0
	}
	d, ok, err := m.dossiers().Get(it.DossierID)
	if err != nil || !ok {
		return 0
	}
	return len(d.Sources)
}

// ingestSignalViaIntake clusters sig into an existing Case (or creates a new
// Case) off the UI thread (so optional AI semantic clustering never blocks UI
// frames) and then runs Option A read-only auto-prep.
func (m *Model) ingestSignalViaIntake(sig intake.Signal, onDone func(intake.IngestResult)) {
	eng := m.intakeEngine
	if eng == nil {
		return
	}
	finish := func(res intake.IngestResult, err error) {
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		if m.todos.tab == todosTabInbox || m.todos.tab == todosTabDone {
			m.todos.tab = todosTabActive
		}
		m.selectTodoItem(res.Case)
		if res.Merged {
			m.toast(feedback.ToastProps{
				Title: locales.TodosClusterMergedToast(res.Case.Title),
				Type:  feedback.ToastSuccess,
			})
		} else {
			m.toast(feedback.ToastProps{
				Title: locales.TodosClusterCreatedToast(res.Case.Title),
				Type:  feedback.ToastInfo,
			})
		}
		if onDone != nil {
			onDone(res)
		}
		m.triggerCasePrepAsync(res.Case.ID)
	}

	if m.post == nil || m.background == nil {
		res, err := eng.Ingest(context.Background(), sig)
		finish(res, err)
		return
	}
	post := m.post
	m.background(func() {
		res, err := eng.Ingest(context.Background(), sig)
		m.toMain(post, func() {
			finish(res, err)
		})
	})
}

// ingestTodoItemsViaIntakeAsync filters already-seen/ignored drafts and routes
// the remaining Slack / Paste items through Option A auto-clustering off the UI
// thread, followed by read-only auto-prep.
func (m *Model) ingestTodoItemsViaIntakeAsync(items []todos.Item, onDone func(created, merged int)) {
	eng := m.intakeEngine
	if eng == nil || len(items) == 0 {
		if onDone != nil {
			onDone(0, 0)
		}
		return
	}
	fresh, _ := m.todoStore().FilterIgnoredOrSeenDrafts(items)
	if len(fresh) == 0 {
		if onDone != nil {
			onDone(0, 0)
		}
		return
	}

	run := func() (created, merged int, touchedIDs []string) {
		seen := map[string]bool{}
		for _, it := range fresh {
			sig := intake.Signal{
				Title:       it.Title,
				Notes:       it.Notes,
				Platform:    it.Source.Platform,
				Connector:   it.Source.Connector,
				ChannelID:   it.Source.ChannelID,
				ChannelName: it.Source.ChannelName,
				SenderName:  it.Source.SenderName,
				MessageTS:   it.Source.MessageTS,
				ThreadTS:    it.Source.ThreadTS,
				Permalink:   it.Source.Permalink,
				RawSnippet:  it.Source.RawSnippet,
				ProjectDir:  it.ProjectDir,
				Provider:    it.Provider,
				Worktree:    it.Worktree,
				PinnedToday: it.PinnedToday,
				Priority:    it.Priority,
				Category:    it.Category,
				MessageAt:   it.Source.MessageAt,
			}
			res, err := eng.Ingest(context.Background(), sig)
			if err != nil {
				continue
			}
			if res.Merged {
				merged++
			} else {
				created++
			}
			if !seen[res.Case.ID] {
				seen[res.Case.ID] = true
				touchedIDs = append(touchedIDs, res.Case.ID)
			}
		}
		return created, merged, touchedIDs
	}

	finish := func(created, merged int, touchedIDs []string) {
		for _, id := range touchedIDs {
			m.triggerCasePrepAsync(id)
		}
		if len(touchedIDs) > 0 {
			if first, ok := m.todoStore().ByID(touchedIDs[0]); ok {
				m.selectTodoItem(first)
			}
		}
		if onDone != nil {
			onDone(created, merged)
		}
	}

	if m.post == nil || m.background == nil {
		created, merged, touchedIDs := run()
		finish(created, merged, touchedIDs)
		return
	}
	post := m.post
	m.background(func() {
		created, merged, touchedIDs := run()
		m.toMain(post, func() {
			finish(created, merged, touchedIDs)
		})
	})
}

// triggerCasePrepAsync runs Option A read-only auto-prep (hydrate + pre-analyze
// + propose Policy-checked plan draft) off the UI thread.
func (m *Model) triggerCasePrepAsync(caseID string) {
	eng := m.intakeEngine
	if eng == nil || strings.TrimSpace(caseID) == "" {
		return
	}
	if m.post == nil {
		_ = eng.PrepCase(context.Background(), caseID)
		m.OnIntakeCaseUpdated(caseID)
		return
	}
	post := m.post
	m.background(func() {
		_ = eng.PrepCase(context.Background(), caseID)
		m.toMain(post, func() {
			m.OnIntakeCaseUpdated(caseID)
		})
	})
}

func (m *Model) splitTodoSource(caseID, sourceID string) {
	eng := m.intakeEngine
	if eng == nil {
		return
	}
	newItem, err := eng.SplitSource(caseID, sourceID)
	if err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	m.toast(feedback.ToastProps{
		Title: locales.TodosSplitSourceToast(newItem.Title),
		Type:  feedback.ToastSuccess,
	})
	m.selectTodoItem(newItem)
	m.triggerCasePrepAsync(newItem.ID)
}

func (m *Model) moveTodoSource(fromCaseID, sourceID, toCaseID string) {
	eng := m.intakeEngine
	if eng == nil || fromCaseID == toCaseID {
		return
	}
	if err := eng.MoveSource(fromCaseID, sourceID, toCaseID); err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	if target, ok := m.todoStore().ByID(toCaseID); ok {
		m.toast(feedback.ToastProps{
			Title: locales.TodosMoveSourceToast(target.Title),
			Type:  feedback.ToastSuccess,
		})
	}
	m.triggerCasePrepAsync(toCaseID)
}

func (m *Model) formatIntakeSyncToast(created, merged int) string {
	total := created + merged
	return locales.TodosSyncAddedToast(strconv.Itoa(total))
}

// autoConsolidateTodosAsync automatically merges any existing unmerged Cases
// sharing the same issue key, permalink, thread, or topic, then runs Option A
// read-only auto-prep on every consolidated Case.
func (m *Model) autoConsolidateTodosAsync() {
	eng := m.intakeEngine
	if eng == nil {
		return
	}
	run := func() (int, []string) {
		n, touched, err := eng.ConsolidateExisting(context.Background())
		if err != nil || n == 0 {
			return 0, nil
		}
		for _, id := range touched {
			_ = eng.PrepCase(context.Background(), id)
		}
		return n, touched
	}
	finish := func(n int, touched []string) {
		if n <= 0 {
			return
		}
		for _, id := range touched {
			m.OnIntakeCaseUpdated(id)
		}
		m.ensureTodoSelection()
	}

	if m.post == nil {
		n, touched := run()
		finish(n, touched)
		return
	}
	post := m.post
	m.background(func() {
		n, touched := run()
		m.toMain(post, func() {
			finish(n, touched)
		})
	})
}

// ignoreTodoCase dismisses a Case (including Ready-for-Approval cases), records
// its fingerprint/issue keys so future auto-syncs will not recreate it, and
// cleans up any cached plan state.
func (m *Model) ignoreTodoCase(todoID string) {
	it, ok := m.todoStore().ByID(todoID)
	if !ok {
		return
	}
	if err := m.todoStore().Ignore(todoID); err != nil {
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
		return
	}
	if m.todos.smartPlanByID != nil {
		delete(m.todos.smartPlanByID, todoID)
	}
	if strings.TrimSpace(it.DossierID) != "" {
		_ = m.dossiers().Delete(it.DossierID)
	}
	if m.todos.selectedID == todoID {
		m.todos.selectedID = ""
		m.todos.editID = ""
	}
	m.ensureTodoSelection()
}

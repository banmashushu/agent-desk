package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

const importHistoryTimeout = 15 * time.Second

var (
	// ErrImportArchived is returned for importing an external session that
	// an archived session already holds: bringing that one back is the way
	// to have it again.
	ErrImportArchived = errors.New("session: this CLI session is already imported and archived; restore it from the archive")
	// ErrAlreadyActive is returned for bringing back an archived session
	// whose external CLI session an active session already holds.
	ErrAlreadyActive = errors.New("session: an active session already holds this CLI session")
)

// ListExternal lists existing external CLI sessions across every configured
// provider that supports listing, excluding ones already tracked by agent-desk.
// Providers are queried concurrently so one slow engine cannot starve others.
func (m *Manager) ListExternal(ctx context.Context) ([]agent.ExternalSession, error) {
	// Archived sessions count too: bringing one back, not a second import,
	// is the way to have it again.
	known := map[string]bool{}
	for _, sm := range m.opts.Store.List() {
		if sm.ProviderID != "" {
			known[string(sm.Provider)+":"+sm.ProviderID] = true
		}
	}
	type providerList struct {
		provider agent.Provider
		lister   agent.SessionLister
		items    []agent.ExternalSession
	}
	var targets []providerList
	for _, p := range m.Providers() {
		lister, ok := m.driver(p).(agent.SessionLister)
		if !ok {
			continue
		}
		targets = append(targets, providerList{provider: p, lister: lister})
	}
	var wg sync.WaitGroup
	for i := range targets {
		wg.Add(1)
		go func(t *providerList) {
			defer wg.Done()
			list, err := t.lister.ListExternal(ctx)
			if err != nil {
				m.opts.Logger.Debug("session: listing external sessions failed", "provider", t.provider, "error", err)
				return
			}
			t.items = list
		}(&targets[i])
	}
	wg.Wait()

	var out []agent.ExternalSession
	at := map[string]int{} // where each listed session is in out
	for _, t := range targets {
		for _, ext := range t.items {
			if ext.ProviderID == "" || !filepath.IsAbs(ext.Cwd) {
				continue
			}
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(ext.Title)), "you predict the user's single most likely next message") {
				continue
			}
			// The session is the registered agent's whose driver listed it,
			// and only that driver can resume it: an ACP driver serves
			// custom agents as well as Antigravity.
			ext.Provider = t.provider
			key := string(ext.Provider) + ":" + ext.ProviderID
			if known[key] {
				continue
			}
			if i, twice := at[key]; twice { // an agent may list a session twice
				if ext.UpdatedAt.After(out[i].UpdatedAt) {
					out[i] = ext
				}
				continue
			}
			at[key] = len(out)
			out = append(out, ext)
		}
	}
	slices.SortFunc(out, func(a, b agent.ExternalSession) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ProviderID, b.ProviderID)
	})
	return out, nil
}

// Import creates an agent-desk session wired to resume an existing external
// CLI session (via ProviderID). If an active session with the same ProviderID
// already exists, its ID is returned; if an archived one does, the import is
// refused with ErrImportArchived. The import counts only once its history is
// written down: otherwise it leaves nothing behind and can be tried again.
func (m *Manager) Import(ext agent.ExternalSession) (string, error) {
	if m.driver(ext.Provider) == nil {
		return "", fmt.Errorf("session: no driver for %q", ext.Provider)
	}
	if ext.ProviderID == "" {
		return "", errors.New("session: import needs a provider session ID")
	}
	if !filepath.IsAbs(ext.Cwd) {
		return "", fmt.Errorf("session: working directory %q is not absolute", ext.Cwd)
	}
	m.archiving.Lock()
	if !m.waitLeaving() {
		m.archiving.Unlock()
		return "", ErrStillStopping
	}
	existingID, err := m.importedAs(ext)
	m.archiving.Unlock()
	if existingID != "" || err != nil {
		return existingID, err
	}
	hist := m.loadImportHistory(ext)

	// One import or bringing back at a time, so no two sessions end up
	// holding the same external session.
	m.archiving.Lock()
	defer m.archiving.Unlock()
	if !m.waitLeaving() {
		return "", ErrStillStopping
	}
	if id, err := m.importedAs(ext); id != "" || err != nil {
		return id, err
	}
	now := m.opts.Now()
	updated := ext.UpdatedAt
	if updated.IsZero() {
		updated = now
	}
	id := newID()
	// A loader may give only the newest of a long history: note how much it
	// left out, so a later sync counts the history from the same place.
	items, skipped := historyToAdd(0, 0, hist)
	if err := m.writeImportLog(id, items); err != nil {
		return "", fmt.Errorf("session: import: %w", err)
	}
	meta := store.SessionMeta{
		ID:             id,
		Title:          ext.Title,
		Provider:       ext.Provider,
		ProviderID:     ext.ProviderID,
		HistorySkipped: skipped,
		StepsJSON:      encodeStepsJSON(hist.Steps),
		Model:          hist.Model,
		Usage:          hist.Usage,
		Cwd:            filepath.Clean(ext.Cwd),
		Permission:     m.startPermission(ext.Provider),
		Status:         agent.StatusIdle,
		CreatedAt:      now,
		UpdatedAt:      updated,
	}
	if err := m.opts.Store.Put(meta); err != nil {
		m.dropImport(id)
		return "", fmt.Errorf("session: import: %w", err)
	}
	if m.add(meta, meta, items) == nil {
		m.dropImport(id)
		return "", fmt.Errorf("session: import: %w", agent.ErrClosed)
	}
	m.changes.Notify()
	return meta.ID, nil
}

// importedAs is the active session that already holds ext, if one does.
// An archived one that holds it gives ErrImportArchived.
func (m *Manager) importedAs(ext agent.ExternalSession) (string, error) {
	archived := false
	for _, sm := range m.opts.Store.List() {
		if sm.Provider != ext.Provider || sm.ProviderID != ext.ProviderID {
			continue
		}
		if !sm.Archived {
			return sm.ID, nil
		}
		archived = true
	}
	if archived {
		return "", ErrImportArchived
	}
	return "", nil
}

// loadImportHistory loads ext's history, if its driver can. A history that
// cannot be loaded is left for a later hydration to fill in.
func (m *Manager) loadImportHistory(ext agent.ExternalSession) agent.SessionHistory {
	loader, ok := m.driver(ext.Provider).(agent.SessionHistoryLoader)
	if !ok {
		return agent.SessionHistory{}
	}
	ctx, cancel := context.WithTimeout(m.ctx, importHistoryTimeout)
	defer cancel()
	h, err := loader.LoadExternalHistory(ctx, ext)
	if err != nil {
		m.opts.Logger.Debug("session: loading external history failed", "provider", ext.Provider, "id", ext.ProviderID, "error", err)
		return agent.SessionHistory{}
	}
	return h
}

// writeImportLog writes an imported session's transcript durably. When
// that fails, it removes what it wrote.
func (m *Manager) writeImportLog(id string, items []agent.Item) error {
	if len(items) == 0 {
		return nil
	}
	log, err := m.opts.Store.OpenLog(id)
	if err != nil {
		return fmt.Errorf("writing the transcript: %w", err)
	}
	for _, it := range items {
		if err = log.Append(it); err != nil {
			break
		}
	}
	if err == nil {
		err = log.Sync()
	}
	if cerr := log.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		m.dropImport(id)
		return fmt.Errorf("writing the transcript: %w", err)
	}
	return nil
}

// dropImport removes what a failed import left behind.
func (m *Manager) dropImport(id string) {
	if err := m.opts.Store.Delete([]string{id}); err != nil {
		m.opts.Logger.Warn("session: cleaning up a failed import failed", "session", id, "error", err)
	}
}

// HydrateImported loads historical transcript and context usage for any active
// imported session (ProviderID != "") whose local transcript is still empty.
func (m *Manager) HydrateImported(ctx context.Context, provider agent.Provider) {
	loader, ok := m.driver(provider).(agent.SessionHistoryLoader)
	if !ok {
		return
	}
	for _, sm := range m.opts.Store.List() {
		if ctx.Err() != nil {
			return
		}
		if sm.Archived || sm.Provider != provider || sm.ProviderID == "" {
			continue
		}
		a, err := m.actor(sm.ID)
		if err != nil {
			continue
		}
		if a.hasUnloadedLocalTranscript(sm) {
			continue
		}
		snap := *a.published.Load()
		if len(snap.Items) > 0 && snap.Usage.ContextWindow > 0 && (len(snap.Steps) > 0 || !snapshotNeedsStepsBackfill(snap)) {
			continue
		}
		hctx, cancel := context.WithTimeout(ctx, importHistoryTimeout)
		hist, err := loader.LoadExternalHistory(hctx, agent.ExternalSession{
			Provider:   sm.Provider,
			ProviderID: sm.ProviderID,
			Title:      sm.Title,
			Cwd:        sm.Cwd,
		})
		cancel()
		if err != nil || (len(hist.Items) == 0 && len(hist.Steps) == 0 && hist.Usage.ContextWindow == 0) {
			continue
		}
		_ = m.queue(sm.ID, cmdHydrate{hist: hist})
	}
}

// hasUnloadedLocalTranscript reports whether a lazily unloaded actor already
// has a persisted local transcript (or non-empty metadata proving it already
// ran or imported locally). Returning true lets HydrateImported skip it without
// loading its JSONL into memory or invoking LoadExternalHistory.
func (a *actor) hasUnloadedLocalTranscript(sm store.SessionMeta) bool {
	if !a.unloaded.Load() {
		return false
	}
	if sm.HistorySkipped > 0 || sm.Usage.Tokens() > 0 || sm.Usage.ContextWindow > 0 || sm.StepsJSON != "" || sm.Status != agent.StatusIdle {
		return true
	}
	items, skipped, err := a.m.opts.Store.Items(sm.ID)
	return err == nil && (len(items) > 0 || skipped > 0)
}

func snapshotNeedsStepsBackfill(snap agent.Snapshot) bool {
	for _, it := range snap.Items {
		if it.Kind != agent.ItemTool {
			continue
		}
		t := strings.ToLower(strings.TrimSpace(it.Title))
		for _, name := range []string{"todowrite", "taskcreate", "taskupdate", "update_plan", "update_steps"} {
			if t == name || strings.HasSuffix(t, "__"+name) || strings.HasSuffix(t, "."+name) || strings.HasPrefix(t, name+" ") || strings.Contains(t, " "+name) {
				return true
			}
		}
	}
	return false
}

// SyncSession reloads an idle session and waits for the actor to persist and
// publish the result. A local turn that overtakes the load keeps its history.
func (m *Manager) SyncSession(ctx context.Context, sessionID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.ctx.Err() != nil {
		return agent.ErrClosed
	}
	a, err := m.actor(sessionID)
	if err != nil {
		return err
	}
	snap := a.published.Load()
	if snap.AtWork() || a.pendingWork.Load() > 0 {
		return ErrBusy
	}
	var providerID string
	for _, sm := range m.opts.Store.List() {
		if sm.ID == sessionID {
			providerID = sm.ProviderID
			break
		}
	}
	if providerID == "" {
		return nil
	}
	loader, ok := m.driver(snap.Provider).(agent.SessionHistoryLoader)
	if !ok {
		return nil
	}
	hctx, cancel := context.WithTimeout(ctx, importHistoryTimeout)
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	hist, err := loader.LoadExternalHistory(hctx, agent.ExternalSession{
		Provider:   snap.Provider,
		ProviderID: providerID,
		Title:      snap.Title,
		Cwd:        snap.Cwd,
	})
	if m.ctx.Err() != nil {
		return agent.ErrClosed
	}
	if err != nil {
		return err
	}
	if err := hctx.Err(); err != nil {
		return err
	}
	result := make(chan error, 1)
	cmd := cmdHydrate{hist: hist, replace: true, ctx: hctx, before: snap, providerID: providerID, result: result}
	// Archive and restore can replace the actor for the same ID while a CLI
	// is reading. Queue the result only on the actor whose history we read.
	m.mu.Lock()
	queued := !m.closed && m.actors[sessionID] == a && a.inbox.push(cmd)
	m.mu.Unlock()
	if !queued {
		return agent.ErrClosed
	}
	select {
	case err := <-result:
		return err
	case <-a.done:
	case <-hctx.Done():
	}
	// The actor may have finished the write just before closing.
	select {
	case err := <-result:
		return err
	default:
	}
	if m.ctx.Err() == nil && hctx.Err() != nil {
		return hctx.Err()
	}
	return agent.ErrClosed
}

// historyToAdd is what of hist a session does not have yet: one with have
// items, after skipped its first import left out. A loader may give only
// the newest of a history; it is counted from its start all the same, so a
// history longer than the window brings what is new, and turns of the
// session's own the agent wrote into it do not come twice. It returns the
// items, and skipped, set by the first import, when have is 0.
func historyToAdd(have, skipped int, hist agent.SessionHistory) ([]agent.Item, int) {
	total := max(hist.Total, len(hist.Items))
	if have == 0 {
		skipped = total - len(hist.Items)
	}
	fresh := min(total-skipped-have, len(hist.Items))
	if fresh <= 0 {
		return nil, skipped
	}
	return hist.Items[len(hist.Items)-fresh:], skipped
}

// historyHave is how many of items the agent's own history has too: all
// but agent-desk's own notes.
func historyHave(items []agent.Item) int {
	n := 0
	for _, it := range items {
		if !localOnly(it) {
			n++
		}
	}
	return n
}

// localOnly reports whether only agent-desk has it. Only a task or a
// child's result can reach the agent, as the message that hands it over;
// every other note is agent-desk's alone, which also places the notes of
// transcripts written before notes were marked.
func localOnly(it agent.Item) bool {
	if it.Local {
		return true
	}
	return it.Kind == agent.ItemNote && it.Code != agent.NoteTask && it.Code != agent.NoteChildResult
}

// carrierNote is the note that stands for the message out hands the agent
// when only notes show it, as results or a task: the agent's history keeps
// that message once. It is -1 when there is no such note.
func carrierNote(items []agent.Item, out outgoing) int {
	if out.empty() {
		return -1
	}
	first := -1
	for i, it := range items {
		if it.Kind != agent.ItemNote {
			return -1
		}
		if first < 0 {
			first = i
		}
	}
	return first
}

// startPermission is how the user starts sessions of agent p.
func (m *Manager) startPermission(p agent.Provider) agent.Permission {
	if m.opts.StartPermission == nil {
		return agent.DefaultPermission(p)
	}
	return agent.FitPermission(p, m.opts.StartPermission(p))
}

package session

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"agent-desk/internal/agent"
)

func (a *actor) hydrateHistory(ctx context.Context, cmd cmdHydrate) error {
	if before := cmd.before; before != nil {
		if ctx.Err() != nil || a.archiving.Load() {
			return agent.ErrClosed
		}
		if err := cmd.ctx.Err(); err != nil {
			return err
		}
		current := a.snapshot()
		// Published transcripts retain their backing array until a replacement.
		// This catches a concurrent backfill even when it preserves the length.
		itemsChanged := len(before.Items) != len(current.Items) || (len(current.Items) > 0 && &before.Items[0] != &current.Items[0])
		if a.pendingWork.Load() > 0 || current.AtWork() || a.meta.ProviderID != cmd.providerID ||
			before.Status != current.Status || !before.UpdatedAt.Equal(current.UpdatedAt) ||
			before.Model != current.Model || before.Usage != current.Usage || !slices.Equal(before.Steps, current.Steps) || itemsChanged {
			return ErrBusy
		}
	}
	hist := cmd.hist
	if len(a.items) == 0 || cmd.replace {
		if err := a.syncHistoryItems(hist); err != nil {
			return err
		}
	}
	if hist.Model != "" && (a.meta.Model == "" || cmd.replace) {
		a.meta.Model = hist.Model
	}
	if hist.Usage.ContextWindow > 0 && (a.meta.Usage.ContextWindow == 0 || cmd.replace) {
		a.meta.Usage.ContextUsed = hist.Usage.ContextUsed
		a.meta.Usage.ContextWindow = hist.Usage.ContextWindow
	}
	if hist.Usage.Tokens() > 0 && (a.meta.Usage.Tokens() == 0 || cmd.replace) {
		a.meta.Usage.Input = hist.Usage.Input
		a.meta.Usage.Cached = hist.Usage.Cached
		a.meta.Usage.Output = hist.Usage.Output
	}
	if len(hist.Steps) > 0 && (len(a.steps) == 0 || cmd.replace) {
		a.steps = slices.Clone(hist.Steps)
		a.meta.StepsJSON = encodeStepsJSON(a.steps)
	}
	return nil
}

func (a *actor) syncHistoryItems(hist agent.SessionHistory) error {
	var add []agent.Item
	skipped := a.meta.HistorySkipped
	merged, backfilled := mergeImportedHistory(a.items, a.ids, hist)
	if merged == nil {
		add, skipped = historyToAdd(historyHave(a.items), skipped, hist)
	} else if !backfilled {
		add = merged[len(a.items):]
	}
	if backfilled || len(a.unlogged) > 0 || a.historyNeedsSync {
		if merged == nil {
			merged = slices.Clone(a.items)
			seen := maps.Clone(a.ids)
			for _, it := range add {
				if !seen[it.ID] {
					merged = append(merged, it)
					seen[it.ID] = true
				}
			}
		}
		if a.log != nil {
			err := a.log.Close()
			a.log = nil
			if err != nil {
				return err
			}
		}
		replaced, err := a.m.opts.Store.ReplaceItems(a.id, merged)
		if replaced {
			a.items = merged
			for _, it := range merged {
				a.ids[it.ID] = true
			}
			clear(a.unlogged)
			a.meta.HistorySkipped = skipped
			a.historyNeedsSync = err != nil
		}
		return err
	}
	for _, it := range add {
		if a.ids[it.ID] {
			continue
		}
		// Advance the visible cursor only for rows actually appended. Close
		// a failing descriptor so the next attempt repairs any partial line.
		if err := a.writeItem(it); err != nil {
			if a.log != nil {
				err = errors.Join(err, a.log.Close())
				a.log = nil
			}
			return err
		}
		a.items = append(a.items, it)
		a.ids[it.ID] = true
		a.meta.HistorySkipped = skipped
	}
	a.meta.HistorySkipped = skipped
	return a.syncLog()
}

// mergeImportedHistory backfills the part of a complete provider history whose
// stored import IDs still match. Locally authored turns and notes keep their
// identity, attachments and checkpoints. A nil result uses ordinary count-based
// sync for a session with no identifiable imported prefix.
func mergeImportedHistory(local []agent.Item, localIDs map[string]bool, hist agent.SessionHistory) ([]agent.Item, bool) {
	if len(hist.NativeItemIDs) == 0 || len(local) == 0 || hist.Total > len(hist.Items) {
		return nil, false
	}
	first := slices.IndexFunc(local, func(it agent.Item) bool { return !localOnly(it) })
	if first < 0 {
		return nil, false
	}
	if _, known := hist.NativeItemIDs[local[first].ID]; !known {
		return nil, false
	}
	imported := make(map[string]int, len(hist.Items))
	native := make(map[string]int, len(hist.NativeItemIDs))
	for i, it := range hist.Items {
		imported[it.ID] = i
		if id := hist.NativeItemIDs[it.ID]; id != "" {
			if _, duplicate := native[id]; duplicate {
				native[id] = -1
			} else {
				native[id] = i
			}
		}
	}
	merged := make([]agent.Item, 0, len(local))
	next, split := 0, 0
	matched, backfilled := false, false
	for ; split < len(local); split++ {
		it := local[split]
		if localOnly(it) {
			merged = append(merged, it)
			continue
		}
		at, ok := imported[it.ID]
		if !ok || at < next || !sameImportedRow(it, hist.Items[at]) {
			break
		}
		for _, missing := range hist.Items[next:at] {
			if !localIDs[missing.ID] && !localIDs[hist.NativeItemIDs[missing.ID]] {
				merged = append(merged, missing)
				backfilled = true
			}
		}
		source := hist.Items[at]
		if it.Kind == agent.ItemTool && it.Title == source.Title {
			if it.Text == "" && source.Text != "" {
				it.Text, backfilled = source.Text, true
			}
			if !it.Failed && source.Failed {
				it.Failed, backfilled = true, true
			}
		}
		merged = append(merged, it)
		next, matched = at+1, true
	}
	if !matched {
		return nil, false
	}
	merged = append(merged, local[split:]...)
	for _, it := range local[split:] {
		if localOnly(it) {
			continue
		}
		at, ok := imported[it.ID]
		if !ok {
			at, ok = native[it.ID]
		}
		if ok && at >= next && it.Kind == hist.Items[at].Kind {
			next = at + 1
		} else {
			next++ // A local user message or a task handed to the agent.
		}
	}
	for _, it := range hist.Items[min(next, len(hist.Items)):] {
		if !localIDs[it.ID] && !localIDs[hist.NativeItemIDs[it.ID]] {
			merged = append(merged, it)
		}
	}
	return merged, backfilled
}

func sameImportedRow(local, source agent.Item) bool {
	if local.Kind != source.Kind {
		return false
	}
	switch local.Kind {
	case agent.ItemAgent, agent.ItemUser:
		return local.Text == source.Text
	case agent.ItemTool:
		return local.Title == source.Title || (local.Text != "" && strings.TrimSpace(local.Text) == strings.TrimSpace(source.Text))
	case agent.ItemThinking:
		return slices.Equal(strings.Fields(local.Text), strings.Fields(source.Text))
	}
	return false
}

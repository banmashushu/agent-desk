package session

import (
	"slices"
	"strings"

	"agent-desk/internal/agent"
)

func (a *actor) syncHistoryItems(hist agent.SessionHistory) {
	var add []agent.Item
	merged, backfilled := mergeImportedHistory(a.items, a.ids, hist)
	switch {
	case backfilled:
		if a.log != nil {
			err := a.log.Close()
			a.log = nil
			if err != nil {
				a.m.opts.Logger.Warn("session: closing the transcript for history sync failed", "session", a.id, "error", err)
				return
			}
		}
		replaced, err := a.m.opts.Store.ReplaceItems(a.id, merged)
		if err != nil {
			a.m.opts.Logger.Warn("session: saving the recovered history failed", "session", a.id, "error", err)
		}
		if !replaced {
			return
		}
		a.items = merged
		for _, it := range merged {
			a.ids[it.ID] = true
		}
		clear(a.unlogged)
		return
	case merged != nil:
		add = merged[len(a.items):]
	default:
		add, a.meta.HistorySkipped = historyToAdd(historyHave(a.items), a.meta.HistorySkipped, hist)
	}
	for _, it := range add {
		a.appendItem(it)
	}
	a.syncLog()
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

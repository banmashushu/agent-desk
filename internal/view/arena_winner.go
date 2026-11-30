package view

import (
	"log/slog"
	"strconv"

	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/locales"
)

// pickArenaWinner keeps the winner, archives the other runs that are done,
// and stops those still at work, so none goes on changing the folder.
func (m *Model) pickArenaWinner(winner arenaRun) {
	m.arena.winnerID = winner.sessionID
	archived, stopped := 0, 0
	for _, r := range m.arena.runs {
		s, ok := m.session(r.sessionID)
		switch {
		case r.sessionID == winner.sessionID || !ok:
		case s.Status.Busy():
			if err := m.core.Interrupt(s.ID); err != nil {
				slog.Warn("stopping an arena run failed", "error", err)
				continue
			}
			stopped++
		default:
			if err := m.core.Archive(s.ID); err == nil {
				archived++
			}
		}
	}
	m.arena.open = false
	m.Refresh()
	m.Select(winner.sessionID)
	m.showSession()
	why := ""
	if stopped > 0 {
		why = locales.ArenaStopped(strconv.Itoa(stopped))
	}
	m.toast(feedback.ToastProps{
		Title:       locales.ArenaWinnerPicked(providerName(winner.provider), strconv.Itoa(archived)),
		Description: why,
		Type:        feedback.ToastSuccess,
	})
}

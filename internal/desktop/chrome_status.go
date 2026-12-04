package desktop

// chromeIdleEffects says which global indicators a non-active Chrome status
// update (a session going idle, released or canceled) may clear. The update
// always clears its own session's live preview; the global HUD and the
// titlebar control / emergency-stop pill are shared, so they stay while
// another session still drives Chrome (stillActive != "") or Computer Use is
// active, and are cleared only when nothing is left running.
type chromeIdleEffects struct {
	hideHUD      bool
	clearControl bool
}

func chromeIdleEffectsFor(stillActive string, computerActive bool) chromeIdleEffects {
	if stillActive != "" || computerActive {
		return chromeIdleEffects{}
	}
	return chromeIdleEffects{hideHUD: true, clearControl: true}
}

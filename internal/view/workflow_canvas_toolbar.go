package view

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

// wfRunControls draws the run progress, Run or Stop, and close at the right
// of the canvas toolbar. The group never shrinks: a run waiting at a human
// gate must always leave the user a Stop to click.
func (m *Model) wfRunControls(c *ui.Context) {
	ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
		if m.hasHeadlessWorkflowEngine() {
			if active := m.activeWorkflowRunCount(); active > 0 {
				btn := action.Button(c, locales.WfRunsActiveCount(strconv.Itoa(active)), action.ButtonProps{Size: theme.Small}).Shrink(0)
				if btn.Clicked() {
					m.wfCanvas.tab = wfTabRuns
				}
			}
			if action.Button(c, locales.WfCanvasRun(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Shrink(0).Clicked() {
				_ = m.startWorkflowCanvas()
			}
			return
		}

		if len(m.wfCanvas.runtime) > 0 {
			done, total := m.wfProgressCounts()
			tagColor := display.TagProcessing
			if done == total {
				tagColor = display.TagSuccess
			}
			display.Tag(c, locales.WfCanvasProgress(strconv.Itoa(done), strconv.Itoa(total)), display.TagProps{
				Size:  theme.Small,
				Color: tagColor,
			}).Shrink(0)
		}

		if m.wfCanvas.running {
			if action.Button(c, locales.WfCanvasStop(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
				m.stopWorkflowCanvas()
			}
		} else {
			if len(m.wfCanvas.runtime) > 0 {
				if action.Button(c, locales.WfCanvasResetRun(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
					m.resetWorkflowRun()
				}
			}
			if action.Button(c, locales.WfCanvasRun(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Shrink(0).Clicked() {
				_ = m.startWorkflowCanvas()
			}
		}
	})
}

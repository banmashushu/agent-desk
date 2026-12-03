package view

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/motion"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// pickerMaxHeight bounds a picker's popup; longer lists scroll in it.
const pickerMaxHeight = 280

// pickOption is a choice of a picker: its label, and a line saying what it
// means when that needs saying.
type pickOption struct {
	Value, Label, Detail string
	// Disabled shows an option that does not apply, greyed: what it is
	// picked for refuses it.
	Disabled bool
}

// pickerProps style a picker's trigger.
type pickerProps struct {
	// Small is the composer's size; Filled gives the trigger a fill.
	Small, Filled, Disabled bool
}

var (
	pickerTransition = ui.ElementTransition{Duration: 150 * time.Millisecond, Ease: motion.EaseOut, Colors: true}
	pickerArrowTurn  = ui.Animation{Duration: 150 * time.Millisecond, Ease: motion.EaseOut}
)

// picker chooses one of options into *selected from a popup, as Lobe's
// Select does, but its options scroll inside a popup no taller than the
// room the window has, so a long list never spills over the trigger.
func picker(c *ui.Context, selected *string, options []pickOption, p pickerProps) ui.Element {
	tk := theme.TokensOf(c)
	height, fontSize, radius, padX, padY := float32(32), float32(14), tk.BorderRadius, float32(11), float32(4)
	if p.Small {
		height, fontSize, radius, padX, padY = 24, 12, tk.BorderRadiusSM, 8, 0
	}
	sel := ui.SelectBase(c, selected)
	tr := sel.Trigger.MinHeight(height).Padding(padY, padX).Gap(6).Radius(radius).FontSize(fontSize).
		AlignItems(ui.Center).TextColor(tk.Text).Cursor(ui.CursorPointer).Unselectable().Transition(pickerTransition)
	switch {
	case p.Filled:
		tr.Background(tk.FillTertiary)
	case tr.Hovered() || sel.Open():
		tr.Background(tk.FillQuaternary)
	}
	if p.Disabled {
		tr.Disabled(true).Cursor(ui.CursorNotAllowed).TextColor(tk.TextDisabled)
	}
	label := ""
	for _, o := range options {
		if o.Value == *selected {
			label = o.Label
		}
	}
	tr.Children(func() {
		ui.Text(c, label).Grow(1).MinWidth(0).SingleLine()
		turn := float32(0)
		if sel.Open() {
			turn = 180
		}
		arrow := ui.Icon(c, lucide.ChevronDown()).FontSize(fontSize + 2).TextColor(tk.TextSecondary).Shrink(0)
		arrow.Rotate(arrow.AnimateTo("turn", turn, pickerArrowTurn))
	})
	width := tr.Bounds().W
	sel.Popup(func(panel ui.Element) {
		panel.Margin(4, 0, 0, 0).Padding(4).Radius(tk.BorderRadius).MinWidth(max(width, 160)).MaxHeight(pickerMaxHeight).
			Background(tk.BgElevated).Transition(motion.Popup()).AttachedOrigin()
		tk.Elevate(panel, theme.BoxShadowSecondary)
		panel.Children(func() {
			ui.Scroll(c).Shrink(1).Children(func() {
				for _, o := range options {
					pickerItem(c.Key(o.Value), tk, sel, o, o.Value == *selected)
				}
			})
		})
	})
	return tr
}

func pickerItem(c *ui.Context, tk *theme.Tokens, sel ui.SelectParts[string], o pickOption, chosen bool) {
	item := sel.Item(o.Value).Padding(6, 12).MinHeight(32).Gap(8).AlignItems(ui.Center).
		Radius(tk.BorderRadiusSM).AlignSelf(ui.Stretch).FontSize(14).TextColor(tk.Text).
		Cursor(ui.CursorPointer).Transition(pickerTransition)
	if item.Highlighted() {
		item.Background(tk.FillTertiary)
	}
	if o.Disabled {
		item.TextColor(tk.TextDisabled).Cursor(ui.CursorNotAllowed)
	}
	item.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, o.Label).SingleLine()
			if o.Detail != "" {
				ui.Text(c, o.Detail).FontSize(12).TextColor(tk.TextDescription).MaxWidth(320)
			}
		})
		if chosen {
			ui.Icon(c, lucide.Check()).FontSize(14).TextColor(tk.Primary).Shrink(0)
		}
	})
}

// pickOptions makes Lobe's select options a picker's.
func pickOptions(options []field.SelectOption) []pickOption {
	out := make([]pickOption, len(options))
	for i, o := range options {
		out[i] = pickOption{Value: o.Value, Label: o.Label}
	}
	return out
}

package control

import (
	"fmt"

	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// ObservedTextOpts configures a headless ObservedText leaf.
type ObservedTextOpts struct {
	Style       ui.TextStyle
	Color       ui.Color
	Label       string
	Description string
	TestID      string
	Role        input.AccessRole
	States      input.AccessStates
}

// ObservedText renders a single ui.Text leaf inside an isolated 1-node ui.Scope
// that subscribes to ch via ch.Observe(c) and formats live L1 channel values
// (rolling counters, percentages, scroll readouts, timers) without rebuilding
// enclosing parent scopes or triggering l2_anim_heavy_scope warnings.
//
// When format is nil, values are formatted with "%.0f". Style inherits active
// ui.EnvTextStyle() defaults, and Color inherits ui.EnvFg() when zero.
// Styling chained on the returned ui.Node configures the outer container wrapper.
func ObservedText(
	c *ui.Ctx,
	ch ui.Channel,
	format func(float32) string,
	opts ...ObservedTextOpts,
) ui.Node {
	var o ObservedTextOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	if format == nil {
		format = defaultObservedFormat
	}
	root := ui.Box(c)
	root.Body(func() {
		ui.Scope(c, func(c *ui.Ctx) {
			txt := format(ch.Observe(c))
			var th ui.Node
			if o.Style != (ui.TextStyle{}) {
				th = ui.Text(c, txt, o.Style)
			} else {
				th = ui.Text(c, txt)
			}
			if !o.Color.IsZero() {
				th = th.Fg(o.Color)
			}
			if o.Role != 0 || o.Label != "" || o.Description != "" || o.TestID != "" || o.States != 0 {
				th.Access(ui.Access{
					Role:        o.Role,
					Label:       o.Label,
					Description: o.Description,
					TestID:      o.TestID,
					States:      o.States,
				})
			}
		})
	})
	return root
}

func defaultObservedFormat(v float32) string {
	return fmt.Sprintf("%.0f", v)
}

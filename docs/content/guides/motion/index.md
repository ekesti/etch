+++
title = "Motion and Scrolling"
nav_title = "Motion and Scrolling"
description = "Mental models and walkthroughs for display-refresh L1 motion on ChannelBank, enter/exit Presence, FLIP layout transitions, inertial scrolling, sticky headers, and pan gestures."
collapsed = true
+++

# Motion and Scrolling

Springs, timed transitions, ambient tweens, enter/exit lifecycles, FLIP layout moves, inertial scrolling, and sticky headers step directly inside `ChannelBank` :badge[L1]{variant="tip"} at display refresh rate (60–144+ Hz) with **zero L2 UI rebuilds** and zero GC scan work. When Go-side code genuinely needs per-frame drag deltas or formatted scalar text, `Node.OnPan` and tiny leaf `Channel.Observe(c)` scopes bridge cleanly without dragging the rest of the tree into frame-rate rebuilds.

For exhaustive option fields, full method tables, slot pool limits, and `ReduceMotion` contracts, see the [Motion API Reference](/reference/motion).

## Guides

:::cards{cols=2}
::card{title="Motion and L1 ChannelBank" href="/guides/motion/motion" badge="L1" description="Compositor stepping, RK4 spring feel and retarget modes, transitions, ambient 30 Hz tweens, Node.Interactive leases, ChanExpr graphs, ReduceMotion, and clock testing."}
::
::card{title="Presence and Layout Transitions (FLIP)" href="/guides/motion/presence-and-flip" badge="L1" description="Enter/exit mount lifecycles with ui.Presence (declarative From overrides and KeepMounted) and zero-rebuild implicit visual and 2D FLIP animations via Node.Animate."}
::
::card{title="Scroll, Sticky, and Pan" href="/guides/motion/scroll-and-pan" badge="L1" description="GPU-bound inertial Node.Scroll, the 1e6 scrollport rules, trackpad dominant-axis target locking, L1 sticky headers, and Node.OnPan drag gestures."}
::
::card{title="Motion API Reference" href="/reference/motion" badge="Reference" description="L1 vs L2 tier chooser, 20-bit slot capacities, frame dt clamping, full motion package surface, and every option struct."}
::
:::

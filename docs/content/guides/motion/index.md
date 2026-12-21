+++
title = "Motion and Scrolling"
nav_title = "Motion and Scrolling"
description = "Display-refresh L1 motion on ChannelBank, enter/exit Presence, FLIP layout transitions, inertial scrolling, and pan gestures."
collapsed = true
+++

# Motion and Scrolling

Springs, transitions, keyframe tweens, enter/exit lifecycles, FLIP layout moves, inertial scrolling, sticky headers, and pan gestures step directly in `ChannelBank` :badge[L1]{variant="tip"} at display refresh rate with zero L2 UI rebuilds.

## Guides

:::cards{cols=2}
::card{title="Motion and ChannelBank" href="/guides/motion/motion" badge="L1" description="Implicit Node.Animate, unified Node.Interactive (hover/press/focus), spring/transition/tween specs, ui.Channel + h.Bind(), ReduceMotion, and clock control."}
::
::card{title="Presence and Layout Transitions (FLIP)" href="/guides/motion/presence-and-flip" badge="L1" description="Mount/unmount lifecycles with ui.Presence (including declarative From styles) and zero-rebuild implicit visual and 2D FLIP animations via Node.Animate."}
::
::card{title="Scroll, Sticky, and Pan" href="/guides/motion/scroll-and-pan" badge="L1" description="GPU-bound inertial Node.Scroll, scroll-linked channels, sticky headers, and Node.OnPan drag gestures."}
::
:::

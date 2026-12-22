+++
title = "Motion and Scrolling"
nav_title = "Motion and Scrolling"
description = "Mental models and walkthroughs for display-refresh L1 motion on ChannelBank, enter/exit Presence, FLIP layout transitions, inertial scrolling, sticky headers, and pan gestures."
collapsed = true
+++

# Motion and Scrolling

Springs, timed transitions, ambient tweens, enter/exit lifecycles, FLIP layout moves, inertial scrolling, and sticky headers step directly inside `ChannelBank` :badge[L1]{variant="tip"} at display refresh rate (60–144+ Hz) with **zero L2 UI rebuilds** and zero GC scan work. When Go-side code genuinely needs per-frame drag deltas or formatted scalar text, `Node.OnPan` and tiny leaf `Channel.Observe(c)` scopes bridge cleanly without dragging the rest of the tree into frame-rate rebuilds.

For exhaustive option fields, full method tables, slot pool limits, and `ReduceMotion` contracts, see the [Motion API Reference](/reference/motion).

## L1 Motion Primitives Map

```lineform
@title "L1 Motion Primitives Map (Zero L2 Rebuilds While Animating)"

col gap=1.8 align=center {
  l2: box "L2 ui Build (Once)" sub="Declares keys, specs & bindings" detail="Runs once on state change; allocates persistent ChannelIDs or declarative L1 metadata"
  cb: group "L1 ChannelBank & hit.Router" badge="60–144+ HZ · 0 L2 REBUILDS" {
    grid cols=2 col_gap=1.6 row_gap=1.2 align=stretch {
      inter: box "Node.Interactive" accent sub="Hover · Press · Focus (0 idle)" detail="Transient L1 leases spawned on interaction and freed immediately on settle"
      anim: box "Node.Animate" accent sub="AnimProp diff & 2D FLIP (0 idle)" detail="Diffs committed visuals and parent-relative AnimPos/AnimSize bounds across commits"
      pres: box "ui.Presence" sub="Enter / Exit & KeepMounted" detail="Keeps exiting subtrees alive in L1; wakes L2 once on OnSettle to unmount"
      chan: box "ui.Channel + Bind / Mix" sub="Spring · Transition · Tween" detail="Topological ChanExpr DAG patching transforms, opacity, colors, and shader uniforms"
      scr: box "Node.Scroll & Sticky" col_span=2 fill=dots sub="Inertial scroll, bounce, dominant-axis lock & L1 sticky clamping" detail="Handles trackpad rubber-band, wheel glide, snap points, and CSS-like sticky headers in L1"
    }
  }
  row gap=2.2 align=center {
    gpu: box "L0 GPU Scene Patch" fill=solid sub="In-place pool patch · DirtyGrid" detail="Patches Transform2D, LayerOp, Item color/size/radius, and Uniforms in place"
    bridge: box "L2 Leaf Bridges (Opt-In)" border=dashed sub="OnPan · ObservedText · Observe(c)" detail="Use Node.OnPan for drag gestures, control.ObservedText or <= 20-node Scope for Go text/layout"
  }
}

l2#s -> cb.inter#n "bind"
l2#s -> cb.anim#n "keyed diff"
cb.inter -> cb.pres
cb.anim -> cb.chan
cb.pres -> cb.scr
cb.chan -> cb.scr
cb.scr#s -> gpu#n "0 L2 cost" style=signal
cb.chan#e -> bridge#n "Observe / OnSettle" curve=smooth
bridge#w --> gpu#e "leaf update"
```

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

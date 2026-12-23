package ui

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/input"
)

func hasNonBgPixel(pix []byte, bgR, bgG, bgB byte) bool {
	for i := 0; i+3 < len(pix); i += 4 {
		// Software renderer stores BGRA8 premultiplied pixels.
		if pix[i+2] != bgR || pix[i+1] != bgG || pix[i+0] != bgB {
			return true
		}
	}
	return false
}

// LAYOUT-01 (P0): shrinking/filtering a deeply scrolled virtualized or deferred list
// must never erase the scroll overscan relayout trigger and leave the list permanently blank.
func TestLayout01ScrollClampPreservesOverscanRelayout(t *testing.T) {
	t.Parallel()

	t.Run("StatefulLinearListShrinkClamp", func(t *testing.T) {
		t.Parallel()
		sr := software.NewRenderer(200, 200, 1)
		defer sr.Destroy()

		count := NewState(300)
		scroll := &ScrollState{}
		var rowIDs []NodeID

		v := newHeadlessView(sr, 200, 200, 1, func(c *Ctx) {
			rowIDs = rowIDs[:0]
			Col(c).Size(Px(200), Px(200)).Bg(RGBA(0, 0, 0, 1)).Scroll(ScrollOpts{State: scroll}).Body(func() {
				n := count.Get(c)
				for range n {
					h := Box(c).Size(Fill, Px(40)).Bg(RGBA(1, 0, 0, 1))
					rowIDs = append(rowIDs, h.id)
				}
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
			t.Fatalf("initial stepFrame: %v", err)
		}
		// Scroll deep past overscan (overscan = max(200*2, 1024) = 1024).
		scroll.ScrollTo(0, 5000)
		if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
			t.Fatalf("deep scroll stepFrame: %v", err)
		}
		if v.hdr(rowIDs[0]).Flags&nodeFlagDeferredLayout == 0 {
			t.Fatalf("expected row 0 deferred while scrolled to y=5000")
		}

		// Filter down to 5 rows (contentH = 200, maxY = 0 -> clamps 5000 -> 0).
		count.Set(5)
		if _, err := v.stepFrame(16*time.Millisecond, 48*time.Millisecond); err != nil {
			t.Fatalf("post-filter stepFrame: %v", err)
		}
		if _, oy := scroll.Offset(); oy != 0 {
			t.Fatalf("expected clamped scrollY=0, got %v", oy)
		}
		for i, id := range rowIDs {
			if v.hdr(id).Flags&nodeFlagDeferredLayout != 0 {
				t.Fatalf("row %d (id=%d) stayed deferred after shrink clamp", i, id)
			}
		}
		if !hasNonBgPixel(sr.Pixels(), 0, 0, 0) {
			t.Fatalf("filtered scrolled list rendered completely blank after clamp")
		}
		if v.needsLayout.Load() {
			t.Fatalf("expected needsLayout=false after synchronous 1-retry convergence")
		}
	})

	t.Run("StatelessScrollShrinkClamp", func(t *testing.T) {
		t.Parallel()
		sr := software.NewRenderer(200, 200, 1)
		defer sr.Destroy()

		count := NewState(300)
		var scrollID NodeID
		var rowIDs []NodeID

		v := newHeadlessView(sr, 200, 200, 1, func(c *Ctx) {
			rowIDs = rowIDs[:0]
			sc := Col(c).Size(Px(200), Px(200)).Bg(RGBA(0, 0, 0, 1)).Scroll(ScrollOpts{})
			scrollID = sc.id
			sc.Body(func() {
				n := count.Get(c)
				for range n {
					h := Box(c).Size(Fill, Px(40)).Bg(RGBA(0, 1, 0, 1))
					rowIDs = append(rowIDs, h.id)
				}
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
			t.Fatalf("initial stepFrame: %v", err)
		}
		sn := v.scrolls[scrollID]
		if sn == nil || !sn.chY.Valid() {
			t.Fatalf("expected stateless scroll channel created")
		}
		v.surf.SetChannel(sn.chY, 5000)
		v.markLayoutDirty()
		if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
			t.Fatalf("scrolled stepFrame: %v", err)
		}
		if v.hdr(rowIDs[0]).Flags&nodeFlagDeferredLayout == 0 {
			t.Fatalf("expected row 0 deferred at y=5000")
		}

		// Shrink to 4 rows -> ConfigureScroll clamps stateless chY from 5000 -> 0.
		count.Set(4)
		if _, err := v.stepFrame(16*time.Millisecond, 48*time.Millisecond); err != nil {
			t.Fatalf("post-shrink stepFrame: %v", err)
		}
		if _, sy := v.nodeScrollOffset(scrollID); sy != 0 {
			t.Fatalf("expected stateless scrollY clamped to 0, got %v", sy)
		}
		for i, id := range rowIDs {
			if v.hdr(id).Flags&nodeFlagDeferredLayout != 0 {
				t.Fatalf("stateless row %d stayed deferred after clamp", i)
			}
		}
		if !hasNonBgPixel(sr.Pixels(), 0, 0, 0) {
			t.Fatalf("stateless scrolled list rendered completely blank after clamp")
		}
	})

	t.Run("VirtualizedForShrinkClamp", func(t *testing.T) {
		t.Parallel()
		sr := software.NewRenderer(200, 200, 1)
		defer sr.Destroy()

		full := make([]int, 300)
		for i := range full {
			full[i] = i
		}
		items := NewState(full)
		scroll := &ScrollState{}

		v := newHeadlessView(sr, 200, 200, 1, func(c *Ctx) {
			Col(c).Size(Px(200), Px(200)).Bg(RGBA(0, 0, 0, 1)).Scroll(ScrollOpts{State: scroll}).Body(func() {
				For(c, items.Get(c), func(i int) int { return i }, func(ic *Ctx, _ int) {
					Box(ic).Size(Fill, Px(40)).Bg(RGBA(0, 0, 1, 1))
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
			t.Fatalf("initial stepFrame: %v", err)
		}
		scroll.ScrollTo(0, 5000)
		if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
			t.Fatalf("deep scroll stepFrame: %v", err)
		}

		// Filter to 5 items.
		items.Set(full[:5])
		if _, err := v.stepFrame(16*time.Millisecond, 48*time.Millisecond); err != nil {
			t.Fatalf("filtered For stepFrame: %v", err)
		}
		if _, oy := scroll.Offset(); oy != 0 {
			t.Fatalf("expected For scrollY clamped to 0, got %v", oy)
		}
		if !hasNonBgPixel(sr.Pixels(), 0, 0, 0) {
			t.Fatalf("virtualized For list rendered blank after shrink clamp")
		}
	})

	t.Run("VirtualizedForNShrinkClampAndPaddedNoThrash", func(t *testing.T) {
		t.Parallel()
		sr := software.NewRenderer(200, 300, 1)
		defer sr.Destroy()

		count := NewState(500)
		scroll := &ScrollState{}
		var renderedCount int

		v := newHeadlessView(sr, 200, 300, 1, func(c *Ctx) {
			// PadAll(60) gives vertical insets=120 > triggerPx (~50), exercising MT-19 parity!
			Col(c).Size(Px(200), Px(300)).PadAll(60).Bg(RGBA(0, 0, 0, 1)).Scroll(ScrollOpts{State: scroll}).Body(func() {
				ForN(c, count.Get(c), func(ic *Ctx, _ int) {
					renderedCount++
					Box(ic).Size(Fill, Px(40)).Bg(RGBA(1, 1, 0, 1))
				}, ForOpts{UniformExtent: 40, Overscan: 200})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
			t.Fatalf("initial stepFrame: %v", err)
		}
		// Steady-state frame with PadAll(60) must NOT thrash ForN refills (MT-19).
		rebuildsBefore := v.Dev().Diagnostics().ScopeRebuilds
		if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
			t.Fatalf("steady stepFrame: %v", err)
		}
		if got := v.Dev().Diagnostics().ScopeRebuilds; got != rebuildsBefore {
			t.Fatalf("padded ForN thrashed scope rebuilds on steady frame: +%d", got-rebuildsBefore)
		}

		// Scroll deep to 8000, then shrink to 50 items (contentH = 50*40 + 120 = 2120, maxY = 1820).
		scroll.ScrollTo(0, 8000)
		if _, err := v.stepFrame(16*time.Millisecond, 48*time.Millisecond); err != nil {
			t.Fatalf("deep scroll stepFrame: %v", err)
		}
		count.Set(50)
		if _, err := v.stepFrame(16*time.Millisecond, 64*time.Millisecond); err != nil {
			t.Fatalf("post-shrink ForN stepFrame: %v", err)
		}
		if _, oy := scroll.Offset(); oy > 1900 {
			t.Fatalf("expected ForN scrollY clamped <= 1900, got %v", oy)
		}
		if !hasNonBgPixel(sr.Pixels(), 0, 0, 0) {
			t.Fatalf("virtualized ForN list rendered blank after shrink clamp")
		}
	})

	t.Run("SharedScrollStateRemountedOntoShortListClampsAndRealizes", func(t *testing.T) {
		t.Parallel()
		sr := software.NewRenderer(200, 200, 1)
		defer sr.Destroy()

		useShortBox := NewState(false)
		scroll := &ScrollState{}
		var shortRowIDs []NodeID

		v := newHeadlessView(sr, 200, 200, 1, func(c *Ctx) {
			if !useShortBox.Get(c) {
				Col(c).Size(Px(200), Px(200)).Bg(RGBA(0, 0, 0, 1)).Scroll(ScrollOpts{State: scroll}).Body(func() {
					for range 300 {
						Box(c).Size(Fill, Px(40)).Bg(RGBA(1, 0, 0, 1))
					}
				})
			} else {
				// Kind swap Col -> Box mounts a brand-new scrollNodeState (sn.chY == 0!)
				// sharing the already-scrolled *ScrollState (y=5000, pendPos==false, pendDelta==false).
				shortRowIDs = shortRowIDs[:0]
				Box(c).Size(Px(200), Px(200)).Bg(RGBA(0, 0, 0, 1)).Scroll(ScrollOpts{State: scroll}).Body(func() {
					Col(c).Size(Fill, Auto).Body(func() {
						for range 5 {
							shortRowIDs = append(shortRowIDs, Box(c).Size(Fill, Px(40)).Bg(RGBA(0, 1, 0, 1)).id)
						}
					})
				})
			}
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
			t.Fatalf("initial stepFrame: %v", err)
		}
		scroll.ScrollTo(0, 5000)
		if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
			t.Fatalf("deep scroll stepFrame: %v", err)
		}
		if _, oy := scroll.Offset(); oy != 5000 {
			t.Fatalf("setup scrollY = %v, want 5000", oy)
		}

		// Remount shared *ScrollState onto a brand-new kind-swapped short container.
		useShortBox.Set(true)
		if _, err := v.stepFrame(16*time.Millisecond, 48*time.Millisecond); err != nil {
			t.Fatalf("remount stepFrame: %v", err)
		}
		if _, oy := scroll.Offset(); oy != 0 {
			t.Fatalf("remounted shared ScrollState offset = %v, want clamped 0", oy)
		}
		for i, id := range shortRowIDs {
			if v.hdr(id).Flags&nodeFlagDeferredLayout != 0 {
				t.Fatalf("short row %d stayed deferred after shared ScrollState remount clamp", i)
			}
		}
		if !hasNonBgPixel(sr.Pixels(), 0, 0, 0) {
			t.Fatalf("shared ScrollState remounted onto short list rendered blank")
		}
	})
}

// LAYOUT-01 caveat coverage: pending ScrollTo (in-bounds vs clamped), pending ScrollBy,
// and pending AnimateTo on mount/during build must all render realized visible rows
// without blanking the viewport or breaking in-bounds ScrollTo pendP semantics.
func TestLayout01PendingScrollToClampScrollByAndAnimateTo(t *testing.T) {
	t.Parallel()

	t.Run("PendingScrollToInBoundsPreservesPendP", func(t *testing.T) {
		t.Parallel()
		sr := software.NewRenderer(200, 200, 1)
		defer sr.Destroy()

		scroll := &ScrollState{}
		scroll.ScrollTo(0, 5000)
		if _, oy := scroll.Offset(); oy != 5000 {
			t.Fatalf("pending in-bounds ScrollTo Offset() = %v, want 5000", oy)
		}
		var rowIDs []NodeID
		v := newHeadlessView(sr, 200, 200, 1, func(c *Ctx) {
			rowIDs = rowIDs[:0]
			Col(c).Size(Px(200), Px(200)).Bg(RGBA(0, 0, 0, 1)).Scroll(ScrollOpts{State: scroll}).Body(func() {
				for range 300 {
					rowIDs = append(rowIDs, Box(c).Size(Fill, Px(40)).Bg(RGBA(1, 0, 0, 1)).id)
				}
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
			t.Fatalf("frame 1: %v", err)
		}
		if _, oy := scroll.Offset(); oy != 5000 {
			t.Fatalf("post-mount ScrollTo Offset() = %v, want 5000", oy)
		}
		// Row 0 is far above 5000 (deferred); row 125 (y=5000) must be realized!
		if v.hdr(rowIDs[0]).Flags&nodeFlagDeferredLayout == 0 {
			t.Fatalf("expected row 0 deferred at y=5000")
		}
		if v.hdr(rowIDs[125]).Flags&nodeFlagDeferredLayout != 0 {
			t.Fatalf("expected row 125 realized at y=5000")
		}
		if !hasNonBgPixel(sr.Pixels(), 0, 0, 0) {
			t.Fatalf("in-bounds pending ScrollTo rendered blank")
		}
	})

	t.Run("PendingScrollToBeyondMaxClampsAndRealizes", func(t *testing.T) {
		t.Parallel()
		sr := software.NewRenderer(200, 200, 1)
		defer sr.Destroy()

		scroll := &ScrollState{}
		scroll.ScrollTo(0, 8000) // maxY will be 50*40 - 200 = 1800
		var rowIDs []NodeID

		v := newHeadlessView(sr, 200, 200, 1, func(c *Ctx) {
			rowIDs = rowIDs[:0]
			Col(c).Size(Px(200), Px(200)).Bg(RGBA(0, 0, 0, 1)).Scroll(ScrollOpts{State: scroll}).Body(func() {
				for range 50 {
					rowIDs = append(rowIDs, Box(c).Size(Fill, Px(40)).Bg(RGBA(0, 1, 0, 1)).id)
				}
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
			t.Fatalf("frame 1: %v", err)
		}
		if _, oy := scroll.Offset(); oy != 1800 {
			t.Fatalf("expected clamped ScrollTo Offset() = 1800, got %v", oy)
		}
		// Visible bottom rows [45..49] at y=1800..2000 must be realized on Frame 1!
		for i := 45; i < 50; i++ {
			if v.hdr(rowIDs[i]).Flags&nodeFlagDeferredLayout != 0 {
				t.Fatalf("row %d stayed deferred after clamped pending ScrollTo", i)
			}
		}
		if !hasNonBgPixel(sr.Pixels(), 0, 0, 0) {
			t.Fatalf("clamped pending ScrollTo rendered blank on frame 1")
		}
	})

	t.Run("PendingScrollByOnMountAndDuringBuild", func(t *testing.T) {
		t.Parallel()
		sr := software.NewRenderer(200, 200, 1)
		defer sr.Destroy()

		scroll := &ScrollState{}
		scroll.ScrollBy(0, 5000)
		var rowIDs []NodeID

		v := newHeadlessView(sr, 200, 200, 1, func(c *Ctx) {
			rowIDs = rowIDs[:0]
			Col(c).Size(Px(200), Px(200)).Bg(RGBA(0, 0, 0, 1)).Scroll(ScrollOpts{State: scroll}).Body(func() {
				for range 300 {
					rowIDs = append(rowIDs, Box(c).Size(Fill, Px(40)).Bg(RGBA(0, 0, 1, 1)).id)
				}
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
			t.Fatalf("frame 1: %v", err)
		}
		if _, oy := scroll.Offset(); oy != 5000 {
			t.Fatalf("pending ScrollBy Offset() = %v, want 5000", oy)
		}
		if v.hdr(rowIDs[125]).Flags&nodeFlagDeferredLayout != 0 {
			t.Fatalf("row 125 stayed deferred after pending ScrollBy(0, 5000)")
		}
		if !hasNonBgPixel(sr.Pixels(), 0, 0, 0) {
			t.Fatalf("pending ScrollBy rendered blank on frame 1")
		}
	})

	t.Run("DuringBuildScrollByAndAnimateToClamped", func(t *testing.T) {
		t.Parallel()
		sr := software.NewRenderer(200, 200, 1)
		defer sr.Destroy()

		scroll := &ScrollState{}
		trigger := NewState(0)
		var rowIDs []NodeID

		v := newHeadlessView(sr, 200, 200, 1, func(c *Ctx) {
			rowIDs = rowIDs[:0]
			mode := trigger.Get(c)
			if mode == 1 {
				// Queued during build (buildDepth > 0): ScrollBy beyond maxY=1800 must clamp and realize bottom rows.
				scroll.ScrollBy(0, 9000)
			} else if mode == 2 {
				// Queued during build: AnimateTo back to 0 must keep current viewport (y=1800) realized on this frame!
				scroll.AnimateTo(0, 0, SpringSpec{Stiffness: 300, Damping: 30})
			}
			Col(c).Size(Px(200), Px(200)).Bg(RGBA(0, 0, 0, 1)).Scroll(ScrollOpts{State: scroll}).Body(func() {
				for range 50 {
					rowIDs = append(rowIDs, Box(c).Size(Fill, Px(40)).Bg(RGBA(0, 1, 1, 1)).id)
				}
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
			t.Fatalf("frame 1: %v", err)
		}

		// Frame 2: during-build ScrollBy(0, 9000) clamps to 1800 and realizes rows [45..49].
		trigger.Set(1)
		if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
			t.Fatalf("frame 2: %v", err)
		}
		if _, oy := scroll.Offset(); oy != 1800 {
			t.Fatalf("during-build ScrollBy(9000) offset = %v, want clamped 1800", oy)
		}
		for i := 45; i < 50; i++ {
			if v.hdr(rowIDs[i]).Flags&nodeFlagDeferredLayout != 0 {
				t.Fatalf("row %d stayed deferred after during-build clamped ScrollBy", i)
			}
		}
		if !hasNonBgPixel(sr.Pixels(), 0, 0, 0) {
			t.Fatalf("during-build clamped ScrollBy rendered blank")
		}

		// Frame 3: during-build AnimateTo(0, 0) must keep starting viewport (y=1800) realized!
		trigger.Set(2)
		v.rebuildFrame()
		for i := 45; i < 50; i++ {
			if v.hdr(rowIDs[i]).Flags&nodeFlagDeferredLayout != 0 {
				t.Fatalf("starting viewport row %d deferred during during-build AnimateTo(0, 0)", i)
			}
		}
		if _, err := v.stepFrame(1*time.Millisecond, 33*time.Millisecond); err != nil {
			t.Fatalf("frame 3: %v", err)
		}
		if !hasNonBgPixel(sr.Pixels(), 0, 0, 0) {
			t.Fatalf("during-build AnimateTo starting viewport rendered blank")
		}
	})

	t.Run("PendingAnimateToRealizesStartingViewportAndAnimates", func(t *testing.T) {
		t.Parallel()
		sr := software.NewRenderer(200, 200, 1)
		defer sr.Destroy()

		scroll := &ScrollState{}
		scroll.AnimateTo(0, 5000, SpringSpec{Stiffness: 300, Damping: 30})
		if _, oy := scroll.Offset(); oy != 0 {
			t.Fatalf("pending non-instant AnimateTo Offset() = %v, want starting offset 0", oy)
		}
		var rowIDs []NodeID

		v := newHeadlessView(sr, 200, 200, 1, func(c *Ctx) {
			rowIDs = rowIDs[:0]
			Col(c).Size(Px(200), Px(200)).Bg(RGBA(0, 0, 0, 1)).Scroll(ScrollOpts{State: scroll}).Body(func() {
				for range 300 {
					rowIDs = append(rowIDs, Box(c).Size(Fill, Px(40)).Bg(RGBA(1, 0, 1, 1)).id)
				}
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		// Frame 1: starting viewport at y=0 MUST be realized (not deferred while animating from 0 -> 5000)!
		v.rebuildFrame()
		for i := range 5 {
			if v.hdr(rowIDs[i]).Flags&nodeFlagDeferredLayout != 0 {
				t.Fatalf("starting viewport row %d deferred during pending AnimateTo(0, 5000)", i)
			}
		}
		if _, err := v.stepFrame(1*time.Millisecond, 1*time.Millisecond); err != nil {
			t.Fatalf("frame 1: %v", err)
		}
		if !hasNonBgPixel(sr.Pixels(), 0, 0, 0) {
			t.Fatalf("pending AnimateTo starting viewport rendered blank on frame 1")
		}

		// Step animation until settled at y=5000; destination rows must realize cleanly.
		now := 1 * time.Millisecond
		for range 120 {
			now += 16 * time.Millisecond
			if _, err := v.stepFrame(16*time.Millisecond, now); err != nil {
				t.Fatalf("anim stepFrame: %v", err)
			}
		}
		if _, oy := scroll.Offset(); math.Abs(float64(oy-5000)) > 5 {
			t.Fatalf("AnimateTo did not settle near 5000: got %v", oy)
		}
		if v.hdr(rowIDs[125]).Flags&nodeFlagDeferredLayout != 0 {
			t.Fatalf("destination row 125 deferred after AnimateTo settled at 5000")
		}
		if !hasNonBgPixel(sr.Pixels(), 0, 0, 0) {
			t.Fatalf("AnimateTo destination rendered blank after settle")
		}
	})

	t.Run("InOverscanScrollZeroRebuildZeroLayoutThrash", func(t *testing.T) {
		t.Parallel()
		sr := software.NewRenderer(200, 200, 1)
		defer sr.Destroy()

		scroll := &ScrollState{}
		v := newHeadlessView(sr, 200, 200, 1, func(c *Ctx) {
			Col(c).Size(Px(200), Px(200)).Scroll(ScrollOpts{State: scroll}).Body(func() {
				for range 200 {
					Box(c).Size(Fill, Px(40)).Bg(RGBA(0.5, 0.5, 0.5, 1))
				}
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
			t.Fatalf("frame 1: %v", err)
		}
		rebuildsBefore := v.Dev().Diagnostics().ScopeRebuilds
		layoutBefore := v.layoutGen
		now := 16 * time.Millisecond
		for range 15 {
			now += 8 * time.Millisecond
			v.surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerScroll, DY: -4, Precise: true, ScrollPhase: input.ScrollPhaseChanged}, now)
			if _, err := v.stepFrame(8*time.Millisecond, now); err != nil {
				t.Fatalf("scroll tick: %v", err)
			}
		}
		if got := v.Dev().Diagnostics().ScopeRebuilds; got != rebuildsBefore {
			t.Fatalf("in-overscan scroll triggered %d scope rebuilds, want 0", got-rebuildsBefore)
		}
		if v.layoutGen != layoutBefore {
			t.Fatalf("in-overscan scroll triggered layout (%d -> %d), want 0", layoutBefore, v.layoutGen)
		}
	})
}

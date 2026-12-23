package hit

import (
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/input"
)

func TestRouterCursorInheritance(t *testing.T) {
	idx := NewIndex()
	idx.Load([]Region{
		{NodeID: 1, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{W: 200, H: 100}, Cursor: input.CursorPointer, Flags: FlagHoverable, Order: 1},
		{NodeID: 2, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{X: 10, Y: 10, W: 80, H: 40}, Flags: FlagHoverable, Order: 2},
		{NodeID: 3, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{X: 110, Y: 10, W: 80, H: 40}, Cursor: input.CursorText, Flags: FlagHoverable, Order: 3},
		{NodeID: 4, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{X: 10, Y: 60, W: 80, H: 30}, Flags: FlagHoverable | FlagOpaque, Order: 4},
	})
	vp := geom.RectF{W: 200, H: 100}
	r := NewRouter()

	// Child without explicit cursor inherits parent's CursorPointer.
	res := r.Handle(input.SurfaceEvent{Kind: input.PointerMove, X: 30, Y: 25}, idx, nil, nil, vp)
	if res.Cursor != input.CursorPointer || !res.CursorChanged {
		t.Fatalf("child cursor = %v (changed=%v), want CursorPointer", res.Cursor, res.CursorChanged)
	}
	// Child with explicit CursorText overrides parent.
	res = r.Handle(input.SurfaceEvent{Kind: input.PointerMove, X: 130, Y: 25}, idx, nil, nil, vp)
	if res.Cursor != input.CursorText || !res.CursorChanged {
		t.Fatalf("explicit child cursor = %v (changed=%v), want CursorText", res.Cursor, res.CursorChanged)
	}
	// Opaque child without cursor blocks parent's cursor behind it.
	res = r.Handle(input.SurfaceEvent{Kind: input.PointerMove, X: 30, Y: 75}, idx, nil, nil, vp)
	if res.Cursor != input.CursorDefault || !res.CursorChanged {
		t.Fatalf("opaque child cursor = %v (changed=%v), want CursorDefault", res.Cursor, res.CursorChanged)
	}
}

func TestRouterScrollAxisDominanceChainingAndShiftWheel(t *testing.T) {
	idx := NewIndex()
	idx.Load([]Region{
		// Outer horizontal scroller (ch 10)
		{NodeID: 1, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{W: 400, H: 300}, Flags: FlagScrollable, ScrollChX: 10, Order: 1},
		// Outer vertical scroller (ch 11)
		{NodeID: 2, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{W: 400, H: 300}, Flags: FlagScrollable, ScrollChY: 11, Order: 2},
		// Inner vertical scroller (ch 12)
		{NodeID: 3, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{X: 20, Y: 20, W: 200, H: 200}, Flags: FlagScrollable, ScrollChY: 12, Order: 3},
	})
	vp := geom.RectF{W: 400, H: 300}
	r := NewRouter()

	canMap := map[uint32]bool{10: true, 11: true, 12: false}
	r.SetScrollCanConsume(func(ch uint32, delta float32) bool { return canMap[ch] })

	// 1. Axis dominance: mostly horizontal swipe (DX=30, DY=2) over inner vertical scroller routes to outer horizontal scroller!
	res := r.Handle(input.SurfaceEvent{Kind: input.PointerScroll, X: 50, Y: 50, DX: 30, DY: 2, ScrollPhase: input.ScrollPhaseBegan}, idx, nil, nil, vp)
	if !res.ScrollHandled || res.ScrollTarget != 1 || res.ScrollChX != 10 {
		t.Fatalf("horizontal dominant scroll got target=%d chX=%d handled=%v, want target=1 chX=10", res.ScrollTarget, res.ScrollChX, res.ScrollHandled)
	}
	r.Handle(input.SurfaceEvent{Kind: input.PointerScroll, X: 50, Y: 50, ScrollPhase: input.ScrollPhaseEnded}, idx, nil, nil, vp)

	// 2. Shift+wheel remaps DY -> DX and routes to horizontal scroller!
	res = r.Handle(input.SurfaceEvent{Kind: input.PointerScroll, X: 50, Y: 50, DY: 40, Mods: input.ModShift}, idx, nil, nil, vp)
	if !res.ScrollHandled || res.ScrollTarget != 1 || res.ScrollChX != 10 {
		t.Fatalf("shift+wheel got target=%d chX=%d handled=%v, want target=1 chX=10", res.ScrollTarget, res.ScrollChX, res.ScrollHandled)
	}

	// 3. Nested vertical chaining: inner (ch 12) cannot consume -> chains to outer vertical (ch 11)!
	res = r.Handle(input.SurfaceEvent{Kind: input.PointerScroll, X: 50, Y: 50, DY: -20, ScrollPhase: input.ScrollPhaseBegan}, idx, nil, nil, vp)
	if !res.ScrollHandled || res.ScrollTarget != 2 || res.ScrollChY != 11 {
		t.Fatalf("chained vertical scroll got target=%d chY=%d handled=%v, want target=2 chY=11", res.ScrollTarget, res.ScrollChY, res.ScrollHandled)
	}
	r.Handle(input.SurfaceEvent{Kind: input.PointerScroll, X: 50, Y: 50, ScrollPhase: input.ScrollPhaseEnded}, idx, nil, nil, vp)

	// 4. Ongoing gesture lock: when inner (ch 12) CAN consume at Began, it locks to inner even if canMap flips false mid-gesture!
	canMap[12] = true
	res = r.Handle(input.SurfaceEvent{Kind: input.PointerScroll, X: 50, Y: 50, DY: -10, ScrollPhase: input.ScrollPhaseBegan}, idx, nil, nil, vp)
	if res.ScrollTarget != 3 {
		t.Fatalf("began target = %d, want 3", res.ScrollTarget)
	}
	canMap[12] = false
	res = r.Handle(input.SurfaceEvent{Kind: input.PointerScroll, X: 50, Y: 50, DY: -10, ScrollPhase: input.ScrollPhaseChanged}, idx, nil, nil, vp)
	if res.ScrollTarget != 3 {
		t.Fatalf("mid-gesture changed target = %d, want locked 3", res.ScrollTarget)
	}
	r.Handle(input.SurfaceEvent{Kind: input.PointerScroll, X: 50, Y: 50, ScrollPhase: input.ScrollPhaseEnded}, idx, nil, nil, vp)

	// 5. Swipe-back passthrough: horizontal Swipe=true when no horizontal scroller can consume returns unhandled.
	canMap[10] = false
	res = r.Handle(input.SurfaceEvent{Kind: input.PointerScroll, X: 50, Y: 50, DX: -25, DY: 1, Swipe: true, ScrollPhase: input.ScrollPhaseBegan}, idx, nil, nil, vp)
	if res.ScrollHandled || res.NeedsL2 || res.ScrollTarget != 0 {
		t.Fatalf("unconsumable horizontal swipe got %+v, want unhandled", res)
	}
}

func TestSC10RT13PortalBarrierStickyHeaderCaptureAndNoAutoFocusSet(t *testing.T) {
	if FlagPortalBarrier != 1<<14 {
		t.Fatalf("FlagPortalBarrier = %#x, want 1<<14 (%#x)", FlagPortalBarrier, NodeFlags(1<<14))
	}
	vp := geom.RectF{W: 800, H: 600}

	t.Run("portal_barrier_blocks_background_scroll_but_allows_inner_and_sticky_header", func(t *testing.T) {
		idx := NewIndex()
		idx.Load([]Region{
			// Background page scroller (ZOrder=0)
			{NodeID: 1, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{W: 800, H: 600}, Flags: FlagScrollable, ZOrder: 0, Order: 1, ScrollChY: 10},
			// MT-21: Sticky table header elevated to ZOrder=1 with FlagOpaque|FlagExplicitZ (NO FlagPortalBarrier!)
			{NodeID: 2, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{X: 0, Y: 0, W: 400, H: 40}, Flags: FlagOpaque | FlagExplicitZ | FlagHoverable, ZOrder: 1, Order: 2},
			// Non-modal opaque portal root at ZOrder=1000 with FlagPortalBarrier
			{NodeID: 10, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{X: 100, Y: 100, W: 300, H: 300}, Flags: FlagOpaque | FlagExplicitZ | FlagPortalBarrier, ZOrder: 1000, Order: 10},
			// Inner scrollable list inside the portal (ZOrder=1000, higher Order)
			{NodeID: 11, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{X: 120, Y: 120, W: 200, H: 150}, Flags: FlagScrollable | FlagExplicitZ, ZOrder: 1000, Order: 11, ScrollChY: 20},
			// Opaque button inside the portal's inner scroller
			{NodeID: 12, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{X: 130, Y: 130, W: 100, H: 30}, Flags: FlagOpaque | FlagExplicitZ | FlagPressable, ZOrder: 1000, Order: 12},
		})
		r := NewRouter()
		canConsume := map[uint32]bool{10: true, 20: true}
		r.SetScrollCanConsume(func(ch uint32, delta float32) bool { return canConsume[ch] })

		// 1. MT-21: Scrolling over ZOrder=1 opaque explicit-Z sticky table header MUST still scroll background table (Node 1)!
		res := r.Handle(input.SurfaceEvent{Kind: input.PointerScroll, X: 50, Y: 20, DY: -20}, idx, nil, nil, vp)
		if !res.ScrollHandled || res.ScrollTarget != 1 || res.ScrollChY != 10 {
			t.Fatalf("MT-21 regression: sticky header blocked table scroll: %+v", res)
		}

		// 2. RT-13: Scrolling over non-scrollable region of opaque FlagPortalBarrier portal (Node 10 at 350,350)
		//    MUST NOT punch through to background scroller (Node 1)!
		res = r.Handle(input.SurfaceEvent{Kind: input.PointerScroll, X: 350, Y: 350, DY: -20}, idx, nil, nil, vp)
		if res.ScrollHandled || res.ScrollTarget != 0 {
			t.Fatalf("RT-13: scroll punched through FlagPortalBarrier to target=%d: %+v", res.ScrollTarget, res)
		}

		// 3. Scrolling over opaque button (Node 12) inside portal scrolls inner portal scroller (Node 11).
		res = r.Handle(input.SurfaceEvent{Kind: input.PointerScroll, X: 150, Y: 140, DY: -20}, idx, nil, nil, vp)
		if !res.ScrollHandled || res.ScrollTarget != 11 || res.ScrollChY != 20 {
			t.Fatalf("expected inner portal scroller Node 11, got %+v", res)
		}

		// 4. When inner portal scroller (ch 20) is at its boundary, fallback stays on Node 11 and NEVER punches through to Node 1!
		canConsume[20] = false
		res = r.Handle(input.SurfaceEvent{Kind: input.PointerScroll, X: 150, Y: 140, DY: -20}, idx, nil, nil, vp)
		if !res.ScrollHandled || res.ScrollTarget != 11 || res.ScrollChY != 20 {
			t.Fatalf("expected boundary scroll inside portal to stay on Node 11 (not punch through to Node 1), got %+v", res)
		}
	})

	t.Run("set_captured_and_clear_capture", func(t *testing.T) {
		idx := NewIndex()
		idx.Load([]Region{
			{NodeID: 50, Gen: 3, ClipIdx: -1, Bounds: geom.RectF{X: 10, Y: 10, W: 80, H: 30}, Flags: FlagHoverable, Cursor: input.CursorText, HasHandler: true, Order: 1},
		})
		r := NewRouter()
		r.SetFocused(99, 1)

		// SetCaptured does NOT populate Pressed.
		r.SetCaptured(50, 3)
		if r.Captured() != 50 || r.CapturedGen() != 3 || r.Pressed() != 0 {
			t.Fatalf("SetCaptured state = (cap=%d/%d pressed=%d), want (50/3 0)", r.Captured(), r.CapturedGen(), r.Pressed())
		}
		// Move far outside region routes to captured Node 50 with NeedsL2=true and CursorText.
		res := r.Handle(input.SurfaceEvent{Kind: input.PointerMove, X: 500, Y: 500, Buttons: 1}, idx, nil, nil, vp)
		if !res.HasHit || res.Hit.NodeID != 50 || !res.NeedsL2 || res.Cursor != input.CursorText {
			t.Fatalf("captured move outside region = %+v", res)
		}
		// ClearCapture releases capture without disturbing Focused.
		r.ClearCapture()
		if r.Captured() != 0 || r.Focused() != 99 {
			t.Fatalf("ClearCapture state = (cap=%d focused=%d), want (0 99)", r.Captured(), r.Focused())
		}
		// Re-capture and verify PointerUp releases capture and notifies L2.
		r.SetCaptured(50, 3)
		res = r.Handle(input.SurfaceEvent{Kind: input.PointerUp, X: 500, Y: 500, Button: 0}, idx, nil, nil, vp)
		if r.Captured() != 0 || !res.NeedsL2 {
			t.Fatalf("PointerUp after SetCaptured = (cap=%d NeedsL2=%v), want (0 true)", r.Captured(), res.NeedsL2)
		}
	})

	t.Run("no_auto_focus_set_policy", func(t *testing.T) {
		idx := NewIndex()
		idx.Load([]Region{
			{NodeID: 1, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{X: 10, Y: 10, W: 100, H: 40}, Flags: FlagFocusable | FlagPressable, Order: 1},
			{NodeID: 2, Gen: 1, ClipIdx: -1, Bounds: geom.RectF{X: 150, Y: 10, W: 100, H: 40}, Flags: FlagFocusable | FlagPressable, Order: 2},
		})
		r := NewRouter()
		r.SetPolicy(RouterPolicy{NoAutoFocusSet: true, NoAutoFocusClear: true})
		r.SetFocused(1, 1)

		// PointerDown on another focusable node MUST NOT mutate Router.Focused() when NoAutoFocusSet is true,
		// while signaling NeedsL2=true so L2 can adjudicate focus (e.g. PreventDefault).
		res := r.Handle(input.SurfaceEvent{Kind: input.PointerDown, X: 180, Y: 25}, idx, nil, nil, vp)
		if r.Focused() != 1 || res.FocusChanged || !res.NeedsL2 {
			t.Fatalf("NoAutoFocusSet PointerDown mutated focus: focused=%d FocusChanged=%v NeedsL2=%v", r.Focused(), res.FocusChanged, res.NeedsL2)
		}
		// Clicking empty space does not clear focus when NoAutoFocusClear is also true.
		res = r.Handle(input.SurfaceEvent{Kind: input.PointerDown, X: 500, Y: 500}, idx, nil, nil, vp)
		if r.Focused() != 1 || res.FocusChanged {
			t.Fatalf("NoAutoFocusClear PointerDown cleared focus: focused=%d FocusChanged=%v", r.Focused(), res.FocusChanged)
		}
	})
}

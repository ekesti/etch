package ui

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	sysinput "ekesti.dev/etch/sys/input"
)

// Gate G-10 (UISTATE-08 ≡ LAYOUT-12, MT-19): ForN inside a padded scroll container
// must refill newly exposed viewport area on window/pane resize in the same frame,
// without triggering spurious rebuilds on steady frames.
func TestForNResizeRefillAndPaddedNoStormG10(t *testing.T) {
	surf := rt.NewSurface(nil, 800, 300, 1)
	var scroll *ScrollState
	var scrollNodeID NodeID
	paneH := NewState[float32](300)

	v := newView(surf, func(c *Ctx) {
		scroll = Use[ScrollState](c)
		// PadAll(40) => vertical insets = 80 DIPs (> 0.25 * effOverscan(200) = 50 DIPs),
		// which previously caused an infinite every-frame double build+layout storm (MT-19).
		scrollNodeID = Col(c).W(Fill).H(Px(paneH.Get(c))).PadAll(40).
			Scroll(ScrollOpts{State: scroll, Axes: ScrollVertical}).Body(func() {
			ForN(c, 500, func(ic *Ctx, i int) {
				Box(ic).Size(Fill, Px(24)).Body(func() {
					Text(ic, fmt.Sprintf("G10Row %d", i))
				})
			}, ForOpts{UniformExtent: 24})
		}).id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	if _, err := v.stepFrame(8*time.Millisecond, now); err != nil {
		t.Fatalf("initial stepFrame: %v", err)
	}
	sn := v.scrolls[scrollNodeID]
	if sn == nil || len(sn.forWindows) != 1 {
		t.Fatalf("expected 1 forWindow on scroll node, got %+v", sn)
	}
	win := sn.forWindows[0]
	initEnd := win.end

	// Steady frames with heavy PadAll(40) must trigger 0 rebuilds (MT-19).
	rebuildsBefore := v.Dev().Diagnostics().ScopeRebuilds
	for i := range 5 {
		now += 8 * time.Millisecond
		v.markLayoutDirty()
		if _, err := v.stepFrame(8*time.Millisecond, now); err != nil {
			t.Fatalf("steady stepFrame %d: %v", i, err)
		}
	}
	if got := v.Dev().Diagnostics().ScopeRebuilds; got != rebuildsBefore {
		t.Fatalf("padded ForN triggered %d spurious rebuilds on layout-only frames (MT-19)", got-rebuildsBefore)
	}

	// Grow pane height via State without window resize -> must refill in the same frame!
	paneH.Set(1000)
	surf.Resize(800, 1200, 1)
	now += 8 * time.Millisecond
	if _, err := v.stepFrame(8*time.Millisecond, now); err != nil {
		t.Fatalf("grow stepFrame: %v", err)
	}
	// Visible content height is 1000 - 80 = 920 DIPs => needs at least ceil(920/24)=39 rows.
	if win.end <= initEnd || float32(win.end)*24 < 920 {
		t.Fatalf("ForN did not refill on viewport growth: initEnd=%d, newEnd=%d", initEnd, win.end)
	}
	// Next steady frame must trigger 0 rebuilds.
	rebuildsAfter := v.Dev().Diagnostics().ScopeRebuilds
	now += 8 * time.Millisecond
	if _, err := v.stepFrame(8*time.Millisecond, now); err != nil {
		t.Fatalf("post-grow steady stepFrame: %v", err)
	}
	if got := v.Dev().Diagnostics().ScopeRebuilds; got != rebuildsAfter {
		t.Fatalf("post-grow steady frame triggered %d extra rebuilds", got-rebuildsAfter)
	}

	// Pure window resize (no State change, root does NOT call Viewport()) must also refill.
	surf2 := rt.NewSurface(nil, 800, 260, 1)
	var scrollID2 NodeID
	v2 := newView(surf2, func(c *Ctx) {
		Col(c).Fill().Body(func() {
			scrollID2 = Col(c).Fill().Scroll(ScrollOpts{Axes: ScrollVertical}).Body(func() {
				ForN(c, 500, func(ic *Ctx, i int) {
					Box(ic).Size(Fill, Px(24))
				}, ForOpts{UniformExtent: 24})
			}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v2.Detach()
	if _, err := v2.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("v2 init: %v", err)
	}
	win2 := v2.scrolls[scrollID2].forWindows[0]
	smallEnd := win2.end
	surf2.Resize(800, 1200, 1)
	if _, err := v2.stepFrame(8*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("v2 resize: %v", err)
	}
	if win2.end <= smallEnd || float32(win2.end)*24 < 1200 {
		t.Fatalf("window-resize ForN did not refill: smallEnd=%d newEnd=%d", smallEnd, win2.end)
	}
}

// UISTATE-07: Empty/collapsed/float item 0 must not bypass Fenwick virtualization,
// and empty/collapsed items must not drift gaps or inflate ContentH.
func TestForItem0EmptyCollapsedFloatAndNoGapDrift(t *testing.T) {
	items := make([]int, 500)
	for i := range items {
		items[i] = i
	}
	var scroll ScrollState
	built := 0
	var row2Ref, row3Ref Ref

	surf := rt.NewSurface(nil, 400, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(200)).Scroll(ScrollOpts{State: &scroll, Axes: ScrollVertical}).Body(func() {
			Col(c).Size(Fill, Hug).Gap(10).Body(func() {
				For(c, items, func(i int) int { return i }, func(ic *Ctx, i int) {
					built++
					switch i {
					case 0:
						// Transparent empty item 0
					case 1:
						// Collapsed item 1
						Box(ic).Size(Fill, Px(30)).Collapsed()
					case 2:
						Box(ic).Size(Fill, Px(20)).Ref(&row2Ref)
					case 3:
						Box(ic).Size(Fill, Px(20)).Ref(&row3Ref)
					default:
						Box(ic).Size(Fill, Px(20))
					}
				}, ForOpts{EstimatedExtent: 20})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("stepFrame: %v", err)
	}
	if built >= 250 {
		t.Fatalf("empty item 0 bypassed For virtualization: built=%d of %d", built, len(items))
	}
	// Item 2 is the first visible item: must start at Y=0 (no phantom leading gap from items 0 and 1).
	b2, ok2 := row2Ref.Bounds()
	b3, ok3 := row3Ref.Bounds()
	if !ok2 || !ok3 {
		t.Fatalf("expected row2 and row3 bounds, got ok2=%v ok3=%v", ok2, ok3)
	}
	if math.Abs(b2.Y) > 0.5 {
		t.Fatalf("first visible row2 Y = %.1f, want 0 (empty/collapsed items 0,1 must not emit gaps)", b2.Y)
	}
	if math.Abs(b3.Y-30) > 0.5 {
		t.Fatalf("second visible row3 Y = %.1f, want 30 (20 + 10 gap)", b3.Y)
	}
	// Total ContentH for 498 visible 20px items with 10px gap = 498*20 + 497*10 = 14930.
	_, contH := scroll.ContentSize()
	wantH := float32(498*20 + 497*10)
	if math.Abs(float64(contH-wantH)) > 1 {
		t.Fatalf("ContentH = %.1f, want %.1f (empty/collapsed items drifted gaps)", contH, wantH)
	}
}

// UISTATE-15: Off-screen realized For item rebuilt standalone via State.Set must
// update Fenwick ContentH and restore nodeFlagDeferredLayout with clean Dirty bits.
func TestForOffscreenStandaloneStateRebuildUpdatesFenwickAndRedefers(t *testing.T) {
	items := make([]int, 400)
	for i := range items {
		items[i] = i
	}
	row0Tall := NewState(false)
	var scroll ScrollState
	var row0ScopeID NodeID

	surf := rt.NewSurface(nil, 400, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(200)).Scroll(ScrollOpts{State: &scroll, Axes: ScrollVertical}).Body(func() {
			Col(c).Size(Fill, Hug).Body(func() {
				For(c, items, func(i int) int { return i }, func(ic *Ctx, i int) {
					h := float32(24)
					if i == 0 {
						row0ScopeID = ic.curParent
						if row0Tall.Get(ic) {
							h = 124
						}
					}
					Box(ic).Size(Fill, Px(h))
				}, ForOpts{EstimatedExtent: 24})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("init stepFrame: %v", err)
	}
	_, contBefore := scroll.ContentSize()

	// Scroll far down so row 0 is off-screen and deferred.
	scroll.ScrollTo(0, 6000)
	if _, err := v.stepFrame(8*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("scroll stepFrame: %v", err)
	}
	if row0ScopeID == 0 || v.hdr(row0ScopeID).Flags&nodeFlagDeferredLayout == 0 {
		t.Fatalf("expected row0 scope #%d to be deferred off-screen", row0ScopeID)
	}

	// Standalone State.Set on off-screen row 0 (+100px height).
	row0Tall.Set(true)
	if _, err := v.stepFrame(8*time.Millisecond, 48*time.Millisecond); err != nil {
		t.Fatalf("state rebuild stepFrame: %v", err)
	}
	_, contAfter := scroll.ContentSize()
	if math.Abs(float64((contAfter-contBefore)-100)) > 1 {
		t.Fatalf("off-screen row0 height change +100 did not update Fenwick ContentH: before=%.1f after=%.1f", contBefore, contAfter)
	}
	if v.hdr(row0ScopeID).Flags&nodeFlagDeferredLayout == 0 {
		t.Fatalf("expected off-screen row0 scope to be re-deferred after standalone rebuild")
	}
	if v.hdr(row0ScopeID).Dirty&nodeDirtyAnyLayout != 0 {
		t.Fatalf("expected off-screen row0 scope Dirty layout bits cleared, got %b", v.hdr(row0ScopeID).Dirty)
	}
}

// LAYOUT-05: Virtualized For inside !hugCross AlignCenter stays virtualized, and
// For followed by a needFixup footer preserves scrolled row coordinates in O(visible).
func TestForWithNeedFixupFooterAndAlignCenter(t *testing.T) {
	items := make([]int, 400)
	for i := range items {
		items[i] = i
	}
	var scroll ScrollState
	var row250Ref, footerRef Ref
	built := 0

	surf := rt.NewSurface(nil, 400, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(200)).Scroll(ScrollOpts{State: &scroll, Axes: ScrollVertical}).Body(func() {
			Col(c).Size(Hug, Hug).Cross(AlignStart).Body(func() {
				For(c, items, func(i int) int { return i }, func(ic *Ctx, i int) {
					built++
					h := Box(ic).Size(Px(200), Px(24))
					if i == 250 {
						h.Ref(&row250Ref)
					}
				}, ForOpts{EstimatedExtent: 24})
				// Trailing W(Fill) sibling inside hugCross triggers needFixup after layoutForListLinear!
				Box(c).Size(Fill, Px(40)).Ref(&footerRef)
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	scroll.ScrollTo(0, 6000)
	if _, err := v.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("stepFrame: %v", err)
	}
	if built >= 250 {
		t.Fatalf("expected O(visible) build count with trailing footer, got %d", built)
	}
	// Row 250 must sit at layout Y = 250*24 = 6000 (not teleported to 0 by needFixup backfill!).
	r250ID := row250Ref.nodeID()
	if r250ID == 0 {
		t.Fatal("row250 was not realized at scrollY=6000")
	}
	if gotY := v.box(r250ID).AbsY; math.Abs(float64(gotY-6000)) > 1 {
		t.Fatalf("row250 AbsY = %.1f, want 6000 (needFixup corrupted scrolled For row)", gotY)
	}
	// Footer must sit at layout Y = 400*24 = 9600 (not collapsed onto the top!).
	fID := footerRef.nodeID()
	if gotFY := v.box(fID).AbsY; math.Abs(float64(gotFY-9600)) > 1 {
		t.Fatalf("footer AbsY = %.1f, want 9600", gotFY)
	}

	// !hugCross + Cross(AlignCenter) must stay O(visible) virtualized.
	var scroll2 ScrollState
	built2 := 0
	surf2 := rt.NewSurface(nil, 400, 200, 1)
	v2 := newView(surf2, func(c *Ctx) {
		Col(c).Size(Px(400), Px(200)).Scroll(ScrollOpts{State: &scroll2, Axes: ScrollVertical}).Body(func() {
			Col(c).Size(Fill, Hug).Cross(AlignCenter).Body(func() {
				For(c, items, func(i int) int { return i }, func(ic *Ctx, i int) {
					built2++
					Box(ic).Size(Px(120), Px(24))
				}, ForOpts{EstimatedExtent: 24})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v2.Detach()
	if _, err := v2.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("alignCenter stepFrame: %v", err)
	}
	if built2 >= 200 {
		t.Fatalf("Cross(AlignCenter) on !hugCross de-virtualized For: built=%d of %d", built2, len(items))
	}
}

// LAYOUT-MISSED-02: measureNodeIndep must propagate activeForListAt so MaxH/Auto
// Scroll containers and FitContent flyouts never eagerly realize all N deferred For scopes.
func TestMeasureNodePreservesForVirtualizationMissed02(t *testing.T) {
	items := make([]int, 1000)
	for i := range items {
		items[i] = i
	}
	built := 0
	surf := rt.NewSurface(nil, 400, 400, 1)
	v := newView(surf, func(c *Ctx) {
		// MaxH(300) with Auto H forces measureNodeIndep on the scrollable Col.
		Col(c).W(Px(300)).MaxH(Px(300)).Scroll(ScrollOpts{Axes: ScrollVertical}).Body(func() {
			For(c, items, func(i int) int { return i }, func(ic *Ctx, i int) {
				built++
				Box(ic).Size(Fill, Px(24))
			}, ForOpts{EstimatedExtent: 24})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("stepFrame: %v", err)
	}
	w, h := v.measureFitContent(300, 0)
	if w <= 0 || h <= 0 {
		t.Fatalf("expected positive FitContent size, got %.1fx%.1f", w, h)
	}
	if built >= 250 {
		t.Fatalf("measureNodeIndep/measureFitContent eagerly realized %d/%d deferred For scopes (LAYOUT-MISSED-02)", built, len(items))
	}
}

// LAYOUT-02 & LAYOUT-03: Scrolled Grid, Wrap, CustomLayout, and RTL/AlignEnd containers
// past 1024px overscan must not falsely defer visible fixed-size children.
type testOffsetCustomLayout struct{}

func (testOffsetCustomLayout) Measure(lc *LayoutCtx, avail Constraints) Size2D {
	return Size2D{W: 300, H: 2600}
}
func (testOffsetCustomLayout) Arrange(lc *LayoutCtx, final Size2D) {
	if lc.ChildCount() > 0 {
		lc.PlaceChild(0, 0, 2200, 300, 200)
	}
}

func TestDeferWindowScrolledGridWrapCustomAndRTLLayout02_03(t *testing.T) {
	// 1. Grid + Wrap + CustomLayout scrolled to Y=2200 (past 1024px overscan).
	var scroll ScrollState
	var gridChildRef, wrapChildRef, customChildRef Ref
	surf := rt.NewSurface(nil, 400, 300, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(300)).Scroll(ScrollOpts{State: &scroll, Axes: ScrollVertical}).Body(func() {
			// Grid with 2000px spacer row + visible row at 2200px
			Grid(c).GridCols(TrackFixed(300)).GridRows(TrackFixed(2200), TrackFixed(100)).Body(func() {
				Box(c).Size(Px(300), Px(2200))
				Col(c).Size(Px(300), Px(100)).Body(func() {
					Box(c).Size(Px(300), Px(40)).Ref(&gridChildRef)
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	scroll.ScrollTo(0, 2200)
	if _, err := v.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("grid stepFrame: %v", err)
	}
	if id := gridChildRef.nodeID(); id == 0 || v.hdr(id).Flags&nodeFlagDeferredLayout != 0 {
		t.Fatalf("visible child inside scrolled Grid was falsely deferred (id=%d)", id)
	}

	// 2. Wrap scrolled to Y=2200
	var scrollW ScrollState
	surfW := rt.NewSurface(nil, 400, 300, 1)
	vW := newView(surfW, func(c *Ctx) {
		Col(c).Size(Px(400), Px(300)).Scroll(ScrollOpts{State: &scrollW, Axes: ScrollVertical}).Body(func() {
			Wrap(c).W(Px(300)).Body(func() {
				Box(c).Size(Px(300), Px(2200))
				Col(c).Size(Px(300), Px(100)).Body(func() {
					Box(c).Size(Px(300), Px(40)).Ref(&wrapChildRef)
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer vW.Detach()
	scrollW.ScrollTo(0, 2200)
	if _, err := vW.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("wrap stepFrame: %v", err)
	}
	if id := wrapChildRef.nodeID(); id == 0 || vW.hdr(id).Flags&nodeFlagDeferredLayout != 0 {
		t.Fatalf("visible child inside scrolled Wrap was falsely deferred (id=%d)", id)
	}

	// 3. CustomLayout PlaceChild at Y=2200
	var scrollC ScrollState
	surfC := rt.NewSurface(nil, 400, 300, 1)
	vC := newView(surfC, func(c *Ctx) {
		Col(c).Size(Px(400), Px(300)).Scroll(ScrollOpts{State: &scrollC, Axes: ScrollVertical}).Body(func() {
			Custom(c, testOffsetCustomLayout{}).Body(func() {
				Col(c).Size(Px(300), Px(200)).Body(func() {
					Box(c).Size(Px(300), Px(40)).Ref(&customChildRef)
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer vC.Detach()
	scrollC.ScrollTo(0, 2200)
	if _, err := vC.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("custom stepFrame: %v", err)
	}
	if id := customChildRef.nodeID(); id == 0 || vC.hdr(id).Flags&nodeFlagDeferredLayout != 0 {
		t.Fatalf("visible child inside scrolled CustomLayout was falsely deferred (id=%d)", id)
	}

	// 4. RTL Row scrolled to X=2200 (LAYOUT-03): child 0 is mirrored to X=[2400..2500], visible at scrollX=2200!
	var scrollRTL ScrollState
	var rtlItem0Ref Ref
	surfRTL := rt.NewSurface(nil, 400, 200, 1)
	vRTL := newView(surfRTL, func(c *Ctx) {
		Row(c).Size(Px(400), Px(200)).Scroll(ScrollOpts{State: &scrollRTL, Axes: ScrollHorizontal}).Body(func() {
			Row(c).Size(Px(2500), Px(200)).Dir(DirRTL).Body(func() {
				Box(c).Size(Px(100), Px(100)).Ref(&rtlItem0Ref)
				Box(c).Size(Px(2400), Px(100))
			})
		})
	}, RootOpts{DisableTasks: true})
	defer vRTL.Detach()
	scrollRTL.ScrollTo(2100, 0)
	if _, err := vRTL.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("rtl stepFrame: %v", err)
	}
	if id := rtlItem0Ref.nodeID(); id == 0 || vRTL.hdr(id).Flags&nodeFlagDeferredLayout != 0 {
		t.Fatalf("visible RTL mirrored child 0 was falsely deferred (id=%d)", id)
	}
}

// LAYOUT-06: reportFitContentSize / measureNodeIndep / intrinsicWidths must NOT clobber
// shaped tx.layout or tx.doc before emitSnapshot.
func TestNonMutatingTextMeasureFitContentAndDocLayout06(t *testing.T) {
	var textRef Ref
	surf := rt.NewSurface(nil, 260, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Row(c).W(Fill).Body(func() {
			Box(c).Size(Px(180), Px(20))
			Text(c, "This is a long wrapping sentence that must wrap inside 80px and never unwrap to 260px").
				W(Flex(1)).Ref(&textRef)
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("stepFrame: %v", err)
	}
	tid := textRef.nodeID()
	tx := v.nodeText(tid)
	if tx == nil || tx.layout == nil {
		t.Fatal("expected shaped tx.layout after layoutPass")
	}
	origParamsW := tx.layout.Params.Width
	origLines := len(tx.layout.Lines)
	if math.Abs(float64(origParamsW-80)) > 1 || origLines < 2 {
		t.Fatalf("expected initial wrapped layout at 80px (>=2 lines), got width=%.1f lines=%d", origParamsW, origLines)
	}

	// Simulate reportFitContentSize probing at MaxWidth = 260px.
	_, _ = v.measureFitContent(260, 0)
	if math.Abs(float64(tx.layout.Params.Width-origParamsW)) > 1e-3 || len(tx.layout.Lines) != origLines {
		t.Fatalf("measureFitContent clobbered tx.layout: width %.1f->%.1f, lines %d->%d (LAYOUT-06)",
			origParamsW, tx.layout.Params.Width, origLines, len(tx.layout.Lines))
	}

	// DocLayout inside Grid auto column: intrinsicWidths probing at 0 must not clobber tx.doc.Params().Width.
	src := text.NewSource("Paragraph one with plenty of words that wrap cleanly inside a 120px grid cell.")
	var docRef Ref
	surf2 := rt.NewSurface(nil, 300, 200, 1)
	v2 := newView(surf2, func(c *Ctx) {
		Grid(c).GridCols(TrackFixed(120), TrackAuto()).Size(Px(300), Px(200)).Body(func() {
			TextSource(c, src, text.Style{Size: 13}).W(Fill).Ref(&docRef)
			Box(c).Size(Px(40), Px(20))
		})
	}, RootOpts{DisableTasks: true})
	defer v2.Detach()
	if _, err := v2.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("doc grid stepFrame: %v", err)
	}
	did := docRef.nodeID()
	dtx := v2.nodeText(did)
	if dtx == nil || dtx.doc == nil {
		t.Fatal("expected arranged tx.doc")
	}
	if math.Abs(float64(dtx.doc.Params().Width-120)) > 1 {
		t.Fatalf("tx.doc arranged width = %.1f, want 120", dtx.doc.Params().Width)
	}
	// Probing intrinsicWidths must NOT clobber tx.doc.Params().Width to 0.
	_, _ = v2.intrinsicWidths(did, 200, false)
	if math.Abs(float64(dtx.doc.Params().Width-120)) > 1 {
		t.Fatalf("intrinsicWidths clobbered tx.doc.Params().Width to %.1f, want 120", dtx.doc.Params().Width)
	}
}

// LAYOUT-10: NoWrap + Truncate and NoWrap + MaxLines must NOT be cached as memoIndepW,
// so resizing updates truncated width accurately.
func TestNoWrapTruncateAndMaxLinesResizeLayout10(t *testing.T) {
	var truncRef, maxLinesRef Ref
	surf := rt.NewSurface(nil, 120, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Fill().Body(func() {
			Text(c, "A very long single-line label that truncates cleanly when constrained").
				NoWrap().Truncate(TruncateEnd).Ref(&truncRef)
			Text(c, "Another very long single-line label constrained via MaxLines").
				NoWrap().MaxLines(1).Ref(&maxLinesRef)
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("small stepFrame: %v", err)
	}
	bSmall, _ := truncRef.Bounds()
	if bSmall.W > 121 {
		t.Fatalf("expected truncated width <= 120, got %.1f", bSmall.W)
	}

	// Grow surface width to 600px: clean measure cache must NOT return stale ~120px width!
	surf.Resize(600, 200, 1)
	if _, err := v.stepFrame(8*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("wide stepFrame: %v", err)
	}
	bWide, _ := truncRef.Bounds()
	if bWide.W <= bSmall.W+40 {
		t.Fatalf("NoWrap+Truncate stayed stuck at stale width %.1f after resize to 600 (want > %.1f)", bWide.W, bSmall.W+40)
	}
	// Verify measureNodeIndep did NOT mark NoWrap+Truncate or NoWrap+MaxLines as memoIndepW.
	_, _, _, indepW1, _ := v.measureNodeIndep(truncRef.nodeID(), 600, 200, false, false, false)
	_, _, _, indepW2, _ := v.measureNodeIndep(maxLinesRef.nodeID(), 600, 200, false, false, false)
	if indepW1 || indepW2 {
		t.Fatalf("NoWrap+Truncate/MaxLines erroneously marked memoIndepW: trunc=%v maxLines=%v", indepW1, indepW2)
	}
}

// UIEMIT-05 + UIEMIT-15 + UIEMIT-20 + UIEMIT-23:
// - canUseDocBands retires docBands on a11y/dynFg/selection fallback & prevents orphaned inPlaceOnly.
// - RichText dynamic Fg binds only default-colored slots, preserving explicit span colors.
// - Selectable pre-.Body() works on DocLayout and scrolled containers.
// - EnvUIFont invalidates shaped text caches.
func TestDocBandsRichTextSelectableAndEnvUIFont(t *testing.T) {
	// 1. UIEMIT-05: toggling AccessibilityOn false -> true must retire docBands,
	//    and subsequent src.Edit must NOT take orphaned inPlaceOnly.
	var paras []string
	for i := range 20 {
		paras = append(paras, fmt.Sprintf("DocBand paragraph %02d sample text.", i))
	}
	src := text.NewSource(strings.Join(paras, "\n"))
	var docRef Ref
	sw := software.NewRenderer(500, 300, 1)
	defer sw.Destroy()
	surf := rt.NewSurface(sw, 500, 300, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(500), Px(300)).Bg(Hex(0x111111)).Clip(ClipRect).Body(func() {
			TextSource(c, src, text.Style{Size: 13}).Fg(Hex(0xFFFFFF)).Ref(&docRef)
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("doc init: %v", err)
	}
	tx := v.nodeText(docRef.nodeID())
	if tx == nil || len(tx.docBands) == 0 {
		t.Fatalf("expected active docBands before a11y toggle, got %d", len(tx.docBands))
	}

	// Flip AccessibilityOn -> true: docBands MUST be retired (len == 0).
	env := surf.Env()
	env.AccessibilityOn = true
	surf.SetEnv(env, input.EnvAccessibility)
	if _, err := v.stepFrame(8*time.Millisecond, 24*time.Millisecond); err != nil {
		t.Fatalf("doc a11y on: %v", err)
	}
	if len(tx.docBands) != 0 {
		t.Fatalf("expected docBands retired on a11y inline fallback, still have %d bands (UIEMIT-05)", len(tx.docBands))
	}
	pixBefore := append([]byte(nil), sw.Pixels()...)

	// Edit paragraph 0 while a11y is on: must update visible pixels (never frozen on orphaned docBands!).
	src.Edit(0, 12, "REPLACED_TXT")
	v.markNodeDirty(docRef.nodeID(), nodeDirtyLayout|nodeDirtySubtreeEmit)
	v.markLayoutDirty()
	if _, err := v.stepFrame(8*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("doc edit under a11y: %v", err)
	}
	if string(pixBefore) == string(sw.Pixels()) {
		t.Fatal("DocLayout edit under AccessibilityOn produced identical pixels (UIEMIT-05 freeze)")
	}

	// 2. UIEMIT-15: RichText dynamic Fg binds ONLY default-colored slots, not explicit span colors.
	var mixCh Channel
	var richRef Ref
	surfR := rt.NewSurface(nil, 400, 100, 1)
	vR := newView(surfR, func(c *Ctx) {
		mixCh = Spring(c, 0.5, SpringSpec{Instant: true})
		RichText(c,
			TextSpan{Text: "RedSpan ", Color: Hex(0xFF0000)},
			TextSpan{Text: "DefaultSpan"},
		).Fg(Mix(c, Hex(0x00FF00), Hex(0x0000FF), mixCh)).Ref(&richRef)
	}, RootOpts{DisableTasks: true})
	defer vR.Detach()
	if _, err := vR.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("richText stepFrame: %v", err)
	}
	wsR := surfR.WorkScene()
	var glyphItems []uint32
	for i, it := range wsR.Items {
		if k, _, _ := scene.UnpackItemKind(it.Kind); k == scene.KindGlyphRun {
			glyphItems = append(glyphItems, uint32(i))
		}
	}
	if len(glyphItems) < 2 {
		t.Fatalf("expected >= 2 glyph run items (red + default), got %d", len(glyphItems))
	}
	if len(vR.textDefaultFgSlots) != 1 || vR.textDefaultFgSlots[0] != glyphItems[1] {
		t.Fatalf("expected only default span slot %d bound to dynamic Fg, got %v (glyphItems=%v)", glyphItems[1], vR.textDefaultFgSlots, glyphItems)
	}

	// 3. UIEMIT-20: Selectable called BEFORE .Body() on a DocLayout inside a scrolled container.
	selSrc := text.NewSource("First paragraph line\nSecond paragraph line\nThird paragraph line")
	var copied string
	var selDocRef Ref
	surfS := rt.NewSurface(nil, 400, 200, 1)
	vS := newView(surfS, func(c *Ctx) {
		Box(c).Size(Px(400), Px(200)).Selectable(SelectableOpts{
			OnCopy:         func(s string) { copied = s },
			WriteClipboard: func(string) {},
		}).Body(func() {
			TextSource(c, selSrc, text.Style{Size: 14}).Ref(&selDocRef)
		})
	}, RootOpts{DisableTasks: true})
	defer vS.Detach()
	if _, err := vS.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("selectable doc stepFrame: %v", err)
	}
	// Triple-click selects all, Cmd/Ctrl+C copies.
	vS.surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 20, Y: 10, Button: 0, Clicks: 3}, 24*time.Millisecond)
	vS.surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 20, Y: 10, Button: 0}, 32*time.Millisecond)
	if _, err := vS.stepFrame(8*time.Millisecond, 40*time.Millisecond); err != nil {
		t.Fatalf("selectable doc highlight stepFrame: %v", err)
	}
	selTx := vS.nodeText(selDocRef.nodeID())
	if !selTx.hasSel || selTx.selEnd <= selTx.selStart {
		t.Fatalf("expected DocLayout selection range after pre-.Body() Selectable triple-click, got hasSel=%v [%d,%d)", selTx.hasSel, selTx.selStart, selTx.selEnd)
	}
	vS.surf.HandleEvent(input.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyC, Mods: sysinput.ModPrimary}, 48*time.Millisecond)
	if copied != selSrc.String() {
		t.Fatalf("DocLayout Selectable copy = %q, want %q", copied, selSrc.String())
	}

	// 4. UIEMIT-23: EnvUIFont change invalidates shaped text caches & marks layout dirty.
	var fontRef Ref
	surfF := rt.NewSurface(nil, 300, 100, 1)
	vF := newView(surfF, func(c *Ctx) {
		Text(c, "UI Font Invalidation Test").Ref(&fontRef)
	}, RootOpts{DisableTasks: true})
	defer vF.Detach()
	if _, err := vF.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("uifont init: %v", err)
	}
	ftx := vF.nodeText(fontRef.nodeID())
	if ftx.layout == nil {
		t.Fatal("expected initial layout before EnvUIFont change")
	}
	fEnv := surfF.Env()
	fEnv.UIFont = "Menlo"
	surfF.SetEnv(fEnv, input.EnvUIFont)
	if ftx.layout != nil || !ftx.dirty {
		t.Fatalf("expected EnvUIFont change to invalidate tx.layout and mark dirty, got layout=%v dirty=%v", ftx.layout != nil, ftx.dirty)
	}
	if !vF.needsLayout.Load() {
		t.Fatal("expected EnvUIFont change to mark layout dirty")
	}
}

// LAYOUT-18: ScrollState ProgressY updates on retained inner scope resize, swapping
// ScrollState does not alias channels, and ScrollIntoView realizes deferred rows same-frame.
func TestScrollProgressSwapAndScrollIntoViewDeferredLayout18(t *testing.T) {
	// 1. Retained inner scope growth updates ProgressY under inPlaceOnly emit.
	tall := NewState(false)
	var scroll ScrollState
	var progCh Channel
	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		progCh = scroll.ProgressY(c)
		Col(c).Size(Px(300), Px(200)).Scroll(ScrollOpts{State: &scroll, Axes: ScrollVertical}).Body(func() {
			Scope(c, func(sc *Ctx) {
				h := float32(400)
				if tall.Get(sc) {
					h = 1200
				}
				Box(sc).Size(Fill, Px(h))
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	if _, err := v.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("prog init: %v", err)
	}
	scroll.ScrollTo(0, 100)
	if _, err := v.stepFrame(8*time.Millisecond, 24*time.Millisecond); err != nil {
		t.Fatalf("prog scroll: %v", err)
	}
	// maxY = 400 - 200 = 200 => progress at y=100 is 0.5.
	p1, _ := surf.ChannelBank().Value(progCh.ch)
	if math.Abs(float64(p1-0.5)) > 0.02 {
		t.Fatalf("initial ProgressY = %.3f, want 0.5", p1)
	}
	// Grow inner scope to 1200 => maxY = 1000 => progress at y=100 must become 0.1!
	tall.Set(true)
	if _, err := v.stepFrame(8*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("prog grow: %v", err)
	}
	p2, _ := surf.ChannelBank().Value(progCh.ch)
	if math.Abs(float64(p2-0.1)) > 0.02 {
		t.Fatalf("ProgressY after inner scope resize = %.3f, want 0.1 (LAYOUT-18)", p2)
	}

	// 2. Swapping ScrollOpts.State on reused scroll node must NOT alias stateB onto stateA's channel.
	var stateA, stateB ScrollState
	useB := NewState(false)
	surf2 := rt.NewSurface(nil, 300, 200, 1)
	v2 := newView(surf2, func(c *Ctx) {
		st := &stateA
		if useB.Get(c) {
			st = &stateB
		}
		Col(c).Size(Px(300), Px(200)).Scroll(ScrollOpts{State: st, Axes: ScrollVertical}).Body(func() {
			Box(c).Size(Fill, Px(1000))
		})
	}, RootOpts{DisableTasks: true})
	defer v2.Detach()
	if _, err := v2.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("swap init: %v", err)
	}
	stateA.ScrollTo(0, 300)
	if _, err := v2.stepFrame(8*time.Millisecond, 24*time.Millisecond); err != nil {
		t.Fatalf("swap scrollA: %v", err)
	}
	useB.Set(true)
	if _, err := v2.stepFrame(8*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("swap to B: %v", err)
	}
	if stateA.ch[1] == stateB.ch[1] && stateA.ch[1].Valid() {
		t.Fatalf("swapping ScrollOpts.State aliased stateB onto stateA's channel %v", stateA.ch[1])
	}
	if _, oyB := stateB.Offset(); math.Abs(float64(oyB)) > 1 {
		t.Fatalf("stateB inherited stateA's scroll offset %.1f, want 0", oyB)
	}

	// 3. Ref.ScrollIntoView on a deferred target realizes deferred sibling rows in the SAME frame.
	var targetRef, neighborRef Ref
	var scroll3 ScrollState
	surf3 := rt.NewSurface(nil, 300, 200, 1)
	v3 := newView(surf3, func(c *Ctx) {
		Col(c).Size(Px(300), Px(200)).Scroll(ScrollOpts{State: &scroll3, Axes: ScrollVertical}).Body(func() {
			for i := range 200 {
				h := Box(c).Size(Fill, Px(30))
				if i == 150 {
					h.Ref(&targetRef)
				} else if i == 149 {
					h.Ref(&neighborRef)
				}
			}
		})
	}, RootOpts{DisableTasks: true})
	defer v3.Detach()
	if _, err := v3.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("siv init: %v", err)
	}
	if v3.hdr(neighborRef.nodeID()).Flags&nodeFlagDeferredLayout == 0 {
		t.Fatal("expected row 149 to start deferred")
	}
	targetRef.ScrollIntoView()
	if _, err := v3.stepFrame(8*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("siv step: %v", err)
	}
	if v3.hdr(neighborRef.nodeID()).Flags&nodeFlagDeferredLayout != 0 {
		t.Fatal("neighbor row 149 around ScrollIntoView target stayed deferred in same frame (LAYOUT-18)")
	}
}

// UIEMIT-20 + LAYOUT-19: nodeLocalCoords inverts ancestor transforms for non-hit Selectable Text children,
// and nodeWorldOrigin/nodeLocalCoords include live sticky offset.
func TestSelectableTextUnderScaleScrollAndStickyLocalCoords(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var scrollSt ScrollState
	var scaledTextID, stickyTextID NodeID

	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(400), Px(300)).Body(func() {
			// Scaled Selectable wrapper: Pos(100, 50), Size(100, 40), Scale(2) around center (150, 70)
			// -> screen bounds [50, 30, 200, 80]. Child Text is at local (10, 5) inside wrapper.
			Box(c).Pos(100, 50).Absolute().Size(Px(100), Px(40)).Pad(Edge{Left: 10, Top: 5}).Scale(2).Selectable().Body(func() {
				scaledTextID = Text(c, "hello world").id
			})

			// Sticky header inside Scroll container with Text child.
			Col(c).Pos(0, 140).Absolute().Size(Px(200), Px(120)).Scroll(ScrollOpts{State: &scrollSt, Axes: ScrollVertical}).Body(func() {
				Box(c).Size(Fill, Px(30)).Pad(Edge{Left: 8, Top: 4}).Sticky(StickyTop(0)).Body(func() {
					stickyTextID = Text(c, "sticky title").id
				})
				Box(c).Size(Fill, Px(500))
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Screen point (90, 50) maps through inverse Scale(2) around (150, 70):
	// wrapper layout X = 150 + (90 - 150)/2 = 120 -> wrapper local X = 20 -> text local X = 20 - 10 = 10.
	// wrapper layout Y = 70 + (50 - 70)/2 = 60 -> wrapper local Y = 10 -> text local Y = 10 - 5 = 5.
	lx, ly := v.nodeLocalCoords(scaledTextID, 90, 50)
	if math.Abs(float64(lx-10)) > 0.5 || math.Abs(float64(ly-5)) > 0.5 {
		t.Fatalf("nodeLocalCoords on non-hit Text under Scale(2) = (%v, %v), want (10, 5)", lx, ly)
	}

	// Scroll sticky container to y=100 on L1: stickyTextID must stay pinned at world (8, 144).
	scrollSt.ScrollTo(0, 100)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	wx, wy := v.nodeWorldOrigin(stickyTextID)
	if math.Abs(float64(wx-8)) > 0.5 || math.Abs(float64(wy-144)) > 0.5 {
		t.Fatalf("nodeWorldOrigin(stickyTextID) at scroll=100 = (%v, %v), want (8, 144)", wx, wy)
	}
	slx, sly := v.nodeLocalCoords(stickyTextID, 18, 150)
	if math.Abs(float64(slx-10)) > 0.5 || math.Abs(float64(sly-6)) > 0.5 {
		t.Fatalf("nodeLocalCoords(stickyTextID) at scroll=100 = (%v, %v), want (10, 6)", slx, sly)
	}
}

// Sanity check for geom import usage in test file if needed.
var _ = geom.RectF{}

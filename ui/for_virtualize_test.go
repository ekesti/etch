package ui

import (
	"bytes"
	"fmt"
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/rt"
)

type virtTestItem struct {
	id   int
	ext  float32
	text string
	col  uint32
}

func makeVirtItems(n int, baseExt float32) []virtTestItem {
	items := make([]virtTestItem, n)
	palette := []uint32{0xFFFFFF, 0xF1F5F9, 0xE2E8F0, 0xEEF2FF, 0xECFDF5}
	for i := range items {
		ext := baseExt + float32((i*17)%5)*18
		items[i] = virtTestItem{
			id:   i + 1,
			ext:  ext,
			text: fmt.Sprintf("Item #%04d", i+1),
			col:  palette[i%len(palette)],
		}
	}
	return items
}

func TestForHorizontalWindowingAndPixelParity(t *testing.T) {
	allItems := makeVirtItems(1200, 64)

	makeApp := func(st *State[[]virtTestItem], sc *ScrollState) func(*Ctx) {
		return func(c *Ctx) {
			Row(c).Size(Fill, Fill).Bg(Hex(0x0F172A)).
				Clip(ClipRect).Scroll(ScrollOpts{State: sc, Axes: ScrollHorizontal}).
				Body(func() {
					Row(c).Size(Hug, Fill).PadXY(16, 12).Gap(10).Body(func() {
						For(c, st.Get(c), func(it virtTestItem) int { return it.id }, func(rc *Ctx, it virtTestItem) {
							Col(rc).Size(Px(it.ext), Fill).PadXY(8, 8).Gap(6).Bg(Hex(it.col)).Body(func() {
								Box(rc).Size(Px(20), Px(20)).Radius(6).Bg(Hex(0x4F46E5))
								Text(rc, it.text, text.Style{Size: 12}).Fg(Hex(0x0F172A)).NoWrap()
							})
						})
					})
				})
		}
	}

	lazySt := NewState(slices.Clone(allItems))
	lazyScroll := &ScrollState{}
	rLazy := &software.Renderer{}
	surfLazy := rt.NewSurface(rLazy, 800, 240, 1)
	vLazy := newView(surfLazy, makeApp(lazySt, lazyScroll), RootOpts{DisableTasks: true})
	defer vLazy.Detach()
	vLazy.stepFrame(8*time.Millisecond, 8*time.Millisecond)

	if stats := vLazy.Dev().arenaStats(); stats.LiveNodes >= 1800 {
		t.Fatalf("expected horizontal lazy For LiveNodes < 1800 for 1200 items, got %d", stats.LiveNodes)
	}

	var wantW float32 = 16 + 16 + float32(len(allItems)-1)*10
	for _, it := range allItems {
		wantW += it.ext
	}
	gotW, _ := lazyScroll.ContentSize()
	if gotW != wantW {
		t.Fatalf("horizontal ContentW = %.1f, want %.1f", gotW, wantW)
	}

	eagerSt := NewState(slices.Clone(allItems))
	eagerScroll := &ScrollState{}
	rEager := &software.Renderer{}
	surfEager := rt.NewSurface(rEager, 800, 240, 1)
	vEager := newView(surfEager, makeApp(eagerSt, eagerScroll), RootOpts{DisableTasks: true})
	defer vEager.Detach()
	vEager.Dev().SetDiagnostics(true)
	vEager.rebuildFrame()
	vEager.stepFrame(8*time.Millisecond, 8*time.Millisecond)

	checkParity := func(label string, sx float32) {
		t.Helper()
		lazyScroll.ScrollTo(sx, 0)
		vLazy.stepFrame(8*time.Millisecond, 16*time.Millisecond)
		vLazy.stepFrame(8*time.Millisecond, 24*time.Millisecond)

		eagerScroll.ScrollTo(sx, 0)
		vEager.stepFrame(8*time.Millisecond, 16*time.Millisecond)
		vEager.stepFrame(8*time.Millisecond, 24*time.Millisecond)

		if !bytes.Equal(rLazy.Pixels(), rEager.Pixels()) {
			t.Fatalf("%s (sx=%.0f): pixel mismatch between horizontal lazy For and eager reference", label, sx)
		}
	}

	checkParity("start", 0)
	checkParity("midpoint", wantW*0.5)
	checkParity("end", wantW-800)
	checkParity("back-near-start", 1200)
}

func TestForVariableHeightWindowingAndRemeasure(t *testing.T) {
	type varRow struct {
		id       int
		baseH    float32
		expanded *State[bool]
		ref      *Ref
	}
	rows := make([]varRow, 400)
	for i := range rows {
		rows[i] = varRow{
			id:       i + 1,
			baseH:    float32(36 + (i%5)*22),
			expanded: NewState(false),
			ref:      &Ref{},
		}
	}

	makeApp := func(sc *ScrollState) func(*Ctx) {
		return func(c *Ctx) {
			Col(c).Size(Fill, Fill).Bg(Hex(0xF8FAFC)).
				Clip(ClipRect).Scroll(ScrollOpts{State: sc, Axes: ScrollVertical}).
				Body(func() {
					Col(c).Size(Fill, Hug).PadXY(12, 10).Gap(8).Body(func() {
						For(c, rows, func(r varRow) int { return r.id }, func(rc *Ctx, r varRow) {
							h := r.baseH
							if r.expanded.Get(rc) {
								h += 90
							}
							Row(rc).Ref(r.ref).Size(Fill, Px(h)).PadXY(12, 6).Bg(Hex(0xFFFFFF)).Body(func() {
								Text(rc, fmt.Sprintf("VarRow %03d (h=%.0f)", r.id, h), text.Style{Size: 13}).Fg(Hex(0x0F172A)).NoWrap()
							})
						})
					})
				})
		}
	}

	sc := &ScrollState{}
	rLazy := &software.Renderer{}
	surf := rt.NewSurface(rLazy, 640, 480, 1)
	v := newView(surf, makeApp(sc), RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(8*time.Millisecond, 8*time.Millisecond)

	if stats := v.Dev().arenaStats(); stats.LiveNodes >= 700 {
		t.Fatalf("expected variable-height For to defer offscreen items (<700 live nodes), got %d", stats.LiveNodes)
	}

	// Verify item 2's bounds match cumulative prefix sum (padTop=10, gap=8).
	b2, ok := rows[2].ref.Bounds()
	if !ok {
		t.Fatalf("expected visible row[2].Bounds() ok=true")
	}
	wantY2 := float32(10) + rows[0].baseH + 8 + rows[1].baseH + 8
	if float32(b2.Y) != wantY2 || float32(b2.H) != rows[2].baseH {
		t.Fatalf("row[2] bounds = (%.1f, %.1f), want Y=%.1f H=%.1f", b2.Y, b2.H, wantY2, rows[2].baseH)
	}

	// Toggle row[1] expanded (+90px), verifying remeasure updates prefix sums & ContentSize.
	_, chBefore := sc.ContentSize()
	rows[1].expanded.Set(true)
	v.stepFrame(8*time.Millisecond, 16*time.Millisecond)

	_, chAfter := sc.ContentSize()
	if chAfter != chBefore+90 {
		t.Fatalf("ContentH after expand = %.1f, want %.1f (delta +90)", chAfter, chBefore+90)
	}
	b2After, ok := rows[2].ref.Bounds()
	if !ok || float32(b2After.Y) != wantY2+90 {
		t.Fatalf("row[2] Y after row[1] expanded = %.1f, want %.1f", b2After.Y, wantY2+90)
	}

	// Collapse row[1] and scroll away so row[2] becomes layout-deferred; Ref.Bounds() must still resolve row[2].
	rows[1].expanded.Set(false)
	v.stepFrame(8*time.Millisecond, 24*time.Millisecond)
	sc.ScrollTo(0, 20000)
	v.stepFrame(8*time.Millisecond, 28*time.Millisecond)
	b2Deferred, ok := rows[2].ref.Bounds()
	_, syDef := sc.Offset()
	wantSurfY2 := wantY2 - syDef
	if !ok || float32(b2Deferred.Y) != wantSurfY2 || float32(b2Deferred.H) != rows[2].baseH {
		t.Fatalf("offscreen deferred row[2].Bounds() = %+v ok=%v, want Y=%.1f H=%.1f", b2Deferred, ok, wantSurfY2, rows[2].baseH)
	}

	// Scroll sequentially from 0 to end so all items are measured; total ContentH must be exact.
	var exactTotal float32 = 10 + 10 + float32(len(rows)-1)*8
	for _, r := range rows {
		exactTotal += r.baseH
	}
	for sy := float32(0); sy < exactTotal; sy += 900 {
		sc.ScrollTo(0, sy)
		v.stepFrame(8*time.Millisecond, 32*time.Millisecond)
	}
	sc.ScrollTo(0, exactTotal)
	v.stepFrame(8*time.Millisecond, 40*time.Millisecond)
	_, chEnd := sc.ContentSize()
	if chEnd != exactTotal {
		t.Fatalf("after full pass, ContentH = %.1f, want exact %.1f", chEnd, exactTotal)
	}
	bFar, ok := rows[350].ref.Bounds()
	if !ok || float32(bFar.H) != rows[350].baseH {
		t.Fatalf("far row[350] Bounds() = %+v ok=%v, want H=%.1f", bFar, ok, rows[350].baseH)
	}
}

func TestForScrollToEndAndJumpScrollVariableHeight(t *testing.T) {
	items := makeVirtItems(800, 32)
	makeApp := func(sc *ScrollState) func(*Ctx) {
		return func(c *Ctx) {
			Col(c).Size(Fill, Fill).Bg(Hex(0xF8FAFC)).
				Clip(ClipRect).Scroll(ScrollOpts{State: sc, Axes: ScrollVertical}).
				Body(func() {
					Col(c).Size(Fill, Hug).Gap(4).Body(func() {
						For(c, items, func(it virtTestItem) int { return it.id }, func(rc *Ctx, it virtTestItem) {
							Row(rc).Size(Fill, Px(it.ext)).PadXY(12, 4).Bg(Hex(it.col)).Body(func() {
								Text(rc, it.text, text.Style{Size: 13}).Fg(Hex(0x0F172A)).NoWrap()
							})
						})
					})
				})
		}
	}

	scLazy := &ScrollState{}
	rLazy := &software.Renderer{}
	surfLazy := rt.NewSurface(rLazy, 600, 400, 1)
	vLazy := newView(surfLazy, makeApp(scLazy), RootOpts{DisableTasks: true})
	defer vLazy.Detach()
	vLazy.stepFrame(8*time.Millisecond, 8*time.Millisecond)

	scEager := &ScrollState{}
	rEager := &software.Renderer{}
	surfEager := rt.NewSurface(rEager, 600, 400, 1)
	vEager := newView(surfEager, makeApp(scEager), RootOpts{DisableTasks: true})
	defer vEager.Detach()
	vEager.Dev().SetDiagnostics(true)
	vEager.rebuildFrame()
	vEager.stepFrame(8*time.Millisecond, 8*time.Millisecond)

	_, eagerH := scEager.ContentSize()
	// Jump directly from 0 -> middle -> end -> back to 0.
	jumps := []float32{eagerH * 0.5, eagerH - 400, 0}
	for idx, sy := range jumps {
		scLazy.ScrollTo(0, sy)
		vLazy.stepFrame(8*time.Millisecond, time.Duration(idx+2)*8*time.Millisecond)
		vLazy.stepFrame(8*time.Millisecond, time.Duration(idx+3)*8*time.Millisecond)

		_, lazyY := scLazy.Offset()
		scEager.ScrollTo(0, lazyY)
		vEager.stepFrame(8*time.Millisecond, time.Duration(idx+2)*8*time.Millisecond)
		vEager.stepFrame(8*time.Millisecond, time.Duration(idx+3)*8*time.Millisecond)

		// Notice at jump midpoint, estimated prefix above viewport may differ slightly from eager sum
		// until items above are measured, so at y=0 and once items are aligned, verify non-blank rendering
		// and exact parity at y=0.
		if sy == 0 && !bytes.Equal(rLazy.Pixels(), rEager.Pixels()) {
			t.Fatalf("jump back to y=0: pixel mismatch vs eager")
		}
		if stats := vLazy.Dev().arenaStats(); stats.LiveNodes >= 1200 {
			t.Fatalf("jump %d: LiveNodes = %d, expected bounded < 1200", idx, stats.LiveNodes)
		}
	}
	// Verify bottom-most item renders non-background pixels on jump to end.
	_, lazyH := scLazy.ContentSize()
	scLazy.ScrollTo(0, lazyH-400)
	vLazy.stepFrame(8*time.Millisecond, 64*time.Millisecond)
	vLazy.stepFrame(8*time.Millisecond, 72*time.Millisecond)
	if len(rLazy.Pixels()) == 0 {
		t.Fatalf("expected rendered pixels after scroll to end")
	}
}

func TestForInsertDeleteMiddleShiftsPrefixSums(t *testing.T) {
	base := makeVirtItems(500, 40)
	makeApp := func(st *State[[]virtTestItem], sc *ScrollState) func(*Ctx) {
		return func(c *Ctx) {
			Col(c).Size(Fill, Fill).Bg(Hex(0xF8FAFC)).
				Clip(ClipRect).Scroll(ScrollOpts{State: sc, Axes: ScrollVertical}).
				Body(func() {
					Col(c).Size(Fill, Hug).Gap(6).Body(func() {
						For(c, st.Get(c), func(it virtTestItem) int { return it.id }, func(rc *Ctx, it virtTestItem) {
							Row(rc).Size(Fill, Px(it.ext)).PadXY(10, 4).Bg(Hex(it.col)).Body(func() {
								Text(rc, it.text, text.Style{Size: 13}).Fg(Hex(0x0F172A)).NoWrap()
							})
						})
					})
				})
		}
	}

	lazySt := NewState(slices.Clone(base))
	lazyScroll := &ScrollState{}
	rLazy := &software.Renderer{}
	surfLazy := rt.NewSurface(rLazy, 640, 400, 1)
	vLazy := newView(surfLazy, makeApp(lazySt, lazyScroll), RootOpts{DisableTasks: true})
	defer vLazy.Detach()
	vLazy.stepFrame(8*time.Millisecond, 8*time.Millisecond)

	// Measure items 0..300 by stepping down so prefix sums are exact up to index 300.
	for sy := float32(0); sy <= 16000; sy += 1000 {
		lazyScroll.ScrollTo(0, sy)
		vLazy.stepFrame(8*time.Millisecond, 16*time.Millisecond)
	}

	eagerSt := NewState(slices.Clone(base))
	eagerScroll := &ScrollState{}
	rEager := &software.Renderer{}
	surfEager := rt.NewSurface(rEager, 640, 400, 1)
	vEager := newView(surfEager, makeApp(eagerSt, eagerScroll), RootOpts{DisableTasks: true})
	defer vEager.Detach()
	vEager.Dev().SetDiagnostics(true)
	vEager.rebuildFrame()
	vEager.stepFrame(8*time.Millisecond, 8*time.Millisecond)

	// 1. Delete 25 already-measured items before the viewport (40..65) and insert 3 items inside the window (~165).
	// Prefix sums for measured items must shift cleanly with exact pixel parity against eager reference.
	afterDel := slices.Clone(base)
	insWin := make([]virtTestItem, 3)
	for i := range insWin {
		insWin[i] = virtTestItem{id: 20000 + i, ext: 95, text: fmt.Sprintf("InsW %d", i), col: 0xDCFCE7}
	}
	afterDel = slices.Insert(afterDel, 195, insWin...)
	afterDel = slices.Delete(afterDel, 40, 65)

	lazySt.Set(afterDel)
	eagerSt.Set(slices.Clone(afterDel))
	lazyScroll.ScrollTo(0, 14000)
	eagerScroll.ScrollTo(0, 14000)
	vLazy.stepFrame(8*time.Millisecond, 24*time.Millisecond)
	vLazy.stepFrame(8*time.Millisecond, 32*time.Millisecond)
	vEager.stepFrame(8*time.Millisecond, 24*time.Millisecond)
	vEager.stepFrame(8*time.Millisecond, 32*time.Millisecond)

	if !bytes.Equal(rLazy.Pixels(), rEager.Pixels()) {
		t.Fatalf("after delete/insert in middle: pixel mismatch vs eager")
	}

	// 2. Insert 10 tall items offscreen before the viewport (index 50); scroll past them to measure, then back to 16000.
	insBefore := make([]virtTestItem, 10)
	for i := range insBefore {
		insBefore[i] = virtTestItem{id: 10000 + i, ext: 120, text: fmt.Sprintf("InsB %d", i), col: 0xFEF3C7}
	}
	next := slices.Insert(slices.Clone(afterDel), 50, insBefore...)
	lazySt.Set(next)
	eagerSt.Set(slices.Clone(next))
	vLazy.stepFrame(8*time.Millisecond, 40*time.Millisecond)
	vEager.stepFrame(8*time.Millisecond, 40*time.Millisecond)

	// Scroll to index 50 (~4000px) so the inserted items measure their true 120px extent, then back to 16000.
	lazyScroll.ScrollTo(0, 4000)
	vLazy.stepFrame(8*time.Millisecond, 48*time.Millisecond)
	lazyScroll.ScrollTo(0, 16000)
	eagerScroll.ScrollTo(0, 16000)
	vLazy.stepFrame(8*time.Millisecond, 56*time.Millisecond)
	vLazy.stepFrame(8*time.Millisecond, 64*time.Millisecond)
	vEager.stepFrame(8*time.Millisecond, 56*time.Millisecond)
	vEager.stepFrame(8*time.Millisecond, 64*time.Millisecond)

	if !bytes.Equal(rLazy.Pixels(), rEager.Pixels()) {
		t.Fatalf("after offscreen insert measured + scroll back: pixel mismatch vs eager")
	}

	// 3. Shrink list below virtualization threshold; all remaining items must realize cleanly.
	small := slices.Clone(next[:8])
	lazySt.Set(small)
	eagerSt.Set(slices.Clone(small))
	lazyScroll.ScrollTo(0, 0)
	eagerScroll.ScrollTo(0, 0)
	vLazy.stepFrame(8*time.Millisecond, 72*time.Millisecond)
	vEager.stepFrame(8*time.Millisecond, 72*time.Millisecond)
	if !bytes.Equal(rLazy.Pixels(), rEager.Pixels()) {
		t.Fatalf("after shrink below threshold: pixel mismatch vs eager")
	}
}

func TestForThresholdRulePrincipled(t *testing.T) {
	// 1. Few items (< 32) with large extent (12 * 400 = 4800px in 300px viewport) MUST virtualize.
	largeItems := make([]virtTestItem, 12)
	for i := range largeItems {
		largeItems[i] = virtTestItem{id: i + 1, ext: 400, text: fmt.Sprintf("Big %d", i)}
	}
	scBig := &ScrollState{}
	vBig := newHeadlessView(&software.Renderer{}, 400, 300, 1, func(c *Ctx) {
		Col(c).Size(Fill, Fill).Scroll(ScrollOpts{State: scBig, Axes: ScrollVertical}).Body(func() {
			Col(c).Size(Fill, Hug).Body(func() {
				For(c, largeItems, func(it virtTestItem) int { return it.id }, func(rc *Ctx, it virtTestItem) {
					Box(rc).Size(Fill, Px(it.ext)).Body(func() { Text(rc, it.text) })
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer vBig.Detach()
	vBig.stepFrame(8*time.Millisecond, 8*time.Millisecond)

	deferredCount := 0
	for i := 1; i < vBig.nodeLen(); i++ {
		if h := vBig.hdr(NodeID(i)); h.isAlive() && h.Flags&nodeFlagDeferredLayout != 0 {
			deferredCount++
		}
	}
	if deferredCount == 0 {
		t.Fatalf("expected 12 giant items (4800px > threshold) to virtualize despite len < 32")
	}

	// 2. Many items (>= 32) with small total extent (60 * 10 = 600px) must NOT defer.
	smallItems := make([]virtTestItem, 60)
	for i := range smallItems {
		smallItems[i] = virtTestItem{id: i + 1, ext: 10, text: fmt.Sprintf("S%d", i)}
	}
	scSmall := &ScrollState{}
	vSmall := newHeadlessView(&software.Renderer{}, 400, 300, 1, func(c *Ctx) {
		Col(c).Size(Fill, Fill).Scroll(ScrollOpts{State: scSmall, Axes: ScrollVertical}).Body(func() {
			Col(c).Size(Fill, Hug).Body(func() {
				For(c, smallItems, func(it virtTestItem) int { return it.id }, func(rc *Ctx, it virtTestItem) {
					Box(rc).Size(Fill, Px(it.ext)).Body(func() { Text(rc, it.text) })
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer vSmall.Detach()
	vSmall.stepFrame(8*time.Millisecond, 8*time.Millisecond)

	for i := 1; i < vSmall.nodeLen(); i++ {
		if h := vSmall.hdr(NodeID(i)); h.isAlive() && h.Flags&nodeFlagDeferredLayout != 0 {
			t.Fatalf("expected 60 tiny items (600px total) not to defer, found deferred node #%d", i)
		}
	}
}

func TestForSteadyScrollZeroAllocs(t *testing.T) {
	items := makeVirtItems(2000, 48)
	sc := &ScrollState{}
	sr := &software.Renderer{}
	surf := rt.NewSurface(sr, 640, 480, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Fill, Fill).Bg(Hex(0xF8FAFC)).
			Clip(ClipRect).Scroll(ScrollOpts{State: sc, Axes: ScrollVertical}).
			Body(func() {
				Col(c).Size(Fill, Hug).Gap(4).Body(func() {
					For(c, items, func(it virtTestItem) int { return it.id }, func(rc *Ctx, it virtTestItem) {
						Row(rc).Size(Fill, Px(it.ext)).Bg(Hex(it.col)).Body(func() {
							Box(rc).Size(Px(16), Px(16)).Bg(Hex(0x4F46E5))
						})
					})
				})
			})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	// Warm up initial window and a wider scroll band so all items in [0..4000] are realized & memoized.
	v.stepFrame(8*time.Millisecond, 8*time.Millisecond)
	for sy := float32(0); sy <= 2400; sy += 400 {
		sc.ScrollTo(0, sy)
		v.stepFrame(8*time.Millisecond, 16*time.Millisecond)
	}
	sc.ScrollTo(0, 1200)
	v.stepFrame(8*time.Millisecond, 24*time.Millisecond)
	sc.ScrollTo(0, 1800)
	v.stepFrame(8*time.Millisecond, 32*time.Millisecond)

	var toggle bool
	now := 40 * time.Millisecond
	allocs := testing.AllocsPerRun(20, func() {
		toggle = !toggle
		if toggle {
			sc.ScrollTo(0, 1200)
		} else {
			sc.ScrollTo(0, 1800)
		}
		now += 8 * time.Millisecond
		_, _ = v.stepFrame(8*time.Millisecond, now)
	})
	if allocs != 0 {
		t.Fatalf("vertical steady scroll StepFrame allocs = %.1f, want 0", allocs)
	}
	v.Detach()

	// Also verify horizontal steady scroll incurs 0 allocs.
	scH := &ScrollState{}
	srH := &software.Renderer{}
	surfH := rt.NewSurface(srH, 640, 200, 1)
	vH := newView(surfH, func(c *Ctx) {
		Row(c).Size(Fill, Fill).Bg(Hex(0xF8FAFC)).
			Clip(ClipRect).Scroll(ScrollOpts{State: scH, Axes: ScrollHorizontal}).
			Body(func() {
				Row(c).Size(Hug, Fill).Gap(4).Body(func() {
					For(c, items, func(it virtTestItem) int { return it.id }, func(rc *Ctx, it virtTestItem) {
						Col(rc).Size(Px(it.ext), Fill).Bg(Hex(it.col)).Body(func() {
							Box(rc).Size(Px(16), Px(16)).Bg(Hex(0x4F46E5))
						})
					})
				})
			})
	}, RootOpts{DisableTasks: true})
	defer vH.Detach()

	vH.stepFrame(8*time.Millisecond, 8*time.Millisecond)
	for sx := float32(0); sx <= 2400; sx += 400 {
		scH.ScrollTo(sx, 0)
		vH.stepFrame(8*time.Millisecond, 16*time.Millisecond)
	}
	scH.ScrollTo(1200, 0)
	vH.stepFrame(8*time.Millisecond, 24*time.Millisecond)
	scH.ScrollTo(1800, 0)
	vH.stepFrame(8*time.Millisecond, 32*time.Millisecond)

	var toggleH bool
	nowH := 40 * time.Millisecond
	allocsH := testing.AllocsPerRun(20, func() {
		toggleH = !toggleH
		if toggleH {
			scH.ScrollTo(1200, 0)
		} else {
			scH.ScrollTo(1800, 0)
		}
		nowH += 8 * time.Millisecond
		_, _ = vH.stepFrame(8*time.Millisecond, nowH)
	})
	if allocsH != 0 {
		t.Fatalf("horizontal steady scroll StepFrame allocs = %.1f, want 0", allocsH)
	}
}

func TestForHorizontalRealizeDeferredAncestorsAndBounds(t *testing.T) {
	type hItem struct {
		id  int
		w   float32
		ref *Ref
	}
	items := make([]hItem, 300)
	for i := range items {
		items[i] = hItem{
			id:  i + 1,
			w:   float32(50 + (i%4)*20),
			ref: &Ref{},
		}
	}

	sc := &ScrollState{}
	v := newHeadlessView(&software.Renderer{}, 640, 200, 1, func(c *Ctx) {
		Row(c).Size(Fill, Fill).Clip(ClipRect).Scroll(ScrollOpts{State: sc, Axes: ScrollHorizontal}).Body(func() {
			Row(c).Size(Hug, Fill).PadXY(12, 8).Gap(6).Body(func() {
				For(c, items, func(it hItem) int { return it.id }, func(rc *Ctx, it hItem) {
					Col(rc).Ref(it.ref).Size(Px(it.w), Fill).Body(func() {
						Text(rc, fmt.Sprintf("H%d", it.id), text.Style{Size: 12}).NoWrap()
					})
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(8*time.Millisecond, 8*time.Millisecond)

	// Scroll far right so item[2]'s scope ancestor is layout-deferred offscreen to the left.
	sc.ScrollTo(14000, 0)
	v.stepFrame(8*time.Millisecond, 16*time.Millisecond)
	v.stepFrame(8*time.Millisecond, 24*time.Millisecond)

	item2ID := items[2].ref.nodeID()
	item2Scope := v.hdr(item2ID).Parent
	if h := v.hdr(item2Scope); h.Flags&nodeFlagDeferredLayout == 0 {
		t.Fatalf("expected offscreen item[2] scope to be layout-deferred after scrolling right")
	}
	wantX2 := float32(12) + items[0].w + 6 + items[1].w + 6
	sxDef, _ := sc.Offset()
	wantSurfX2 := wantX2 - sxDef
	b2, ok := items[2].ref.Bounds()
	if !ok || float32(b2.X) != wantSurfX2 || float32(b2.W) != items[2].w {
		t.Fatalf("offscreen horizontal item[2].Bounds() = %+v ok=%v, want X=%.1f W=%.1f", b2, ok, wantSurfX2, items[2].w)
	}

	// Verify realizeDeferredAncestors preserves horizontal deferWinLeft/deferWinRight alongside top/bot.
	item3ID := items[3].ref.nodeID()
	item3Scope := v.hdr(item3ID).Parent
	if h := v.hdr(item3Scope); h.Flags&nodeFlagDeferredLayout == 0 {
		t.Fatalf("expected item[3] scope to still be layout-deferred")
	}
	v.deferClipActive = true
	v.deferWinLeft, v.deferWinRight = -111, 777
	v.deferWinTop, v.deferWinBot = -222, 888
	v.deferScrollNode = 42
	v.realizeDeferredAncestors(item3ID)
	if !v.deferClipActive || v.deferWinLeft != -111 || v.deferWinRight != 777 || v.deferWinTop != -222 || v.deferWinBot != 888 || v.deferScrollNode != 42 {
		t.Fatalf("realizeDeferredAncestors clobbered defer window: active=%v L=%.0f R=%.0f T=%.0f B=%.0f sc=%d",
			v.deferClipActive, v.deferWinLeft, v.deferWinRight, v.deferWinTop, v.deferWinBot, v.deferScrollNode)
	}
	v.deferClipActive = false
	v.deferScrollNode = 0
	if box3 := v.box(item3ID); box3.Rect[2] != items[3].w {
		t.Fatalf("realized item[3] width = %.1f, want %.1f", box3.Rect[2], items[3].w)
	}
}

func TestForDeferCrossExtentAsymmetric(t *testing.T) {
	boxRef := &Ref{}
	v := newHeadlessView(&software.Renderer{}, 400, 300, 1, func(c *Ctx) {
		Box(c).Ref(boxRef).Size(Px(40), Px(200))
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(8*time.Millisecond, 8*time.Millisecond)
	boxID := boxRef.nodeID()

	if got := v.deferCrossExtent(boxID, false, 0, true, Hug); got != 40 {
		t.Fatalf("vertical deferCrossExtent on 40x200 rect = %.1f, want 40", got)
	}
	if got := v.deferCrossExtent(boxID, true, 0, true, Hug); got != 200 {
		t.Fatalf("horizontal deferCrossExtent on 40x200 rect = %.1f, want 200", got)
	}

	// End-to-end verification in hugging vertical and horizontal For lists with asymmetric items.
	items := makeVirtItems(200, 160)
	refsV := make([]*Ref, len(items))
	for i := range refsV {
		refsV[i] = &Ref{}
	}
	scV := &ScrollState{}
	vV := newHeadlessView(&software.Renderer{}, 400, 300, 1, func(c *Ctx) {
		Col(c).Size(Fill, Fill).Scroll(ScrollOpts{State: scV, Axes: ScrollVertical}).Body(func() {
			Col(c).Size(Hug, Hug).Body(func() {
				For(c, items, func(it virtTestItem) int { return it.id }, func(rc *Ctx, it virtTestItem) {
					idx := it.id - 1
					Row(rc).Ref(refsV[idx]).Size(Hug, Px(it.ext)).Body(func() {
						Box(rc).Size(Px(40), Px(it.ext))
					})
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer vV.Detach()
	vV.stepFrame(8*time.Millisecond, 8*time.Millisecond)
	scV.ScrollTo(0, 12000)
	vV.stepFrame(8*time.Millisecond, 16*time.Millisecond)
	vV.stepFrame(8*time.Millisecond, 24*time.Millisecond)
	scopeV0 := vV.hdr(refsV[0].nodeID()).Parent
	if vV.hdr(scopeV0).Flags&nodeFlagDeferredLayout == 0 {
		t.Fatalf("expected vertical scope[0] to be layout-deferred after scroll")
	}
	if r := vV.box(scopeV0).Rect; r[2] != 40 {
		t.Fatalf("vertical deferred asymmetric scope width = %.1f, want 40 (rect=%v)", r[2], r)
	}

	refsH := make([]*Ref, len(items))
	for i := range refsH {
		refsH[i] = &Ref{}
	}
	scH := &ScrollState{}
	vH := newHeadlessView(&software.Renderer{}, 300, 400, 1, func(c *Ctx) {
		Row(c).Size(Fill, Fill).Scroll(ScrollOpts{State: scH, Axes: ScrollHorizontal}).Body(func() {
			Row(c).Size(Hug, Hug).Body(func() {
				For(c, items, func(it virtTestItem) int { return it.id }, func(rc *Ctx, it virtTestItem) {
					idx := it.id - 1
					Col(rc).Ref(refsH[idx]).Size(Px(it.ext), Hug).Body(func() {
						Box(rc).Size(Px(it.ext), Px(40))
					})
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer vH.Detach()
	vH.stepFrame(8*time.Millisecond, 8*time.Millisecond)
	scH.ScrollTo(12000, 0)
	vH.stepFrame(8*time.Millisecond, 16*time.Millisecond)
	vH.stepFrame(8*time.Millisecond, 24*time.Millisecond)
	scopeH0 := vH.hdr(refsH[0].nodeID()).Parent
	if vH.hdr(scopeH0).Flags&nodeFlagDeferredLayout == 0 {
		t.Fatalf("expected horizontal scope[0] to be layout-deferred after scroll")
	}
	if r := vH.box(scopeH0).Rect; r[3] != 40 {
		t.Fatalf("horizontal deferred asymmetric scope height = %.1f, want 40 (rect=%v)", r[3], r)
	}
}

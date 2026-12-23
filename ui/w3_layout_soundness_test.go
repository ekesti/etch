package ui

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/rt"
)

// LAYOUT-04: relayoutLocalSubtree must fall back to parent layout when an empty scope
// becomes Fill/Spacer, changes Flex/Fixed effective axis, or changes its Baseline.
func TestRelayoutLocalSubtreeTransitionsAndBaseline(t *testing.T) {
	t.Run("EmptyScopeToFillAndSpacer", func(t *testing.T) {
		surf := rt.NewSurface(nil, 300, 100, 1)
		mode := NewState(0) // 0=empty, 1=Fill box, 2=Spacer
		var scNode, childID NodeID

		v := newView(surf, func(c *Ctx) {
			Row(c).Size(Px(300), Px(40)).Body(func() {
				Box(c).Size(Px(100), Px(40))
				Scope(c, func(c *Ctx) {
					scNode = c.curParent
					switch mode.Get(c) {
					case 1:
						childID = Box(c).Fill().id
					case 2:
						childID = Spacer(c).id
					}
				})
				Box(c).Size(Px(50), Px(40))
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		if v.box(scNode).Rect[2] != 0 {
			t.Fatalf("empty scope width = %v, want 0", v.box(scNode).Rect[2])
		}

		mode.Set(1)
		_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
		if got := v.box(childID).Rect[2]; math.Abs(float64(got-150)) > 0.5 {
			t.Fatalf("empty->Fill scope collapsed to %v, want 150", got)
		}

		mode.Set(0)
		_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
		mode.Set(2)
		_, _ = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
		if got := v.box(childID).Rect[2]; math.Abs(float64(got-150)) > 0.5 {
			t.Fatalf("empty->Spacer scope collapsed to %v, want 150", got)
		}
	})

	t.Run("FlexWeightAndFixedToFillRedistribute", func(t *testing.T) {
		surf := rt.NewSurface(nil, 400, 60, 1)
		weight := NewState(float32(1))
		fixed := NewState(true)
		var aID, bID NodeID

		v := newView(surf, func(c *Ctx) {
			Row(c).Size(Px(400), Px(60)).Body(func() {
				Scope(c, func(c *Ctx) {
					if fixed.Get(c) {
						aID = Box(c).Size(Px(100), Px(60)).id
					} else {
						aID = Box(c).Size(Flex(weight.Get(c)), Px(60)).id
					}
				})
				bID = Box(c).Size(Flex(1), Px(60)).id
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		if v.box(aID).Rect[2] != 100 || v.box(bID).Rect[2] != 300 {
			t.Fatalf("initial Px(100)+Flex(1) = (%v,%v), want (100,300)", v.box(aID).Rect[2], v.box(bID).Rect[2])
		}

		// Px(100) -> Flex(1): must split 200/200!
		fixed.Set(false)
		_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
		if math.Abs(float64(v.box(aID).Rect[2]-200)) > 0.5 || math.Abs(float64(v.box(bID).Rect[2]-200)) > 0.5 {
			t.Fatalf("Px->Flex(1) gave (%v,%v), want (200,200)", v.box(aID).Rect[2], v.box(bID).Rect[2])
		}

		// Flex(1) -> Flex(3): must redistribute 300/100!
		weight.Set(3)
		_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
		if math.Abs(float64(v.box(aID).Rect[2]-300)) > 0.5 || math.Abs(float64(v.box(bID).Rect[2]-100)) > 0.5 {
			t.Fatalf("Flex(1)->Flex(3) gave (%v,%v), want (300,100)", v.box(aID).Rect[2], v.box(bID).Rect[2])
		}
	})

	t.Run("BaselineChangeTriggersParentRelayout", func(t *testing.T) {
		surf := rt.NewSurface(nil, 300, 100, 1)
		big := NewState(false)
		var sibID NodeID

		v := newView(surf, func(c *Ctx) {
			Row(c).Size(Px(300), Px(100)).Cross(AlignBaseline).Body(func() {
				Scope(c, func(c *Ctx) {
					sz := float32(12)
					if big.Get(c) {
						sz = 36
					}
					// Keep outer box height fixed at 50 so Rect[2..3] is unchanged while Baseline shifts!
					Box(c).Size(Px(100), Px(50)).Body(func() {
						Text(c, "Ag", TextStyle{Size: sz})
					})
				})
				sibID = Text(c, "sib", TextStyle{Size: 12}).id
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		yBefore := v.box(sibID).Rect[1]

		big.Set(true)
		_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
		yAfter := v.box(sibID).Rect[1]
		if yAfter <= yBefore+5 {
			t.Fatalf("sibling Y did not shift for baseline change under fixed-size Scope: before=%v after=%v", yBefore, yAfter)
		}
	})
}

// LAYOUT-08: Unbounded intrinsicWidths / measureFitContent probes must not explode Pct sizes.
func TestUnboundedPercentDoesNotExplodeGridOrFitContent(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var col0ID, col1ID, flyoutID NodeID

	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(300)).Body(func() {
			Grid(c).W(Px(300)).GridCols(TrackAuto(), TrackFixed(100)).Body(func() {
				col0ID = Col(c).Body(func() {
					Box(c).W(Pct(1)).H(Px(20))
					Text(c, "ok", TextStyle{Size: 14})
				}).id
				col1ID = Box(c).Size(Px(100), Px(20)).id
			})
			flyoutID = Col(c).Body(func() {
				Box(c).W(Px(120)).H(Pct(0.5))
				Box(c).Size(Px(120), Px(30))
			}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	w0 := v.box(col0ID).Rect[2]
	if math.IsNaN(float64(w0)) || math.IsInf(float64(w0), 0) || w0 > 250 {
		t.Fatalf("Grid auto column with nested W(Pct(1)) exploded: w0=%v (col1=%v)", w0, v.box(col1ID).Rect[2])
	}
	fitW, fitH := v.measureFitContent(300, 0)
	if fitW > 400 || fitH > 400 || math.IsNaN(float64(fitH)) || math.IsInf(float64(fitH), 0) {
		t.Fatalf("measureFitContent(300, 0) with H(Pct(0.5)) exploded: (%v, %v) (flyout=%d)", fitW, fitH, flyoutID)
	}
}

// LAYOUT-09: Dropping Gap/Cross on a reused Row/Col invalidates clean descendant Memo
// caches, while unchanged rebuilds do NOT thrash Memo caches.
func TestReusedRowDroppingGapOrCrossInvalidatesMemoCache(t *testing.T) {
	surf := rt.NewSurface(nil, 300, 100, 1)
	withGapAndCenter := NewState(true)
	tick := NewState(0)
	var memoNode, aID, bID NodeID

	v := newView(surf, func(c *Ctx) {
		_ = tick.Get(c)
		r := Row(c).Size(Px(300), Px(80))
		if withGapAndCenter.Get(c) {
			r = r.Gap(20).Cross(AlignCenter)
		}
		r.Body(func() {
			Memo(c, 0, func(c *Ctx, _ int) {
				memoNode = c.curParent
				aID = Box(c).Size(Px(40), Px(20)).id
				bID = Box(c).Size(Px(40), Px(60)).id
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if gap := v.box(bID).Rect[0] - (v.box(aID).Rect[0] + 40); math.Abs(float64(gap-20)) > 0.5 {
		t.Fatalf("initial Memo inherited gap = %v, want 20", gap)
	}
	if y := v.box(aID).Rect[1]; math.Abs(float64(y-20)) > 0.5 {
		t.Fatalf("initial Memo inherited center Y = %v, want 20", y)
	}

	// Unchanged parent rebuild must NOT bust Memo's arrFlags cache.
	tick.Set(1)
	v.buildDirty()
	if v.cache(memoNode).arrFlags&memoValid == 0 {
		t.Fatalf("unchanged Row.Gap/Cross rebuild unnecessarily cleared Memo arrFlags cache")
	}
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	// Dropping Gap and Cross must invalidate clean Memo and snap gap->0, Y->0.
	withGapAndCenter.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if gap := v.box(bID).Rect[0] - (v.box(aID).Rect[0] + 40); math.Abs(float64(gap)) > 0.5 {
		t.Fatalf("dropping Gap left stale Memo gap = %v, want 0", gap)
	}
	if y := v.box(aID).Rect[1]; math.Abs(float64(y)) > 0.5 {
		t.Fatalf("dropping Cross(AlignCenter) left stale Memo Y = %v, want 0", y)
	}
}

type testCustomSizer struct {
	wantW, wantH float32
	arrangedSize Size2D
	visRect      geom.RectF
}

func (l *testCustomSizer) Measure(lc *LayoutCtx, avail Constraints) Size2D {
	if lc.ChildCount() > 0 {
		sz := lc.MeasureChild(0, Constraints{MaxW: avail.MaxW, MaxH: avail.MaxH})
		return Size2D{W: max(l.wantW, sz.W), H: max(l.wantH, sz.H)}
	}
	return Size2D{W: l.wantW, H: l.wantH}
}

func (l *testCustomSizer) Arrange(lc *LayoutCtx, final Size2D) {
	l.arrangedSize = final
	l.visRect = lc.VisibleRect()
	if lc.ChildCount() > 0 {
		lc.PlaceChild(0, 0, 0, final.W, final.H)
	}
}

// LAYOUT-11: CustomLayout marks emit dirty when resized by inner Scope, passes clamped
// dimensions to Arrange, updates VisibleRect before Arrange, and avoids stale baseline on measureOnly.
func TestCustomLayoutEmitDirtyOnResizeAndClampedArrange(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	tall := NewState(false)
	cl := &testCustomSizer{wantW: 240, wantH: 20}
	var customID NodeID

	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(300)).Body(func() {
			customID = Custom(c, cl).MaxW(Px(120)).Bg(RGBA(0.2, 0.4, 0.8, 1)).Body(func() {
				Scope(c, func(c *Ctx) {
					h := float32(30)
					if tall.Get(c) {
						h = 90
					}
					Box(c).Size(Px(80), Px(h))
				})
			}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if cl.arrangedSize.W != 120 {
		t.Fatalf("CustomLayout.Arrange received unclamped W=%v, want clamped 120", cl.arrangedSize.W)
	}
	if cl.visRect.W != 120 || cl.visRect.H != 30 {
		t.Fatalf("CustomLayout VisibleRect during Arrange = %+v, want 120x30", cl.visRect)
	}

	// Inner scope grows height 30 -> 90 without rebuilding customID itself.
	tall.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if v.box(customID).Rect[3] != 90 {
		t.Fatalf("customID height = %v, want 90", v.box(customID).Rect[3])
	}
	// Verify emitted scene item for customID reflects the new 90px height (emit-dirty was not silenced!).
	ws := surf.WorkScene()
	found90 := false
	for _, it := range ws.Items {
		if math.Abs(float64(it.Geom[2]-120)) < 0.5 && math.Abs(float64(it.Geom[3]-90)) < 0.5 {
			found90 = true
			break
		}
	}
	if !found90 {
		t.Fatalf("CustomLayout background item was not re-emitted at 120x90 after inner Scope resize")
	}

	// measureNode (measureOnly) must not return stale pre-arrange baseline.
	_, _, mb := v.measureNode(customID, 400, 300, false, false, false)
	if mb != 0 {
		t.Fatalf("measureOnly CustomLayout returned non-zero baseline %v, want 0", mb)
	}
}

// LAYOUT-13: Fixed-main layoutLinear must not crush empty padded/bordered leaves or
// cross-Fill/AlignStretch + Aspect children to 0px.
func TestFlexLeafPadBorderAndCrossFillAspect(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 100, 1)
	var padID, brdID, aspID NodeID

	v := newView(surf, func(c *Ctx) {
		Row(c).Size(Px(400), Px(60)).Body(func() {
			padID = Box(c).PadAll(12).id
			brdID = Box(c).Border(Border{Width: 4, Position: BorderInside, Color: Hex(0xffffff)}).id
			aspID = Box(c).H(Fill).Aspect(1.5).id
			Box(c).W(Flex(1))
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if v.box(padID).Rect[2] != 24 {
		t.Fatalf("padded empty leaf crushed to W=%v, want 24", v.box(padID).Rect[2])
	}
	if v.box(brdID).Rect[2] != 8 {
		t.Fatalf("bordered empty leaf crushed to W=%v, want 8", v.box(brdID).Rect[2])
	}
	if math.Abs(float64(v.box(aspID).Rect[2]-90)) > 0.5 {
		t.Fatalf("H(Fill).Aspect(1.5) in 60px Row gave W=%v, want 90", v.box(aspID).Rect[2])
	}
}

// LAYOUT-14: Grid FitContent row cap, TrackMinMax not starving TrackAuto with Fr,
// per-row AlignBaseline (Row 1), and H(Pct) resolving against resolved row spanH.
func TestGridFitContentRowMinMaxAutoBaselineAndPctRow(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 400, 1)
	var fitRowItem, autoColItem, r1Small, r1Large, pctChild NodeID

	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(400)).Body(func() {
			// 1. FitContent row cap
			Grid(c).W(Px(200)).GridCols(TrackFixed(200)).GridRows(TrackFitContent(40)).Body(func() {
				fitRowItem = Box(c).Size(Px(100), Px(90)).id
			})
			// 2. TrackAuto + TrackMinMax + TrackFr: MinMax must not starve Auto
			Grid(c).W(Px(300)).GridCols(TrackAuto(), TrackMinMax(50, 200), TrackFr(1)).Body(func() {
				autoColItem = Box(c).Size(Px(80), Px(20)).id
				Box(c).Size(Px(50), Px(20))
				Box(c).Size(Px(20), Px(20))
			})
			// 3. Per-row AlignBaseline on Row 1
			Grid(c).W(Px(300)).GridCols(TrackFixed(100), TrackFixed(100)).Cross(AlignBaseline).Body(func() {
				Text(c, "r0a", TextStyle{Size: 12})
				Text(c, "r0b", TextStyle{Size: 12})
				r1Small = Text(c, "r1a", TextStyle{Size: 12}).id
				r1Large = Text(c, "r1b", TextStyle{Size: 30}).id
			})
			// 4. H(Pct(0.5)) in TrackAuto row resolves against row height (100 -> 50), not Grid innerH!
			Grid(c).Size(Px(200), Px(200)).GridCols(TrackFixed(100), TrackFixed(100)).Body(func() {
				Box(c).Size(Px(100), Px(100))
				pctChild = Box(c).W(Px(100)).H(Pct(0.5)).id
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	fitGrid := v.hdr(fitRowItem).Parent
	if got := v.box(fitGrid).Rect[3]; math.Abs(float64(got-40)) > 0.5 {
		t.Fatalf("Grid TrackFitContent(40) row expanded to %v, want capped 40", got)
	}
	if got := v.box(autoColItem).Rect[2]; math.Abs(float64(got-80)) > 0.5 {
		t.Fatalf("TrackMinMax+TrackFr starved TrackAuto col to %v, want 80", got)
	}
	bSmall := v.box(r1Small).Rect[1] + v.box(r1Small).Baseline
	bLarge := v.box(r1Large).Rect[1] + v.box(r1Large).Baseline
	if math.Abs(float64(bSmall-bLarge)) > 1.0 {
		t.Fatalf("Row 1 AlignBaseline misaligned: smallBaseY=%v largeBaseY=%v", bSmall, bLarge)
	}
	if got := v.box(pctChild).Rect[3]; math.Abs(float64(got-50)) > 0.5 {
		t.Fatalf("H(Pct(0.5)) in 100px Auto Grid row resolved to %v, want 50", got)
	}
}

// LAYOUT-15: Deep nested TrackAuto Grids must not suffer O(2^D) intrinsicWidths blowup.
func TestNestedGridIntrinsicWidthsLinearTime(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 400, 1)
	var leafID NodeID
	var buildNested func(c *Ctx, depth int)
	buildNested = func(c *Ctx, depth int) {
		if depth == 0 {
			leafID = Box(c).Size(Px(40), Px(20)).id
			return
		}
		Grid(c).GridCols(TrackAuto()).Body(func() {
			buildNested(c, depth-1)
		})
	}
	v := newView(surf, func(c *Ctx) {
		buildNested(c, 18)
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	start := time.Now()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("depth-18 nested TrackAuto Grids took %v (exponential intrinsicWidths blowup)", elapsed)
	}
	if v.box(leafID).Rect[2] != 40 {
		t.Fatalf("nested Grid leaf width = %v, want 40", v.box(leafID).Rect[2])
	}
}

// LAYOUT-16: Wrap respects innerW over larger MaxW, stretches H(Fill)/AlignStretch to line crossSize,
// and includes lineLeadY in outBaseline.
func TestWrapRespectsInnerWOverMaxWStretchAndBaseline(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var wrap1, item1B, fillItem, tallItem, wrap2 NodeID

	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(300)).Body(func() {
			// MaxW(400) inside 200px parent must still wrap at 200px!
			Box(c).W(Px(200)).Body(func() {
				wrap1 = Wrap(c).MaxW(Px(400)).Body(func() {
					Box(c).Size(Px(120), Px(20))
					item1B = Box(c).Size(Px(120), Px(20)).id
				}).id
			})
			// H(Fill) in Wrap must stretch to line height (40), NOT container height (150)!
			wrap2 = Wrap(c).Size(Px(300), Px(150)).AlignContent(AlignCenter).Body(func() {
				tallItem = Text(c, "Tall", TextStyle{Size: 28}).H(Px(40)).id
				fillItem = Box(c).W(Px(60)).H(Fill).id
			}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if v.box(item1B).Rect[1] < 20 {
		t.Fatalf("Wrap.MaxW(400) inside 200px parent failed to wrap item1B (Y=%v, wrapW=%v)", v.box(item1B).Rect[1], v.box(wrap1).Rect[2])
	}
	if got := v.box(fillItem).Rect[3]; math.Abs(float64(got-40)) > 0.5 {
		t.Fatalf("H(Fill) inside Wrap line stretched to %v, want line crossSize 40 (tall=%v)", got, v.box(tallItem).Rect[3])
	}
	wantLead := float32((150 - 40) / 2)
	if got := v.box(wrap2).Baseline; got < wantLead {
		t.Fatalf("Wrap AlignContent(AlignCenter) outBaseline=%v omitted lineLeadY=%v", got, wantLead)
	}
}

// LAYOUT-17: measureNodeIndep parity for HasScroll, Shrink, and layoutBoxOrStack pass-2
// ordering for W(Fill) wrapping text inside hugging Box.
func TestMeasureParityScrollAspectShrinkAndBoxFillOrder(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var shrinkRow, hugBox, bgFill NodeID

	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(300)).Body(func() {
			shrinkRow = Row(c).W(Px(120)).Body(func() {
				Box(c).Size(Px(80), Px(20)).Shrink(1)
				Box(c).Size(Px(80), Px(20)).Shrink(1)
			}).id
			hugBox = Box(c).Body(func() {
				Box(c).Size(Px(220), Px(10))
				Text(c, "Short wrapping label that fits easily on one line in 220px", TextStyle{Size: 13}).W(Fill)
				bgFill = Box(c).Fill().id
			}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	mw, _, _ := v.measureNode(shrinkRow, 400, 300, false, false, false)
	if math.Abs(float64(mw-120)) > 0.5 {
		t.Fatalf("measureNode on shrinking Row(120) = %v, want 120", mw)
	}
	// Wrapping text at 220px takes ~1-2 lines (< 50px), NOT single-character-column height (> 150px)!
	if got := v.box(hugBox).Rect[3]; got > 60 {
		t.Fatalf("hugging Box with W(Fill) wrapping text inflated height to %v (pass-1 aw=0 bug)", got)
	}
	if math.Abs(float64(v.box(bgFill).Rect[3]-v.box(hugBox).Rect[3])) > 0.5 {
		t.Fatalf("Fill layer height %v did not match post-wrap hugging Box height %v", v.box(bgFill).Rect[3], v.box(hugBox).Rect[3])
	}
}

// LAYOUT-22: clampConstraintSize derives aspect-ratio from MinW/MinH on empty auto boxes
// and preserves aspect ratio under MaxW/MaxH while honoring hard bounds.
func TestAspectRatioTransferredMinMaxBounds(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var minOnly, maxClamped, conflict NodeID

	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(300)).Body(func() {
			minOnly = Box(c).MinW(Px(200)).Aspect(2).id
			maxClamped = Box(c).MaxW(Px(100)).Aspect(2).Body(func() {
				Box(c).Size(Px(10), Px(80))
			}).id
			conflict = Box(c).MinW(Px(200)).MaxH(Px(40)).Aspect(2).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if r := v.box(minOnly).Rect; r[2] != 200 || r[3] != 100 {
		t.Fatalf("MinW(200).Aspect(2) = %vx%v, want 200x100", r[2], r[3])
	}
	if r := v.box(maxClamped).Rect; r[2] != 100 || r[3] != 50 {
		t.Fatalf("MaxW(100).Aspect(2) with 80px child = %vx%v, want 100x50", r[2], r[3])
	}
	if r := v.box(conflict).Rect; r[2] != 200 || r[3] != 40 {
		t.Fatalf("MinW(200).MaxH(40).Aspect(2) = %vx%v, want 200x40", r[2], r[3])
	}
}

// LAYOUT-23: Fixed-main layoutLinear distributes Flex proportionally from zero basis
// while clamping binding MinW/MaxW and preserving deficit Shrink.
func TestFixedMainFlexProportionalWithNonBindingMin(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 200, 1)
	var eqA, eqB, bindA, bindB, defA, defB NodeID

	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(200)).Body(func() {
			// Non-binding MinW(100) + Flex(1) in 300px -> 150 / 150
			Row(c).Size(Px(300), Px(40)).Body(func() {
				eqA = Box(c).W(Flex(1)).MinW(Px(100)).H(Px(40)).id
				eqB = Box(c).W(Flex(1)).H(Px(40)).id
			})
			// Binding MinW(220) + Flex(1) in 300px -> 220 / 80
			Row(c).Size(Px(300), Px(40)).Body(func() {
				bindA = Box(c).W(Flex(1)).MinW(Px(220)).H(Px(40)).id
				bindB = Box(c).W(Flex(1)).H(Px(40)).id
			})
			// Deficit: Px(100).Shrink(1) + Flex(1).MinW(100) in 150px -> 50 / 100
			Row(c).Size(Px(150), Px(40)).Body(func() {
				defA = Box(c).Size(Px(100), Px(40)).Shrink(1).id
				defB = Box(c).W(Flex(1)).MinW(Px(100)).H(Px(40)).id
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if math.Abs(float64(v.box(eqA).Rect[2]-150)) > 0.5 || math.Abs(float64(v.box(eqB).Rect[2]-150)) > 0.5 {
		t.Fatalf("non-binding MinW flex split = (%v, %v), want (150, 150)", v.box(eqA).Rect[2], v.box(eqB).Rect[2])
	}
	if math.Abs(float64(v.box(bindA).Rect[2]-220)) > 0.5 || math.Abs(float64(v.box(bindB).Rect[2]-80)) > 0.5 {
		t.Fatalf("binding MinW flex split = (%v, %v), want (220, 80)", v.box(bindA).Rect[2], v.box(bindB).Rect[2])
	}
	if math.Abs(float64(v.box(defA).Rect[2]-50)) > 0.5 || math.Abs(float64(v.box(defB).Rect[2]-100)) > 0.5 {
		t.Fatalf("deficit shrink+flexMin split = (%v, %v), want (50, 100)", v.box(defA).Rect[2], v.box(defB).Rect[2])
	}
}

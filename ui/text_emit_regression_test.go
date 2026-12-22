package ui

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gfx/textbridge"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
)

func TestAtlasLifecycleMakeRoomAndRepackInvalidation(t *testing.T) {
	label := NewState("ABCDEFGHIJKLMNO")
	var txtID NodeID

	surf := rt.NewSurface(nil, 600, 300, 1)
	v := newView(surf, func(c *Ctx) {
		h := Text(c, label.Get(c), text.Style{Size: 28})
		txtID = h.id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	// Replace with an owned tiny AtlasPool so multi-glyph emission saturates page 0 and exercises MakeRoom + RepackEpoch.
	tinySys := textbridge.NewSystemWithPool(1, 128).(*text.System)
	defer tinySys.Close()
	v.textSys = tinySys

	v.rebuildFrame()
	_, _ = v.stepFrame(8*time.Millisecond, 8*time.Millisecond)

	// Force overflow with lots of distinct large glyphs/CJK characters.
	label.Set("PQRSTUVWXYZ0123456789天地玄黄宇宙洪荒日月盈昃辰宿列张")
	v.rebuildFrame()
	_, _ = v.stepFrame(8*time.Millisecond, 16*time.Millisecond)

	ws := surf.WorkScene()
	if len(ws.Glyphs) == 0 && len(ws.CurveShapes) <= 1 {
		t.Fatalf("expected non-empty glyph emission after atlas overflow recovery, glyphs=%d", len(ws.Glyphs))
	}
	for _, gi := range ws.Glyphs {
		if int(gi.MetricIdx) >= len(ws.GlyphMetrics) {
			t.Fatalf("invalid glyph metric index %d >= %d", gi.MetricIdx, len(ws.GlyphMetrics))
		}
		m := ws.GlyphMetrics[gi.MetricIdx]
		if m.DU <= 0 || m.DV <= 0 || m.W <= 0 || m.H <= 0 {
			t.Fatalf("expected valid glyph metric after MakeRoom recovery, got %+v", m)
		}
	}

	// Simulate an unpinned page reclamation advancing RepackEpoch externally and verify retained text invalidates cleanly.
	tx := v.nodeText(txtID)
	_ = tx
	ep0 := textbridge.RepackEpoch(tinySys)
	textbridge.BeginPoolFrame(tinySys)
	textbridge.ResetUnpinnedMask(tinySys)
	textbridge.EndPoolFrame(tinySys)
	if textbridge.RepackEpoch(tinySys) <= ep0 {
		t.Fatalf("expected RepackEpoch to advance on ResetUnpinnedPage: %d -> %d", ep0, textbridge.RepackEpoch(tinySys))
	}

	// Next frame even with a Case A-eligible string change must detect RepackEpoch and invalidate retained segments cleanly.
	label.Set("Hello Repack")
	v.rebuildFrame()
	_, _ = v.stepFrame(8*time.Millisecond, 24*time.Millisecond)
	if v.lastAtlasRepackEpoch != textbridge.RepackEpoch(tinySys) {
		t.Fatalf("View did not sync lastAtlasRepackEpoch (%d != %d)", v.lastAtlasRepackEpoch, textbridge.RepackEpoch(tinySys))
	}
	if len(surf.WorkScene().Glyphs) == 0 {
		t.Fatalf("expected valid glyphs after RepackEpoch invalidation")
	}
}

func TestTextTranslationInvarianceAndScaleCurveOrEffScale(t *testing.T) {
	posX := NewState(float32(10.15))
	dynScaleSt := NewState(float32(1.0))
	v := newHeadlessView(nil, 500, 300, 1, func(c *Ctx) {
		Col(c).PadAll(0).Body(func() {
			Box(c).Pos(posX.Get(c), 12).Body(func() {
				Text(c, "Invariance", text.Style{Size: 16})
			})
			Box(c).Pos(20, 60).Scale(2.0).Body(func() {
				Text(c, "Static2X", text.Style{Size: 16})
			})
			animBox := Box(c).Pos(20, 120)
			animBox.Bind().Scale(Spring(c, dynScaleSt.Get(c), SpringSpec{Instant: true}))
			animBox.Body(func() {
				Text(c, "AnimScale", text.Style{Size: 20})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(8*time.Millisecond, 8*time.Millisecond)
	ws0 := v.surf.WorkScene()

	// Collect first glyph run items for "Invariance" (run 0) and "Static2X" (run 1).
	var runs0 []scene.Item
	for _, it := range ws0.Items {
		if k, _, _ := scene.UnpackItemKind(it.Kind); k == scene.KindGlyphRun {
			runs0 = append(runs0, it)
		}
	}
	if len(runs0) < 2 {
		t.Fatalf("expected at least 2 glyph runs (unit + Static2X), got %d", len(runs0))
	}

	// Verify Static2X keeps reserved bit 13 (formerly FlagSnapText) cleared.
	staticItem := runs0[1]
	_, staticFlags := scene.UnpackXFFlags(staticItem.XFFlags)
	if staticFlags&(1<<13) != 0 {
		t.Fatalf("scaled text must not set reserved bit 13")
	}

	// Verify dynamic-scaled "AnimScale" emitted Slug KindCurve (on darwin where GlyphPath is supported) or fallback raster.
	if len(ws0.CurveShapes) > 1 {
		foundCurve := false
		for _, it := range ws0.Items {
			if k, _, _ := scene.UnpackItemKind(it.Kind); k == scene.KindCurve {
				foundCurve = true
				break
			}
		}
		if !foundCurve {
			t.Fatalf("expected KindCurve items when CurveShapes are populated")
		}
	}

	// Shift fractional posX from 10.15 to 10.75: glyph local DXQ4 and metric dimensions must stay translation-invariant.
	r0Start := int(math.Float32bits(runs0[0].Param[0]))
	r0Len := int(runs0[0].Param[1])
	firstGlyphs0 := append([]scene.GlyphInst(nil), ws0.Glyphs[r0Start:r0Start+r0Len]...)

	posX.Set(10.75)
	_, _ = v.stepFrame(8*time.Millisecond, 16*time.Millisecond)
	ws1 := v.surf.WorkScene()
	var run1 scene.Item
	for _, it := range ws1.Items {
		if k, _, _ := scene.UnpackItemKind(it.Kind); k == scene.KindGlyphRun {
			run1 = it
			break
		}
	}
	r1Start := int(math.Float32bits(run1.Param[0]))
	r1Len := int(run1.Param[1])
	if r1Len != len(firstGlyphs0) {
		t.Fatalf("glyph count changed on fractional shift: %d vs %d", r1Len, len(firstGlyphs0))
	}
	for i := range firstGlyphs0 {
		if ws1.Glyphs[r1Start+i].DXQ4 != firstGlyphs0[i].DXQ4 || ws1.Glyphs[r1Start+i].DYQ4 != firstGlyphs0[i].DYQ4 {
			t.Fatalf("glyph[%d] local pos shifted under fractional origin move: %+v vs %+v (swimming bug!)", i, ws1.Glyphs[r1Start+i], firstGlyphs0[i])
		}
	}
}

func TestDocLayoutBandEvictionAndLiveScrollSync(t *testing.T) {
	paras := make([]string, 240)
	for i := range paras {
		paras[i] = fmt.Sprintf("Paragraph %03d: Etch unified document band eviction and live L1 scroll sync verification line.", i)
	}
	src := text.NewSource(strings.Join(paras, "\n"))
	scrollSt := &ScrollState{}
	var docID NodeID

	v := newHeadlessView(nil, 400, 180, 1, func(c *Ctx) {
		Box(c).Scroll(ScrollOpts{State: scrollSt, Axes: ScrollVertical}).Size(Px(400), Px(180)).Body(func() {
			h := TextSource(c, src, text.Style{Size: 14})
			docID = h.id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(8*time.Millisecond, 8*time.Millisecond)
	tx := v.nodeText(docID)
	if tx == nil || len(tx.docBands) < 40 {
		t.Fatalf("expected >= 40 docBands for 240 paragraphs, got %d", len(tx.docBands))
	}
	countLiveBands := func() int {
		n := 0
		for i := range tx.docBands {
			if tx.docBands[i].segID != 0 {
				n++
			}
		}
		return n
	}
	topLive := countLiveBands()
	if topLive == 0 || topLive > 15 {
		t.Fatalf("expected O(viewport) initial live doc bands, got %d", topLive)
	}

	// Scroll to near bottom via L1 ScrollState and trigger emission update.
	scrollSt.ScrollTo(0, 2600)
	_, _ = v.stepFrame(8*time.Millisecond, 16*time.Millisecond)
	v.rebuildFrame()
	_, _ = v.stepFrame(8*time.Millisecond, 24*time.Millisecond)

	if tx.docActiveFirst == 0 {
		t.Fatalf("expected active doc band window to advance after L1 scroll, still at 0 (last=%d)", tx.docActiveLast)
	}
	if tx.docBands[0].segID != 0 {
		t.Fatalf("expected top offscreen band 0 segID to be evicted after scrolling down, still %d", tx.docBands[0].segID)
	}
	botLive := countLiveBands()
	if botLive >= len(tx.docBands)/2 {
		t.Fatalf("expected bounded live doc bands after scrolling (%d total), got %d", len(tx.docBands), botLive)
	}

	// Small in-overscan scroll update followed by a paragraph edit inside the visible band should succeed via Case A live L1 sync.
	scrollSt.ScrollTo(0, 2610)
	_, _ = v.stepFrame(8*time.Millisecond, 32*time.Millisecond)
	pIdx := tx.docActiveFirst * docBandSize
	ps, pe := src.ParagraphByteRange(pIdx)
	src.Edit(ps, pe-ps, "Edited paragraph inside active live scroll window")
	v.markNodeDirty(docID, nodeDirtyLayout|nodeDirtySubtreeEmit)
	v.rebuildFrame()
	_, _ = v.stepFrame(8*time.Millisecond, 40*time.Millisecond)
	if len(v.surf.WorkScene().Items) == 0 {
		t.Fatalf("expected valid scene items after live-scrolled DocLayout edit")
	}

	// Jump back to top without intervening rebuild -> next edit forces Case B rematerialize of band 0 cleanly.
	scrollSt.ScrollTo(0, 0)
	_, _ = v.stepFrame(8*time.Millisecond, 48*time.Millisecond)
	p0s, p0e := src.ParagraphByteRange(0)
	src.Edit(p0s, p0e-p0s, "Edited paragraph 0 after L1 scroll back to top")
	v.markNodeDirty(docID, nodeDirtyLayout|nodeDirtySubtreeEmit)
	v.rebuildFrame()
	_, _ = v.stepFrame(8*time.Millisecond, 56*time.Millisecond)
	if tx.docActiveFirst != 0 || tx.docBands[0].segID == 0 || !tx.docBands[0].valid {
		t.Fatalf("expected band 0 rematerialized after scrolling back to top: activeFirst=%d band0={segID:%d valid:%v}", tx.docActiveFirst, tx.docBands[0].segID, tx.docBands[0].valid)
	}
}

func TestEmitParityFiltersBordersRichTextSelectableHover3D(t *testing.T) {
	sw := software.NewRenderer(640, 480, 1)
	spanClicked := false
	scaleX := NewState(float32(1.0))
	fgMixT := NewState(float32(0.0))
	var hoverBoxID, hoverTextID, mixTextID, richID, selID NodeID

	mat3D := [16]float32{
		1, 0, 0, 0,
		0, 1, 0, 0,
		0, 0, 1, 0,
		15, 25, 0, 1,
	}

	v := newHeadlessView(sw, 640, 480, 1, func(c *Ctx) {
		Col(c).Gap(8).Body(func() {
			// 1. ExportLayer (internal) + Canvas masking + Opacity + Filters + BackdropFilters.
			Box(c).Size(Px(120), Px(60)).
				exportLayer(11, false).
				Opacity(0.85).
				Filters(FilterBlur(3), FilterSaturate(0.5), FilterBrightness(1.1), FilterContrast(1.1), FilterGrayscale(0.2)).
				BackdropFilters(FilterBlur(4), FilterGrayscale(0.6)).
				CornerStyle(CornerContinuous).
				Radius(10).
				Bg(Hex(0x223344))

			// 1b. Canvas path-brush masking (real LayerOpMaskBegin/MaskEnd + pixel check).
			Box(c).Absolute().Pos(400, 20).Size(Px(60), Px(60)).Draw(func(cv *Canvas, r geom.RectF) {
				var pb svg.PathBuilder
				pb.MoveTo(float32(r.X)+10, float32(r.Y)+10)
				pb.LineTo(float32(r.X)+50, float32(r.Y)+10)
				pb.LineTo(float32(r.X)+50, float32(r.Y)+50)
				pb.LineTo(float32(r.X)+10, float32(r.Y)+50)
				pb.Close()
				cv.FillPathBrush(pb.Build(), svg.FillNonZero, LinearGradient(90, ColorStop(0, Hex(0xFF0000)), ColorStop(1, Hex(0x00FF00))))
			})

			// 2. CornerBevel + Unequal Border.Sides + BorderOutside + BorderDashed + Border.Brush + Shadow.
			Box(c).Size(Px(100), Px(40)).
				CornerStyle(CornerBevel).
				Radius(6).
				Border(Border{
					Sides:    [4]float32{2, 4, 2, 4},
					Style:    BorderDashed,
					Position: BorderOutside,
					Brush:    LinearGradient(0, ColorStop(0, Hex(0xFF0000)), ColorStop(1, Hex(0x0000FF))),
				}).
				Shadow(Shadow{OffsetX: 2, OffsetY: 2, Blur: 4, Color: RGBA(0, 0, 0, 0.5)})

			// 3. RichText with spans + OnClick + Selectable + reactive Fg Mix + Multi-property Interactive Hover.
			rh := RichText(c,
				TextSpan{Text: "Hello ", FontSize: 16, Color: Hex(0xAABBCC)},
				TextSpan{Text: "ClickMe", FontSize: 16, Color: Hex(0xFFFFFF), Bg: Hex(0x334455), Underline: true, OnClick: func(*InputEvent) {
					spanClicked = true
				}},
			)
			richID = rh.id

			sh := Text(c, "Selectable Text").Selectable(SelectableOpts{SelectionColor: RGBA(0.2, 0.4, 0.9, 0.4)})
			selID = sh.id

			mt := Text(c, "ReactiveFg").Fg(Mix(c, Hex(0xFF0000), Hex(0x0000FF), Spring(c, fgMixT.Get(c), SpringSpec{Instant: true})))
			mixTextID = mt.id

			hb := Box(c).Pos(10, 220).Size(Px(140), Px(44)).
				Bg(Hex(0x112233)).
				Border(Stroke(2, Hex(0x445566))).
				Interactive(Interactive{
					Hover:  Visual{}.Bg(Hex(0x446688)).Opacity(0.6).Border(Stroke(2, Hex(0xFFAA00))),
					Spring: SpringSpec{Instant: true},
				}).
				Body(func() {
					ht := Text(c, "HoverFg").
						Fg(Hex(0xCCCCCC)).
						Interactive(Interactive{Hover: Visual{}.Fg(Hex(0x00FF88)), Spring: SpringSpec{Instant: true}})
					hoverTextID = ht.id
				})
			hoverBoxID = hb.id

			// 4. Independent Bind().ScaleX + Transform3D chained under ScaleX (explicit origin (0,0) for raw matrix check).
			sxBox := Box(c).Size(Px(80), Px(30)).TransformOrigin(0, 0)
			sxBox.Bind().ScaleX(Spring(c, scaleX.Get(c), SpringSpec{Instant: true}))
			sxBox.Body(func() {
				Box(c).Size(Px(40), Px(20)).Transform3D(mat3D).Bg(Hex(0x556677))
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	// Set selection highlight on Selectable node and run a frame.
	_, _ = v.stepFrame(8*time.Millisecond, 8*time.Millisecond)
	setNodeSelectionRange(v, selID, 0, 6)
	v.rebuildFrame()
	_, _ = v.stepFrame(8*time.Millisecond, 16*time.Millisecond)

	ws := v.surf.WorkScene()

	// Verify LayerOps order includes Push, MaskBegin, MaskEnd, Pop, Export, Backdrop.
	var hasPush, hasMaskB, hasMaskE, hasPop, hasExport, hasBackdrop, hasCF bool
	for _, op := range ws.LayerOps {
		switch op.Kind {
		case scene.LayerOpPush:
			hasPush = true
			if op.ColorFilter != ([4]float32{}) {
				hasCF = true
			}
		case scene.LayerOpMaskBegin:
			hasMaskB = true
		case scene.LayerOpMaskEnd:
			hasMaskE = true
		case scene.LayerOpPop:
			hasPop = true
		case scene.LayerOpExport:
			hasExport = true
		case scene.LayerOpBackdrop:
			hasBackdrop = true
		}
	}
	if !hasPush || !hasMaskB || !hasMaskE || !hasPop || !hasExport || !hasBackdrop || !hasCF {
		t.Fatalf("missing LayerOps in composed export/mask/filters/backdrop: push=%v maskB=%v maskE=%v pop=%v export=%v backdrop=%v cf=%v",
			hasPush, hasMaskB, hasMaskE, hasPop, hasExport, hasBackdrop, hasCF)
	}
	// Verify Canvas masked gradient rendered visible pixels inside the mask and stayed empty outside.
	rb := make([]byte, 640*480*4)
	if _, _, _, ok := sw.Readback(rb); ok {
		pxAt := func(x, y int) [4]byte {
			i := (y*640 + x) * 4
			return [4]byte{rb[i], rb[i+1], rb[i+2], rb[i+3]}
		}
		inside := pxAt(430, 50)
		outside := pxAt(402, 22)
		if inside[3] < 200 || (inside[0] == 0 && inside[1] == 0) {
			t.Fatalf("canvas mask inside pixel should be visible gradient, got %v", inside)
		}
		if outside[3] != 0 {
			t.Fatalf("canvas mask outside pixel should be transparent, got %v", outside)
		}
	}

	// Verify FlagSquircle, FlagBevel, FlagBorderDashed present in emitted items.
	var hasSquircle, hasBevel, hasDashed bool
	for _, it := range ws.Items {
		_, fl := scene.UnpackXFFlags(it.XFFlags)
		if fl&scene.FlagSquircle != 0 {
			hasSquircle = true
		}
		if fl&scene.FlagBevel != 0 {
			hasBevel = true
		}
		if fl&scene.FlagBorderDashed != 0 {
			hasDashed = true
		}
	}
	if !hasSquircle || !hasBevel || !hasDashed {
		t.Fatalf("missing item flags: squircle=%v bevel=%v dashed=%v", hasSquircle, hasBevel, hasDashed)
	}

	// Verify RichText clickable span fires on pointer click at the "ClickMe" span center.
	rbox := v.box(richID)
	tx := v.nodeText(richID)
	if tx == nil || tx.layout == nil {
		t.Fatalf("expected laid out RichText")
	}
	selRects := tx.layout.AppendSelection(nil, 6, 13, false)
	if len(selRects) == 0 {
		t.Fatalf("expected non-empty selection bounds for RichText span")
	}
	cx := rbox.AbsX + selRects[0].X + selRects[0].W*0.5
	cy := rbox.AbsY + selRects[0].Y + selRects[0].H*0.5
	_ = v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: float64(cx), Y: float64(cy), Button: 0, Buttons: 1, Clicks: 1})
	_ = v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: float64(cx), Y: float64(cy), Button: 0})
	if !spanClicked {
		t.Fatalf("expected RichText span OnClick to fire on click at (%v, %v)", cx, cy)
	}

	// Verify colorBinds.fg emitted a TargetParamColor bind for mixTextID.
	if _, ok := v.colorBinds[mixTextID]; !ok {
		t.Fatalf("expected colorBinds entry on ReactiveFg node")
	}
	_ = fgMixT

	// Verify Hover drives Bg, Border, Opacity on hoverBoxID and Fg on hoverTextID cleanly in L1 without L2 rebuild!
	hbox := v.box(hoverBoxID)
	_ = v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: float64(hbox.AbsX + hbox.Rect[2]*0.5), Y: float64(hbox.AbsY + hbox.Rect[3]*0.5)})
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	_ = v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: float64(v.box(hoverTextID).AbsX + 2), Y: float64(v.box(hoverTextID).AbsY + 2)})
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)

	// Verify multi-property hover binds exist for hoverBoxID (TargetParamColor + TargetBorderColor + TargetLayerOpacity).
	var gotHBg, gotHBorder, gotHOpacity, gotHFg bool
	for _, cb := range v.surf.ActiveMeta().ChannelBinds {
		if cb.NodeID == uint64(hoverBoxID) && cb.EventMask == rt.EventHover {
			switch cb.TargetKind {
			case rt.TargetParamColor:
				gotHBg = true
			case rt.TargetBorderColor:
				gotHBorder = true
			case rt.TargetLayerOpacity:
				gotHOpacity = true
			}
		}
		if cb.NodeID == uint64(hoverTextID) && cb.EventMask == rt.EventHover && cb.TargetKind == rt.TargetParamColor {
			gotHFg = true
		}
	}
	if !gotHBg || !gotHBorder || !gotHOpacity || !gotHFg {
		t.Fatalf("missing multi-property hover binds: bg=%v border=%v opacity=%v fg=%v", gotHBg, gotHBorder, gotHOpacity, gotHFg)
	}

	// Verify animated border/opacity values mutated in WorkScene on hover.
	wsH := v.surf.WorkScene()
	borderChanged := false
	opacityChanged := false
	for _, it := range wsH.Items {
		if it.Param[0] == 2 && math.Abs(float64(it.Param[1]-1.0)) < 0.05 && math.Abs(float64(it.Param[2]-170.0/255.0)) < 0.05 {
			borderChanged = true
		}
	}
	for _, op := range wsH.LayerOps {
		if math.Abs(float64(op.Opacity-0.6)) < 0.05 {
			opacityChanged = true
		}
	}
	if !borderChanged || !opacityChanged {
		t.Fatalf("expected L1 hover lease to mutate border color (%v) and layer opacity (%v)", borderChanged, opacityChanged)
	}

	// Verify Independent BindScaleX(2.5) scales X without scaling Y, and Transform3D child chains under parent scale.
	scaleX.Set(2.5)
	_, _ = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	foundIndepChain := false
	for _, xf := range v.surf.WorkScene().Transforms {
		if math.Abs(float64(xf.H[0][0]-2.5)) < 0.05 && math.Abs(float64(xf.H[1][1]-1.0)) < 0.05 && math.Abs(float64(xf.H[0][3]-37.5)) < 0.5 {
			// mat3D translation x=15 scaled by parent BindScaleX(2.5) -> 37.5, y=25 -> 25!
			foundIndepChain = true
			break
		}
	}
	if !foundIndepChain {
		t.Fatalf("expected BindScaleX(2.5) to scale X independently and chain into Transform3D child translation (37.5, 25)")
	}
	_ = geom.RectF{}
}

func countTextSceneKinds(sc *scene.GPUScene) (glyphRuns, curves int) {
	for _, it := range sc.Items {
		switch k, _, _ := scene.UnpackItemKind(it.Kind); k {
		case scene.KindGlyphRun:
			glyphRuns++
		case scene.KindCurve:
			curves++
		}
	}
	return glyphRuns, curves
}

func glyphRunMetricsSnapshot(sc *scene.GPUScene) []scene.GlyphMetric {
	var out []scene.GlyphMetric
	for _, it := range sc.Items {
		if k, _, _ := scene.UnpackItemKind(it.Kind); k != scene.KindGlyphRun {
			continue
		}
		first := int(math.Float32bits(it.Param[0]))
		count := int(it.Param[1])
		for i := first; i < first+count && i < len(sc.Glyphs); i++ {
			mi := int(sc.Glyphs[i].MetricIdx)
			if mi < len(sc.GlyphMetrics) {
				out = append(out, sc.GlyphMetrics[mi])
			}
		}
	}
	return out
}

func platformSupportsGlyphPath(v *Root) bool {
	if v == nil || v.textSys == nil {
		return false
	}
	lay := v.textSys.Layout(text.Params{Text: "Ag", Style: text.Style{Size: 16}})
	if lay == nil || len(lay.Lines) == 0 {
		return false
	}
	for _, g := range lay.Lines[0].Glyphs {
		if g.Font != nil && len(text.GlyphPath(g.Font, g.ID)) > 0 {
			return true
		}
	}
	return false
}

func TestDynamicScaleTextBitmapVsVectorPolicy(t *testing.T) {
	t.Run("SubtleScale108KeepsGlyphRunAndUniformRasterScale", func(t *testing.T) {
		sr := software.NewRenderer(300, 160, 2)
		defer sr.Destroy()

		target := NewState[float32](1.0)
		tick := NewState(0)
		v := newHeadlessView(sr, 300, 160, 2, func(c *Ctx) {
			_ = tick.Get(c)
			s := Spring(c, target.Get(c), SpringSnappy(), 1.08)
			Box(c).Fill().Bg(Hex(0x141414)).Body(func() {
				Box(c).Size(Px(200), Px(60)).Bg(Hex(0x222222)).
					TransformOrigin(0.5, 0.5).
					Bind().Scale(s).Node().
					Body(func() {
						Text(c, "Card Heading", text.Style{Size: 13})
					})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		// Frame 0 (enter start at 1.08 -> 1.0) must emit native KindGlyphRun (zero KindCurve).
		now := 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		ws0 := v.surf.WorkScene()
		runs0, curves0 := countTextSceneKinds(ws0)
		if runs0 == 0 || curves0 != 0 {
			t.Fatalf("1.08->1.0 frame 0 emitted glyphRuns=%d curves=%d, want >0 and 0", runs0, curves0)
		}
		metrics0 := glyphRunMetricsSnapshot(ws0)
		if len(metrics0) == 0 {
			t.Fatal("expected non-empty glyph metrics on frame 0")
		}

		// Mid-flight during 1.08 -> 1.0 keeps KindGlyphRun with zero KindCurve.
		for range 8 {
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)
			runs, curves := countTextSceneKinds(v.surf.WorkScene())
			if runs == 0 || curves != 0 {
				t.Fatalf("1.08->1.0 mid-flight emitted glyphRuns=%d curves=%d, want >0 and 0", runs, curves)
			}
		}

		// Settle at 1.0 and trigger an L2 rebuild: glyph metrics must match Frame 0 (same rasterScale=surfScale).
		for range 60 {
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)
		}
		tick.Set(1)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		wsRest := v.surf.WorkScene()
		runsRest, curvesRest := countTextSceneKinds(wsRest)
		if runsRest == 0 || curvesRest != 0 {
			t.Fatalf("settled 1.0 emitted glyphRuns=%d curves=%d, want >0 and 0", runsRest, curvesRest)
		}
		metricsRest := glyphRunMetricsSnapshot(wsRest)
		if len(metricsRest) != len(metrics0) {
			t.Fatalf("glyph metric count changed from 1.08 to 1.0: %d vs %d", len(metrics0), len(metricsRest))
		}
		for i := range metrics0 {
			if metricsRest[i].W != metrics0[i].W || metricsRest[i].H != metrics0[i].H ||
				metricsRest[i].DU != metrics0[i].DU || metricsRest[i].DV != metrics0[i].DV {
				t.Fatalf("glyph[%d] atlas metric mismatch between 1.08 and 1.0: frame0=%+v rest=%+v", i, metrics0[i], metricsRest[i])
			}
		}

		// Exit animation (1.0 -> 1.08) also keeps KindGlyphRun (zero KindCurve) throughout flight.
		target.Set(1.08)
		for range 12 {
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)
			runs, curves := countTextSceneKinds(v.surf.WorkScene())
			if runs == 0 || curves != 0 {
				t.Fatalf("1.0->1.08 exit flight emitted glyphRuns=%d curves=%d, want >0 and 0", runs, curves)
			}
		}
	})

	t.Run("LargeDynamicScaleAndRotateEmitKindCurve", func(t *testing.T) {
		vScale := newHeadlessView(nil, 300, 160, 2, func(c *Ctx) {
			s := Spring(c, 2.0, SpringSnappy(), 1.0)
			Box(c).Size(Px(200), Px(60)).Bind().Scale(s).Node().Body(func() {
				Text(c, "Zooming", text.Style{Size: 14})
			})
		}, RootOpts{DisableTasks: true})
		defer vScale.Detach()

		_, _ = vScale.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		hasPaths := platformSupportsGlyphPath(vScale)
		runsS, curvesS := countTextSceneKinds(vScale.surf.WorkScene())
		if hasPaths && (curvesS == 0 || runsS != 0) {
			t.Fatalf("1.0->2.0 dynamic scale emitted glyphRuns=%d curves=%d, want 0 and >0", runsS, curvesS)
		}

		vRot := newHeadlessView(nil, 300, 160, 2, func(c *Ctx) {
			r := Spring(c, 0.25, SpringSnappy(), 0)
			Box(c).Size(Px(200), Px(60)).Bind().Rotate(r).Node().Body(func() {
				Text(c, "Rotating", text.Style{Size: 14})
			})
		}, RootOpts{DisableTasks: true})
		defer vRot.Detach()

		_, _ = vRot.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		runsR, curvesR := countTextSceneKinds(vRot.surf.WorkScene())
		if hasPaths && (curvesR == 0 || runsR != 0) {
			t.Fatalf("Bind().Rotate emitted glyphRuns=%d curves=%d, want 0 and >0", runsR, curvesR)
		}

		vFlip := newHeadlessView(nil, 300, 160, 2, func(c *Ctx) {
			s := Spring(c, 1.0, SpringSnappy(), -1.0)
			Box(c).Size(Px(200), Px(60)).Bind().ScaleX(s).Node().Body(func() {
				Text(c, "Flipped", text.Style{Size: 14})
			})
		}, RootOpts{DisableTasks: true})
		defer vFlip.Detach()

		_, _ = vFlip.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		runsF, curvesF := countTextSceneKinds(vFlip.surf.WorkScene())
		if hasPaths && (curvesF == 0 || runsF != 0) {
			t.Fatalf("negative scale (-1.0->1.0) emitted glyphRuns=%d curves=%d, want 0 and >0", runsF, curvesF)
		}
	})

	t.Run("CacheScaledEmitsGlyphRunAndHitsAcrossScale", func(t *testing.T) {
		sr := software.NewRenderer(260, 140, 2)
		defer sr.Destroy()

		target := NewState[float32](1.0)
		tick := NewState(0)
		v := newHeadlessView(sr, 260, 140, 2, func(c *Ctx) {
			_ = tick.Get(c)
			s := Spring(c, target.Get(c), SpringSnappy(), 1.08)
			Box(c).Fill().Bg(Hex(0x141414)).Body(func() {
				Box(c).Size(Px(160), Px(60)).Bg(Hex(0x1E293B)).Radius(8).
					TransformOrigin(0.5, 0.5).
					Cache(CacheScaled).
					Bind().Scale(s).Node().
					Body(func() {
						Text(c, "Cached Card", text.Style{Size: 13})
					})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		if st := v.surf.LastStats; st.CachedLayerMisses != 1 || st.CachedLayerHits != 0 {
			t.Fatalf("frame 0 CacheScaled stats = (hits=%d, misses=%d), want (0, 1)", st.CachedLayerHits, st.CachedLayerMisses)
		}
		if runs, curves := countTextSceneKinds(v.surf.WorkScene()); runs == 0 || curves != 0 {
			t.Fatalf("CacheScaled 1.08->1.0 emitted glyphRuns=%d curves=%d, want >0 and 0", runs, curves)
		}
		cachedMetrics0 := glyphRunMetricsSnapshot(v.surf.WorkScene())
		if len(cachedMetrics0) == 0 {
			t.Fatal("expected non-empty glyph metrics inside CacheScaled on frame 0")
		}

		var hits, misses uint32
		for range 40 {
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)
			st := v.surf.LastStats
			hits += st.CachedLayerHits
			misses += st.CachedLayerMisses
		}
		if hits < 15 || misses != 0 {
			t.Fatalf("CacheScaled 1.08->1.0 flight stats = (hits=%d, misses=%d), want hits>=15 misses=0", hits, misses)
		}

		// Settle and trigger an L2 rebuild at 1.0: glyph metrics must remain identical
		// to Frame 0 (same rasterScale=surfScale, zero atlas-scale weight/size jump).
		for range 40 {
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)
		}
		tick.Set(1)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		if runs, curves := countTextSceneKinds(v.surf.WorkScene()); runs == 0 || curves != 0 {
			t.Fatalf("CacheScaled settled 1.0 emitted glyphRuns=%d curves=%d, want >0 and 0", runs, curves)
		}
		cachedMetricsRest := glyphRunMetricsSnapshot(v.surf.WorkScene())
		if len(cachedMetricsRest) != len(cachedMetrics0) {
			t.Fatalf("CacheScaled glyph metric count changed from 1.08 to 1.0: %d vs %d", len(cachedMetrics0), len(cachedMetricsRest))
		}
		for i := range cachedMetrics0 {
			if cachedMetricsRest[i].W != cachedMetrics0[i].W || cachedMetricsRest[i].H != cachedMetrics0[i].H ||
				cachedMetricsRest[i].DU != cachedMetrics0[i].DU || cachedMetricsRest[i].DV != cachedMetrics0[i].DV {
				t.Fatalf("CacheScaled glyph[%d] metric mismatch between 1.08 and 1.0: frame0=%+v rest=%+v", i, cachedMetrics0[i], cachedMetricsRest[i])
			}
		}

		// CacheScaled with large bounded scale (1.0 -> 1.8, exceeding 1.5x) still emits KindGlyphRun into the cached bitmap.
		srLarge := software.NewRenderer(300, 180, 2)
		defer srLarge.Destroy()
		largeTarget := NewState[float32](1.0)
		vLarge := newHeadlessView(srLarge, 300, 180, 2, func(c *Ctx) {
			s := Spring(c, largeTarget.Get(c), SpringSnappy())
			Box(c).Fill().Bg(Hex(0x141414)).Body(func() {
				Box(c).Size(Px(120), Px(50)).Bg(Hex(0x1E293B)).
					TransformOrigin(0.5, 0.5).
					Cache(CacheScaled).
					Bind().Scale(s).Node().
					Body(func() {
						Text(c, "Scaled Cache", text.Style{Size: 13})
					})
			})
		}, RootOpts{DisableTasks: true})
		defer vLarge.Detach()

		nowL := 16 * time.Millisecond
		_, _ = vLarge.stepFrame(16*time.Millisecond, nowL)
		largeTarget.Set(1.8)
		nowL += 16 * time.Millisecond
		_, _ = vLarge.stepFrame(16*time.Millisecond, nowL)
		if runs, curves := countTextSceneKinds(vLarge.surf.WorkScene()); runs == 0 || curves != 0 {
			t.Fatalf("CacheScaled 1.0->1.8 emitted glyphRuns=%d curves=%d, want >0 and 0", runs, curves)
		}
		var lHits, lMisses uint32
		for range 30 {
			nowL += 16 * time.Millisecond
			_, _ = vLarge.stepFrame(16*time.Millisecond, nowL)
			st := vLarge.surf.LastStats
			lHits += st.CachedLayerHits
			lMisses += st.CachedLayerMisses
		}
		if lHits < 15 || lMisses != 0 {
			t.Fatalf("CacheScaled 1.0->1.8 flight stats = (hits=%d, misses=%d), want hits>=15 misses=0", lHits, lMisses)
		}

		// CacheScaled combined with Bind().Rotate(...) bypasses cache when rotated, so it must still use KindCurve.
		vCacheRot := newHeadlessView(nil, 260, 140, 2, func(c *Ctx) {
			s := Spring(c, 1.08, SpringSnappy(), 1.0)
			r := Spring(c, 0.3, SpringSnappy(), 0)
			Box(c).Size(Px(160), Px(60)).Cache(CacheScaled).Bind().Scale(s).Rotate(r).Node().Body(func() {
				Text(c, "Cached Rot", text.Style{Size: 13})
			})
		}, RootOpts{DisableTasks: true})
		defer vCacheRot.Detach()

		_, _ = vCacheRot.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		if platformSupportsGlyphPath(vCacheRot) {
			if runs, curves := countTextSceneKinds(vCacheRot.surf.WorkScene()); curves == 0 || runs != 0 {
				t.Fatalf("CacheScaled + Bind().Rotate emitted glyphRuns=%d curves=%d, want 0 and >0", runs, curves)
			}
		}
	})
}

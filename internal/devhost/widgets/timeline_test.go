package widgets_test

import (
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/internal/devhost/widgets"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func assertClose(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Fatalf("%s = %.6f, want %.6f (tol %.6f)", name, got, want, tol)
	}
}

func TestTimelineViewportMath(t *testing.T) {
	t.Parallel()
	// 1. Clamp defaults and FollowLive pinning
	vp := (widgets.TimelineViewport{Start: -10, Span: 4, FollowLive: false}).Clamp(100, 0, 0)
	assertClose(t, "Clamp minSpan default", vp.Span, 8, 1e-9)
	assertClose(t, "Clamp negative Start", vp.Start, 0, 1e-9)

	vpZero := (widgets.TimelineViewport{}).Clamp(100, 8, 0)
	assertClose(t, "Clamp zero Span fits total", vpZero.Span, 100, 1e-9)
	assertClose(t, "Clamp zero Start", vpZero.Start, 0, 1e-9)

	vpLive := (widgets.TimelineViewport{Start: 5, Span: 25, FollowLive: true}).Clamp(100, 8, 0)
	assertClose(t, "Clamp FollowLive Start", vpLive.Start, 75, 1e-9)
	assertClose(t, "Clamp FollowLive Span", vpLive.Span, 25, 1e-9)

	// 2. ZoomAt anchor invariance
	base := widgets.TimelineViewport{Start: 20, Span: 40, FollowLive: false}
	const anchorFrac = 0.35
	anchorBefore := base.Start + anchorFrac*base.Span // 34.0
	zoomedIn := base.ZoomAt(0.5, anchorFrac, 100, 8, 0)
	if zoomedIn.FollowLive {
		t.Fatalf("ZoomAt zoom-in should clear FollowLive, got %+v", zoomedIn)
	}
	assertClose(t, "ZoomAt span halved", zoomedIn.Span, 20, 1e-9)
	anchorAfter := zoomedIn.Start + anchorFrac*zoomedIn.Span
	assertClose(t, "ZoomAt anchor sample invariant", anchorAfter, anchorBefore, 1e-9)

	// ZoomAt from FollowLive=true uses clamped Start (60) and clears FollowLive
	liveBase := widgets.TimelineViewport{Start: 20, Span: 40, FollowLive: true}
	zoomedFromLive := liveBase.ZoomAt(0.5, anchorFrac, 100, 8, 0)
	if zoomedFromLive.FollowLive {
		t.Fatalf("ZoomAt from FollowLive should clear FollowLive, got %+v", zoomedFromLive)
	}
	assertClose(t, "ZoomAt from FollowLive anchor sample", zoomedFromLive.Start+anchorFrac*zoomedFromLive.Span, 60+anchorFrac*40, 1e-9)

	// Zooming all the way out when pinned at right edge re-enables FollowLive
	rightPinned := widgets.TimelineViewport{Start: 75, Span: 25, FollowLive: false}
	zoomedOut := rightPinned.ZoomAt(10.0, 1.0, 100, 8, 0)
	assertClose(t, "ZoomAt full span", zoomedOut.Span, 100, 1e-9)
	assertClose(t, "ZoomAt full start", zoomedOut.Start, 0, 1e-9)
	if !zoomedOut.FollowLive {
		t.Fatalf("ZoomAt full out at right edge should enable FollowLive, got %+v", zoomedOut)
	}

	// Zooming out to a capped maxSpan at the left edge keeps FollowLive=false
	cappedOut := (widgets.TimelineViewport{Start: 0, Span: 20}).ZoomAt(4.0, 0.0, 100, 8, 50)
	assertClose(t, "ZoomAt capped maxSpan", cappedOut.Span, 50, 1e-9)
	assertClose(t, "ZoomAt capped left start", cappedOut.Start, 0, 1e-9)
	if cappedOut.FollowLive {
		t.Fatalf("ZoomAt capped at left edge should not enable FollowLive, got %+v", cappedOut)
	}

	// 3. PanBy clamps and toggles FollowLive cleanly
	atRight := widgets.TimelineViewport{Start: 80, Span: 20, FollowLive: true}
	pannedLeft := atRight.PanBy(-0.25, 100, 8, 0)
	if pannedLeft.FollowLive {
		t.Fatalf("PanBy left should clear FollowLive even for small step, got %+v", pannedLeft)
	}
	assertClose(t, "PanBy left Start", pannedLeft.Start, 79.75, 1e-9)

	pannedFarLeft := pannedLeft.PanBy(-200, 100, 8, 0)
	assertClose(t, "PanBy clamps at 0", pannedFarLeft.Start, 0, 1e-9)

	// Pan right within 0.5 samples of right edge snaps and sets FollowLive = true
	nearRight := widgets.TimelineViewport{Start: 70, Span: 20, FollowLive: false}
	pannedRight := nearRight.PanBy(9.7, 100, 8, 0) // 79.7 is within 0.5 of 80
	assertClose(t, "PanBy right snap Start", pannedRight.Start, 80, 1e-9)
	if !pannedRight.FollowLive {
		t.Fatalf("PanBy within 0.5 of right edge should enable FollowLive, got %+v", pannedRight)
	}

	// 4. FitAll
	fit := pannedLeft.FitAll(120, 8)
	assertClose(t, "FitAll Start", fit.Start, 0, 1e-9)
	assertClose(t, "FitAll Span", fit.Span, 120, 1e-9)
	if !fit.FollowLive {
		t.Fatalf("FitAll should set FollowLive=true, got %+v", fit)
	}

	// 5. CenterOn
	centered := (widgets.TimelineViewport{Start: 0, Span: 20, FollowLive: true}).CenterOn(50, 100, 8, 0)
	if centered.FollowLive {
		t.Fatalf("CenterOn should clear FollowLive, got %+v", centered)
	}
	assertClose(t, "CenterOn Start", centered.Start, 40.5, 1e-9)
	assertClose(t, "CenterOn Span", centered.Span, 20, 1e-9)
}

func TestTimelineChartScrollZoomDragPanClickSelectAndMinimap(t *testing.T) {
	t.Parallel()
	samples := makeStackedSamples(100)
	samplesState := ui.NewState(samples)
	vpState := ui.NewState(widgets.TimelineViewport{Start: 0, Span: 100, FollowLive: true})

	rootBuilds := 0
	var hovered []int
	var selected []int
	var markerClicks [][2]int
	var vpChanges []widgets.TimelineViewport
	var lastParts widgets.TimelineChartParts
	var canvasRef *ui.Ref

	// Canvas is 400x140 at (20, 10):
	// Ruler: y in [10, 28) (local [0, 18))
	// Main:  y in [28, 128) (local [18, 118))
	// Minimap: y in [128, 150) (local [118, 140))
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		rootBuilds++
		widgets.TimelineChart(c, samplesState.Get(c), vpState, func(c *ui.Ctx, parts widgets.TimelineChartParts) {
			lastParts = parts
			canvasRef = ui.Use[ui.Ref](c)
			parts.Canvas.Ref(canvasRef).Size(ui.Px(400), ui.Px(140)).Pos(20, 10)
		}, widgets.TimelineChartOpts{
			MaxValue:       20,
			MinSpan:        8,
			BarGap:         1,
			Radius:         2,
			SelectedIndex:  -1,
			SelectedColor:  ui.RGBA(1, 1, 1, 0.35),
			HoverColor:     ui.RGBA(0, 1, 0, 0.25),
			CrosshairColor: ui.Hex(0xFFFFFF),
			AccentColor:    ui.Hex(0x38BDF8),
			Thresholds: []widgets.ThresholdLine{
				{Value: 10, Color: ui.Hex(0xFF0000), Label: "Budget"},
			},
			Markers: []widgets.TimelineMarker{
				{Index: 25, Color: ui.Hex(0xF59E0B), Label: "Spike"},
			},
			ShowRuler:   true,
			ShowMinimap: true,
			RulerLabel:  func(idx int) string { return fmt.Sprintf("F%d", idx) },
			Label:       "Frame Timeline",
			TestID:      "frame-timeline",
			OnHover:     func(idx int) { hovered = append(hovered, idx) },
			OnSelect:    func(idx int) { selected = append(selected, idx) },
			OnMarkerClick: func(mIdx, sIdx int) {
				markerClicks = append(markerClicks, [2]int{mIdx, sIdx})
			},
			OnViewportChange: func(vp widgets.TimelineViewport) {
				vpChanges = append(vpChanges, vp)
			},
		})
	}, uitest.TestRootOpts{Width: 460, Height: 170, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	if rootBuilds != 1 {
		t.Fatalf("initial rootBuilds = %d, want 1", rootBuilds)
	}
	if nodes := tv.Root().Dev().TreeSnapshot(); len(nodes) > 6 {
		t.Fatalf("expected single-canvas tree without per-bar nodes, got len(DevTreeSnapshot)=%d", len(nodes))
	}

	// Render check on software backend:
	// - Threshold line at Value=10 (50% of chartH=100 -> local y = 18 + 50 = 68 -> window y = 78) is red.
	// - Main band bar 0 at bottom (window x = 21, window y = 126) has CPU blue #38BDF8.
	// - Minimap at bottom (window x = 20..420, window y = 128..150) has non-zero drawn pixels.
	w, _, pix := tv.Readback()
	pxAt := func(x, y int) [4]uint8 {
		off := (y*w + x) * 4
		return [4]uint8{pix[off], pix[off+1], pix[off+2], pix[off+3]}
	}
	if thPx := pxAt(150, 78); thPx[0] < 200 || thPx[1] > 40 || thPx[2] > 40 {
		t.Fatalf("expected red threshold pixel at (150,78), got %v", thPx)
	}
	if barPx := pxAt(21, 126); barPx[2] < 200 || barPx[0] > 80 {
		t.Fatalf("expected CPU blue bar pixel at (21,126), got %v", barPx)
	}
	if mmPx := pxAt(22, 146); mmPx[2] == 0 && mmPx[3] == 0 {
		t.Fatalf("expected non-zero minimap bar pixel at (22,146), got %v", mmPx)
	}

	// 1. Cursor-anchored PointerScroll vertical wheel zooms Span in/out without panning away sample under cursor.
	// Cursor at X = 20 + 0.25*400 = 120 (anchorFrac = 0.25 -> sample 25.0).
	anchorWinX := float64(120)
	anchorBefore := vpState.Peek().Start + 0.25*vpState.Peek().Span // 25.0
	tv.SendEvent(uitest.Event{Kind: uitest.PointerScroll, X: anchorWinX, Y: 70, DY: 200, Precise: true})
	tv.StepFrame(16 * time.Millisecond)
	vpZoomIn := vpState.Peek()
	if vpZoomIn.Span >= 100 {
		t.Fatalf("expected vertical scroll DY>0 to zoom in (Span < 100), got %+v", vpZoomIn)
	}
	if vpZoomIn.FollowLive {
		t.Fatalf("zooming in should clear FollowLive, got %+v", vpZoomIn)
	}
	assertClose(t, "anchored sample preserved after zoom-in", vpZoomIn.Start+0.25*vpZoomIn.Span, anchorBefore, 1e-4)

	// Zoom back out slightly with negative DY, still anchored at X=120
	tv.SendEvent(uitest.Event{Kind: uitest.PointerScroll, X: anchorWinX, Y: 70, DY: -80, Precise: true})
	tv.StepFrame(16 * time.Millisecond)
	vpZoomOut := vpState.Peek()
	if vpZoomOut.Span <= vpZoomIn.Span {
		t.Fatalf("expected negative DY to zoom out: before=%.2f after=%.2f", vpZoomIn.Span, vpZoomOut.Span)
	}
	assertClose(t, "anchored sample preserved after zoom-out", vpZoomOut.Start+0.25*vpZoomOut.Span, anchorBefore, 1e-4)

	// 2. Dragging >3px in Main band pans Start and sets FollowLive=false without firing OnSelect.
	// First set a known zoomed viewport at right edge with FollowLive=true.
	vpState.Set(widgets.TimelineViewport{Start: 60, Span: 40, FollowLive: true})
	tv.StepFrame(16 * time.Millisecond)
	selCountBeforeDrag := len(selected)

	// Drag right by +80px -> pans viewport left by -8 samples (Start 60 -> 52).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 200, Y: 70, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 202, Y: 70}) // within 3px slop
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 280, Y: 70}) // beyond slop (+80px total)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 280, Y: 70, Button: 0})
	tv.StepFrame(16 * time.Millisecond)

	vpAfterDrag := vpState.Peek()
	assertClose(t, "drag pan Start", vpAfterDrag.Start, 52, 0.25)
	if vpAfterDrag.FollowLive {
		t.Fatalf("drag pan left should set FollowLive=false, got %+v", vpAfterDrag)
	}
	if len(selected) != selCountBeforeDrag {
		t.Fatalf("drag pan should not fire OnSelect, selected=%v", selected)
	}

	// 3. Clicking <=3px fires OnSelect for exact sample under cursor cleanly even when zoomed+panned!
	// Current viewport: Start=52, Span=40, w=400 (10px per sample).
	// Target sample 65 -> local x = (65 + 0.5 - 52) / 40 * 400 = 135 -> window X = 155.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 155, Y: 70, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 157, Y: 71}) // <= 3px slop
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 157, Y: 71, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.SelectedIndex != 65 || !slices.Equal(selected, []int{65}) {
		t.Fatalf("click select when zoomed+panned: SelectedIndex=%d selected=%v, want 65", lastParts.SelectedIndex, selected)
	}

	// 4. Hover fires OnHover ONLY when index changes, and clears on PointerLeave.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerLeave})
	tv.StepFrame(16 * time.Millisecond)
	hovered = hovered[:0]
	// Sample 65 is at window X=155
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 155, Y: 70})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 156, Y: 70}) // same sample 65 -> should not refire
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 165, Y: 70}) // sample 66 -> fires once
	tv.SendEvent(uitest.Event{Kind: uitest.PointerLeave})
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(hovered, []int{65, 66, -1}) {
		t.Fatalf("OnHover sequence = %v, want [65 66 -1]", hovered)
	}

	// 5. Minimap drag and edge resize update Start and Span.
	// Set viewport to [20, 40]: minimap left = 20 + 0.2*400 = 100, right = 20 + 0.6*400 = 260, y=139.
	vpState.Set(widgets.TimelineViewport{Start: 20, Span: 40, FollowLive: false})
	tv.StepFrame(16 * time.Millisecond)

	// Drag minimap center from X=180 to X=220 (+40px = +10 samples -> Start=30, Span=40).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 180, Y: 139, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 220, Y: 139})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 220, Y: 139, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	assertClose(t, "minimap drag Start", vpState.Peek().Start, 30, 0.25)
	assertClose(t, "minimap drag Span", vpState.Peek().Span, 40, 0.25)

	// Now window is [30, 70] -> left edge at X = 20 + 0.3*400 = 140, right edge at X = 20 + 0.7*400 = 300.
	// Resize left edge from X=140 to X=180 (+40px = +10 samples -> Start=40, Span=30).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 140, Y: 139, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 180, Y: 139})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 180, Y: 139, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	assertClose(t, "minimap left resize Start", vpState.Peek().Start, 40, 0.25)
	assertClose(t, "minimap left resize Span", vpState.Peek().Span, 30, 0.25)

	// Resize right edge from X=300 to X=340 (+40px = +10 samples -> Start=40, Span=40).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 300, Y: 139, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 340, Y: 139})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 340, Y: 139, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	assertClose(t, "minimap right resize Start", vpState.Peek().Start, 40, 0.25)
	assertClose(t, "minimap right resize Span", vpState.Peek().Span, 40, 0.25)

	// 6. Clicking ruler marker invokes OnMarkerClick and selects marker sample.
	// Marker is at index 25. Viewport [0, 50] -> marker X = 20 + ((25.5)/50)*400 = 224, ruler Y = 19.
	vpState.Set(widgets.TimelineViewport{Start: 0, Span: 50, FollowLive: false})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 224, Y: 19, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 224, Y: 19, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	if len(markerClicks) != 1 || markerClicks[0] != [2]int{0, 25} {
		t.Fatalf("markerClicks = %v, want [[0 25]]", markerClicks)
	}
	if lastParts.SelectedIndex != 25 {
		t.Fatalf("marker click did not select sample 25, got %d", lastParts.SelectedIndex)
	}

	// 7. Keyboard navigation & zoom shortcuts on focused Canvas.
	canvasRef.Focus()
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.SelectedIndex != 26 {
		t.Fatalf("KeyRight SelectedIndex=%d, want 26", lastParts.SelectedIndex)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.SelectedIndex != 25 {
		t.Fatalf("KeyLeft SelectedIndex=%d, want 25", lastParts.SelectedIndex)
	}
	spanBeforeKey := vpState.Peek().Span
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEqual})
	tv.StepFrame(16 * time.Millisecond)
	assertClose(t, "KeyEqual zooms by 0.75", vpState.Peek().Span, spanBeforeKey*0.75, 1e-4)

	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyMinus})
	tv.StepFrame(16 * time.Millisecond)
	assertClose(t, "KeyMinus zooms by 1.33", vpState.Peek().Span, spanBeforeKey*0.75*1.33, 1e-4)

	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.Key0})
	tv.StepFrame(16 * time.Millisecond)
	assertClose(t, "Key0 FitAll Span", vpState.Peek().Span, 100, 1e-4)
	if !vpState.Peek().FollowLive {
		t.Fatalf("Key0 FitAll should enable FollowLive")
	}

	// 8. Horizontal scroll pans viewport.
	vpState.Set(widgets.TimelineViewport{Start: 10, Span: 40, FollowLive: false})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerScroll, X: 200, Y: 70, DX: 100, Precise: true})
	tv.StepFrame(16 * time.Millisecond)
	assertClose(t, "horizontal scroll DX=100 pans +10 samples", vpState.Peek().Start, 20, 1e-4)

	// 9. Parent scope never rebuilt during interactive hover/select/zoom/pan!
	if rootBuilds != 1 {
		t.Fatalf("TimelineChart interactions rebuilt parent scope: rootBuilds=%d, want 1", rootBuilds)
	}
	if len(vpChanges) == 0 {
		t.Fatalf("expected OnViewportChange callbacks to fire")
	}

	// 10. FollowLive tracks newly appended samples automatically.
	vpState.Set(widgets.TimelineViewport{Start: 80, Span: 20, FollowLive: true})
	samplesState.Set(makeStackedSamples(130))
	tv.StepFrame(16 * time.Millisecond)
	assertClose(t, "FollowLive tracks new tail Start", lastParts.Viewport.Start, 110, 1e-4)

	// 11. Accessibility check.
	tree, _ := tv.Harness().AccessTree()
	if an, ok := findAccessByLabel(tree, "Frame Timeline"); !ok || an.Role != input.RoleGroup || an.TestID != "frame-timeline" {
		t.Fatalf("unexpected TimelineChart AccessNode: ok=%v %+v", ok, an)
	}

	// 12. Empty samples renders cleanly without panic.
	samplesState.Set(nil)
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.SelectedIndex != -1 || lastParts.HoveredIndex != -1 {
		t.Fatalf("empty samples did not clamp selection/hover: %+v", lastParts)
	}
}

func TestTimelineChartNilViewportFallbackAndAuditParity(t *testing.T) {
	t.Parallel()
	samples := makeStackedSamples(48)
	var gotParts widgets.TimelineChartParts

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		widgets.TimelineChart(c, samples, nil, func(c *ui.Ctx, parts widgets.TimelineChartParts) {
			gotParts = parts
			parts.Root.Size(ui.Px(240), ui.Px(120)).Pos(10, 10)
		}, widgets.TimelineChartOpts{
			SelectedIndex: 10,
			SelectedColor: ui.RGBA(1, 1, 1, 0.25),
			ShowRuler:     true,
			ShowMinimap:   true,
			Thresholds:    []widgets.ThresholdLine{{Value: 8, Color: ui.Hex(0xFFFFFF)}},
			Markers:       []widgets.TimelineMarker{{Index: 12, Color: ui.Hex(0x22C55E), Label: "OK"}},
		})
	}, uitest.TestRootOpts{Width: 280, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	assertClose(t, "nil viewport defaults to FitAll span", gotParts.Viewport.Span, 48, 1e-4)
	if err := tv.AuditRebuildParity(2); err != nil {
		t.Fatalf("TimelineChart AuditRebuildParity: %v", err)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerScroll, X: 130, Y: 60, DY: 150, Precise: true})
	tv.StepFrame(16 * time.Millisecond)
	if gotParts.Viewport.Span >= 48 {
		t.Fatalf("nil viewport fallback did not zoom on PointerScroll: %+v", gotParts.Viewport)
	}
}

func TestTimelineChartRangeSelectionToolsResizeAndEscape(t *testing.T) {
	t.Parallel()
	samples := makeStackedSamples(100)
	vpState := ui.NewState(widgets.TimelineViewport{Start: 0, Span: 100, FollowLive: false})
	toolState := ui.NewState(widgets.TimelineDragSelect)
	selState := ui.NewState(widgets.TimelineSelection{})
	var lastParts widgets.TimelineChartParts

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		tool := toolState.Get(c)
		sel := selState.Get(c)
		widgets.TimelineChart(c, samples, vpState, func(c *ui.Ctx, parts widgets.TimelineChartParts) {
			lastParts = parts
			parts.Root.Size(ui.Px(400), ui.Px(140)).Pos(0, 0)
		}, widgets.TimelineChartOpts{
			DragTool:    tool,
			Selection:   sel,
			ShowRuler:   true,
			ShowMinimap: true,
			TestID:      "sel-timeline",
			OnSelectionChange: func(s widgets.TimelineSelection) {
				selState.Set(s)
			},
		})
	}, uitest.TestRootOpts{Width: 400, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// 1. In TimelineDragSelect mode, drag from X=80 (sample 20) to X=200 (sample 50).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 80, Y: 60})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 80, Y: 60, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 200, Y: 60})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 200, Y: 60, Button: 0})
	tv.StepFrame(16 * time.Millisecond)

	s := selState.Peek()
	if !s.Active || s.Start != 20 || s.End != 50 {
		t.Fatalf("expected selection [20..50], got %+v", s)
	}
	if lastParts.Selection != s {
		t.Fatalf("expected parts.Selection=%+v, got %+v", s, lastParts.Selection)
	}

	// 2. Resize right edge of active selection from X=204 (edge of sample 50) to X=280 (sample 70).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 204, Y: 60})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 204, Y: 60, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 280, Y: 60})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 280, Y: 60, Button: 0})
	tv.StepFrame(16 * time.Millisecond)

	s = selState.Peek()
	if !s.Active || s.Start != 20 || s.End != 70 {
		t.Fatalf("expected resized selection [20..70], got %+v", s)
	}

	// 3. Pressing Esc clears selection.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	tv.StepFrame(16 * time.Millisecond)
	if selState.Peek().Active {
		t.Fatalf("expected Esc to clear selection, got %+v", selState.Peek())
	}

	// 4. Switch to TimelineDragPan mode + Shift+Drag creates a range selection [10..30].
	toolState.Set(widgets.TimelineDragPan)
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 120, Y: 60, Mods: input.ModShift})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 120, Y: 60, Button: 0, Clicks: 1, Mods: input.ModShift})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 40, Y: 60, Mods: input.ModShift})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 40, Y: 60, Button: 0, Mods: input.ModShift})
	tv.StepFrame(16 * time.Millisecond)

	s = selState.Peek()
	if !s.Active || s.Start != 10 || s.End != 30 {
		t.Fatalf("expected Shift+Drag selection [10..30], got %+v", s)
	}

	// 5. Drag on top ruler (Y=8) creates range selection [60..80] without Shift.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 240, Y: 8})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 240, Y: 8, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 320, Y: 8})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 320, Y: 8, Button: 0})
	tv.StepFrame(16 * time.Millisecond)

	s = selState.Peek()
	if !s.Active || s.Start != 60 || s.End != 80 {
		t.Fatalf("expected ruler drag selection [60..80], got %+v", s)
	}
}

func TestTimelineChartRootBodyPreservesCanvasAndAppendsCaller(t *testing.T) {
	t.Parallel()
	samples := make([]widgets.BarSample, 40)
	for i := range samples {
		samples[i] = widgets.BarSample{Segments: []widgets.BarSegment{{Value: float32(i%7 + 1), Color: ui.Hex(0x38BDF8)}}}
	}
	selected := -1

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		widgets.TimelineChart(c, samples, nil, func(c *ui.Ctx, parts widgets.TimelineChartParts) {
			parts.Root.Size(ui.Px(400), ui.Px(120)).Pos(0, 0).Body(func() {
				parts.Canvas.Fill()
				ui.Box(c).TestID("timeline-extra").Size(ui.Px(4), ui.Px(4)).Pos(0, 0)
			})
		}, widgets.TimelineChartOpts{
			Label:    "Frames",
			TestID:   "timeline-canvas",
			OnSelect: func(idx int) { selected = idx },
		})
	}, uitest.TestRootOpts{Width: 420, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	if _, ok := tv.FindByTestID("timeline-extra"); !ok {
		t.Fatal("caller-appended child missing")
	}
	if _, ok := tv.FindByTestID("timeline-canvas"); !ok {
		t.Fatal("internal canvas missing after Root.Body")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 200, Y: 60})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 200, Y: 60, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 200, Y: 60, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	if selected < 0 {
		t.Fatalf("canvas click after Root.Body did not select a sample (selected=%d)", selected)
	}
}

func TestTimelineChartRulerLabelsRasterizeThroughCanvasText(t *testing.T) {
	t.Parallel()
	samples := make([]widgets.BarSample, 40)
	for i := range samples {
		samples[i] = widgets.BarSample{Segments: []widgets.BarSegment{{Value: 1, Color: ui.Hex(0x000000)}}}
	}
	black := ui.RGBA(0, 0, 0, 1)
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		widgets.TimelineChart(c, samples, nil, func(c *ui.Ctx, parts widgets.TimelineChartParts) {
			parts.Root.Size(ui.Px(400), ui.Px(120)).Pos(0, 0)
		}, widgets.TimelineChartOpts{
			ShowRuler: true,
			RulerBg:   black,
			TextColor: ui.RGBA(1, 1, 1, 1),
			Label:     "Frames",
		})
	}, uitest.TestRootOpts{Width: 400, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	w, _, pix := tv.Readback()
	bright := 0
	for y := 0; y < 14; y++ {
		for x := 0; x < 400; x++ {
			off := (y*w + x) * 4
			if pix[off] > 160 && pix[off+1] > 160 && pix[off+2] > 160 {
				bright++
			}
		}
	}
	if bright < 12 {
		t.Fatalf("ruler labels painted only %d bright pixels; glyphs were not rasterized", bright)
	}
}

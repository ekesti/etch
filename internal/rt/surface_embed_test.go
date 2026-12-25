package rt

import (
	"math"
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/hit"
)

type rtTestEmbeddedView struct {
	id           int
	focused      bool
	focusCalls   int
	blurCalls    int
	tabIntoCalls []bool
	closed       bool
}

func (v *rtTestEmbeddedView) Focus() { v.focused = true; v.focusCalls++ }
func (v *rtTestEmbeddedView) Blur()  { v.focused = false; v.blurCalls++ }
func (v *rtTestEmbeddedView) TabInto(back bool) {
	v.focused = true
	v.tabIntoCalls = append(v.tabIntoCalls, back)
}
func (v *rtTestEmbeddedView) Close() { v.closed = true; v.focused = false }

type orderedOpHost struct {
	driver.RenderHost
	log        *[]string
	opaqueLog  []bool
	placeLog   [][]driver.ViewPlacement
	placeCalls int
}

func (h *orderedOpHost) SetBackground(driver.Color) {}
func (h *orderedOpHost) SetOpaque(opaque bool) {
	h.opaqueLog = append(h.opaqueLog, opaque)
	if h.log != nil {
		if opaque {
			*h.log = append(*h.log, "SetOpaque(true)")
		} else {
			*h.log = append(*h.log, "SetOpaque(false)")
		}
	}
}
func (h *orderedOpHost) placeViews(views []driver.ViewPlacement) {
	h.placeCalls++
	var cp []driver.ViewPlacement
	if len(views) > 0 {
		cp = make([]driver.ViewPlacement, len(views))
		for i, p := range views {
			if len(p.Covers) > 0 {
				p.Covers = slices.Clone(p.Covers)
			}
			cp[i] = p
		}
	}
	h.placeLog = append(h.placeLog, cp)
	if h.log != nil {
		if len(views) == 0 {
			*h.log = append(*h.log, "PlaceViews(nil)")
		} else {
			*h.log = append(*h.log, "PlaceViews(nonEmpty)")
		}
	}
}

type orderedLogRenderer struct {
	log       *[]string
	tag       string
	destroyed bool
}

func (r *orderedLogRenderer) Caps() gpu.Caps                 { return gpu.Caps{Backend: gpu.BackendSoftware} }
func (r *orderedLogRenderer) Resize(int, int, float32) error { return nil }
func (r *orderedLogRenderer) BufferAge() uint32              { return 1 }
func (r *orderedLogRenderer) Render(*scene.GPUScene, *gpu.RDGPlan, gpu.Resources) (gpu.FrameStats, error) {
	if r.log != nil {
		*r.log = append(*r.log, "Render:"+r.tag)
	}
	return gpu.FrameStats{}, nil
}
func (r *orderedLogRenderer) Present() error {
	if r.log != nil {
		*r.log = append(*r.log, "Present:"+r.tag)
	}
	return nil
}
func (r *orderedLogRenderer) SetResidency(gpu.ResidencyTier) {}
func (r *orderedLogRenderer) Destroy() {
	r.destroyed = true
	if r.log != nil {
		*r.log = append(*r.log, "Destroy:"+r.tag)
	}
}

func commitNativeViewScene(
	s *Surface,
	gen uint64,
	opaque bool,
	views []NativeViewDesc,
	hitsBefore []hit.Region,
	hitsAfter []hit.Region,
	scrollChY ChannelID,
	clipRect *geom.RectF,
	opacityCh ChannelID,
	initOpacity float32,
	scaleX, scaleY float32,
	rotRad float32,
) {
	enc := NewEncoder()
	txn := s.BeginScene()
	txn.Gen = gen
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, s.Scale()
	txn.Opaque = opaque
	if opaque {
		txn.ClearColor = [4]float32{1, 1, 1, 1}
	}
	txn.HasClearState = true
	txn.FullReplace = true
	txn.FullDamage = true
	enc.BeginScene(txn, true)

	for _, h := range hitsBefore {
		enc.AddHit(h)
	}
	if clipRect != nil {
		enc.PushClipRect([4]float32{float32(clipRect.X), float32(clipRect.Y), float32(clipRect.W), float32(clipRect.H)}, [4]float32{}, 0)
	}
	pushedXF := false
	if scrollChY.Valid() {
		pushedXF = true
		sxf := enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, 0, 0}, true)
		enc.BindChannel(ChannelBind{
			TargetKind:    TargetTransform2D,
			ChannelY:      scrollChY,
			TargetSlot:    uint32(sxf),
			BaseTransform: scene.Transform2D{1, 0, 0, 1, 0, 0},
			AxisY:         -1,
			Bounds:        geom.RectF{W: 800, H: 600},
		})
	} else if scaleX != 0 || scaleY != 0 || rotRad != 0 {
		pushedXF = true
		if scaleX == 0 {
			scaleX = 1
		}
		if scaleY == 0 {
			scaleY = 1
		}
		c, sn := float32(math.Cos(float64(rotRad))), float32(math.Sin(float64(rotRad)))
		enc.PushLocalTransform2D(scene.Transform2D{c * scaleX, sn * scaleX, -sn * scaleY, c * scaleY, 10, 20}, false)
	}
	pushedOp := false
	if opacityCh.Valid() || (initOpacity > 0 && initOpacity < 1) {
		pushedOp = true
		op := initOpacity
		if op <= 0 {
			op = 1
		}
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: op, Bounds: geom.RectF{W: 800, H: 600}})
		if opacityCh.Valid() {
			if opIdx := enc.LastLayerOpIdx(); opIdx >= 0 {
				enc.BindChannel(ChannelBind{
					TargetKind: TargetLayerOpacity,
					Channel:    opacityCh,
					TargetSlot: uint32(opIdx),
					Bounds:     geom.RectF{W: 800, H: 600},
				})
			}
		}
	}
	for _, nv := range views {
		enc.AddHit(hit.Region{
			NodeID: nv.NodeID, Gen: nv.NodeGen, Bounds: nv.ContentBox,
			Flags: hit.FlagOpaque | hit.FlagFocusable, HasHandler: true,
		})
		enc.AddNativeView(nv)
	}
	if pushedOp {
		enc.PopLayer()
	}
	if pushedXF {
		enc.PopTransform()
	}
	if clipRect != nil {
		enc.PopClip()
	}
	for _, h := range hitsAfter {
		enc.AddHit(h)
	}
	enc.CommitSegment(1, 0, 0, false, false, nil)
	enc.EndScene()
	s.CommitScene(txn)
}

func TestSurfaceNativeViewsSetOpaqueOrderingAndPlaceViews(t *testing.T) {
	var ops []string
	r := &orderedLogRenderer{log: &ops, tag: "r1"}
	surf := NewSurface(r, 800, 600, 1)
	host := &orderedOpHost{log: &ops}
	surf.AttachConn(&content.Conn{
		Host:       host,
		PlaceViews: host.placeViews,
	})

	// Frame 1: plain opaque scene, 0 native views -> Render/Present, then SetOpaque(true), no PlaceViews.
	commitNativeViewScene(surf, 1, true, nil, nil, nil, 0, nil, 0, 1, 0, 0, 0)
	if _, err := surf.StepFrame(0, 1*time.Millisecond); err != nil {
		t.Fatalf("frame 1: %v", err)
	}
	wantF1 := []string{"Render:r1", "Present:r1", "SetOpaque(true)"}
	if !slices.Equal(ops, wantF1) {
		t.Fatalf("frame 1 op order = %v, want %v", ops, wantF1)
	}
	if host.placeCalls != 0 {
		t.Fatalf("frame 1 placeCalls = %d, want 0", host.placeCalls)
	}

	// Frame 2: mount 1 native view -> SetOpaque(false) BEFORE Render/Present, then PlaceViews(nonEmpty) AFTER Present.
	ops = ops[:0]
	ev := &rtTestEmbeddedView{id: 1}
	commitNativeViewScene(surf, 2, true, []NativeViewDesc{{
		NodeID: 10, NodeGen: 1, View: ev,
		ContentBox: geom.RectF{X: 40, Y: 50, W: 300, H: 200},
		InnerRadii: [4]float32{8, 8, 8, 8}, StaticOpacity: 1,
	}}, nil, nil, 0, nil, 0, 1, 0, 0, 0)
	if _, err := surf.StepFrame(0, 2*time.Millisecond); err != nil {
		t.Fatalf("frame 2: %v", err)
	}
	wantF2 := []string{"SetOpaque(false)", "Render:r1", "Present:r1", "PlaceViews(nonEmpty)"}
	if !slices.Equal(ops, wantF2) {
		t.Fatalf("frame 2 op order = %v, want %v", ops, wantF2)
	}
	if host.placeCalls != 1 || len(host.placeLog[0]) != 1 {
		t.Fatalf("frame 2 placements = %+v", host.placeLog)
	}
	p := host.placeLog[0][0]
	if p.View != ev || p.Frame != (geom.RectF{X: 40, Y: 50, W: 300, H: 200}) || p.Radii != ([4]float64{8, 8, 8, 8}) || p.Opacity != 1 {
		t.Fatalf("unexpected placement: %+v", p)
	}

	// Frame 3: forced re-render with unchanged placement -> 0 additional PlaceViews or SetOpaque calls.
	ops = ops[:0]
	surf.forceRender = true
	if _, err := surf.StepFrame(0, 3*time.Millisecond); err != nil {
		t.Fatalf("frame 3: %v", err)
	}
	wantF3 := []string{"Render:r1", "Present:r1"}
	if !slices.Equal(ops, wantF3) {
		t.Fatalf("frame 3 op order = %v, want %v", ops, wantF3)
	}
	if host.placeCalls != 1 {
		t.Fatalf("frame 3 redundant placeCalls = %d, want 1", host.placeCalls)
	}

	// Frame 4: remove native view -> Render/Present, then PlaceViews(nil), then SetOpaque(true).
	ops = ops[:0]
	commitNativeViewScene(surf, 3, true, nil, nil, nil, 0, nil, 0, 1, 0, 0, 0)
	if _, err := surf.StepFrame(0, 4*time.Millisecond); err != nil {
		t.Fatalf("frame 4: %v", err)
	}
	wantF4 := []string{"Render:r1", "Present:r1", "PlaceViews(nil)", "SetOpaque(true)"}
	if !slices.Equal(ops, wantF4) {
		t.Fatalf("frame 4 op order = %v, want %v", ops, wantF4)
	}
}

func TestSurfaceNativeViewsShowsMaterialNeverStompsOpaque(t *testing.T) {
	host := &orderedOpHost{}
	surf := NewSurface(&orderedLogRenderer{tag: "mat"}, 800, 600, 1)
	surf.AttachConn(&content.Conn{
		Env:        input.Env{ShowsMaterial: true},
		Host:       host,
		PlaceViews: host.placeViews,
	})
	ev := &rtTestEmbeddedView{id: 1}
	commitNativeViewScene(surf, 1, true, []NativeViewDesc{{
		NodeID: 1, NodeGen: 1, View: ev,
		ContentBox: geom.RectF{X: 10, Y: 10, W: 100, H: 100}, StaticOpacity: 1,
	}}, nil, nil, 0, nil, 0, 1, 0, 0, 0)
	_, _ = surf.StepFrame(0, time.Millisecond)

	commitNativeViewScene(surf, 2, true, nil, nil, nil, 0, nil, 0, 1, 0, 0, 0)
	_, _ = surf.StepFrame(0, 2*time.Millisecond)

	for _, op := range host.opaqueLog {
		if op {
			t.Fatalf("ShowsMaterial window must never call SetOpaque(true): %v", host.opaqueLog)
		}
	}
}

func TestSurfaceNativeViewsZeroAllocSteadyStateAndScroll(t *testing.T) {
	surf := NewSurface(nil, 800, 600, 2)
	var placedCount int
	var lastFrame geom.RectF
	surf.AttachConn(&content.Conn{
		Host: &orderedOpHost{},
		PlaceViews: func(views []driver.ViewPlacement) {
			placedCount++
			if len(views) > 0 {
				lastFrame = views[0].Frame
			}
		},
	})
	scrollY := surf.CreateChannel(ChanScroll, 0)
	ev := &rtTestEmbeddedView{id: 42}
	clip := geom.RectF{X: 0, Y: 40, W: 400, H: 300}
	coversAfter := []hit.Region{
		{NodeID: 99, Gen: 1, Bounds: geom.RectF{X: 50, Y: 80, W: 120, H: 60}, Flags: hit.FlagOpaque},
		{NodeID: 100, Gen: 1, Bounds: geom.RectF{X: 60, Y: 90, W: 40, H: 20}, Flags: hit.FlagOpaque}, // subsumed by 99
		{NodeID: 101, Gen: 1, Bounds: geom.RectF{X: 10, Y: 10, W: 400, H: 400}, Flags: hit.FlagPassThrough},
	}
	commitNativeViewScene(surf, 1, true, []NativeViewDesc{{
		NodeID: 10, NodeGen: 1, View: ev,
		ContentBox: geom.RectF{X: 20, Y: 60, W: 260, H: 180},
		InnerRadii: [4]float32{6, 6, 6, 6}, StaticOpacity: 1,
	}}, nil, coversAfter, scrollY, &clip, 0, 1, 0, 0, 0)

	// Warm up scratch buffers.
	_, _ = surf.StepFrame(0, time.Millisecond)
	if placedCount != 1 {
		t.Fatalf("initial placedCount = %d, want 1", placedCount)
	}
	if len(surf.lastPlaced) != 1 || len(surf.lastPlaced[0].Covers) != 1 {
		t.Fatalf("expected 1 deduplicated cover (excluding subsumed & PassThrough), got %+v", surf.lastPlaced)
	}

	// Steady-state unchanged RenderFrame: 0 allocs/op and 0 extra PlaceViews calls.
	beforeCalls := placedCount
	steadyAllocs := testing.AllocsPerRun(100, func() {
		surf.forceRender = true
		_, _ = surf.StepFrame(0, 2*time.Millisecond)
	})
	if placedCount != beforeCalls {
		t.Fatalf("unchanged frames triggered %d extra PlaceViews calls", placedCount-beforeCalls)
	}
	if steadyAllocs != 0 {
		t.Fatalf("steady-state PlaceViews allocs = %v, want 0", steadyAllocs)
	}

	// L1 scroll updates Frame/Clip/Covers every frame with 0 allocs/op.
	step := float32(1)
	scrollAllocs := testing.AllocsPerRun(100, func() {
		step = 3 - step // alternate 1 <-> 2 so placement changes each run
		surf.SetChannel(scrollY, step)
		_, _ = surf.StepFrame(0, 3*time.Millisecond)
	})
	if scrollAllocs != 0 {
		t.Fatalf("L1 scroll PlaceViews allocs = %v, want 0", scrollAllocs)
	}
	if lastFrame.Y != 59 && lastFrame.Y != 58 {
		t.Fatalf("unexpected scrolled frame Y = %v", lastFrame.Y)
	}
}

func TestSurfaceNativeViewsTransformsOpacityAndDedup(t *testing.T) {
	host := &orderedOpHost{}
	surf := NewSurface(nil, 800, 600, 1)
	surf.AttachConn(&content.Conn{Host: host, PlaceViews: host.placeViews})

	ev := &rtTestEmbeddedView{id: 7}
	opCh := surf.CreateChannel(ChanConst, 0.75)

	// 1. Scaled upright transform preserves layout Width/Height and scales Frame.
	commitNativeViewScene(surf, 1, true, []NativeViewDesc{
		{NodeID: 1, NodeGen: 1, View: ev, ContentBox: geom.RectF{X: 10, Y: 10, W: 100, H: 50}, InnerRadii: [4]float32{4, 4, 4, 4}, StaticOpacity: 1, Inert: true},
		{NodeID: 2, NodeGen: 1, View: ev, ContentBox: geom.RectF{X: 20, Y: 30, W: 100, H: 50}, InnerRadii: [4]float32{4, 4, 4, 4}, StaticOpacity: 1, Inert: false},
	}, nil, nil, 0, nil, opCh, 0.75, 2.0, 1.5, 0)
	_, _ = surf.StepFrame(0, time.Millisecond)

	if len(host.placeLog) != 1 || len(host.placeLog[0]) != 1 {
		t.Fatalf("expected 1 deduplicated placement (non-inert wins), got %+v", host.placeLog)
	}
	p := host.placeLog[0][0]
	if p.Width != 100 || p.Height != 50 {
		t.Fatalf("scaled layout size = (%v,%v), want (100,50)", p.Width, p.Height)
	}
	if p.Frame != (geom.RectF{X: 50, Y: 65, W: 200, H: 75}) {
		t.Fatalf("scaled Frame = %+v, want {50,65,200,75}", p.Frame)
	}
	if math.Abs(p.Opacity-0.75) > 1e-4 {
		t.Fatalf("Opacity = %v, want 0.75", p.Opacity)
	}
	if p.Radii != ([4]float64{4, 4, 4, 4}) {
		t.Fatalf("upright Radii = %v, want [4 4 4 4]", p.Radii)
	}

	// 2. L1 opacity channel mutation updates ViewPlacement.Opacity without recommitting.
	surf.SetChannel(opCh, 0.25)
	_, _ = surf.StepFrame(0, 2*time.Millisecond)
	if len(host.placeLog) != 2 || math.Abs(host.placeLog[1][0].Opacity-0.25) > 1e-4 {
		t.Fatalf("after L1 opacity channel update, placements = %+v", host.placeLog)
	}

	// 3. Rotated transform zeroes Radii and uses upright bounding box.
	commitNativeViewScene(surf, 2, true, []NativeViewDesc{
		{NodeID: 2, NodeGen: 1, View: ev, ContentBox: geom.RectF{X: 100, Y: 100, W: 100, H: 50}, InnerRadii: [4]float32{8, 8, 8, 8}, StaticOpacity: 1},
	}, nil, nil, 0, nil, 0, 1, 1, 1, 0.5)
	_, _ = surf.StepFrame(0, 3*time.Millisecond)
	pr := host.placeLog[len(host.placeLog)-1][0]
	if pr.Radii != ([4]float64{}) {
		t.Fatalf("rotated Radii = %v, want zero", pr.Radii)
	}
	if pr.Frame.W <= 100 || pr.Frame.H <= 50 {
		t.Fatalf("rotated bounding Frame too small: %+v", pr.Frame)
	}
}

type renewMockSurface struct {
	driver.Surface
	log       *[]string
	opaqueLog []bool
	created   int
	renderers []*orderedLogRenderer
	frameReqs int
}

func (m *renewMockSurface) Size() (float64, float64, float64) { return 800, 600, 1 }
func (m *renewMockSurface) RequestFrame(driver.FrameUrgency)  { m.frameReqs++ }
func (m *renewMockSurface) SetBackground(driver.Color)        {}
func (m *renewMockSurface) SetOpaque(opaque bool) {
	m.opaqueLog = append(m.opaqueLog, opaque)
	if m.log != nil {
		if opaque {
			*m.log = append(*m.log, "SetOpaque(true)")
		} else {
			*m.log = append(*m.log, "SetOpaque(false)")
		}
	}
}
func (m *renewMockSurface) NewGPURenderer() gpu.Renderer {
	m.created++
	tag := "r1"
	if m.created == 2 {
		tag = "r2"
	}
	if m.log != nil {
		*m.log = append(*m.log, "Create:"+tag)
	}
	r := &orderedLogRenderer{log: m.log, tag: tag}
	m.renderers = append(m.renderers, r)
	return r
}

func TestSurfaceRenewDestroysOldBeforeCreateAndPreservesReady(t *testing.T) {
	var ops []string
	ms := &renewMockSurface{log: &ops}
	readyCalls := 0
	placeCalls := 0
	surf := NewSurface(nil, 800, 600, 1)
	surf.AttachContent(&content.Conn{
		Surface: ms,
		Host:    ms,
		Ready:   func() { readyCalls++ },
		PlaceViews: func([]driver.ViewPlacement) {
			placeCalls++
			ops = append(ops, "PlaceViews")
		},
	})
	if ms.created != 1 {
		t.Fatalf("expected initial renderer creation, got %d", ms.created)
	}

	ev := &rtTestEmbeddedView{id: 1}
	commitNativeViewScene(surf, 1, true, []NativeViewDesc{{
		NodeID: 10, NodeGen: 1, View: ev,
		ContentBox: geom.RectF{X: 10, Y: 10, W: 200, H: 150}, StaticOpacity: 1,
	}}, nil, nil, 0, nil, 0, 1, 0, 0, 0)
	if _, err := surf.StepFrame(0, time.Millisecond); err != nil {
		t.Fatalf("initial StepFrame: %v", err)
	}
	if readyCalls != 1 || placeCalls != 1 {
		t.Fatalf("after frame 1: readyCalls=%d placeCalls=%d, want 1/1", readyCalls, placeCalls)
	}

	// Deliver SurfaceRenew: MUST destroy r1 BEFORE creating r2, and MUST NOT fire Ready again.
	ops = ops[:0]
	out := surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceRenew}, 2*time.Millisecond)
	if out != input.OutcomeHandled {
		t.Fatalf("SurfaceRenew outcome = %v, want OutcomeHandled", out)
	}
	wantRenew := []string{"Destroy:r1", "Create:r2"}
	if !slices.Equal(ops, wantRenew) {
		t.Fatalf("SurfaceRenew order = %v, want %v", ops, wantRenew)
	}
	if !ms.renderers[0].destroyed || ms.renderers[1].destroyed {
		t.Fatalf("unexpected renderer destruction flags: r1=%v r2=%v", ms.renderers[0].destroyed, ms.renderers[1].destroyed)
	}

	// Next frame re-applies SetOpaque(false), renders with r2, re-places views, and does NOT fire Ready twice.
	ops = ops[:0]
	if _, err := surf.StepFrame(0, 3*time.Millisecond); err != nil {
		t.Fatalf("post-renew StepFrame: %v", err)
	}
	wantPost := []string{"SetOpaque(false)", "Render:r2", "Present:r2", "PlaceViews"}
	if !slices.Equal(ops, wantPost) {
		t.Fatalf("post-renew frame order = %v, want %v", ops, wantPost)
	}
	if readyCalls != 1 {
		t.Fatalf("Ready() fired %d times across SurfaceRenew, want 1", readyCalls)
	}
}

func TestSurfaceViewInputEventRoutingL1(t *testing.T) {
	surf := NewSurface(nil, 800, 600, 1)
	var received []Event
	surf.SetEventSink(func(e Event) { received = append(received, e) })

	ev := &rtTestEmbeddedView{id: 3}
	commitNativeViewScene(surf, 1, true, []NativeViewDesc{{
		NodeID: 55, NodeGen: 1, View: ev,
		ContentBox: geom.RectF{X: 100, Y: 100, W: 200, H: 150}, StaticOpacity: 1,
	}}, nil, nil, 0, nil, 0, 1, 0, 0, 0)
	_, _ = surf.StepFrame(0, time.Millisecond)

	if out := surf.HandleEvent(input.SurfaceEvent{Kind: input.ViewPress, X: 150, Y: 150, Button: 0, View: ev}, 2*time.Millisecond); out != input.OutcomeHandled {
		t.Fatalf("ViewPress outcome = %v, want OutcomeHandled", out)
	}
	if out := surf.HandleEvent(input.SurfaceEvent{Kind: input.ViewKey, Key: input.KeyK, Mods: input.ModSuper, View: ev}, 3*time.Millisecond); out != input.OutcomeHandled {
		t.Fatalf("ViewKey outcome = %v, want OutcomeHandled", out)
	}
	if out := surf.HandleEvent(input.SurfaceEvent{Kind: input.ViewTabOut, Key: input.KeyTab, Mods: input.ModShift, View: ev}, 4*time.Millisecond); out != input.OutcomeHandled {
		t.Fatalf("ViewTabOut outcome = %v, want OutcomeHandled", out)
	}

	if len(received) != 3 {
		t.Fatalf("received %d events, want 3: %+v", len(received), received)
	}
	if received[0].Input.Kind != input.ViewPress || received[0].RouterRes.Hit.NodeID != 55 {
		t.Fatalf("unexpected ViewPress event: %+v", received[0])
	}
	if received[1].Input.Kind != input.ViewKey || received[1].Input.Key != input.KeyK || received[1].Input.View != ev {
		t.Fatalf("unexpected ViewKey event: %+v", received[1])
	}
	if received[2].Input.Kind != input.ViewTabOut || received[2].Input.Mods != input.ModShift || received[2].Input.View != ev {
		t.Fatalf("unexpected ViewTabOut event: %+v", received[2])
	}
}

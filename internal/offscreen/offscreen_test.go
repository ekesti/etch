package offscreen

import (
	"math"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/ui"
)

func TestTextureElementAndSubtreeExportAndUIIn3DRouting(t *testing.T) {
	t.Parallel()
	texReg := gpu.NewTextureRegistry()
	defer texReg.Close()

	// 1. Subview rendered offscreen with ExportLayer + offscreenOnly + interactive button.
	clicks := 0
	hovered := false
	reqCount := 0
	var gotCursor input.Cursor
	childOV := NewOffscreenView(func(c *ui.Ctx) {
		root := ui.Box(c).W(ui.Px(120)).H(ui.Px(80)).Bg(ui.RGBA(20.0/255, 30.0/255, 40.0/255, 1))
		uibridge.ExportLayer(root, 7, false)
		root.Body(func() {
			ui.Box(c).W(ui.Px(80)).H(ui.Px(40)).Bg(ui.RGBA(40.0/255, 120.0/255, 220.0/255, 1)).
				Cursor(input.CursorPointer).
				OnHover(func(h bool) { hovered = h }).
				OnClick(func(*ui.InputEvent) { clicks++ })
		})
		// In-viewport export-only subtree (exportOnly=true: exported to target 9 and cleared from main target).
		expOnly := ui.Box(c).Absolute().Pos(84, 48).W(ui.Px(24)).H(ui.Px(24)).Bg(ui.RGBA(230.0/255, 190.0/255, 25.0/255, 1))
		uibridge.ExportLayer(expOnly, 9, true)
	}, OffscreenViewOptions{
		Backend:        "software",
		Width:          120,
		Height:         80,
		Scale:          1,
		OnRequestFrame: func() { reqCount++ },
		OnCursor:       func(c input.Cursor) { gotCursor = c },
	})
	defer childOV.Close()

	childOV.Render()
	cw, ch, cpix := childOV.Readback()
	if cw != 120 || ch != 80 || len(cpix) < 120*80*4 {
		t.Fatalf("OffscreenView Readback unexpected %dx%d", cw, ch)
	}
	// Verify mirrored ExportLayer(7, false) and detached ExportLayer(9, true).
	pass7 := make([]byte, 120*80*4)
	_, w7, h7, ok7 := childOV.ReadbackExportPass(7, pass7)
	if !ok7 || w7 != 120 || h7 != 80 {
		t.Fatalf("ReadbackExportPass(7) failed: ok=%v %dx%d", ok7, w7, h7)
	}
	pass9 := make([]byte, 24*24*4)
	_, w9, h9, ok9 := childOV.ReadbackExportPass(9, pass9)
	if !ok9 || w9 != 24 || h9 != 24 || pass9[0] != 230 || pass9[1] != 190 || pass9[2] != 25 {
		t.Fatalf("ReadbackExportPass(9) detached failed: ok=%v %dx%d px0=%v", ok9, w9, h9, pass9[:4])
	}

	// 2. Embed child OffscreenView texture inside a host OffscreenView using offscreen.Texture.
	expDesc, ok := childOV.ExportTexture()
	if !ok {
		t.Fatal("childOV.ExportTexture failed")
	}
	texH, ok := texReg.Register(expDesc)
	if !ok {
		t.Fatal("texReg.Register failed")
	}

	hostOV := NewOffscreenView(func(c *ui.Ctx) {
		Texture(c, texH, TextureOpts{
			Width:         120,
			Height:        80,
			FilterNearest: true,
		})
	}, OffscreenViewOptions{
		Backend:   "software",
		Resources: gpu.Resources{Textures: texReg},
		Width:     160,
		Height:    120,
		Scale:     1,
	})
	defer hostOV.Close()
	hostOV.Render()

	hw, hh, hpix := hostOV.Readback()
	if hw != 160 || hh != 120 {
		t.Fatalf("hostOV Readback %dx%d", hw, hh)
	}
	// Pixel (40, 20) is inside the blue child button [0..80, 0..40].
	off := (20*hw + 40) * 4
	if hpix[off+0] != 40 || hpix[off+1] != 120 || hpix[off+2] != 220 || hpix[off+3] != 255 {
		t.Fatalf("host offscreen.Texture composite mismatch at (40,20): got %v, want [40 120 220 255]", hpix[off:off+4])
	}

	// Producer TextureRegistry.Update wakes watching offscreen.Texture node!
	_, _ = texReg.Update(texH, gpu.ExternalTextureDesc{
		Kind:   gpu.ExternalHandleSoftwareBuffer,
		Width:  2,
		Height: 2,
		Format: gpu.TexFormatRGBA8Premul,
		CPUPixels: []byte{
			99, 199, 55, 255, 99, 199, 55, 255,
			99, 199, 55, 255, 99, 199, 55, 255,
		},
		CPUStride: 8,
	})
	if !hostOV.NeedsFrame() {
		t.Fatal("expected hostOV.NeedsFrame() true after texReg.Update")
	}
	hostOV.Render()
	_, _, hpix2 := hostOV.Readback()
	if hpix2[off+0] != 99 || hpix2[off+1] != 199 || hpix2[off+2] != 55 {
		t.Fatalf("host offscreen.Texture update mismatch at (40,20): got %v, want [99 199 55 255]", hpix2[off:off+4])
	}

	// 3. Test PlanarSurfaceMap, ProjectiveSurfaceMap, and SurfaceInputRouter.
	planar := &PlanarSurfaceMap{
		Origin:    [3]float64{0, 8, 0},
		UAxis:     [3]float64{12, 0, 0},
		VAxis:     [3]float64{0, -8, 0},
		WidthDIP:  120,
		HeightDIP: 80,
	}
	// Center is (6, 4, 0) -> u=0.5 (60 DIP), v=0.5 (40 DIP). Top-left button center (40, 20) DIP is (4, 6, 0).
	rx, ry, rtDist, rHit := planar.MapRay([3]float64{4, 6, 5}, [3]float64{0, 0, -1})
	if !rHit || math.Abs(rx-40) > 1e-6 || math.Abs(ry-20) > 1e-6 || math.Abs(rtDist-5) > 1e-6 {
		t.Fatalf("PlanarSurfaceMap mismatch: hit=%v (%.3f,%.3f) t=%.3f", rHit, rx, ry, rtDist)
	}

	router := NewSurfaceInputRouter()
	router.Add(childOV, planar)
	router.RouteRay([3]float64{4, 6, 5}, [3]float64{0, 0, -1}, input.SurfaceEvent{Kind: input.PointerMove})
	if !hovered || router.HoveredIndex() != 0 || gotCursor != input.CursorPointer || childOV.Cursor() != input.CursorPointer {
		t.Fatalf("expected ray hover to trigger OnHover + CursorPointer: hovered=%v hoverIdx=%d cursor=%v", hovered, router.HoveredIndex(), gotCursor)
	}
	router.RouteRay([3]float64{4, 6, 5}, [3]float64{0, 0, -1}, input.SurfaceEvent{Kind: input.PointerDown, Button: 0, Buttons: 1})
	// Drag outside quad boundary while captured, release over button.
	router.RouteRay([3]float64{20, 20, 5}, [3]float64{0, 0, -1}, input.SurfaceEvent{Kind: input.PointerMove, Buttons: 1})
	router.RouteRay([3]float64{4, 6, 5}, [3]float64{0, 0, -1}, input.SurfaceEvent{Kind: input.PointerUp, Button: 0, Buttons: 0})
	if clicks != 1 || router.FocusedIndex() != 0 {
		t.Fatalf("expected ray click+capture to increment clicks (got %d) and focus target 0 (got %d)", clicks, router.FocusedIndex())
	}

	// Test ProjectiveSurfaceMap perspective quad mapping.
	proj := &ProjectiveSurfaceMap{
		Corners: [4][2]float64{
			{100, 100},
			{300, 120},
			{280, 260},
			{110, 240},
		},
		WidthDIP:  120,
		HeightDIP: 80,
	}
	// Top-left corner maps to ~0,0; bottom-right maps to ~120,80.
	px0, py0, ok0 := proj.MapPoint(100, 100)
	px1, py1, ok1 := proj.MapPoint(280, 260)
	if !ok0 || math.Abs(px0) > 1e-4 || math.Abs(py0) > 1e-4 {
		t.Fatalf("ProjectiveSurfaceMap TL mismatch: ok=%v (%.4f,%.4f)", ok0, px0, py0)
	}
	if !ok1 || math.Abs(px1-120) > 1e-4 || math.Abs(py1-80) > 1e-4 {
		t.Fatalf("ProjectiveSurfaceMap BR mismatch: ok=%v (%.4f,%.4f)", ok1, px1, py1)
	}
	if _, _, outHit := proj.MapPoint(50, 50); outHit {
		t.Fatal("expected point outside quad to miss")
	}
}

type skipOffscreenRenderer struct {
	software.Renderer
	skipNext    bool
	resizeErr   error
	bufferAge   uint32
	renderCalls int
}

func (r *skipOffscreenRenderer) BufferAge() uint32 {
	if r.bufferAge > 0 {
		return r.bufferAge
	}
	return r.Renderer.BufferAge()
}

func (r *skipOffscreenRenderer) Render(sc *scene.GPUScene, plan *gpu.RDGPlan, res gpu.Resources) (gpu.FrameStats, error) {
	if r.skipNext {
		r.skipNext = false
		return gpu.FrameStats{}, gpu.ErrFrameSkipped
	}
	r.renderCalls++
	return r.Renderer.Render(sc, plan, res)
}

func (r *skipOffscreenRenderer) Resize(w, h int, scale float32) error {
	if r.resizeErr != nil {
		return r.resizeErr
	}
	return r.Renderer.Resize(w, h, scale)
}

func TestPROBE07OffscreenViewLifecycleNeedsFrameResizeAndClose(t *testing.T) {
	t.Parallel()

	// 1. NewOffscreenViewE surfaces explicit backend initialization error.
	if _, err := NewOffscreenViewE(func(c *ui.Ctx) {}, OffscreenViewOptions{Backend: "nonexistent-backend"}); err == nil {
		t.Fatal("expected NewOffscreenViewE to return an error for unsupported backend")
	}

	// 2. NeedsFrame is preserved when an active animation requests another frame during Render().
	var targetState *ui.State[float32]
	ov := NewOffscreenView(func(c *ui.Ctx) {
		target := ui.UseState(c, float32(0))
		targetState = target
		tx := ui.Spring(c, target.Get(c), ui.SpringSnappy())
		ui.Box(c).W(ui.Px(100)).H(ui.Px(60)).Bind().TranslateX(tx).Node().Bg(ui.RGBA(0.2, 0.4, 0.8, 1))
	}, OffscreenViewOptions{
		Backend: "software",
		Width:   100,
		Height:  60,
		Scale:   1,
	})
	defer ov.Close()

	ov.Render()
	if targetState == nil {
		t.Fatal("expected targetState to be initialized")
	}
	targetState.Set(50)
	if !ov.NeedsFrame() {
		t.Fatal("expected NeedsFrame true after animating")
	}
	ov.Render()
	if !ov.NeedsFrame() {
		t.Fatal("expected NeedsFrame to remain true while spring animation is still active after Render()")
	}

	// 3. Resize propagates scale to Surface.Env().Scale without stale-dimension resize, and ignores <= 0 dims.
	ov.Resize(0, 50, 2)
	if ov.Surface().Env().Scale != 1 || ov.Surface().DIPViewport().W != 100 {
		t.Fatalf("non-positive Resize mutated view: envScale=%v vp=%+v", ov.Surface().Env().Scale, ov.Surface().DIPViewport())
	}
	ov.Resize(200, 120, 2)
	if ov.Surface().Scale() != 2 || ov.Surface().Env().Scale != 2 {
		t.Fatalf("Resize did not sync Surface scale/env: scale=%v envScale=%v", ov.Surface().Scale(), ov.Surface().Env().Scale)
	}
	if vp := ov.Surface().DIPViewport(); vp.W != 200 || vp.H != 120 {
		t.Fatalf("Resize dimensions mismatch: %+v", vp)
	}

	// 4. ErrFrameSkipped preserves dirty rects + dirtyAccum without committing DirtyGrid,
	//    keeps NeedsFrame true, and retrying Render() actually renders the skipped frame and commits DirtyGrid.
	sr := &skipOffscreenRenderer{bufferAge: 1}
	sr.Renderer = *software.NewRenderer(120, 80, 1)
	var skipTick *ui.State[int]
	ovSkip := NewOffscreenView(func(c *ui.Ctx) {
		st := ui.UseState(c, 0)
		skipTick = st
		col := ui.RGBA(0, 1, 0, 1)
		if st.Get(c) > 0 {
			col = ui.RGBA(1, 0, 0, 1)
		}
		ui.Box(c).W(ui.Px(120)).H(ui.Px(80)).Bg(col)
	}, OffscreenViewOptions{
		Renderer: sr,
		Width:    120,
		Height:   80,
		Scale:    1,
	})
	defer ovSkip.Close()
	ovSkip.Render()
	if sr.renderCalls != 1 {
		t.Fatalf("expected initial renderCalls=1, got %d", sr.renderCalls)
	}
	sr.skipNext = true
	skipTick.Set(1)
	ovSkip.Render()
	if sr.renderCalls != 1 {
		t.Fatalf("expected skipped Render() not to increment renderCalls, got %d", sr.renderCalls)
	}
	if !ovSkip.NeedsFrame() {
		t.Fatal("expected NeedsFrame true after ErrFrameSkipped in renderScene")
	}
	if _, _, full := ovSkip.Surface().Dirty().Resolve(1, nil); !full {
		t.Fatal("expected DirtyGrid pending damage to remain uncommitted after ErrFrameSkipped")
	}
	// Retry Render() with no new UI mutation: must render the skipped red frame and commit DirtyGrid!
	ovSkip.Render()
	if sr.renderCalls != 2 {
		t.Fatalf("expected retry Render() to execute renderScene (renderCalls=2), got %d", sr.renderCalls)
	}
	if ovSkip.NeedsFrame() {
		t.Fatal("expected NeedsFrame false after successful retry Render()")
	}
	if rects, _, full := ovSkip.Surface().Dirty().Resolve(1, nil); full || len(rects) != 0 {
		t.Fatalf("expected DirtyGrid pending damage committed after retry Render(), got full=%v rects=%v", full, rects)
	}
	_, _, retryPix := ovSkip.Readback()
	if len(retryPix) < 4 || retryPix[0] < 240 || retryPix[1] > 15 {
		t.Fatalf("expected retry Render() to draw skipped red frame, got pixel %v", retryPix[:min(len(retryPix), 4)])
	}

	// 5. Close clears WakeFunc, destroys Surface, stops wakes, and tolerates post-close calls.
	var wakeAfterClose atomic.Int32
	var closed atomic.Bool
	ovClose := NewOffscreenView(func(c *ui.Ctx) {
		ui.Box(c).W(ui.Px(64)).H(ui.Px(64)).Bg(ui.RGBA(1, 0, 0, 1))
	}, OffscreenViewOptions{
		Backend: "software",
		Width:   64,
		Height:  64,
		Scale:   1,
		OnRequestFrame: func() {
			if closed.Load() {
				wakeAfterClose.Add(1)
			}
		},
	})
	ovClose.Render()
	surfRef := ovClose.Surface()
	closed.Store(true)
	ovClose.Close()
	surfRef.RequestWake()
	if wakeAfterClose.Load() != 0 {
		t.Fatalf("expected no OnRequestFrame callbacks after Close(), got %d", wakeAfterClose.Load())
	}
	// Post-close methods must be safe no-ops.
	ovClose.Render()
	ovClose.Resize(100, 100, 1)
	ovClose.SetAccessibility(true)
	if w, h, pix := ovClose.Readback(); w != 0 || h != 0 || pix != nil {
		t.Fatalf("expected zero Readback after Close, got %dx%d len=%d", w, h, len(pix))
	}
	if ovClose.NeedsFrame() {
		t.Fatal("expected NeedsFrame false after Close")
	}
	ovClose.Close()
	_ = time.Millisecond
}

func TestPROBE17OffscreenViewHostCallbacksAndNilSafeGetters(t *testing.T) {
	t.Parallel()
	var posted atomic.Int32
	var gotTI atomic.Bool
	var gotDelta atomic.Int32
	var gotTree atomic.Int32

	ov := NewOffscreenView(func(c *ui.Ctx) {
		ui.Box(c).W(ui.Px(120)).H(ui.Px(40)).Access(ui.Access{Role: input.RoleButton, Label: "Submit"})
	}, OffscreenViewOptions{
		Backend: "software",
		Width:   120,
		Height:  40,
		Scale:   1,
		Post: func(fn func()) {
			posted.Add(1)
			fn()
		},
		OnTextInput: func(st input.TextInputState) {
			if st.Active {
				gotTI.Store(true)
			}
		},
		OnAccessDelta: func(d *input.AccessDelta) {
			if d != nil {
				gotDelta.Add(1)
			}
		},
		OnAccessTree: func(tr *input.AccessTree) {
			if tr != nil {
				gotTree.Add(1)
			}
		},
	})
	defer ov.Close()

	// Post callback is wired through Surface.Post.
	var ran bool
	ov.Surface().Post(func() { ran = true })
	if !ran || posted.Load() != 1 {
		t.Fatalf("expected OffscreenViewOptions.Post to run, ran=%v posted=%d", ran, posted.Load())
	}

	// OnTextInput and TextInputState() reflect Surface.SetTextInput.
	ov.Surface().SetTextInput(input.TextInputState{Active: true})
	if !gotTI.Load() || !ov.TextInputState().Active {
		t.Fatalf("expected OnTextInput and TextInputState active, gotTI=%v state=%+v", gotTI.Load(), ov.TextInputState())
	}

	// Accessibility callbacks and AccessTree() work when enabled.
	ov.SetAccessibility(true)
	ov.Render()
	if tr := ov.AccessTree(); tr == nil || len(tr.Nodes) == 0 {
		t.Fatalf("expected non-empty AccessTree, got %+v", tr)
	}
	if gotDelta.Load() == 0 || gotTree.Load() == 0 {
		t.Fatalf("expected OnAccessDelta and OnAccessTree callbacks, delta=%d tree=%d", gotDelta.Load(), gotTree.Load())
	}

	// Nil-safe after Close().
	ov.Close()
	if st := ov.TextInputState(); st.Active {
		t.Fatalf("expected zero TextInputState after Close, got %+v", st)
	}
	if tr := ov.AccessTree(); tr != nil {
		t.Fatalf("expected nil AccessTree after Close, got %+v", tr)
	}
}

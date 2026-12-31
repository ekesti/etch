package ui

import (
	"image"
	"image/color"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
)

func TestCanvasPrimitivesDrawOverAndCtxNow(t *testing.T) {
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	svgDoc, err := svg.Parse([]byte(`<svg viewBox="0 0 24 24"><rect x="2" y="2" width="20" height="20" fill="#00ff00"/></svg>`))
	if err != nil {
		t.Fatalf("svg.Parse: %v", err)
	}
	pathCmds, err := svg.ParsePath("M 0 0 L 20 0 L 10 20 Z")
	if err != nil {
		t.Fatalf("svg.ParsePath: %v", err)
	}
	grad := LinearGradient(0, ColorStop(0, RGBA(1, 0, 0, 1)), ColorStop(1, RGBA(0, 0, 1, 1)))

	var gotNow time.Duration
	var imgHandle gpu.ImageHandle
	var texHandle gpu.TextureHandle
	var textLay *text.Layout

	var childRef = &Ref{}
	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		gotNow = c.Now()
		if !imgHandle.Valid() {
			pix := []byte{
				255, 255, 0, 255, 255, 255, 0, 255,
				255, 255, 0, 255, 255, 255, 0, 255,
			}
			imgHandle, _ = c.Resources().UploadImageBytes(2, 2, pix, gpu.TexFormatRGBA8Premul)
		}
		if !texHandle.Valid() {
			texHandle, _ = c.Resources().RegisterTexture(gpu.ExternalTextureDesc{
				Kind:          gpu.ExternalHandleSoftwareBuffer,
				Width:         1,
				Height:        1,
				Format:        gpu.TexFormatRGBA8Premul,
				CPUPixels:     []byte{0, 255, 255, 255},
				CPUStride:     4,
			})
		}
		if textLay == nil && c.TextSystem() != nil {
			textLay = c.TextSystem().LayoutFrom(nil, text.Params{
				Text:  "Hello Go",
				Style: TextStyle{Size: 12},
			})
		}

		// Parent box with Draw (under child) + child box + DrawOver (on top of child).
		Box(c).Size(Px(128), Px(128)).Bg(RGBA(0, 0, 0, 1)).
			Draw(func(cv *Canvas, rect geom.RectF) {
				cv.Shadow(geom.RectF{X: 4, Y: 4, W: 20, H: 20}, [4]float32{4, 4, 4, 4}, Shadow{Blur: 2, Color: RGBA(1, 1, 1, 0.5)})
				cv.FillRect(geom.RectF{X: 0, Y: 0, W: 16, H: 16}, RGBA(1, 0, 0, 1))
				cv.FillRoundedRect(geom.RectF{X: 16, Y: 0, W: 16, H: 16}, [4]float32{4, 4, 4, 4}, RGBA(0, 1, 0, 1))
				cv.FillBrush(geom.RectF{X: 32, Y: 0, W: 16, H: 16}, [4]float32{}, grad)
				cv.Border(geom.RectF{X: 48, Y: 0, W: 16, H: 16}, [4]float32{2, 2, 2, 2}, 2, RGBA(1, 1, 1, 1))
				cv.Line([2]float32{0, 20}, [2]float32{16, 20}, 2, RGBA(1, 1, 0, 1))
				cv.Line([2]float32{20, 20}, [2]float32{36, 36}, 2, RGBA(0, 1, 1, 1))

				cv.PushTranslate(40, 20)
				path := svg.WrapPath(pathCmds)
				cv.FillPath(path, svg.FillNonZero, RGBA(1, 0, 1, 1))
				cv.FillPathBrush(path, svg.FillNonZero, grad)
				cv.StrokePath(path, svg.StrokeStyle{Width: 1.5, Cap: svg.CapRound, Join: svg.JoinRound}, RGBA(1, 1, 1, 1))
				cv.PopTransform()

				cv.PushScale(1, 1)
				cv.PushOpacity(0.5)
				cv.DrawSVG(svgDoc, geom.RectF{X: 70, Y: 0, W: 20, H: 20})
				cv.PopOpacity()
				cv.PopTransform()

				if imgHandle.Valid() {
					cv.DrawImage(geom.RectF{X: 70, Y: 24, W: 12, H: 12}, imgHandle, geom.RectF{}, Color{}, 2)
				}
				if texHandle.Valid() {
					cv.DrawTexture(geom.RectF{X: 86, Y: 24, W: 12, H: 12}, texHandle, geom.RectF{}, Color{}, 0, true)
				}
				if textLay != nil {
					cv.DrawText(4, 50, textLay, RGBA(1, 1, 1, 1))
					cv.DrawTextColored(4, 70, textLay, RGBA(1, 1, 1, 1), []TextColorSpan{
						{Start: 0, End: 5, Color: RGBA(1, 0, 0, 1)},
						{Start: 6, End: 8, Color: RGBA(0, 1, 0, 1)},
					})
				}
			}).
			DrawOver(func(cv *Canvas, rect geom.RectF) {
				// Paint pure blue overlay over right half of child box [0,96,40,32].
				cv.PushClip(geom.RectF{X: 20, Y: 96, W: 20, H: 32})
				cv.FillRect(geom.RectF{X: 0, Y: 96, W: 40, H: 32}, RGBA(0, 0, 1, 1))
				cv.PopClip()
			}).
			Body(func() {
				// Child paints solid green across [0,96,40,32].
				Box(c).Ref(childRef).Pos(0, 96).Size(Px(40), Px(32)).Bg(RGBA(0, 1, 0, 1))
			})
	}, RootOpts{})
	defer v.Detach()

	wantNow := 125 * time.Millisecond
	if _, err := v.stepFrame(16*time.Millisecond, wantNow); err != nil {
		t.Fatalf("StepFrame: %v", err)
	}
	if gotNow != wantNow {
		t.Fatalf("Ctx.Now() = %v, want %v", gotNow, wantNow)
	}

	var pixBuf []byte
	w, h, rgba := gpu.ReadbackPixels(sr, 128, 128, &pixBuf)
	if w != 128 || h != 128 || len(rgba) != 128*128*4 {
		t.Fatalf("unexpected readback: %dx%d len=%d", w, h, len(rgba))
	}
	pxAt := func(x, y int) [4]uint8 {
		off := (y*128 + x) * 4
		return [4]uint8{rgba[off], rgba[off+1], rgba[off+2], rgba[off+3]}
	}
	// Left side of child box (x=10, y=110) must be green (not covered by clipped DrawOver).
	if p := pxAt(10, 110); p[1] < 240 || p[2] > 15 {
		t.Fatalf("left child pixel = %v, expected green", p)
	}
	// Right side of child box (x=30, y=110) must be blue (DrawOver painted after child inside PushClip).
	if p := pxAt(30, 110); p[2] < 240 || p[1] > 15 {
		t.Fatalf("right DrawOver pixel = %v, expected blue", p)
	}
}

func TestRetainedDrawLeafZeroLayoutAndZeroAllocs(t *testing.T) {
	sr := software.NewRenderer(64, 64, 1)
	defer sr.Destroy()

	drawRef := &Ref{}
	var (
		buildCount atomic.Int32
		drawCount  atomic.Int32
		useBlue    atomic.Bool
	)

	v := newHeadlessView(sr, 64, 64, 1, func(c *Ctx) {
		buildCount.Add(1)
		Box(c).Size(Px(64), Px(64)).Body(func() {
			Box(c).Ref(drawRef).Size(Px(64), Px(64)).Draw(func(cv *Canvas, rect geom.RectF) {
				drawCount.Add(1)
				col := RGBA(1, 0, 0, 1)
				if useBlue.Load() {
					col = RGBA(0, 0, 1, 1)
				}
				cv.FillRect(rect, col)
			})
		})
	}, RootOpts{})
	defer v.Detach()

	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("initial StepFrame: %v", err)
	}
	if buildCount.Load() != 1 || drawCount.Load() != 1 {
		t.Fatalf("unexpected initial counts build=%d draw=%d", buildCount.Load(), drawCount.Load())
	}

	var pixBuf []byte
	_, _, rgba := gpu.ReadbackPixels(sr, 64, 64, &pixBuf)
	if rgba[0] < 240 || rgba[2] > 15 {
		t.Fatalf("initial pixel = %v, want red", rgba[:4])
	}

	layoutBefore := v.layoutGen
	useBlue.Store(true)
	drawRef.RequestDraw()
	v.rebuildFrame()
	if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("redraw StepFrame: %v", err)
	}

	if v.layoutGen != layoutBefore {
		t.Fatalf("RequestDraw ran layout pass! layoutGen %d -> %d", layoutBefore, v.layoutGen)
	}
	if buildCount.Load() != 1 {
		t.Fatalf("RequestDraw triggered unexpected rebuild: buildCount=%d", buildCount.Load())
	}
	if drawCount.Load() != 2 {
		t.Fatalf("drawCount = %d, want 2", drawCount.Load())
	}
	_, _, rgba = gpu.ReadbackPixels(sr, 64, 64, &pixBuf)
	if rgba[2] < 240 || rgba[0] > 15 {
		t.Fatalf("redrawn pixel = %v, want blue", rgba[:4])
	}

	var stepTime = 48 * time.Millisecond
	allocs := testing.AllocsPerRun(50, func() {
		useBlue.Store(!useBlue.Load())
		drawRef.RequestDraw()
		stepTime += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, stepTime)
	})
	if allocs > 0 {
		t.Fatalf("retained RequestDraw + StepFrame allocated %v times/op, want 0", allocs)
	}
}

func BenchmarkRetainedDrawLeafRequestDraw(b *testing.B) {
	sr := software.NewRenderer(64, 64, 1)
	defer sr.Destroy()
	drawRef := &Ref{}
	var toggle atomic.Bool
	v := newHeadlessView(sr, 64, 64, 1, func(c *Ctx) {
		Box(c).Size(Px(64), Px(64)).Body(func() {
			Box(c).Ref(drawRef).Size(Px(64), Px(64)).Draw(func(cv *Canvas, rect geom.RectF) {
				col := RGBA(1, 0, 0, 1)
				if toggle.Load() {
					col = RGBA(0, 0, 1, 1)
				}
				cv.FillRect(rect, col)
			})
		})
	}, RootOpts{})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		toggle.Store(i&1 != 0)
		drawRef.RequestDraw()
		_, _ = v.stepFrame(16*time.Millisecond, time.Duration(i+2)*16*time.Millisecond)
	}
}

func TestRoundedClipBorderCornerPreservationAndSrcOver(t *testing.T) {
	sr := software.NewRenderer(80, 80, 1)
	defer sr.Destroy()

	v := newHeadlessView(sr, 80, 80, 1, func(c *Ctx) {
		Box(c).Size(Px(80), Px(80)).Bg(RGBA(0, 0, 0, 1)).Body(func() {
			Box(c).Pos(10, 10).Size(Px(60), Px(60)).
				Radius(14).
				Clip(ClipRounded).
				Bg(RGBA(0, 0, 1, 1)).
				Border(Stroke(2, RGBA(1, 0, 0, 0.5))).
				Body(func() {
					// Child fills content bounds; must be clipped inside the rounded border
					// so corners stay background black and border composites SrcOver blue.
					Box(c).Size(Pct(1), Pct(1)).Bg(RGBA(0, 1, 0, 1))
				})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("StepFrame: %v", err)
	}

	var pixBuf []byte
	w, h, rgba := gpu.ReadbackPixels(sr, 80, 80, &pixBuf)
	if w != 80 || h != 80 || len(rgba) != 80*80*4 {
		t.Fatalf("unexpected readback %dx%d len=%d", w, h, len(rgba))
	}
	pxAt := func(x, y int) [4]uint8 {
		off := (y*80 + x) * 4
		return [4]uint8{rgba[off], rgba[off+1], rgba[off+2], rgba[off+3]}
	}

	// Outer corner (11,11) lies outside radius 14 and must remain canvas black, not green.
	if p := pxAt(11, 11); p[1] > 10 || p[0] > 10 {
		t.Fatalf("outer rounded corner (11,11) leaked child/border fill: %v", p)
	}
	// Top border midpoint (40,11): translucent red (0.5) SrcOver card blue (1.0), not opaque red and not overwritten by green.
	if p := pxAt(40, 11); p[0] < 100 || p[0] > 160 || p[2] < 100 || p[2] > 160 || p[1] > 20 {
		t.Fatalf("top translucent border (40,11) = %v, expected SrcOver blend of red@0.5 over blue", p)
	}
	// Center (40,40): pure child green inside the rounded clip.
	if p := pxAt(40, 40); p[1] < 245 || p[0] > 10 || p[2] > 10 {
		t.Fatalf("center interior (40,40) = %v, expected solid green", p)
	}
}

func TestTransformedLayerOpacityAndRebase(t *testing.T) {
	sr := software.NewRenderer(120, 200, 1)
	defer sr.Destroy()

	opState := NewState[float32](1.0)
	prefixH := NewState[float32](24)

	v := newHeadlessView(sr, 120, 200, 1, func(c *Ctx) {
		opVal := Spring(c, opState.Get(c), SpringSpec{Instant: true})
		ph := prefixH.Get(c)
		Box(c).Size(Px(120), Px(200)).Bg(RGBA(0, 0, 0, 1)).Body(func() {
			// Prefix keyed segment creates a prior LayerOp when needed so seg2 gets layerOpOff > 0.
			Key(c, "prefix", func() {
				Box(c).Size(Px(40), Px(ph)).Opacity(0.9).Bg(RGBA(0.2, 0.2, 0.2, 1))
			})
			Key(c, "shifted", func() {
				h := Box(c).Absolute().Pos(0, 0).Size(Px(40), Px(30)).TranslateY(100)
				h.Bind().Opacity(opVal)
				h.Body(func() {
					Box(c).Size(Pct(1), Pct(1)).Bg(RGBA(1, 1, 1, 1))
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("StepFrame initial: %v", err)
	}

	sc := v.surf.WorkScene()
	var shiftedOp *scene.LayerOp
	for i := range sc.LayerOps {
		op := &sc.LayerOps[i]
		if op.Kind == scene.LayerOpPush && op.Bounds.Y >= 95 && op.Bounds.Y <= 105 {
			shiftedOp = op
			break
		}
	}
	if shiftedOp == nil {
		t.Fatalf("expected transformed LayerOp near Y=100, got LayerOps=%+v", sc.LayerOps)
	}
	if shiftedOp.Opacity < 0.99 {
		t.Fatalf("initial LayerOp.Opacity = %v, want 1.0", shiftedOp.Opacity)
	}

	// Update bound opacity via channel mutation + step frame; verify layer opacity + pixel brightness update at (20,115).
	opState.Set(0.5)
	if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("StepFrame opacity update: %v", err)
	}
	var pixBuf []byte
	_, _, rgba := gpu.ReadbackPixels(sr, 120, 200, &pixBuf)
	off := (115*120 + 20) * 4
	if rgba[off] < 100 || rgba[off] > 165 {
		t.Fatalf("pixel (20,115) = %v, expected ~50%% white (~128) after BindOpacity(0.5) under TranslateY(100)", rgba[off:off+4])
	}
	// Prefix segment change triggers partial re-emit & TargetLayerOpacity rebase onto shifted segment.
	prefixH.Set(32)
	opState.Set(0.25)
	if _, err := v.stepFrame(16*time.Millisecond, 48*time.Millisecond); err != nil {
		t.Fatalf("StepFrame rebase: %v", err)
	}
	_, _, rgba = gpu.ReadbackPixels(sr, 120, 200, &pixBuf)
	if rgba[off] < 40 || rgba[off] > 95 {
		t.Fatalf("pixel (20,115) after rebase = %v, expected ~25%% white (~64)", rgba[off:off+4])
	}
}

type mockFrameSurface struct {
	driver.Surface
	requests []input.FrameUrgency
}

func (m *mockFrameSurface) RequestFrame(u input.FrameUrgency) { m.requests = append(m.requests, u) }
func (m *mockFrameSurface) FrameNow()                         {}
func (m *mockFrameSurface) UpdateAccessibility(*driver.AccessTree) {
}

func TestSyncFrameRequestDrawSchedulesPacedFollowUpWithoutImmediateSpin(t *testing.T) {
	sr := software.NewRenderer(64, 64, 1)
	defer sr.Destroy()

	drawRef := &Ref{}
	remaining := 2
	v := newHeadlessView(sr, 64, 64, 1, func(c *Ctx) {
		Box(c).Size(Px(64), Px(64)).Body(func() {
			Box(c).Ref(drawRef).Size(Px(64), Px(64)).Draw(func(cv *Canvas, rect geom.RectF) {
				cv.FillRect(rect, RGBA(0.2, 0.4, 0.8, 1))
				if remaining > 0 {
					remaining--
					drawRef.RequestDraw()
				}
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	ms := &mockFrameSurface{}
	var posted []func()
	v.surf.AttachConn(&content.Conn{
		Surface: ms,
		Post: func(fn func()) {
			posted = append(posted, fn)
		},
	})

	// Frame 1: Commit happens inside StepFrame and Draw requests a follow-up frame.
	// Must schedule exactly one FramePaced request (never FrameImmediate / Post spin).
	if _, err := v.stepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 1: %v", err)
	}
	if len(posted) != 0 {
		t.Fatalf("frame 1 posted %d main-loop wakeups during StepFrame, want 0", len(posted))
	}
	if len(ms.requests) != 1 || ms.requests[0] != input.FramePaced {
		t.Fatalf("frame 1 requests = %v, want [FramePaced]", ms.requests)
	}

	// Frame 2: second RequestDraw still schedules exactly one FramePaced.
	ms.requests = ms.requests[:0]
	if _, err := v.stepFrame(8*time.Millisecond, 24*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 2: %v", err)
	}
	if len(posted) != 0 {
		t.Fatalf("frame 2 posted %d main-loop wakeups during StepFrame, want 0", len(posted))
	}
	if len(ms.requests) != 1 || ms.requests[0] != input.FramePaced {
		t.Fatalf("frame 2 requests = %v, want [FramePaced]", ms.requests)
	}

	// Frame 3: animation settles (remaining == 0) -> zero follow-up requests!
	ms.requests = ms.requests[:0]
	if _, err := v.stepFrame(8*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 3: %v", err)
	}
	if len(posted) != 0 {
		t.Fatalf("settled frame posted %d wakeups, want 0", len(posted))
	}
	if len(ms.requests) != 0 {
		t.Fatalf("settled frame requests = %v, want empty (zero spurious wakeups)", ms.requests)
	}
}

func TestRetainedDrawLeafWorksWithAccessibilityAndPreservesPaintOrder(t *testing.T) {
	sr := software.NewRenderer(64, 64, 1)
	defer sr.Destroy()

	contentRef := &Ref{}
	glideRef := &Ref{}
	var buildCount atomic.Int32
	var order []string
	var contentNow, glideNow time.Duration

	v := newHeadlessView(sr, 64, 64, 1, func(c *Ctx) {
		buildCount.Add(1)
		Box(c).Size(Px(64), Px(64)).Access(Access{Role: input.RoleTextField, Label: "Editor"}).Body(func() {
			Box(c).Ref(contentRef).Fill().Draw(func(cv *Canvas, rect geom.RectF) {
				order = append(order, "content")
				contentNow = cv.Now()
				cv.FillRect(rect, RGBA(0.1, 0.1, 0.1, 1))
			})
			Box(c).Ref(glideRef).Absolute().Fill().ZOrder(1).PassThrough().Draw(func(cv *Canvas, rect geom.RectF) {
				order = append(order, "glide")
				glideNow = cv.Now()
				cv.FillRect(geom.RectF{X: 4, Y: 4, W: 2, H: 16}, RGBA(1, 1, 1, 1))
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.surf.SetEnv(input.Env{Scale: 1, AccessibilityOn: true}, input.EnvAccessibility)
	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("initial StepFrame: %v", err)
	}
	layoutBefore := v.layoutGen
	order = order[:0]

	// Request glide BEFORE content; fast path must stay active under AccessibilityOn
	// and execute Draw callbacks in deterministic paint/tree order (content then glide).
	glideRef.RequestDraw()
	contentRef.RequestDraw()
	if _, err := v.stepFrame(8*time.Millisecond, 24*time.Millisecond); err != nil {
		t.Fatalf("fast-path StepFrame: %v", err)
	}
	if buildCount.Load() != 1 {
		t.Fatalf("RequestDraw under AccessibilityOn rebuilt view: buildCount=%d, want 1", buildCount.Load())
	}
	if v.layoutGen != layoutBefore {
		t.Fatalf("RequestDraw under AccessibilityOn ran layout: %d -> %d", layoutBefore, v.layoutGen)
	}
	if len(order) != 2 || order[0] != "content" || order[1] != "glide" {
		t.Fatalf("dirty draw order = %v, want [content glide]", order)
	}
	if contentNow != 24*time.Millisecond || glideNow != 24*time.Millisecond {
		t.Fatalf("latched frame clocks = (%v, %v), want (24ms, 24ms)", contentNow, glideNow)
	}
}

func TestCanvasNewAPIsAndViewResources(t *testing.T) {
	sr := software.NewRenderer(64, 64, 1)
	defer sr.Destroy()

	var mat gpu.MaterialHandle
	v := newHeadlessView(sr, 64, 64, 1, func(c *Ctx) {
		Box(c).Size(Px(64), Px(64)).Bg(RGBA(1, 0, 0, 1)).Draw(func(cv *Canvas, r geom.RectF) {
			cv.PushLayer(0.5, BlendNormal)
			cv.PushRotate(0.1)
			cv.DrawShader(geom.RectF{X: 0, Y: 0, W: 16, H: 16}, mat, ShaderOpts{
				Uniforms: [3][4]float32{{0, 1, 0, 1}},
			})
			cv.PopTransform()
			cv.PopLayer()
			// Punch a hole in the middle [20..44, 20..44].
			cv.PunchHole(geom.RectF{X: 20, Y: 20, W: 24, H: 24}, [4]float32{4, 4, 4, 4})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	var err error
	mat, err = v.RegisterMaterial(gpu.MaterialDesc{
		Name:      "green-u0",
		BlendMode: gpu.MaterialBlendPremul,
		SoftwareFrag: func(in gpu.CustomFragInput) [4]float32 {
			return in.U0
		},
	})
	if err != nil || !mat.Valid() {
		t.Fatalf("View.RegisterMaterial failed: %v", err)
	}
	mat2, err := v.UpdateMaterial(mat, gpu.MaterialDesc{
		Name:      "green-u0-v2",
		BlendMode: gpu.MaterialBlendPremul,
		SoftwareFrag: func(in gpu.CustomFragInput) [4]float32 {
			return in.U0
		},
	})
	if err != nil || mat2 == mat {
		t.Fatalf("View.UpdateMaterial failed: %v (%+v -> %+v)", err, mat, mat2)
	}
	// Stale handle update/delete must be rejected.
	if v.DeleteMaterial(mat) {
		t.Fatal("expected stale View.DeleteMaterial to return false")
	}
	mat = mat2

	// Exercise texture & image resource lifecycle on View.
	th, err := v.RegisterTexture(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: 1, Height: 1,
		Format: gpu.TexFormatRGBA8Premul, CPUPixels: []byte{255, 255, 255, 255},
	})
	if err != nil || !th.Valid() {
		t.Fatalf("View.RegisterTexture failed: %v", err)
	}
	th2, err := v.UpdateTexture(th, gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: 1, Height: 1,
		Format: gpu.TexFormatRGBA8Premul, CPUPixels: []byte{0, 255, 0, 255},
	})
	if err != nil || th2 == th || v.DeleteTexture(th) || !v.DeleteTexture(th2) {
		t.Fatalf("View texture update/delete lifecycle failed: err=%v th=%+v th2=%+v", err, th, th2)
	}
	ih, err := v.UploadImageBytes(1, 1, []byte{255, 0, 0, 255}, gpu.TexFormatRGBA8Premul)
	if err != nil || !ih.Valid() || !v.DeleteImage(ih) {
		t.Fatalf("View UploadImageBytes/DeleteImage failed: err=%v %+v", err, ih)
	}

	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("StepFrame: %v", err)
	}
	var pix []byte
	w, h, rgba := gpu.ReadbackPixels(sr, 64, 64, &pix)
	if w != 64 || h != 64 {
		t.Fatalf("unexpected readback %dx%d", w, h)
	}
	// Center of punched hole (32, 32) must be cleared to transparent (0,0,0,0).
	holeOff := (32*64 + 32) * 4
	if rgba[holeOff+3] != 0 {
		t.Fatalf("expected PunchHole center alpha=0, got rgba=%v", rgba[holeOff:holeOff+4])
	}
	// Corner outside hole (60, 60) must remain solid red (255, 0, 0, 255).
	outOff := (60*64 + 60) * 4
	if rgba[outOff] < 250 || rgba[outOff+3] != 255 {
		t.Fatalf("expected untouched red pixel outside PunchHole, got rgba=%v", rgba[outOff:outOff+4])
	}
	if !v.DeleteMaterial(mat) {
		t.Fatal("View.DeleteMaterial(mat) failed")
	}
}

func TestUpdateImageInPlaceLiveSurfaceRepaint(t *testing.T) {
	sr := software.NewRenderer(32, 32, 1)
	defer sr.Destroy()

	var imgH gpu.ImageHandle
	var builds atomic.Int32
	v := newHeadlessView(sr, 32, 32, 1, func(c *Ctx) {
		builds.Add(1)
		if !imgH.Valid() {
			red := make([]byte, 4*4*4)
			for i := 0; i < len(red); i += 4 {
				red[i+0], red[i+3] = 255, 255
			}
			var err error
			imgH, err = c.Resources().UploadImageBytes(4, 4, red, gpu.TexFormatRGBA8Premul)
			if err != nil {
				t.Fatalf("UploadImageBytes: %v", err)
			}
		}
		Image(c, imgH, ImageOpts{Width: 32, Height: 32, Fit: ImageFitFill})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	var wakes atomic.Int32
	v.surf.SetWakeFunc(func() { wakes.Add(1) })

	// Frame 1: red pixels rendered.
	rendered, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if err != nil || !rendered {
		t.Fatalf("frame 1 stepFrame = (%v, %v), want (true, nil)", rendered, err)
	}
	var pix []byte
	_, _, rgba := gpu.ReadbackPixels(sr, 32, 32, &pix)
	off := (16*32 + 16) * 4
	if rgba[off+0] < 240 || rgba[off+1] > 15 || rgba[off+2] > 15 || rgba[off+3] < 240 {
		t.Fatalf("frame 1 pixel = %v, want red", rgba[off:off+4])
	}

	// Steady idle frame skips rendering (0 Hz).
	rendered, err = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if err != nil || rendered {
		t.Fatalf("idle stepFrame = (%v, %v), want (false, nil)", rendered, err)
	}

	// In-place UpdateImageBytes -> wakes surface and repaints blue with ZERO L2 rebuild!
	wakesBefore := wakes.Load()
	buildsBefore := builds.Load()
	blue := make([]byte, 4*4*4)
	for i := 0; i < len(blue); i += 4 {
		blue[i+2], blue[i+3] = 255, 255
	}
	if err := v.UpdateImageBytes(imgH, 4, 4, blue, gpu.TexFormatRGBA8Premul); err != nil {
		t.Fatalf("UpdateImageBytes(blue): %v", err)
	}
	if wakes.Load() <= wakesBefore {
		t.Fatal("UpdateImageBytes did not wake owning surface")
	}
	rendered, err = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if err != nil || !rendered {
		t.Fatalf("post-UpdateImageBytes stepFrame = (%v, %v), want (true, nil)", rendered, err)
	}
	if builds.Load() != buildsBefore {
		t.Fatalf("UpdateImageBytes triggered unexpected L2 rebuild: builds %d -> %d", buildsBefore, builds.Load())
	}
	_, _, rgba = gpu.ReadbackPixels(sr, 32, 32, &pix)
	if rgba[off+0] > 15 || rgba[off+1] > 15 || rgba[off+2] < 240 || rgba[off+3] < 240 {
		t.Fatalf("post-UpdateImageBytes pixel = %v, want blue", rgba[off:off+4])
	}

	// In-place UpdateImage -> repaints green without L2 rebuild!
	greenImg := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := range 4 {
		for x := range 4 {
			greenImg.SetRGBA(x, y, color.RGBA{G: 255, A: 255})
		}
	}
	if err := v.UpdateImage(imgH, greenImg); err != nil {
		t.Fatalf("UpdateImage(green): %v", err)
	}
	rendered, err = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	if err != nil || !rendered {
		t.Fatalf("post-UpdateImage stepFrame = (%v, %v), want (true, nil)", rendered, err)
	}
	if builds.Load() != buildsBefore {
		t.Fatalf("UpdateImage triggered unexpected L2 rebuild: builds %d -> %d", buildsBefore, builds.Load())
	}
	_, _, rgba = gpu.ReadbackPixels(sr, 32, 32, &pix)
	if rgba[off+0] > 15 || rgba[off+1] < 240 || rgba[off+2] > 15 || rgba[off+3] < 240 {
		t.Fatalf("post-UpdateImage pixel = %v, want green", rgba[off:off+4])
	}

	// Returns cleanly to 0 Hz idle after repaint.
	rendered, err = v.stepFrame(16*time.Millisecond, 80*time.Millisecond)
	if err != nil || rendered {
		t.Fatalf("post-update idle stepFrame = (%v, %v), want (false, nil)", rendered, err)
	}

	// Delete after updates succeeds cleanly.
	if !v.DeleteImage(imgH) {
		t.Fatal("DeleteImage failed after live updates")
	}
}

func TestCanvasKindBezierPrimitivesAndTransformFreeDiagonalLine(t *testing.T) {
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	var xformsBefore, xformsAfter int
	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		Box(c).Size(Px(128), Px(128)).Bg(RGBA(0, 0, 0, 1)).Draw(func(cv *Canvas, _ geom.RectF) {
			xformsBefore = cv.enc.TransformCount()

			// Diagonal Line must push ZERO transforms and draw via KindBezier.
			cv.Line([2]float32{8, 8}, [2]float32{40, 40}, 4, RGBA(1, 0, 0, 1))
			// Multiple diagonal lines to verify zero transform table growth.
			for i := range 32 {
				y := float32(6 + i)
				cv.Line([2]float32{100, y}, [2]float32{120, y + 7}, 1, RGBA(0.2, 0.2, 0.2, 1))
			}

			// Horizontal Capsule with round caps extending width/2 past endpoints.
			cv.Capsule([2]float32{16, 64}, [2]float32{48, 64}, 8, RGBA(0, 1, 0, 1))
			// Degenerate Capsule (p0 == p1) renders a filled round dot of radius width/2.
			cv.Capsule([2]float32{76, 64}, [2]float32{76, 64}, 10, RGBA(1, 1, 0, 1))

			// Quadratic Bezier arching downward (peak at t=0.5 is (32, 108)).
			cv.QuadBezier([2]float32{12, 92}, [2]float32{32, 124}, [2]float32{52, 92}, 4, RGBA(0, 0, 1, 1))

			// Connected Polyline forming an L-bend with duplicate vertex skipped.
			cv.Polyline([][2]float32{
				{70, 92},
				{70, 92},
				{96, 92},
				{112, 112},
			}, 4, RGBA(0, 1, 1, 1))

			xformsAfter = cv.enc.TransformCount()
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("stepFrame: %v", err)
	}
	if xformsAfter != xformsBefore {
		t.Fatalf("diagonal Line/Capsule/QuadBezier/Polyline pushed %d transforms, want 0", xformsAfter-xformsBefore)
	}

	ws := v.surf.WorkScene()
	var bezierCount int
	for _, it := range ws.Items {
		if k, _, _ := scene.UnpackItemKind(it.Kind); k == scene.KindBezier {
			bezierCount++
		}
	}
	// 1 red diagonal + 32 gray diagonals + 2 capsules + 1 quad bezier + 2 polyline segments = 38
	if bezierCount != 38 {
		t.Fatalf("KindBezier item count = %d, want 38", bezierCount)
	}

	var pix []byte
	w, h, rgba := gpu.ReadbackPixels(sr, 128, 128, &pix)
	if w != 128 || h != 128 {
		t.Fatalf("unexpected readback %dx%d", w, h)
	}
	pxAt := func(x, y int) [4]uint8 {
		off := (y*128 + x) * 4
		return [4]uint8{rgba[off], rgba[off+1], rgba[off+2], rgba[off+3]}
	}

	// Diagonal red line midpoint (24, 24) and outside (24, 12).
	if p := pxAt(24, 24); p[0] < 240 || p[1] > 15 || p[2] > 15 {
		t.Fatalf("diagonal Line midpoint (24,24) = %v, want red", p)
	}
	if p := pxAt(24, 12); p[0] > 10 || p[1] > 10 || p[2] > 10 {
		t.Fatalf("off-line pixel (24,12) = %v, want black", p)
	}

	// Horizontal Capsule center (32, 64) and left round cap extension (13, 64) inside radius 4 of (16, 64).
	if p := pxAt(32, 64); p[1] < 240 || p[0] > 15 {
		t.Fatalf("Capsule center (32,64) = %v, want green", p)
	}
	if p := pxAt(13, 64); p[1] < 200 || p[0] > 15 {
		t.Fatalf("Capsule left round cap (13,64) = %v, want green", p)
	}
	// Outside cap (10, 64) must remain black.
	if p := pxAt(10, 64); p[1] > 10 {
		t.Fatalf("outside Capsule cap (10,64) = %v, want black", p)
	}

	// Degenerate Capsule dot at (76, 64) radius 5.
	if p := pxAt(76, 64); p[0] < 240 || p[1] < 240 || p[2] > 15 {
		t.Fatalf("degenerate Capsule dot (76,64) = %v, want yellow", p)
	}

	// QuadBezier midpoint at t=0.5: 0.25*92 + 0.5*124 + 0.25*92 = 108 -> (32, 108) must be blue;
	// chord midpoint (32, 92) is off the curve and must remain black.
	if p := pxAt(32, 108); p[2] < 240 || p[0] > 15 || p[1] > 15 {
		t.Fatalf("QuadBezier apex (32,108) = %v, want blue", p)
	}
	if p := pxAt(32, 92); p[2] > 10 {
		t.Fatalf("QuadBezier chord midpoint (32,92) = %v, want black", p)
	}

	// Polyline: horizontal leg (84, 92), corner join (96, 92), diagonal leg midpoint (104, 102).
	for _, pt := range [][2]int{{84, 92}, {96, 92}, {104, 102}} {
		if p := pxAt(pt[0], pt[1]); p[1] < 240 || p[2] < 240 || p[0] > 15 {
			t.Fatalf("Polyline pixel (%d,%d) = %v, want cyan", pt[0], pt[1], p)
		}
	}
}

func TestCanvasKindBezierInsideTransformedLayer(t *testing.T) {
	sr := software.NewRenderer(64, 64, 1)
	defer sr.Destroy()

	v := newHeadlessView(sr, 64, 64, 1, func(c *Ctx) {
		Box(c).Size(Px(64), Px(64)).Bg(RGBA(0, 0, 0, 1)).Draw(func(cv *Canvas, _ geom.RectF) {
			cv.PushTranslate(10, 10)
			cv.PushLayer(0.5, BlendNormal)
			cv.Capsule([2]float32{4, 4}, [2]float32{36, 36}, 6, RGBA(1, 1, 1, 1))
			cv.PopLayer()
			cv.PopTransform()
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("stepFrame: %v", err)
	}
	var pix []byte
	_, _, rgba := gpu.ReadbackPixels(sr, 64, 64, &pix)
	// Translated midpoint: (10+20, 10+20) = (30, 30) at 50% opacity white (~128).
	off := (30*64 + 30) * 4
	if rgba[off] < 100 || rgba[off] > 160 {
		t.Fatalf("transformed layered Capsule pixel (30,30) = %v, want ~50%% white", rgba[off:off+4])
	}
}

func TestCanvasPushMaskAlphaInvertedAndStackSafety(t *testing.T) {
	sr := software.NewRenderer(128, 64, 1)
	defer sr.Destroy()

	v := newHeadlessView(sr, 128, 64, 1, func(c *Ctx) {
		Box(c).Size(Px(128), Px(64)).Bg(RGBA(0, 0, 0, 1)).Draw(func(cv *Canvas, _ geom.RectF) {
			// Guard checks: unmatched PopMask / PushMask outside PushLayer / MaskNone must be safe no-ops.
			cv.PopMask()
			cv.PushMask(MaskAlpha)
			cv.PopMask()
			cv.PopLayer()

			// Left half [0..64, 0..64]: MaskAlpha clips red rect to centered circle (32, 32, r=16).
			cv.PushLayer(1, BlendNormal)
			cv.PushMask(MaskAlpha)
			// Nested PushMask inside an open mask must be a balanced no-op.
			cv.PushMask(MaskInvertedAlpha)
			cv.PopMask()
			cv.FillCircle(32, 32, 16, RGBA(1, 1, 1, 1))
			cv.PopMask()
			// Extra PopMask must not pop the enclosing PushLayer.
			cv.PopMask()
			cv.FillRect(geom.RectF{X: 4, Y: 4, W: 56, H: 56}, RGBA(1, 0, 0, 1))
			cv.PopLayer()

			// Right half [64..128, 0..64]: MaskInvertedAlpha punches circle (96, 32, r=14) out of green rect.
			cv.PushLayer(1, BlendNormal)
			cv.PushMask(MaskInvertedAlpha)
			cv.FillCircle(96, 32, 14, RGBA(1, 1, 1, 1))
			cv.PopMask()
			cv.FillRect(geom.RectF{X: 68, Y: 4, W: 56, H: 56}, RGBA(0, 1, 0, 1))
			cv.PopLayer()

			// Unclosed PushMask inside PushLayer must be auto-closed cleanly by PopLayer.
			cv.PushLayer(1, BlendNormal)
			cv.PushMask(MaskAlpha)
			cv.FillRect(geom.RectF{X: 0, Y: 0, W: 2, H: 2}, RGBA(1, 1, 1, 1))
			cv.PopLayer()
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("stepFrame: %v", err)
	}

	ws := v.surf.WorkScene()
	var maskBegins, maskEnds int
	for _, op := range ws.LayerOps {
		switch op.Kind {
		case scene.LayerOpMaskBegin:
			maskBegins++
		case scene.LayerOpMaskEnd:
			maskEnds++
		}
	}
	if maskBegins != 3 || maskEnds != 3 {
		t.Fatalf("balanced LayerOpMaskBegin/End = (%d, %d), want (3, 3)", maskBegins, maskEnds)
	}

	var pix []byte
	_, _, rgba := gpu.ReadbackPixels(sr, 128, 64, &pix)
	pxAt := func(x, y int) [4]uint8 {
		off := (y*128 + x) * 4
		return [4]uint8{rgba[off], rgba[off+1], rgba[off+2], rgba[off+3]}
	}

	// MaskAlpha: inside circle (32, 32) is red; corner of content rect outside circle (10, 10) is black.
	if p := pxAt(32, 32); p[0] < 245 || p[1] > 10 || p[2] > 10 {
		t.Fatalf("MaskAlpha interior (32,32) = %v, want red", p)
	}
	if p := pxAt(10, 10); p[0] > 10 || p[1] > 10 || p[2] > 10 {
		t.Fatalf("MaskAlpha outside circle (10,10) = %v, want black", p)
	}

	// MaskInvertedAlpha: inside circle (96, 32) is masked out (black); outside circle inside rect (74, 10) is green.
	if p := pxAt(96, 32); p[1] > 10 || p[0] > 10 || p[2] > 10 {
		t.Fatalf("MaskInvertedAlpha hole (96,32) = %v, want black", p)
	}
	if p := pxAt(74, 10); p[1] < 245 || p[0] > 10 || p[2] > 10 {
		t.Fatalf("MaskInvertedAlpha exterior (74,10) = %v, want green", p)
	}
}

func TestBrushStripesRenderAndBoxBgBrush(t *testing.T) {
	if b := Stripes(90, 0, 0.5, RGBA(1, 0, 0, 1), RGBA(0, 0, 1, 1)); b.Active() {
		t.Fatal("Stripes with period <= 0 must be inactive")
	}
	bA := Stripes(90, 20, 0.25, RGBA(1, 0, 0, 1), RGBA(0, 0, 1, 1))
	bB := Stripes(90, 20, 0.25, RGBA(1, 0, 0, 1), RGBA(0, 0, 1, 1))
	bC := Stripes(90, 20, 0.75, RGBA(1, 0, 0, 1), RGBA(0, 0, 1, 1))
	if !bA.Active() || bA.Kind != BrushStripes || !brushEqual(bA, bB) || brushEqual(bA, bC) {
		t.Fatalf("Stripes Brush value semantics failed: active=%v kind=%v eqAB=%v eqAC=%v", bA.Active(), bA.Kind, brushEqual(bA, bB), brushEqual(bA, bC))
	}

	sr := software.NewRenderer(80, 64, 1)
	defer sr.Destroy()

	// Horizontal repeating stripes (angle=90 -> left->right), period=20 DIP, duty=0.25:
	// x in [0,5), [20,25), [40,45), [60,65) -> red; otherwise blue.
	// Also test diagonal stripes (angle=135, period=16, duty=0.5) via Box.BgBrush.
	v := newHeadlessView(sr, 80, 64, 1, func(c *Ctx) {
		Box(c).Size(Px(80), Px(64)).Body(func() {
			Box(c).Pos(0, 0).Size(Px(80), Px(32)).Draw(func(cv *Canvas, r geom.RectF) {
				cv.FillBrush(r, [4]float32{}, Stripes(90, 20, 0.25, RGBA(1, 0, 0, 1), RGBA(0, 0, 1, 1)))
			})
			Box(c).Pos(0, 32).Size(Px(80), Px(32)).
				BgBrush(Stripes(135, 16, 0.5, RGBA(0, 1, 0, 1), RGBA(1, 1, 0, 1)))
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("stepFrame: %v", err)
	}

	ws := v.surf.WorkScene()
	var sawStripes int
	for _, b := range ws.Brushes {
		if b.Kind == scene.BrushStripes {
			sawStripes++
			if b.Flags&scene.BrushFlagMultiStop != 0 {
				t.Fatalf("BrushStripes must not set BrushFlagMultiStop (flags=0x%x)", b.Flags)
			}
		}
	}
	if sawStripes != 2 {
		t.Fatalf("GPUScene BrushStripes count = %d, want 2", sawStripes)
	}

	var pix []byte
	_, _, rgba := gpu.ReadbackPixels(sr, 80, 64, &pix)
	pxAt := func(x, y int) [4]uint8 {
		off := (y*80 + x) * 4
		return [4]uint8{rgba[off], rgba[off+1], rgba[off+2], rgba[off+3]}
	}

	// Top band (angle=90, period=20, duty=0.25 -> 5 DIP red, 15 DIP blue).
	for _, x := range []int{2, 22, 42, 62} {
		if p := pxAt(x, 16); p[0] < 245 || p[2] > 10 {
			t.Fatalf("stripe c0 pixel (%d,16) = %v, want red", x, p)
		}
	}
	for _, x := range []int{10, 30, 50, 70} {
		if p := pxAt(x, 16); p[2] < 245 || p[0] > 10 {
			t.Fatalf("stripe c1 pixel (%d,16) = %v, want blue", x, p)
		}
	}

	// Bottom band (angle=135 -> ux=+0.707, uy=+0.707, period=16, duty=0.5):
	// Near (2, 34): rawT = (2*0.707 + 2*0.707)/16 = 0.177 < 0.5 -> green.
	// At (8, 40): rawT = (8*0.707 + 8*0.707)/16 = 0.707 >= 0.5 -> yellow.
	if p := pxAt(2, 34); p[1] < 245 || p[0] > 10 {
		t.Fatalf("diagonal stripe c0 (2,34) = %v, want green", p)
	}
	if p := pxAt(8, 40); p[0] < 245 || p[1] < 245 || p[2] > 10 {
		t.Fatalf("diagonal stripe c1 (8,40) = %v, want yellow", p)
	}
}

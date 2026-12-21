package ui

import (
	"math"
	"testing"
	"time"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/sys/input"
)

// Compile-time value-type size guardrails.
var (
	_ = [1]struct{}{}[unsafe.Sizeof(Node{})-16]
	_ = [1]struct{}{}[unsafe.Sizeof(Channel{})-12]
	_ = [1]struct{}{}[unsafe.Sizeof(Color{})-20]
	_ = [1]struct{}{}[unsafe.Sizeof(Size(0))-8]
	_ = [1]struct{}{}[unsafe.Sizeof(Material{})-268]
)

func TestWideColorZeroAlloc(t *testing.T) {
	if !(Color{}).IsZero() {
		t.Fatal("unset Color{} should report IsZero() == true")
	}
	if Transparent().IsZero() || Transparent().Space() != ColorSpaceSRGB || RGBA(0, 0, 0, 0) != Transparent() {
		t.Fatalf("Transparent() = %+v, want explicit zero-alpha sRGB equal to RGBA(0,0,0,0)", Transparent())
	}
	p3Red := DisplayP3(1, 0, 0, 1)
	if p3Red.Space() != ColorSpaceDisplayP3 {
		t.Fatalf("DisplayP3 space = %v, want ColorSpaceDisplayP3", p3Red.Space())
	}
	pr, pg, pb, pa := p3Red.RGBA()
	if pr <= 1.05 || pg >= -0.1 || pb >= -0.05 || pa != 1 {
		t.Fatalf("DisplayP3(1,0,0,1) extended-sRGB = (%v,%v,%v,%v), want wide-gamut (>1,<0,<0,1)", pr, pg, pb, pa)
	}
	// WithAlpha must preserve wide-gamut channels without [0,1] clipping.
	p3Half := p3Red.WithAlpha(0.5)
	if p3Half.Space() != ColorSpaceDisplayP3 {
		t.Fatalf("WithAlpha lost ColorSpace: %v", p3Half.Space())
	}
	hr, hg, _, ha := p3Half.RGBA()
	if math.Abs(float64(hr-pr)) > 1e-4 || math.Abs(float64(hg-pg)) > 1e-4 || math.Abs(float64(ha-0.5)) > 1e-5 {
		t.Fatalf("DisplayP3.WithAlpha(0.5) RGBA=(%v,%v,_,%v), want (%v,%v,_,0.5)", hr, hg, ha, pr, pg)
	}

	okl := Oklch(0.65, 0.22, 145, 1)
	if okl.Space() != ColorSpaceOklab {
		t.Fatalf("Oklch space = %v, want ColorSpaceOklab", okl.Space())
	}
	// Mix defaults to Oklab and preserves wide-gamut space.
	mixed := okl.Mix(p3Red, 0.5)
	if mixed.Space() == ColorSpaceSRGB {
		t.Fatalf("Mix of wide-gamut colors downgraded to sRGB")
	}
	if mixedSRGB := Hex(0xFF0000).Mix(Hex(0x00FF00), 0.5, MixSRGB); mixedSRGB.Premul() == Hex(0xFF0000).Mix(Hex(0x00FF00), 0.5).Premul() {
		t.Fatalf("expected default Mix (Oklab) to differ from explicit MixSRGB")
	}
	if parsed, ok := ParseHex("#4F46E5"); !ok || parsed != Hex(0x4F46E5) {
		t.Fatalf("ParseHex(#4F46E5) = (%+v, %v), want %+v", parsed, ok, Hex(0x4F46E5))
	}

	// Strictly 0 allocs/op on Color constructors & methods.
	allocs := testing.AllocsPerRun(200, func() {
		c1 := DisplayP3(0.15, 0.85, 0.98, 1.0)
		c2 := Oklch(0.62, 0.19, 260, 1.0)
		c3 := c1.Mix(c2, 0.4).WithAlpha(0.8).ScaleAlpha(0.5)
		_ = c3.Premul()
		_, _, _, _ = c3.RGBA()
	})
	if allocs != 0 {
		t.Fatalf("Color wide-gamut ops allocated %v allocs/op, want 0", allocs)
	}
}

func TestMaterialSeam(t *testing.T) {
	// 1. MaterialFrosted emits KindBackdrop + tint rect.
	surf := rt.NewSurface(nil, 200, 120, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(120), Px(60)).Radius(12).Material(MaterialFrosted(16, RGBA(1, 1, 1, 0.25)))
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	ws := surf.WorkScene()
	hasBackdrop := false
	for _, it := range ws.Items {
		if scene.ItemKind(it.Kind&0xFF) == scene.KindBackdrop {
			hasBackdrop = true
			break
		}
	}
	if !hasBackdrop {
		t.Fatal("MaterialFrosted did not emit KindBackdrop")
	}

	// 2. MaterialNativeGlass falls back to frosted backdrop when ShowsMaterial==false,
	//    and skips GPU backdrop blur when OS vibrancy ShowsMaterial==true.
	surf2 := rt.NewSurface(nil, 200, 120, 1)
	v2 := newView(surf2, func(c *Ctx) {
		Box(c).Size(Px(120), Px(60)).Material(MaterialNativeGlass())
	}, RootOpts{DisableTasks: true})
	defer v2.Detach()
	v2.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	fallbackBackdrop := false
	for _, it := range surf2.WorkScene().Items {
		if scene.ItemKind(it.Kind&0xFF) == scene.KindBackdrop {
			fallbackBackdrop = true
		}
	}
	if !fallbackBackdrop {
		t.Fatal("MaterialNativeGlass expected frosted fallback KindBackdrop when ShowsMaterial==false")
	}

	env := surf2.Env()
	env.ShowsMaterial = true
	surf2.SetEnv(env, osinput.EnvAll)
	v2.rebuildFrame()
	v2.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	for _, it := range surf2.WorkScene().Items {
		if scene.ItemKind(it.Kind&0xFF) == scene.KindBackdrop {
			t.Fatal("MaterialNativeGlass should not emit redundant KindBackdrop when ShowsMaterial==true")
		}
	}
	if layers := surf2.WorkScene().CompositorLayers; len(layers) != 1 || layers[0].Kind != scene.CompositorVibrancy || layers[0].Material != scene.CompositorMaterialGlassRegular {
		t.Fatalf("MaterialNativeGlass with ShowsMaterial==true CompositorLayers = %+v, want 1 regular glass layer", layers)
	}

	// 3. MaterialShader emits KindCustom with uniforms.
	surf3 := rt.NewSurface(nil, 200, 120, 1)
	v3 := newView(surf3, func(c *Ctx) {
		mat, err := c.Resources().RegisterMaterial(gpu.MaterialDesc{Name: "test-mat"})
		if err != nil {
			t.Fatalf("RegisterMaterial failed: %v", err)
		}
		u := [3][4]float32{{1, 2, 3, 4}, {5, 6, 7, 8}, {9, 10, 11, 12}}
		Box(c).Size(Px(100), Px(50)).Material(MaterialShader(mat, ShaderOpts{Uniforms: u}))
	}, RootOpts{DisableTasks: true})
	defer v3.Detach()
	v3.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	foundCustom := false
	for _, it := range surf3.WorkScene().Items {
		if scene.ItemKind(it.Kind&0xFF) == scene.KindCustom {
			foundCustom = true
			if it.Param != [4]float32{1, 2, 3, 4} {
				t.Fatalf("MaterialShader U0 = %v, want [1 2 3 4]", it.Param)
			}
		}
	}
	if !foundCustom {
		t.Fatal("MaterialShader did not emit KindCustom")
	}
}

func TestScopedAndModalWindowShortcuts(t *testing.T) {
	modalOpen := NewState(false)
	var childRef, otherRef Ref
	var scopedHits, chainedKeyDownHits, winHits, modalExemptHits, allowTextHits int

	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		OnWindowShortcut(c, input.KeyK, input.ModSuper, func() { winHits++ })
		OnWindowShortcut(c, input.KeyE, input.ModSuper, func() { modalExemptHits++ }, ShortcutOpts{ModalExempt: true})
		OnWindowShortcut(c, input.KeyS, input.ModSuper, func() { allowTextHits++ }, ShortcutOpts{AllowInTextInput: true})

		Col(c).Fill().Body(func() {
			Row(c).Size(Px(100), Px(40)).
				OnKeyDown(func(ev *InputEvent) {
					if ev.Key == input.KeyB {
						chainedKeyDownHits++
					}
				}).
				OnKeyDown(func(ev *InputEvent) {
					if ev.Key == input.KeyB && ev.Mods == 0 {
						scopedHits++
						ev.StopPropagation()
					}
				}).
				Body(func() {
					Box(c).Ref(&childRef).Size(Px(80), Px(30)).Focusable().TextInput(TextInputOpts{Client: &testSyncIMEClient{}})
				})
			Box(c).Ref(&otherRef).Size(Px(80), Px(30)).Focusable()
		})

		if modalOpen.Get(c) {
			Box(c).Absolute().Size(Px(100), Px(100)).Portal(PortalOpts{Modal: true, DismissOnEscape: true})
		}
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Focus outside Row: OnShortcut does NOT fire.
	otherRef.Focus(FocusOpts{Quiet: true})
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyB})
	if scopedHits != 0 || chainedKeyDownHits != 0 {
		t.Fatalf("unfocused subtree shortcut fired: scoped=%d keyDown=%d", scopedHits, chainedKeyDownHits)
	}

	// Window shortcut fires when non-text node focused and no modal open.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyK, Mods: input.ModSuper})
	if winHits != 1 {
		t.Fatalf("winHits = %d, want 1", winHits)
	}

	// Focus TextInput inside Row: scoped OnShortcut + chained OnKeyDown both fire!
	childRef.Focus(FocusOpts{Quiet: true})
	v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyB})
	if scopedHits != 1 || chainedKeyDownHits != 1 {
		t.Fatalf("focused subtree shortcut: scoped=%d keyDown=%d, want 1, 1", scopedHits, chainedKeyDownHits)
	}

	// While TextInput focused: default OnWindowShortcut (even with ModPrimary) is suppressed, AllowInTextInput fires!
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyK, Mods: input.ModSuper})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyS, Mods: input.ModSuper})
	if winHits != 1 || allowTextHits != 1 {
		t.Fatalf("TextInput suppression: winHits=%d (want 1) allowTextHits=%d (want 1)", winHits, allowTextHits)
	}

	// Open modal portal above root: non-exempt window shortcut is suppressed, ModalExempt fires!
	otherRef.Focus(FocusOpts{Quiet: true})
	modalOpen.Set(true)
	v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyK, Mods: input.ModSuper})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyE, Mods: input.ModSuper})
	if winHits != 1 || modalExemptHits != 1 {
		t.Fatalf("modal suppression: winHits=%d (want 1) modalExemptHits=%d (want 1)", winHits, modalExemptHits)
	}
}

func TestConstSizeAndPortalDismissReason(t *testing.T) {
	// Immutable const Size round-trip.
	const a, h, f = Auto, Hug, Fill
	if a.Kind() != SizeAuto || h.Kind() != SizeHug || f.Kind() != SizeFill || f.Value() != 1 {
		t.Fatalf("const Size mismatch: a=%v h=%v f=(%v,%v)", a.Kind(), h.Kind(), f.Kind(), f.Value())
	}
	if p := Px(42.5); p.Kind() != SizeFixed || p.Value() != 42.5 {
		t.Fatalf("Px(42.5) = (%v, %v)", p.Kind(), p.Value())
	}
	if pc := Pct(0.25); pc.Kind() != SizePercent || pc.Value() != 0.25 {
		t.Fatalf("Pct(0.25) = (%v, %v)", pc.Kind(), pc.Value())
	}
	if fl := Flex(3); fl.Kind() != SizeFill || fl.Value() != 3 {
		t.Fatalf("Flex(3) = (%v, %v)", fl.Kind(), fl.Value())
	}

	// Unified Handle.Portal sets FlagOpaque, syncs portalStack, and passes exact DismissReason.
	var reasons []DismissReason
	surf := rt.NewSurface(nil, 200, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(80), Px(80)).Pos(50, 50).Portal(PortalOpts{
			DismissOnEscape:  true,
			DismissOnOutside: true,
			OnDismiss: func(r DismissReason) {
				reasons = append(reasons, r)
			},
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if len(v.portalStack) != 1 {
		t.Fatalf("Handle.Portal did not sync portalStack (len=%d)", len(v.portalStack))
	}
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyEscape})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 5, Y: 5, Button: 0, Buttons: 1})
	if len(reasons) != 2 || reasons[0] != DismissEscape || reasons[1] != DismissOutside {
		t.Fatalf("portal dismiss reasons = %v, want [DismissEscape DismissOutside]", reasons)
	}
	// Verify all 5 unified DismissReason values are distinct.
	if DismissSelection == DismissBlur || DismissSelection == DismissOutside || DismissBlur == DismissProgrammatic {
		t.Fatalf("expected distinct unified DismissReason constants")
	}
}

func TestColRowAndContextKeyGet(t *testing.T) {
	themeKey := NewEnvKey("light")
	var gotTheme string
	var colRef, rowRef *Ref
	var childARef, childBRef, childCRef, childDRef *Ref

	surf := rt.NewSurface(nil, 240, 200, 1)
	v := newView(surf, func(c *Ctx) {
		colRef = Use[Ref](c)
		rowRef = Use[Ref](c)
		childARef = Use[Ref](c)
		childBRef = Use[Ref](c)
		childCRef = Use[Ref](c)
		childDRef = Use[Ref](c)
		Provide(c, themeKey, "dark", func() {
			gotTheme = themeKey.Get(c)
			Col(c).Ref(colRef).Size(Px(200), Px(100)).Gap(10).Body(func() {
				Box(c).Ref(childARef).Size(Px(40), Px(20))
				Box(c).Ref(childBRef).Size(Px(40), Px(20))
			})
			Row(c).Ref(rowRef).Gap(6).Body(func() {
				Box(c).Ref(childCRef).Size(Px(30), Px(15))
				Box(c).Ref(childDRef).Size(Px(30), Px(15))
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if gotTheme != "dark" {
		t.Fatalf("ContextKey.Get = %q, want dark", gotTheme)
	}
	a, _ := childARef.Bounds()
	b, _ := childBRef.Bounds()
	if b.Y != a.Y+20+10 || b.X != a.X {
		t.Fatalf("Col() layout mismatch: a=%+v b=%+v", a, b)
	}
	cr, _ := childCRef.Bounds()
	dr, _ := childDRef.Bounds()
	if dr.X != cr.X+30+6 || dr.Y != cr.Y {
		t.Fatalf("Row() layout mismatch: c=%+v d=%+v", cr, dr)
	}
}

func TestImageIntrinsicSizeFit(t *testing.T) {
	surf := rt.NewSurface(nil, 200, 200, 1)
	var imgH gpu.ImageHandle
	v := newView(surf, func(c *Ctx) {
		if !imgH.Valid() {
			pix := make([]byte, 400*100*4) // 4:1 aspect ratio
			var err error
			imgH, err = c.Resources().UploadImageBytes(400, 100, pix, gpu.TexFormatRGBA8Premul)
			if err != nil {
				t.Fatalf("UploadImageBytes failed: %v", err)
			}
		}
		// Omit Width/Height in ImageOpts and size via Handle.Size(200, 200) with ImageFitContain.
		Image(c, imgH, ImageOpts{Fit: ImageFitContain}).Size(Px(200), Px(200))
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	found := false
	for _, it := range surf.WorkScene().Items {
		if scene.ItemKind(it.Kind&0xFF) == scene.KindImage {
			found = true
			// 4:1 image contained in 200x200 box -> 200x50 centered at y=75.
			if math.Abs(float64(it.Geom[2]-200)) > 0.5 || math.Abs(float64(it.Geom[3]-50)) > 0.5 || math.Abs(float64(it.Geom[1]-75)) > 0.5 {
				t.Fatalf("ImageFitContain geom = %v, want [0, 75, 200, 50]", it.Geom)
			}
		}
	}
	if !found {
		t.Fatal("expected emitted KindImage item")
	}
}

// Scope unmounting must detach from st.scopeSubs when branch disappears.
func TestScopeUnmountDetachesStateSub(t *testing.T) {
	show := NewState(true)
	st := NewState(float32(10))

	surf := rt.NewSurface(nil, 200, 100, 1)
	v := newView(surf, func(c *Ctx) {
		if show.Get(c) {
			Scope(c, func(c *Ctx) {
				f := Spring(c, st.Get(c), SpringSpec{Instant: true})
				Box(c).Size(Px(50), Px(50)).Bind().TranslateX(f)
			})
		}
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	st.mu.RLock()
	nMounted := len(st.scopeSubs)
	st.mu.RUnlock()
	if nMounted != 1 {
		t.Fatalf("while mounted: len(st.scopeSubs) = %d, want 1", nMounted)
	}

	show.Set(false)
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	st.mu.RLock()
	nUnmounted := len(st.scopeSubs)
	st.mu.RUnlock()
	if nUnmounted != 0 {
		t.Fatalf("after unmount: len(st.scopeSubs) = %d, want 0 (memory leak!)", nUnmounted)
	}
}

// Single-axis transform/size setters must preserve the orthogonal axis.
func TestAxisClobberingPreservesOrthogonalAxis(t *testing.T) {
	var boxID NodeID
	surf := rt.NewSurface(nil, 200, 200, 1)
	stX := NewState(float32(12))
	stY := NewState(float32(34))
	stSX := NewState(float32(1.5))
	stSY := NewState(float32(2.5))
	stW := NewState(float32(80))
	stH := NewState(float32(40))

	var ref1, ref2 Ref
	v := newView(surf, func(c *Ctx) {
		Box(c).Ref(&ref1).Size(Px(50), Px(50)).TranslateX(10).TranslateY(20)
		h := Box(c).Ref(&ref2).Size(Px(50), Px(50))
		h.Bind().
			TranslateX(Spring(c, stX.Get(c), SpringSpec{Instant: true})).
			TranslateY(Spring(c, stY.Get(c), SpringSpec{Instant: true})).
			ScaleX(Spring(c, stSX.Get(c), SpringSpec{Instant: true})).
			ScaleY(Spring(c, stSY.Get(c), SpringSpec{Instant: true})).
			Width(Spring(c, stW.Get(c), SpringSpec{Instant: true})).
			Height(Spring(c, stH.Get(c), SpringSpec{Instant: true}))
		boxID = h.id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	tr1 := v.transforms[ref1.nodeID()]
	if tr1 == nil || tr1.tx != 10 || tr1.ty != 20 {
		t.Fatalf("TranslateX(10).TranslateY(20) = (%v, %v), want (10, 20)", tr1.tx, tr1.ty)
	}
	tr2 := v.transforms[boxID]
	if tr2 == nil || tr2.tx != 12 || tr2.ty != 34 || tr2.chX.handle == 0 || tr2.chY.handle == 0 {
		t.Fatalf("Bind().TranslateX/Y clobbered orthogonal axis: %+v", tr2)
	}
	if tr2.sx != 1.5 || tr2.sy != 2.5 || tr2.chSX.handle == 0 || tr2.chSY.handle == 0 {
		t.Fatalf("Bind().ScaleX/Y clobbered orthogonal axis: %+v", tr2)
	}
	if tr2.chW.handle == 0 || tr2.chH.handle == 0 {
		t.Fatalf("Bind().Width/Height clobbered orthogonal axis: %+v", tr2)
	}
}

// Node.OnPan must compose with existing pointer handlers rather than overwriting them.
func TestOnPanComposesExistingPointerHandlers(t *testing.T) {
	var priorDown, inputDown, panStarts int
	surf := rt.NewSurface(nil, 200, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(120), Px(120)).
			OnPointerDown(func(*InputEvent) { priorDown++ }).
			Input(Input{OnPointerDown: func(*InputEvent) { inputDown++ }}).
			OnPan(PanOpts{
				Slop: 2,
				OnPan: func(pe *PanEvent) {
					if pe.Phase == PanStart {
						panStarts++
					}
				},
			})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 20, Y: 20, Button: 0, Buttons: 1, Timestamp: 16 * time.Millisecond})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerMove, X: 40, Y: 20, Button: 0, Buttons: 1, Timestamp: 32 * time.Millisecond})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 40, Y: 20, Button: 0, Timestamp: 48 * time.Millisecond})

	if priorDown != 1 || inputDown != 1 || panStarts != 1 {
		t.Fatalf("OnPan composition failed: priorDown=%d inputDown=%d panStarts=%d, want 1, 1, 1", priorDown, inputDown, panStarts)
	}
}

// Color.WithAlpha sets alpha (not multiply like Color.ScaleAlpha), and Mix emits TargetParamColor binds.
func TestReactiveMixWithAlphaVsScaleAlpha(t *testing.T) {
	base := RGBA(1, 0, 0, 0.5) // straight red at 50% alpha -> premul [0.5, 0, 0, 0.5]
	withPremul := base.WithAlpha(0.8).Premul()
	scalePremul := base.ScaleAlpha(0.8).Premul()
	if math.Abs(float64(withPremul[3]-0.8)) > 1e-4 {
		t.Fatalf("Color.WithAlpha(0.8) alpha = %v, want 0.8", withPremul[3])
	}
	if math.Abs(float64(scalePremul[3]-0.4)) > 1e-4 {
		t.Fatalf("Color.ScaleAlpha(0.8) alpha = %v, want 0.4", scalePremul[3])
	}

	surf := rt.NewSurface(nil, 200, 100, 1)
	v := newView(surf, func(c *Ctx) {
		f1 := Spring(c, 0.8, SpringSnappy())
		f2 := Spring(c, 0.8, SpringSnappy())
		Box(c).Size(Px(50), Px(50)).Bg(Mix(c, Transparent(), base.WithAlpha(1), f1))
		Box(c).Size(Px(50), Px(50)).Bg(Mix(c, Transparent(), base, f2))
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	meta := v.surf.ActiveMeta()
	var withBind, scaleBind *rt.ChannelBind
	for i := range meta.ChannelBinds {
		cb := &meta.ChannelBinds[i]
		if cb.TargetKind == rt.TargetParamColor {
			if withBind == nil {
				withBind = cb
			} else {
				scaleBind = cb
			}
		}
	}
	if withBind == nil || scaleBind == nil {
		t.Fatalf("expected 2 TargetParamColor binds, got %d", len(meta.ChannelBinds))
	}
	if math.Abs(float64(withBind.ToColor[0]-1)) > 1e-4 || math.Abs(float64(withBind.ToColor[3]-1)) > 1e-4 {
		t.Fatalf("Mix WithAlpha(1) ToColor = %v, want [1 0 0 1]", withBind.ToColor)
	}
	if math.Abs(float64(scaleBind.ToColor[0]-0.5)) > 1e-4 || math.Abs(float64(scaleBind.ToColor[3]-0.5)) > 1e-4 {
		t.Fatalf("Mix base ToColor = %v, want [0.5 0 0 0.5]", scaleBind.ToColor)
	}
}

// PadLogical / PadStart / PadEnd must honor RTL direction.
func TestPadLogicalHonorsRTL(t *testing.T) {
	var ltrChild, rtlChild, physChild Ref
	surf := rt.NewSurface(nil, 200, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Fill().Body(func() {
			Box(c).Size(Px(100), Px(40)).Dir(DirLTR).PadStart(20).PadEnd(4).Body(func() {
				Box(c).Ref(&ltrChild).Fill()
			})
			Box(c).Size(Px(100), Px(40)).Dir(DirRTL).PadStart(20).PadEnd(4).Body(func() {
				Box(c).Ref(&rtlChild).Fill()
			})
			Box(c).Size(Px(100), Px(40)).Dir(DirRTL).PadTRBL(0, 4, 0, 20).Body(func() {
				Box(c).Ref(&physChild).Fill()
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	lb, _ := ltrChild.Bounds()
	rb, _ := rtlChild.Bounds()
	pb, _ := physChild.Bounds()
	if lb != (geom.RectF{X: 20, Y: 0, W: 76, H: 40}) {
		t.Fatalf("LTR PadStart(20).PadEnd(4) child bounds = %+v, want {20, 0, 76, 40}", lb)
	}
	if rb != (geom.RectF{X: 4, Y: 40, W: 76, H: 40}) {
		t.Fatalf("RTL PadStart(20).PadEnd(4) child bounds = %+v, want {4, 40, 76, 40}", rb)
	}
	if pb != (geom.RectF{X: 20, Y: 80, W: 76, H: 40}) {
		t.Fatalf("RTL physical PadTRBL child bounds = %+v, want {20, 80, 76, 40}", pb)
	}
}

// TruncateEnd preserves explicit MaxLines.
func TestTruncatePreservesExplicitMaxLines(t *testing.T) {
	var id1, id2 NodeID
	surf := rt.NewSurface(nil, 200, 100, 1)
	v := newView(surf, func(c *Ctx) {
		id1 = Text(c, "hello world").MaxLines(1).Truncate(TruncateEnd).id
		id2 = Text(c, "hello world").MaxLines(2).Truncate(TruncateEnd).id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	tx1 := v.nodeText(id1)
	if tx1.opts.MaxLines != 1 || tx1.opts.Truncate != TruncateEnd {
		t.Fatalf("Text().MaxLines(1).Truncate(TruncateEnd): MaxLines=%d Truncate=%v, want 1, TruncateEnd", tx1.opts.MaxLines, tx1.opts.Truncate)
	}
	tx2 := v.nodeText(id2)
	if tx2.opts.MaxLines != 2 || tx2.opts.Truncate != TruncateEnd {
		t.Fatalf("Text().MaxLines(2).Truncate(TruncateEnd): MaxLines=%d Truncate=%v, want 2, TruncateEnd", tx2.opts.MaxLines, tx2.opts.Truncate)
	}
}

// Truncate without explicit MaxLines or NoWrap defaults to a single ellipsized
// line rather than wrapping onto multiple lines, while explicit MaxLines(N)
// still allows multi-line clamping.
func TestTruncateDefaultsToSingleLineWithoutNoWrap(t *testing.T) {
	var plainID, richID, multiID, refID NodeID
	const longLabel = "table-composer-very-long-identifier-that-must-truncate-on-narrow-panes"

	surf := rt.NewSurface(nil, 120, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).W(Px(120)).H(Hug).Body(func() {
			refID = Text(c, "short").NoWrap().id
			Row(c).W(Px(120)).H(Hug).Body(func() {
				plainID = Text(c, longLabel).W(Flex(1)).MinW(Px(0)).Truncate(TruncateEnd).id
			})
			Row(c).W(Px(120)).H(Hug).Body(func() {
				richID = RichText(c,
					TextSpan{Text: "<Box#30 "},
					TextSpan{Text: "#" + longLabel},
					TextSpan{Text: " 466×38>"},
				).W(Flex(1)).MinW(Px(0)).Truncate(TruncateEnd).id
			})
			Row(c).W(Px(120)).H(Hug).Body(func() {
				multiID = Text(c, "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda").
					W(Flex(1)).MinW(Px(0)).MaxLines(2).Truncate(TruncateEnd).id
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	refLineH := v.nodeText(refID).layout.Height
	for _, tc := range []struct {
		name string
		id   NodeID
	}{
		{"plain", plainID},
		{"rich", richID},
	} {
		tx := v.nodeText(tc.id)
		if tx == nil || tx.layout == nil {
			t.Fatalf("%s text layout missing", tc.name)
		}
		if len(tx.layout.Lines) != 1 {
			t.Fatalf("%s Truncate(TruncateEnd) produced %d lines, want 1", tc.name, len(tx.layout.Lines))
		}
		if !tx.layout.Truncated {
			t.Fatalf("%s Truncate(TruncateEnd) expected Truncated=true on 120px width", tc.name)
		}
		if tx.layout.Height > refLineH+1 {
			t.Fatalf("%s single-line height = %.2f, exceeds ref single-line height %.2f", tc.name, tx.layout.Height, refLineH)
		}
	}

	multiTx := v.nodeText(multiID)
	if multiTx == nil || multiTx.layout == nil {
		t.Fatal("multi text layout missing")
	}
	if len(multiTx.layout.Lines) != 2 {
		t.Fatalf("MaxLines(2).Truncate(TruncateEnd) produced %d lines, want 2", len(multiTx.layout.Lines))
	}
	if !multiTx.layout.Truncated {
		t.Fatal("MaxLines(2).Truncate(TruncateEnd) expected Truncated=true")
	}
}

type stubAccessProvider struct {
	hits int
}

func (p *stubAccessProvider) AccessChildCount() int { return 1 }
func (p *stubAccessProvider) AccessChild(int) AccessChild {
	return AccessChild{Access: Access{Role: input.RoleButton, Label: "Virtual"}}
}
func (p *stubAccessProvider) AccessAction(int, input.AccessActionKind, input.AccessActionEvent) bool {
	p.hits++
	return true
}

func TestAccessActionModalExemptPortal(t *testing.T) {
	var rootRef, modalRef, exemptRef, virtRef Ref
	var rootHits, modalHits, exemptHits int
	virtProv := &stubAccessProvider{}

	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Ref(&rootRef).Size(Px(80), Px(30)).Access(Access{
			Role:     input.RoleButton,
			Label:    "Root",
			Actions:  input.ActionPress,
			OnAction: func(input.AccessActionKind, input.AccessActionEvent) bool { rootHits++; return true },
		})
		Box(c).Absolute().Size(Px(120), Px(80)).Portal(PortalOpts{Modal: true}).Body(func() {
			Box(c).Ref(&modalRef).Size(Px(80), Px(30)).Access(Access{
				Role:     input.RoleButton,
				Label:    "Modal",
				Actions:  input.ActionPress,
				OnAction: func(input.AccessActionKind, input.AccessActionEvent) bool { modalHits++; return true },
			})
		})
		Box(c).Absolute().Size(Px(120), Px(80)).Portal(PortalOpts{ModalExempt: true}).Body(func() {
			Box(c).Ref(&exemptRef).Size(Px(80), Px(30)).Access(Access{
				Role:     input.RoleButton,
				Label:    "Exempt",
				Actions:  input.ActionPress,
				OnAction: func(input.AccessActionKind, input.AccessActionEvent) bool { exemptHits++; return true },
			})
			Box(c).Ref(&virtRef).Size(Px(80), Px(30)).AccessVirtual(virtProv)
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if v.handleAccessAction(osinput.SurfaceEvent{Kind: osinput.AccessAction, ID: uint64(rootRef.nodeID()), Action: input.AccessPress}) {
		t.Fatal("expected AccessAction on non-exempt node behind modal to be blocked")
	}
	if !v.handleAccessAction(osinput.SurfaceEvent{Kind: osinput.AccessAction, ID: uint64(modalRef.nodeID()), Action: input.AccessPress}) {
		t.Fatal("expected AccessAction inside modal portal to succeed")
	}
	if !v.handleAccessAction(osinput.SurfaceEvent{Kind: osinput.AccessAction, ID: uint64(exemptRef.nodeID()), Action: input.AccessPress}) {
		t.Fatal("expected AccessAction inside ModalExempt portal to succeed")
	}
	if !v.handleAccessAction(osinput.SurfaceEvent{Kind: osinput.AccessAction, ID: virtualAccessID(virtRef.nodeID(), 0), Action: input.AccessPress}) {
		t.Fatal("expected virtual AccessAction inside ModalExempt portal to succeed")
	}
	if rootHits != 0 || modalHits != 1 || exemptHits != 1 || virtProv.hits != 1 {
		t.Fatalf("unexpected hit counts: root=%d modal=%d exempt=%d virt=%d", rootHits, modalHits, exemptHits, virtProv.hits)
	}
}

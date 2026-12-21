package ui

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
)

func mustParseTestSVG(t *testing.T, src string) *svg.Doc {
	t.Helper()
	doc, err := svg.Parse([]byte(src))
	if err != nil {
		t.Fatalf("svg.Parse failed: %v", err)
	}
	return doc
}

func samplePixelRGBA(sr *software.Renderer, w, x, y int) (r, g, b, a uint8) {
	pix := sr.Pixels()
	off := (y*w + x) * 4
	return pix[off], pix[off+1], pix[off+2], pix[off+3]
}

func resolvedSceneItemColor(ws *scene.GPUScene, it scene.Item) [4]float32 {
	_, pid, _ := scene.UnpackItemKind(it.Kind)
	_, fl := scene.UnpackXFFlags(it.XFFlags)
	if fl&scene.FlagParamColor != 0 && pid > 0 && int(pid) < len(ws.Params) {
		return ws.Params[pid].Color
	}
	return it.Color0
}

func TestSVGSteadyRebuildZeroAllocs(t *testing.T) {
	docA := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M4 12H20" fill="none" stroke="currentColor" stroke-width="2"/></svg>`)
	docB := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M12 4V20" fill="none" stroke="currentColor" stroke-width="2"/></svg>`)

	tick := NewState(0)
	swap := NewState(false)
	surf := rt.NewSurface(nil, 240, 120, 1)
	var firstSVG NodeID

	v := newView(surf, func(c *Ctx) {
		Provide(c, EnvFg(), Hex(0x38BDF8), func() {
			Scope(c, func(sc *Ctx) {
				_ = tick.Get(sc)
				doc := docA
				sw := float32(1.5)
				if swap.Get(sc) {
					doc = docB
					sw = 2.0
				}
				Row(sc).Body(func() {
					for i := range 8 {
						n := SVG(sc, doc, SVGOpts{Width: 24, Height: 24, StrokeWidth: sw})
						if i == 0 {
							firstSVG = n.id
						}
					}
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)
	if v.svgEmitCount == 0 || firstSVG == 0 {
		t.Fatalf("expected initial frame to emit SVG curves (emitCount=%d id=%d)", v.svgEmitCount, firstSVG)
	}
	// Warm one steady-state frame so CurveTable / encoder scratch buffers are sized.
	tick.Set(1)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)

	// Verify steady-state rebuild does NOT mark the SVG node dirty for emit.
	tick.Set(2)
	v.buildDirty()
	if dirty := v.hdr(firstSVG).Dirty; dirty&nodeDirtySubtreeEmit != 0 {
		t.Fatalf("steady-state ui.SVG rebuild marked nodeDirtySubtreeEmit (dirty=%#x)", dirty)
	}
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)

	step := 2
	allocsSteady := testing.AllocsPerRun(50, func() {
		step++
		tick.Set(step)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	})
	if allocsSteady != 0 {
		t.Fatalf("steady-state ui.SVG rebuild + stepFrame allocs = %v, want 0", allocsSteady)
	}

	// Mutating doc/opts in place must mark nodeDirtySubtreeEmit and allocate 0 bytes on rebuild.
	swap.Set(true)
	v.buildDirty()
	if dirty := v.hdr(firstSVG).Dirty; dirty&nodeDirtySubtreeEmit == 0 {
		t.Fatalf("changed ui.SVG did not mark nodeDirtySubtreeEmit (dirty=%#x)", dirty)
	}
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)

	allocsUpdate := testing.AllocsPerRun(50, func() {
		step++
		swap.Set(step%2 == 1)
		v.rebuildFrame()
	})
	if allocsUpdate != 0 {
		t.Fatalf("in-place ui.SVG update allocs = %v, want 0", allocsUpdate)
	}

	// Verify doc -> nil -> doc clears sparse SVG state cleanly and re-mounts.
	showDoc := NewState(true)
	surf2 := rt.NewSurface(nil, 64, 64, 1)
	var svgID2 NodeID
	v2 := newView(surf2, func(c *Ctx) {
		var d *svg.Doc
		if showDoc.Get(c) {
			d = docA
		}
		svgID2 = SVG(c, d, SVGOpts{Width: 24, Height: 24, Alt: "icon", TestID: "ic"}).id
	}, RootOpts{DisableTasks: true})
	defer v2.Detach()
	_, _ = v2.stepFrame(0, 0)
	if v2.svgs[svgID2] == nil {
		t.Fatal("expected svgs entry when doc != nil")
	}
	showDoc.Set(false)
	_, _ = v2.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if v2.svgs[svgID2] != nil {
		t.Fatal("expected svgs entry to be cleared when doc becomes nil")
	}
	showDoc.Set(true)
	_, _ = v2.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if v2.svgs[svgID2] == nil || v2.svgs[svgID2].doc != docA {
		t.Fatal("expected svgs entry to re-mount when doc becomes non-nil again")
	}
}

func TestSVGEnvFgAndFgCascade(t *testing.T) {
	monoDoc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 20"><rect x="0" y="0" width="20" height="20" fill="currentColor"/></svg>`)
	multiDoc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 20"><rect x="0" y="0" width="10" height="20" fill="currentColor"/><rect x="10" y="0" width="10" height="20" fill="#00FF00"/></svg>`)

	envRed := Hex(0xFF0000)
	envCyan := Hex(0x00FFFF)
	overrideBlue := Hex(0x0000FF)
	explicitMagenta := Hex(0xFF00FF)
	tintYellow := Hex(0xFFFF00)

	envCol := NewState(envRed)

	sr := software.NewRenderer(120, 20, 1)
	surf := rt.NewSurface(sr, 120, 20, 1)
	v := newView(surf, func(c *Ctx) {
		Row(c).Body(func() {
			// Slot 0 [0..20): no EnvFg, no Fg, no opts -> backward-compatible black.
			SVG(c, monoDoc, SVGOpts{Width: 20, Height: 20})

			Provide(c, EnvFg(), envCol.Get(c), func() {
				// Slot 1 [20..40): inherits EnvFg inside a Memo (auto-subscribed to EnvFg).
				Memo(c, struct{}{}, func(mc *Ctx, _ struct{}) {
					SVG(mc, monoDoc, SVGOpts{Width: 20, Height: 20})
				})
				// Slot 2 [40..60): .Fg() overrides EnvFg.
				SVG(c, monoDoc, SVGOpts{Width: 20, Height: 20}).Fg(overrideBlue)
				// Slot 3 [60..80): explicit opts.CurrentColor overrides EnvFg and .Fg().
				SVG(c, monoDoc, SVGOpts{Width: 20, Height: 20, CurrentColor: explicitMagenta}).Fg(overrideBlue)
				// Slot 4 [80..100): multi-color SVG uses EnvFg for currentColor half, preserves #00FF00 half.
				SVG(c, multiDoc, SVGOpts{Width: 20, Height: 20})
				// Slot 5 [100..120): explicit opts.Tint overrides all paints (both halves).
				SVG(c, multiDoc, SVGOpts{Width: 20, Height: 20, Tint: tintYellow})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(0, 0)

	// Slot 0: default black (opaque).
	r, g, b, a := samplePixelRGBA(sr, 120, 10, 10)
	if r > 5 || g > 5 || b > 5 || a < 250 {
		t.Fatalf("slot 0 (default black) = (%d,%d,%d,%d), want ~(0,0,0,255)", r, g, b, a)
	}
	// Slot 1: inherited EnvFg red.
	r, g, b, a = samplePixelRGBA(sr, 120, 30, 10)
	if r < 240 || g > 10 || b > 10 || a < 250 {
		t.Fatalf("slot 1 (EnvFg red) = (%d,%d,%d,%d), want ~(255,0,0,255)", r, g, b, a)
	}
	// Slot 2: .Fg(overrideBlue).
	r, g, b, a = samplePixelRGBA(sr, 120, 50, 10)
	if r > 10 || g > 10 || b < 240 || a < 250 {
		t.Fatalf("slot 2 (.Fg blue) = (%d,%d,%d,%d), want ~(0,0,255,255)", r, g, b, a)
	}
	// Slot 3: explicit opts.CurrentColor magenta.
	r, g, b, a = samplePixelRGBA(sr, 120, 70, 10)
	if r < 240 || g > 10 || b < 240 || a < 250 {
		t.Fatalf("slot 3 (opts.CurrentColor magenta) = (%d,%d,%d,%d), want ~(255,0,255,255)", r, g, b, a)
	}
	// Slot 4 left: multi-color currentColor half = EnvFg red; right: explicit #00FF00 preserved.
	r, g, b, a = samplePixelRGBA(sr, 120, 85, 10)
	if r < 240 || g > 10 || b > 10 || a < 250 {
		t.Fatalf("slot 4 left (multi currentColor) = (%d,%d,%d,%d), want ~(255,0,0,255)", r, g, b, a)
	}
	r, g, b, a = samplePixelRGBA(sr, 120, 95, 10)
	if r > 10 || g < 240 || b > 10 || a < 250 {
		t.Fatalf("slot 4 right (multi explicit green) = (%d,%d,%d,%d), want ~(0,255,0,255)", r, g, b, a)
	}
	// Slot 5: opts.Tint yellow overrides both halves.
	r, g, b, a = samplePixelRGBA(sr, 120, 105, 10)
	if r < 240 || g < 240 || b > 10 || a < 250 {
		t.Fatalf("slot 5 left (opts.Tint yellow) = (%d,%d,%d,%d), want ~(255,255,0,255)", r, g, b, a)
	}
	r, g, b, a = samplePixelRGBA(sr, 120, 115, 10)
	if r < 240 || g < 240 || b > 10 || a < 250 {
		t.Fatalf("slot 5 right (opts.Tint yellow) = (%d,%d,%d,%d), want ~(255,255,0,255)", r, g, b, a)
	}

	// Reactive EnvFg change updates Slot 1 (inside Memo!) and Slot 4 left, without disturbing overrides.
	envCol.Set(envCyan)
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	r, g, b, a = samplePixelRGBA(sr, 120, 30, 10)
	if r > 10 || g < 240 || b < 240 || a < 250 {
		t.Fatalf("slot 1 after EnvFg->cyan = (%d,%d,%d,%d), want ~(0,255,255,255)", r, g, b, a)
	}
	r, g, b, a = samplePixelRGBA(sr, 120, 85, 10)
	if r > 10 || g < 240 || b < 240 || a < 250 {
		t.Fatalf("slot 4 left after EnvFg->cyan = (%d,%d,%d,%d), want ~(0,255,255,255)", r, g, b, a)
	}
	r, g, b, a = samplePixelRGBA(sr, 120, 95, 10)
	if r > 10 || g < 240 || b > 10 || a < 250 {
		t.Fatalf("slot 4 right after EnvFg->cyan = (%d,%d,%d,%d), want ~(0,255,0,255)", r, g, b, a)
	}
	r, g, b, a = samplePixelRGBA(sr, 120, 70, 10)
	if r < 240 || g > 10 || b < 240 || a < 250 {
		t.Fatalf("slot 3 after EnvFg->cyan = (%d,%d,%d,%d), want ~(255,0,255,255)", r, g, b, a)
	}
}

func TestSVGInteractiveFgAndAnimate(t *testing.T) {
	monoDoc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="0" y="0" width="24" height="24" fill="currentColor"/></svg>`)

	t.Run("InteractiveHoverAndPressZeroRebuild", func(t *testing.T) {
		sr := software.NewRenderer(64, 64, 1)
		surf := rt.NewSurface(sr, 64, 64, 1)
		builds := 0
		baseBlue := Hex(0x0000FF)
		hoverGreen := Hex(0x00FF00)
		pressRed := Hex(0xFF0000)

		v := newView(surf, func(c *Ctx) {
			builds++
			Provide(c, EnvFg(), baseBlue, func() {
				SVG(c, monoDoc, SVGOpts{Width: 32, Height: 32}).
					OnClick(func(*InputEvent) {}).
					Interactive(Interactive{
						Hover:  Visual{}.Fg(hoverGreen),
						Press:  Visual{}.Fg(pressRed),
						Spring: SpringSpec{Stiffness: 900, Damping: 60, Mass: 1},
					})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		initialBuilds := builds

		r, g, b, a := samplePixelRGBA(sr, 64, 16, 16)
		if r > 10 || g > 10 || b < 240 || a < 250 {
			t.Fatalf("base pixel = (%d,%d,%d,%d), want blue", r, g, b, a)
		}

		// Verify L1 TargetParamColor binds exist on the SVG item slot.
		meta := surf.ActiveMeta()
		paramBinds := 0
		for _, cb := range meta.ChannelBinds {
			if cb.TargetKind == rt.TargetParamColor {
				paramBinds++
			}
		}
		if paramBinds < 2 {
			t.Fatalf("expected >= 2 TargetParamColor binds (Hover+Press) on SVG, got %d", paramBinds)
		}

		stepMany := func(n int) {
			for range n {
				now += 8 * time.Millisecond
				_, _ = v.stepFrame(8*time.Millisecond, now)
			}
		}

		// Hover -> green with 0 L2 rebuilds!
		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 16, Y: 16}, now+8*time.Millisecond)
		stepMany(35)
		r, g, b, a = samplePixelRGBA(sr, 64, 16, 16)
		if g < 220 || b > 40 || r > 40 || a < 250 {
			t.Fatalf("hovered pixel = (%d,%d,%d,%d), want green", r, g, b, a)
		}
		if builds != initialBuilds {
			t.Fatalf("expected 0 L2 rebuilds on SVG hover, got %d -> %d", initialBuilds, builds)
		}

		// Press -> red with 0 L2 rebuilds!
		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 16, Y: 16, Button: 0, Buttons: 1}, now+8*time.Millisecond)
		stepMany(35)
		r, g, b, a = samplePixelRGBA(sr, 64, 16, 16)
		if r < 220 || g > 40 || b > 40 || a < 250 {
			t.Fatalf("pressed pixel = (%d,%d,%d,%d), want red", r, g, b, a)
		}
		if builds != initialBuilds {
			t.Fatalf("expected 0 L2 rebuilds on SVG press, got %d -> %d", initialBuilds, builds)
		}

		// Release + Leave -> back to baseBlue with 0 idle leases and 0 rebuilds!
		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 16, Y: 16, Button: 0, Buttons: 0}, now+8*time.Millisecond)
		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 56, Y: 56}, now+16*time.Millisecond)
		stepMany(50)
		r, g, b, a = samplePixelRGBA(sr, 64, 16, 16)
		if b < 220 || r > 40 || g > 40 || a < 250 {
			t.Fatalf("unhovered pixel = (%d,%d,%d,%d), want blue", r, g, b, a)
		}
		if got := surf.ChannelBank().ActiveInteractiveLeaseCount(); got != 0 {
			t.Fatalf("expected 0 active interactive leases after leave settle, got %d", got)
		}
		if builds != initialBuilds {
			t.Fatalf("expected 0 L2 rebuilds across hover/press/leave, got %d -> %d", initialBuilds, builds)
		}
	})

	t.Run("ParentHoverChannelViaEnvFgMixZeroRebuild", func(t *testing.T) {
		sr := software.NewRenderer(64, 64, 1)
		surf := rt.NewSurface(sr, 64, 64, 1)
		builds := 0
		baseBlue := Hex(0x0000FF)
		hoverGreen := Hex(0x00FF00)

		v := newView(surf, func(c *Ctx) {
			builds++
			btn := Box(c).Size(Px(40), Px(40))
			hv := btn.HoverChannel(SpringSpec{Instant: true})
			btn.Body(func() {
				Provide(c, EnvFg(), Mix(c, baseBlue, hoverGreen, hv), func() {
					SVG(c, monoDoc, SVGOpts{Width: 32, Height: 32})
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		initialBuilds := builds

		r, g, b, _ := samplePixelRGBA(sr, 64, 16, 16)
		if b < 240 || g > 10 || r > 10 {
			t.Fatalf("initial button SVG pixel = (%d,%d,%d), want blue", r, g, b)
		}

		// Hover the parent button outside the 32x32 icon (at 36, 36) -> icon turns green with 0 L2 rebuilds!
		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 36, Y: 36}, now+8*time.Millisecond)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		r, g, b, _ = samplePixelRGBA(sr, 64, 16, 16)
		if g < 220 || b > 40 || r > 40 {
			t.Fatalf("parent-hovered SVG pixel = (%d,%d,%d), want green", r, g, b)
		}
		if builds != initialBuilds {
			t.Fatalf("expected 0 L2 rebuilds on parent HoverChannel->EnvFg(Mix), got %d -> %d", initialBuilds, builds)
		}
	})

	t.Run("AnimateFgTransitionZeroRebuildInFlight", func(t *testing.T) {
		active := NewState(false)
		builds := 0
		surf := rt.NewSurface(nil, 100, 100, 1)
		tr := TransitionSpec{Duration: 120 * time.Millisecond}

		v := newView(surf, func(c *Ctx) {
			builds++
			fg := RGBA(0.1, 0.1, 0.9, 1)
			if active.Get(c) {
				fg = RGBA(0.9, 0.1, 0.1, 1)
			}
			Key(c, "icon", func() {
				SVG(c, monoDoc, SVGOpts{Width: 24, Height: 24}).Fg(fg).Animate(Anim{Transition: &tr})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		active.Set(true)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		buildsAfterCommit := builds

		now += 40 * time.Millisecond
		_, _ = v.stepFrame(40*time.Millisecond, now)
		ws := surf.WorkScene()
		foundCurve := false
		for _, it := range ws.Items {
			k, _, _ := scene.UnpackItemKind(it.Kind)
			if k == scene.KindCurve {
				foundCurve = true
				col := resolvedSceneItemColor(ws, it)
				if col[0] <= 0.15 || col[0] >= 0.85 {
					t.Fatalf("expected mid-transition SVG Fg.R in (0.15, 0.85), got %v", col[0])
				}
				break
			}
		}
		if !foundCurve {
			t.Fatal("expected KindCurve item for animated SVG")
		}
		for range 20 {
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)
		}
		if builds != buildsAfterCommit {
			t.Fatalf("expected 0 L2 rebuilds during SVG Fg transition, got %d -> %d", buildsAfterCommit, builds)
		}
		if got := surf.ChannelBank().ActiveAnimLeaseCount(); got != 0 {
			t.Fatalf("expected 0 idle anim leases after SVG Fg transition settle, got %d", got)
		}
		ws = surf.WorkScene()
		for _, it := range ws.Items {
			k, _, _ := scene.UnpackItemKind(it.Kind)
			if k == scene.KindCurve {
				col := resolvedSceneItemColor(ws, it)
				if math.Abs(float64(col[0]-0.9)) > 0.02 {
					t.Fatalf("settled SVG Fg.R = %v, want ~0.9", col[0])
				}
				break
			}
		}
	})

	t.Run("TintExprPrecedenceOverFg", func(t *testing.T) {
		sr := software.NewRenderer(64, 64, 1)
		surf := rt.NewSurface(sr, 64, 64, 1)
		v := newView(surf, func(c *Ctx) {
			btn := Box(c).Size(Px(40), Px(40))
			hv := btn.HoverChannel(SpringSpec{Instant: true})
			btn.Body(func() {
				// Dynamic opts.Tint takes precedence over .Fg() and EnvFg().
				SVG(c, monoDoc, SVGOpts{
					Width:  32,
					Height: 32,
					Tint:   Mix(c, Hex(0xFF0000), Hex(0xFFFF00), hv),
				}).Fg(Hex(0x0000FF))
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		r, g, b, _ := samplePixelRGBA(sr, 64, 16, 16)
		if r < 240 || g > 10 || b > 10 {
			t.Fatalf("initial dynamic Tint pixel = (%d,%d,%d), want red", r, g, b)
		}
		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 16, Y: 16}, now+8*time.Millisecond)
		_, _ = v.stepFrame(16*time.Millisecond, now+16*time.Millisecond)
		r, g, b, _ = samplePixelRGBA(sr, 64, 16, 16)
		if r < 220 || g < 220 || b > 40 {
			t.Fatalf("hovered dynamic Tint pixel = (%d,%d,%d), want yellow", r, g, b)
		}
	})

	t.Run("DefaultBlackBaseRestoresOnHoverLeave", func(t *testing.T) {
		sr := software.NewRenderer(64, 64, 1)
		surf := rt.NewSurface(sr, 64, 64, 1)
		v := newView(surf, func(c *Ctx) {
			// No EnvFg, no .Fg, no CurrentColor/Tint -> base color is opaque black.
			SVG(c, monoDoc, SVGOpts{Width: 32, Height: 32}).Interactive(Interactive{
				Hover:  Visual{}.Fg(Hex(0x00FF00)),
				Spring: SpringSpec{Instant: true},
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		r, g, b, a := samplePixelRGBA(sr, 64, 16, 16)
		if r > 5 || g > 5 || b > 5 || a < 250 {
			t.Fatalf("default base pixel = (%d,%d,%d,%d), want black", r, g, b, a)
		}
		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 16, Y: 16}, now+8*time.Millisecond)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		r, g, b, _ = samplePixelRGBA(sr, 64, 16, 16)
		if g < 220 || r > 20 || b > 20 {
			t.Fatalf("hovered default pixel = (%d,%d,%d), want green", r, g, b)
		}
		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 56, Y: 56}, now+8*time.Millisecond)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		r, g, b, a = samplePixelRGBA(sr, 64, 16, 16)
		if r > 5 || g > 5 || b > 5 || a < 250 {
			t.Fatalf("unhovered default pixel = (%d,%d,%d,%d), want black", r, g, b, a)
		}
	})
}

func TestSVGStrokeWidthForwarding(t *testing.T) {
	progDoc := svg.NewDoc(24, 24,
		svg.StrokeOp(
			svg.WrapPath(svg.LinePath(4, 12, 20, 12)),
			svg.StrokeStyle{Width: 2, Cap: svg.CapRound, Join: svg.JoinRound},
			svg.CurrentColorPaint(),
		),
	)
	xmlDoc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M4 12H20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>`)

	countLitPixels := func(doc *svg.Doc, sw float32) int {
		sr := software.NewRenderer(48, 48, 1)
		surf := rt.NewSurface(sr, 48, 48, 1)
		v := newView(surf, func(c *Ctx) {
			Provide(c, EnvFg(), Hex(0xFFFFFF), func() {
				SVG(c, doc, SVGOpts{Width: 48, Height: 48, StrokeWidth: sw})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(0, 0)
		pix := sr.Pixels()
		lit := 0
		for i := 3; i < len(pix); i += 4 {
			if pix[i] > 16 {
				lit++
			}
		}
		return lit
	}

	for name, doc := range map[string]*svg.Doc{"programmatic": progDoc, "xml": xmlDoc} {
		thin := countLitPixels(doc, 1.0)
		base := countLitPixels(doc, 0) // keeps compiled stroke-width=2
		thick := countLitPixels(doc, 4.0)
		baseAfter := countLitPixels(doc, 0) // shared *svg.Doc must not be mutated
		if thin <= 0 || base <= thin || thick <= base {
			t.Fatalf("%s StrokeWidth coverage not strictly increasing: thin(1.0)=%d base(2.0)=%d thick(4.0)=%d", name, thin, base, thick)
		}
		if baseAfter != base {
			t.Fatalf("%s shared *svg.Doc mutated by StrokeWidth override: base before=%d after=%d", name, base, baseAfter)
		}
	}
}

func TestSVGNonOriginScaledPartialDamage(t *testing.T) {
	// Multi-path stroked icon with a nested <g transform> in a 24x24 viewBox.
	iconDoc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
		<path d="M4 6H20M4 18H20" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round"/>
		<g transform="translate(12 12) rotate(45)">
			<rect x="-4" y="-4" width="8" height="8" fill="none" stroke="currentColor" stroke-width="2"/>
		</g>
	</svg>`)

	countColorPixels := func(sr *software.Renderer) (blue, red, total int) {
		pix := sr.Pixels()
		for i := 0; i < len(pix); i += 4 {
			r, g, b, a := pix[i], pix[i+1], pix[i+2], pix[i+3]
			if a <= 16 {
				continue
			}
			total++
			if b > r+20 && b > g+20 {
				blue++
			}
			if r > b+20 && r > g+20 {
				red++
			}
		}
		return blue, red, total
	}

	baseBlue := Hex(0x0000FF)
	hoverRed := Hex(0xFF0000)

	// 1. Upscaled (48x48, scale=2) non-origin SVG at (16, 16) under Interactive.Fg.
	t.Run("UpscaledNonOriginInteractiveFg", func(t *testing.T) {
		sr := software.NewRenderer(96, 96, 1)
		surf := rt.NewSurface(sr, 96, 96, 1)
		builds := 0
		v := newView(surf, func(c *Ctx) {
			builds++
			Provide(c, EnvFg(), baseBlue, func() {
				Box(c).Size(Px(96), Px(96)).PadAll(16).Body(func() {
					SVG(c, iconDoc, SVGOpts{Width: 48, Height: 48, StrokeWidth: 2.5}).Interactive(Interactive{
						Hover:  Visual{}.Fg(hoverRed),
						Spring: SpringSpec{Instant: true},
					})
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		initialBuilds := builds
		blue0, red0, total0 := countColorPixels(sr)
		if total0 == 0 || blue0 != total0 || red0 != 0 {
			t.Fatalf("initial upscaled SVG pixels: blue=%d red=%d total=%d", blue0, red0, total0)
		}

		// Hover inside [16..64, 16..64] -> 100% of lit pixels must turn red (0 stale blue) with 0 L2 rebuilds.
		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 40, Y: 40}, now+8*time.Millisecond)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		blue1, red1, total1 := countColorPixels(sr)
		if total1 != total0 || red1 != total1 || blue1 != 0 {
			t.Fatalf("hovered upscaled SVG pixels: blue=%d red=%d total=%d (want 0 blue, %d red)", blue1, red1, total1, total0)
		}
		if builds != initialBuilds {
			t.Fatalf("expected 0 L2 rebuilds on upscaled SVG hover, got %d -> %d", initialBuilds, builds)
		}
	})

	// 2. Downscaled (16x16, scale=0.667) non-origin SVG at (200, 100) under Interactive.Fg.
	t.Run("DownscaledNonOriginInteractiveFg", func(t *testing.T) {
		sr := software.NewRenderer(256, 160, 1)
		surf := rt.NewSurface(sr, 256, 160, 1)
		builds := 0
		v := newView(surf, func(c *Ctx) {
			builds++
			Provide(c, EnvFg(), baseBlue, func() {
				Box(c).Size(Px(256), Px(160)).Body(func() {
					SVG(c, iconDoc, SVGOpts{Width: 16, Height: 16, StrokeWidth: 2.0}).
						Pos(200, 100).
						Interactive(Interactive{
							Hover:  Visual{}.Fg(hoverRed),
							Spring: SpringSpec{Instant: true},
						})
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		initialBuilds := builds
		blue0, _, total0 := countColorPixels(sr)
		if total0 == 0 || blue0 != total0 {
			t.Fatalf("initial downscaled SVG pixels: blue=%d total=%d", blue0, total0)
		}

		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 208, Y: 108}, now+8*time.Millisecond)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		blue1, red1, total1 := countColorPixels(sr)
		if total1 != total0 || red1 != total1 || blue1 != 0 {
			t.Fatalf("hovered downscaled SVG pixels: blue=%d red=%d total=%d (want 0 blue, %d red)", blue1, red1, total1, total0)
		}
		if builds != initialBuilds {
			t.Fatalf("expected 0 L2 rebuilds on downscaled SVG hover, got %d -> %d", initialBuilds, builds)
		}
	})

	// 3. Downscaled non-origin SVG at (200, 100) under dynamic ColorExpr (HoverChannel -> EnvFg(Mix)).
	t.Run("DownscaledNonOriginColorExpr", func(t *testing.T) {
		sr := software.NewRenderer(256, 160, 1)
		surf := rt.NewSurface(sr, 256, 160, 1)
		builds := 0
		v := newView(surf, func(c *Ctx) {
			builds++
			Box(c).Size(Px(256), Px(160)).Body(func() {
				btn := Box(c).Pos(196, 96).Size(Px(24), Px(24)).PadAll(4)
				hv := btn.HoverChannel(SpringSpec{Instant: true})
				btn.Body(func() {
					Provide(c, EnvFg(), Mix(c, baseBlue, hoverRed, hv), func() {
						SVG(c, iconDoc, SVGOpts{Width: 16, Height: 16, StrokeWidth: 2.0})
					})
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		initialBuilds := builds
		blue0, _, total0 := countColorPixels(sr)
		if total0 == 0 || blue0 != total0 {
			t.Fatalf("initial ColorExpr SVG pixels: blue=%d total=%d", blue0, total0)
		}

		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 208, Y: 108}, now+8*time.Millisecond)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		blue1, red1, total1 := countColorPixels(sr)
		if total1 != total0 || red1 != total1 || blue1 != 0 {
			t.Fatalf("hovered ColorExpr SVG pixels: blue=%d red=%d total=%d (want 0 blue, %d red)", blue1, red1, total1, total0)
		}
		if builds != initialBuilds {
			t.Fatalf("expected 0 L2 rebuilds on ColorExpr hover, got %d -> %d", initialBuilds, builds)
		}
	})

	// 4. Downscaled non-origin SVG at (200, 100) under Animate Fg transition.
	t.Run("DownscaledNonOriginAnimateFg", func(t *testing.T) {
		sr := software.NewRenderer(256, 160, 1)
		surf := rt.NewSurface(sr, 256, 160, 1)
		active := NewState(false)
		builds := 0
		tr := TransitionSpec{Duration: 80 * time.Millisecond}

		v := newView(surf, func(c *Ctx) {
			builds++
			fg := baseBlue
			if active.Get(c) {
				fg = hoverRed
			}
			Box(c).Size(Px(256), Px(160)).Body(func() {
				Key(c, "anim-icon", func() {
					SVG(c, iconDoc, SVGOpts{Width: 16, Height: 16, StrokeWidth: 2.0}).
						Pos(200, 100).
						Fg(fg).
						Animate(Anim{Transition: &tr})
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		blue0, _, total0 := countColorPixels(sr)
		if total0 == 0 || blue0 != total0 {
			t.Fatalf("initial Animate SVG pixels: blue=%d total=%d", blue0, total0)
		}

		active.Set(true)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		buildsAfterCommit := builds

		for range 12 {
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)
		}
		blue1, red1, total1 := countColorPixels(sr)
		if total1 != total0 || red1 != total1 || blue1 != 0 {
			t.Fatalf("settled Animate SVG pixels: blue=%d red=%d total=%d (want 0 blue, %d red)", blue1, red1, total1, total0)
		}
		if builds != buildsAfterCommit {
			t.Fatalf("expected 0 L2 rebuilds during Animate Fg flight, got %d -> %d", buildsAfterCommit, builds)
		}
	})
}

func TestSVG2DReflectionVisibleAndHitTestable(t *testing.T) {
	asymDoc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="0" y="0" width="8" height="24" fill="currentColor"/></svg>`)
	innerFlipDoc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><g transform="translate(24 0) scale(-1 1)"><rect x="0" y="0" width="8" height="24" fill="currentColor"/></g></svg>`)

	sr := software.NewRenderer(64, 32, 1)
	surf := rt.NewSurface(sr, 64, 32, 1)
	clicks := 0

	v := newView(surf, func(c *Ctx) {
		Provide(c, EnvFg(), Hex(0xFF0000), func() {
			Row(c).Body(func() {
				// Slot 0 [0..24): Node.ScaleXY(-1, 1) mirrors left third [0..8) -> right third [16..24).
				SVG(c, asymDoc, SVGOpts{Width: 24, Height: 24}).
					ScaleXY(-1, 1).
					OnClick(func(*InputEvent) { clicks++ })
				// Slot 1 [24..48): SVG-internal <g transform="translate(24 0) scale(-1 1)"> mirrors left third -> [40..48).
				SVG(c, innerFlipDoc, SVGOpts{Width: 24, Height: 24})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)

	// Node.ScaleXY(-1, 1): original left side x=4 is empty; mirrored right side x=20 is opaque red.
	if _, _, _, a := samplePixelRGBA(sr, 64, 4, 12); a != 0 {
		t.Fatalf("Node.ScaleXY(-1,1) unflipped side (4,12) alpha = %d, want 0", a)
	}
	r, g, b, a := samplePixelRGBA(sr, 64, 20, 12)
	if r < 240 || g > 10 || b > 10 || a < 250 {
		t.Fatalf("Node.ScaleXY(-1,1) mirrored side (20,12) = (%d,%d,%d,%d), want opaque red", r, g, b, a)
	}

	// Inner SVG <g transform="scale(-1 1)">: original left side x=28 is empty; mirrored right side x=44 is opaque red.
	if _, _, _, a := samplePixelRGBA(sr, 64, 28, 12); a != 0 {
		t.Fatalf("inner SVG scale(-1 1) unflipped side (28,12) alpha = %d, want 0", a)
	}
	r, g, b, a = samplePixelRGBA(sr, 64, 44, 12)
	if r < 240 || g > 10 || b > 10 || a < 250 {
		t.Fatalf("inner SVG scale(-1 1) mirrored side (44,12) = (%d,%d,%d,%d), want opaque red", r, g, b, a)
	}

	// Hit-testing on the reflected node must still deliver clicks.
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 18, Y: 12, Button: 0, Buttons: 1}, now+8*time.Millisecond)
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 18, Y: 12, Button: 0, Buttons: 0}, now+16*time.Millisecond)
	_, _ = v.stepFrame(16*time.Millisecond, now+16*time.Millisecond)
	if clicks != 1 {
		t.Fatalf("click count on ScaleXY(-1, 1) SVG = %d, want 1", clicks)
	}
}

func TestSVGMultiColorAndDuotoneDynamicL1Bindings(t *testing.T) {
	// 3 vertical bands across 24x24:
	//   [0..8):   currentColor alpha 1.0
	//   [8..16):  currentColor inside <g opacity="0.25"> (duotone)
	//   [16..24): explicit #00FF00 alpha 1.0
	multiDuotoneDoc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
		<rect x="0" y="0" width="8" height="24" fill="currentColor"/>
		<g opacity="0.25"><rect x="8" y="0" width="8" height="24" fill="currentColor"/></g>
		<rect x="16" y="0" width="8" height="24" fill="#00FF00"/>
	</svg>`)
	// Same layout with path-level opacity="0.25" (Phosphor duotone style).
	pathOpacityDoc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
		<rect x="0" y="0" width="8" height="24" fill="currentColor"/>
		<rect x="8" y="0" width="8" height="24" fill="currentColor" opacity="0.25"/>
		<rect x="16" y="0" width="8" height="24" fill="#00FF00"/>
	</svg>`)
	explicitOnlyDoc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
		<rect x="0" y="0" width="24" height="24" fill="#00FF00"/>
	</svg>`)

	red := Hex(0xFF0000)
	blue := Hex(0x0000FF)

	assertBand := func(t *testing.T, sr *software.Renderer, w, x int, wantR, wantG, wantB, wantA uint8, tol int, label string) {
		t.Helper()
		r, g, b, a := samplePixelRGBA(sr, w, x, 12)
		diff := func(got, want uint8) int {
			d := int(got) - int(want)
			if d < 0 {
				return -d
			}
			return d
		}
		if diff(r, wantR) > tol || diff(g, wantG) > tol || diff(b, wantB) > tol || diff(a, wantA) > tol {
			t.Fatalf("%s at x=%d = (%d,%d,%d,%d), want ~(%d,%d,%d,%d) ±%d", label, x, r, g, b, a, wantR, wantG, wantB, wantA, tol)
		}
	}

	t.Run("EnvFgMixZeroRebuild", func(t *testing.T) {
		for name, doc := range map[string]*svg.Doc{"groupOpacity": multiDuotoneDoc, "pathOpacity": pathOpacityDoc} {
			t.Run(name, func(t *testing.T) {
				sr := software.NewRenderer(48, 32, 1)
				surf := rt.NewSurface(sr, 48, 32, 1)
				builds := 0
				v := newView(surf, func(c *Ctx) {
					builds++
					btn := Box(c).Size(Px(32), Px(32))
					hv := btn.HoverChannel(SpringSpec{Instant: true})
					btn.Body(func() {
						Provide(c, EnvFg(), Mix(c, red, blue, hv), func() {
							SVG(c, doc, SVGOpts{Width: 24, Height: 24})
						})
					})
				}, RootOpts{DisableTasks: true})
				defer v.Detach()

				now := time.Duration(0)
				_, _ = v.stepFrame(0, now)
				initialBuilds := builds

				assertBand(t, sr, 48, 4, 255, 0, 0, 255, 4, "base primary")
				assertBand(t, sr, 48, 12, 64, 0, 0, 64, 4, "base duotone")
				assertBand(t, sr, 48, 20, 0, 255, 0, 255, 4, "base explicit green")

				surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 28, Y: 12}, now+8*time.Millisecond)
				now += 16 * time.Millisecond
				_, _ = v.stepFrame(16*time.Millisecond, now)

				assertBand(t, sr, 48, 4, 0, 0, 255, 255, 4, "hovered primary")
				assertBand(t, sr, 48, 12, 0, 0, 64, 64, 4, "hovered duotone")
				assertBand(t, sr, 48, 20, 0, 255, 0, 255, 4, "hovered explicit green preserved")
				if builds != initialBuilds {
					t.Fatalf("expected 0 L2 rebuilds on EnvFg(Mix) hover, got %d -> %d", initialBuilds, builds)
				}
			})
		}
	})

	t.Run("InteractiveFgZeroRebuild", func(t *testing.T) {
		sr := software.NewRenderer(48, 32, 1)
		surf := rt.NewSurface(sr, 48, 32, 1)
		builds := 0
		v := newView(surf, func(c *Ctx) {
			builds++
			Provide(c, EnvFg(), red, func() {
				SVG(c, multiDuotoneDoc, SVGOpts{Width: 24, Height: 24}).Interactive(Interactive{
					Hover:  Visual{}.Fg(blue),
					Spring: SpringSpec{Instant: true},
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		initialBuilds := builds

		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 12, Y: 12}, now+8*time.Millisecond)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)

		assertBand(t, sr, 48, 4, 0, 0, 255, 255, 4, "interactive primary")
		assertBand(t, sr, 48, 12, 0, 0, 64, 64, 4, "interactive duotone")
		assertBand(t, sr, 48, 20, 0, 255, 0, 255, 4, "interactive explicit green preserved")
		if builds != initialBuilds {
			t.Fatalf("expected 0 L2 rebuilds on Interactive.Fg hover, got %d -> %d", initialBuilds, builds)
		}
	})

	t.Run("AnimateFgZeroRebuildAndPreservesDuotoneAndExplicit", func(t *testing.T) {
		sr := software.NewRenderer(48, 32, 1)
		surf := rt.NewSurface(sr, 48, 32, 1)
		active := NewState(false)
		builds := 0
		tr := TransitionSpec{Duration: 100 * time.Millisecond}

		v := newView(surf, func(c *Ctx) {
			builds++
			fg := red
			if active.Get(c) {
				fg = blue
			}
			Key(c, "duotone-anim", func() {
				SVG(c, multiDuotoneDoc, SVGOpts{Width: 24, Height: 24}).Fg(fg).Animate(Anim{Transition: &tr})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		active.Set(true)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		buildsAfterCommit := builds

		// Mid-flight sample (Oklab red->blue blend passes through perceptual purple,
		// so green is non-zero but remains strictly below both red and blue).
		now += 40 * time.Millisecond
		_, _ = v.stepFrame(40*time.Millisecond, now)
		pr, pg, pb, pa := samplePixelRGBA(sr, 48, 4, 12)
		if pr < 20 || pb < 20 || pg >= pr || pg >= pb || pa < 250 {
			t.Fatalf("mid-flight primary = (%d,%d,%d,%d), want Oklab red->blue blend", pr, pg, pb, pa)
		}
		dr, dg, db, da := samplePixelRGBA(sr, 48, 12, 12)
		if da < 56 || da > 72 || dr < 5 || db < 5 || dg >= dr || dg >= db {
			t.Fatalf("mid-flight duotone = (%d,%d,%d,%d), want ~25%% alpha Oklab red->blue blend", dr, dg, db, da)
		}
		assertBand(t, sr, 48, 20, 0, 255, 0, 255, 2, "mid-flight explicit green preserved")

		// Settle.
		for range 12 {
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)
		}
		assertBand(t, sr, 48, 4, 0, 0, 255, 255, 4, "settled primary")
		assertBand(t, sr, 48, 12, 0, 0, 64, 64, 4, "settled duotone")
		assertBand(t, sr, 48, 20, 0, 255, 0, 255, 2, "settled explicit green preserved")
		if builds != buildsAfterCommit {
			t.Fatalf("expected 0 L2 rebuilds during Animate Fg flight, got %d -> %d", buildsAfterCommit, builds)
		}
		if got := surf.ChannelBank().ActiveAnimLeaseCount(); got != 0 {
			t.Fatalf("expected 0 idle anim leases after settle, got %d", got)
		}
	})

	t.Run("DynamicTintOverridesAllPreservingRelativeOpacity", func(t *testing.T) {
		sr := software.NewRenderer(48, 32, 1)
		surf := rt.NewSurface(sr, 48, 32, 1)
		builds := 0
		v := newView(surf, func(c *Ctx) {
			builds++
			btn := Box(c).Size(Px(32), Px(32))
			hv := btn.HoverChannel(SpringSpec{Instant: true})
			btn.Body(func() {
				SVG(c, pathOpacityDoc, SVGOpts{
					Width:  24,
					Height: 24,
					Tint:   Mix(c, red, blue, hv),
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		initialBuilds := builds

		assertBand(t, sr, 48, 4, 255, 0, 0, 255, 4, "base tint band 0")
		assertBand(t, sr, 48, 12, 64, 0, 0, 64, 4, "base tint band 1 (25% opacity)")
		assertBand(t, sr, 48, 20, 255, 0, 0, 255, 4, "base tint overrides explicit band 2")

		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 28, Y: 12}, now+8*time.Millisecond)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)

		assertBand(t, sr, 48, 4, 0, 0, 255, 255, 4, "hovered tint band 0")
		assertBand(t, sr, 48, 12, 0, 0, 64, 64, 4, "hovered tint band 1 (25% opacity)")
		assertBand(t, sr, 48, 20, 0, 0, 255, 255, 4, "hovered tint overrides explicit band 2")
		if builds != initialBuilds {
			t.Fatalf("expected 0 L2 rebuilds on dynamic Tint hover, got %d -> %d", initialBuilds, builds)
		}
	})

	t.Run("ExplicitOnlySVGUntouchedByInteractiveAndAnimate", func(t *testing.T) {
		sr := software.NewRenderer(48, 32, 1)
		surf := rt.NewSurface(sr, 48, 32, 1)
		active := NewState(false)
		tr := TransitionSpec{Duration: 60 * time.Millisecond}

		v := newView(surf, func(c *Ctx) {
			fg := red
			if active.Get(c) {
				fg = blue
			}
			Key(c, "explicit-only", func() {
				SVG(c, explicitOnlyDoc, SVGOpts{Width: 24, Height: 24}).
					Fg(fg).
					Animate(Anim{Transition: &tr}).
					Interactive(Interactive{
						Hover:  Visual{}.Fg(blue),
						Spring: SpringSpec{Instant: true},
					})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		assertBand(t, sr, 48, 12, 0, 255, 0, 255, 2, "base explicit-only")

		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 12, Y: 12}, now+8*time.Millisecond)
		active.Set(true)
		for range 8 {
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)
		}
		assertBand(t, sr, 48, 12, 0, 255, 0, 255, 2, "hover+animate explicit-only unchanged")
	})

	t.Run("MultiPathDuotoneDeduplicatesParamSlotsO1", func(t *testing.T) {
		// 6 paths across only 2 opacity levels (3 primary + 2 duotone + 1 explicit green)
		// must share 2 ParamEntry binds rather than emitting 5 per-item binds.
		multiPathDoc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
			<rect x="0" y="0" width="8" height="8" fill="currentColor"/>
			<rect x="0" y="8" width="8" height="8" fill="currentColor"/>
			<rect x="0" y="16" width="8" height="8" fill="currentColor"/>
			<rect x="8" y="0" width="8" height="12" fill="currentColor" opacity="0.25"/>
			<rect x="8" y="12" width="8" height="12" fill="currentColor" opacity="0.25"/>
			<rect x="16" y="0" width="8" height="24" fill="#00FF00"/>
		</svg>`)

		sr := software.NewRenderer(48, 32, 1)
		surf := rt.NewSurface(sr, 48, 32, 1)
		v := newView(surf, func(c *Ctx) {
			btn := Box(c).Size(Px(32), Px(32))
			hv := btn.HoverChannel(SpringSpec{Instant: true})
			btn.Body(func() {
				Provide(c, EnvFg(), Mix(c, red, blue, hv), func() {
					SVG(c, multiPathDoc, SVGOpts{Width: 24, Height: 24})
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)

		paramBinds := 0
		for _, cb := range surf.ActiveMeta().ChannelBinds {
			if cb.TargetKind == rt.TargetParamColor {
				if cb.TargetSlot == 0 {
					t.Fatalf("expected SVG dynamic color bind to target ParamID (TargetSlot > 0), got %+v", cb)
				}
				paramBinds++
			}
		}
		if paramBinds != 2 {
			t.Fatalf("expected 2 deduplicated ParamEntry binds for 5 currentColor paths (2 opacity buckets), got %d", paramBinds)
		}

		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 28, Y: 12}, now+8*time.Millisecond)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		assertBand(t, sr, 48, 4, 0, 0, 255, 255, 4, "multi-path primary")
		assertBand(t, sr, 48, 12, 0, 0, 64, 64, 4, "multi-path duotone")
		assertBand(t, sr, 48, 20, 0, 255, 0, 255, 4, "multi-path explicit green preserved")
	})

	t.Run("DynamicColorFromTransparentZeroRebuild", func(t *testing.T) {
		// 4 vertical bands across 24x24:
		//   [0..6):   currentColor alpha 1.0
		//   [6..12):  currentColor opacity 0.25 (duotone)
		//   [12..18): currentColor opacity 0 (must remain culled)
		//   [18..24): explicit #00FF00
		doc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
			<rect x="0" y="0" width="6" height="24" fill="currentColor"/>
			<rect x="6" y="0" width="6" height="24" fill="currentColor" opacity="0.25"/>
			<rect x="12" y="0" width="6" height="24" fill="currentColor" opacity="0"/>
			<rect x="18" y="0" width="6" height="24" fill="#00FF00"/>
		</svg>`)

		t.Run("EnvFgMix", func(t *testing.T) {
			sr := software.NewRenderer(48, 32, 1)
			surf := rt.NewSurface(sr, 48, 32, 1)
			builds := 0
			v := newView(surf, func(c *Ctx) {
				builds++
				btn := Box(c).Size(Px(32), Px(32))
				hv := btn.HoverChannel(SpringSpec{Instant: true})
				btn.Body(func() {
					Provide(c, EnvFg(), Mix(c, blue.WithAlpha(0), blue, hv), func() {
						SVG(c, doc, SVGOpts{Width: 24, Height: 24})
					})
				})
			}, RootOpts{DisableTasks: true})
			defer v.Detach()

			now := time.Duration(0)
			_, _ = v.stepFrame(0, now)
			initialBuilds := builds

			assertBand(t, sr, 48, 3, 0, 0, 0, 0, 0, "base transparent primary")
			assertBand(t, sr, 48, 9, 0, 0, 0, 0, 0, "base transparent duotone")
			assertBand(t, sr, 48, 15, 0, 0, 0, 0, 0, "base zero-opacity")
			assertBand(t, sr, 48, 21, 0, 255, 0, 255, 4, "base explicit green")

			surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 28, Y: 12}, now+8*time.Millisecond)
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)

			assertBand(t, sr, 48, 3, 0, 0, 255, 255, 4, "hovered primary")
			assertBand(t, sr, 48, 9, 0, 0, 64, 64, 4, "hovered duotone")
			assertBand(t, sr, 48, 15, 0, 0, 0, 0, 0, "hovered zero-opacity remains invisible")
			assertBand(t, sr, 48, 21, 0, 255, 0, 255, 4, "hovered explicit green preserved")
			if builds != initialBuilds {
				t.Fatalf("expected 0 L2 rebuilds on transparent EnvFg(Mix) hover, got %d -> %d", initialBuilds, builds)
			}
		})

		t.Run("DynamicTint", func(t *testing.T) {
			sr := software.NewRenderer(48, 32, 1)
			surf := rt.NewSurface(sr, 48, 32, 1)
			builds := 0
			v := newView(surf, func(c *Ctx) {
				builds++
				btn := Box(c).Size(Px(32), Px(32))
				hv := btn.HoverChannel(SpringSpec{Instant: true})
				btn.Body(func() {
					SVG(c, doc, SVGOpts{Width: 24, Height: 24, Tint: Mix(c, blue.WithAlpha(0), blue, hv)})
				})
			}, RootOpts{DisableTasks: true})
			defer v.Detach()

			now := time.Duration(0)
			_, _ = v.stepFrame(0, now)
			initialBuilds := builds

			assertBand(t, sr, 48, 3, 0, 0, 0, 0, 0, "base transparent tint primary")
			assertBand(t, sr, 48, 9, 0, 0, 0, 0, 0, "base transparent tint duotone")
			assertBand(t, sr, 48, 15, 0, 0, 0, 0, 0, "base transparent tint zero-opacity")
			assertBand(t, sr, 48, 21, 0, 0, 0, 0, 0, "base transparent tint explicit")

			surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 28, Y: 12}, now+8*time.Millisecond)
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)

			assertBand(t, sr, 48, 3, 0, 0, 255, 255, 4, "hovered tint primary")
			assertBand(t, sr, 48, 9, 0, 0, 64, 64, 4, "hovered tint duotone")
			assertBand(t, sr, 48, 15, 0, 0, 0, 0, 0, "hovered tint zero-opacity remains invisible")
			assertBand(t, sr, 48, 21, 0, 0, 255, 255, 4, "hovered tint explicit")
			if builds != initialBuilds {
				t.Fatalf("expected 0 L2 rebuilds on transparent Tint hover, got %d -> %d", initialBuilds, builds)
			}
		})

		t.Run("InteractiveFg", func(t *testing.T) {
			sr := software.NewRenderer(48, 32, 1)
			surf := rt.NewSurface(sr, 48, 32, 1)
			builds := 0
			v := newView(surf, func(c *Ctx) {
				builds++
				SVG(c, doc, SVGOpts{Width: 24, Height: 24}).Fg(Transparent()).Interactive(Interactive{
					Hover:  Visual{}.Fg(blue),
					Spring: SpringSpec{Instant: true},
				})
			}, RootOpts{DisableTasks: true})
			defer v.Detach()

			now := time.Duration(0)
			_, _ = v.stepFrame(0, now)
			initialBuilds := builds

			assertBand(t, sr, 48, 3, 0, 0, 0, 0, 0, "base interactive transparent primary")
			assertBand(t, sr, 48, 9, 0, 0, 0, 0, 0, "base interactive transparent duotone")

			surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 12, Y: 12}, now+8*time.Millisecond)
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)

			assertBand(t, sr, 48, 3, 0, 0, 255, 255, 4, "hovered interactive primary")
			assertBand(t, sr, 48, 9, 0, 0, 64, 64, 4, "hovered interactive duotone")
			assertBand(t, sr, 48, 15, 0, 0, 0, 0, 0, "hovered interactive zero-opacity remains invisible")
			assertBand(t, sr, 48, 21, 0, 255, 0, 255, 4, "hovered interactive explicit green preserved")
			if builds != initialBuilds {
				t.Fatalf("expected 0 L2 rebuilds on transparent Interactive.Fg hover, got %d -> %d", initialBuilds, builds)
			}
		})

		t.Run("CurrentColorGradientStaysTransparent", func(t *testing.T) {
			gradDoc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
				<defs>
					<linearGradient id="g">
						<stop offset="0%" stop-color="currentColor"/>
						<stop offset="100%" stop-color="currentColor"/>
					</linearGradient>
				</defs>
				<rect x="0" y="0" width="24" height="24" fill="url(#g)"/>
			</svg>`)
			sr := software.NewRenderer(48, 32, 1)
			surf := rt.NewSurface(sr, 48, 32, 1)
			v := newView(surf, func(c *Ctx) {
				btn := Box(c).Size(Px(32), Px(32))
				hv := btn.HoverChannel(SpringSpec{Instant: true})
				btn.Body(func() {
					Provide(c, EnvFg(), Mix(c, blue.WithAlpha(0), blue, hv), func() {
						SVG(c, gradDoc, SVGOpts{Width: 24, Height: 24})
					})
				})
			}, RootOpts{DisableTasks: true})
			defer v.Detach()

			_, _ = v.stepFrame(0, 0)
			assertBand(t, sr, 48, 12, 0, 0, 0, 0, 0, "currentColor gradient at alpha=0 stays transparent")
		})

		t.Run("AnimateFgFromAndToTransparent", func(t *testing.T) {
			sr := software.NewRenderer(48, 32, 1)
			surf := rt.NewSurface(sr, 48, 32, 1)
			visible := NewState(false)
			builds := 0
			tr := TransitionSpec{Duration: 100 * time.Millisecond}

			v := newView(surf, func(c *Ctx) {
				builds++
				fg := Transparent()
				if visible.Get(c) {
					fg = blue
				}
				Key(c, "anim-transparent", func() {
					SVG(c, doc, SVGOpts{Width: 24, Height: 24}).Fg(fg).Animate(Anim{Transition: &tr})
				})
			}, RootOpts{DisableTasks: true})
			defer v.Detach()

			now := time.Duration(0)
			_, _ = v.stepFrame(0, now)
			assertBand(t, sr, 48, 3, 0, 0, 0, 0, 0, "initial transparent primary")
			assertBand(t, sr, 48, 9, 0, 0, 0, 0, 0, "initial transparent duotone")
			assertBand(t, sr, 48, 15, 0, 0, 0, 0, 0, "initial zero-opacity")
			assertBand(t, sr, 48, 21, 0, 255, 0, 255, 2, "initial explicit green")

			// Animate Transparent() -> blue.
			visible.Set(true)
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)
			buildsAfterIn := builds

			now += 40 * time.Millisecond
			_, _ = v.stepFrame(40*time.Millisecond, now)
			_, _, pb, pa := samplePixelRGBA(sr, 48, 3, 12)
			if pb < 20 || pb > 235 || pa < 20 || pa > 235 {
				t.Fatalf("fade-in mid-flight primary = (b=%d,a=%d), want intermediate blue alpha", pb, pa)
			}
			_, _, db, da := samplePixelRGBA(sr, 48, 9, 12)
			if db < 4 || da < 4 || da >= pa {
				t.Fatalf("fade-in mid-flight duotone = (b=%d,a=%d), want proportional 25%% alpha < primary %d", db, da, pa)
			}
			assertBand(t, sr, 48, 15, 0, 0, 0, 0, 0, "fade-in zero-opacity remains invisible")
			assertBand(t, sr, 48, 21, 0, 255, 0, 255, 2, "fade-in explicit green preserved")

			for range 12 {
				now += 16 * time.Millisecond
				_, _ = v.stepFrame(16*time.Millisecond, now)
			}
			assertBand(t, sr, 48, 3, 0, 0, 255, 255, 4, "fade-in settled primary")
			assertBand(t, sr, 48, 9, 0, 0, 64, 64, 4, "fade-in settled duotone")
			if builds != buildsAfterIn {
				t.Fatalf("expected 0 L2 rebuilds during fade-in, got %d -> %d", buildsAfterIn, builds)
			}

			// Animate blue -> Transparent().
			visible.Set(false)
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)
			buildsAfterOut := builds

			now += 40 * time.Millisecond
			_, _ = v.stepFrame(40*time.Millisecond, now)
			_, _, ob, oa := samplePixelRGBA(sr, 48, 3, 12)
			if ob < 20 || ob > 235 || oa < 20 || oa > 235 {
				t.Fatalf("fade-out mid-flight primary = (b=%d,a=%d), want intermediate blue alpha", ob, oa)
			}
			assertBand(t, sr, 48, 21, 0, 255, 0, 255, 2, "fade-out explicit green preserved")

			for range 12 {
				now += 16 * time.Millisecond
				_, _ = v.stepFrame(16*time.Millisecond, now)
			}
			assertBand(t, sr, 48, 3, 0, 0, 0, 0, 0, "fade-out settled primary")
			assertBand(t, sr, 48, 9, 0, 0, 0, 0, 0, "fade-out settled duotone")
			assertBand(t, sr, 48, 21, 0, 255, 0, 255, 2, "fade-out settled explicit green")
			if builds != buildsAfterOut {
				t.Fatalf("expected 0 L2 rebuilds during fade-out, got %d -> %d", buildsAfterOut, builds)
			}
			if got := surf.ChannelBank().ActiveAnimLeaseCount(); got != 0 {
				t.Fatalf("expected 0 idle anim leases after settle, got %d", got)
			}
		})
	})
}

func TestSVGBindNegativeScaleReflectionAndRebuildParity(t *testing.T) {
	asymDoc := mustParseTestSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="0" y="0" width="8" height="24" fill="currentColor"/></svg>`)

	sr := software.NewRenderer(48, 48, 1)
	surf := rt.NewSurface(sr, 48, 48, 1)

	sxState := NewState[float32](1)
	rotState := NewState[float32](0)
	revState := NewState[int](0)
	clicks := 0

	v := newView(surf, func(c *Ctx) {
		_ = revState.Get(c)
		sxCh := Spring(c, sxState.Get(c), SpringSpec{Stiffness: 600, Damping: 40, Mass: 1})
		rotCh := Spring(c, rotState.Get(c), SpringSpec{Instant: true})
		Provide(c, EnvFg(), Hex(0xFF0000), func() {
			n := SVG(c, asymDoc, SVGOpts{Width: 24, Height: 24}).
				TransformOrigin(0.5, 0.5).
				OnClick(func(*InputEvent) { clicks++ })
			n.Bind().ScaleX(sxCh).Rotate(rotCh)
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)
	if r, _, _, a := samplePixelRGBA(sr, 48, 4, 12); r < 240 || a < 250 {
		t.Fatalf("initial left band (4,12) = (%d, a=%d), want opaque red", r, a)
	}

	// Animate Bind().ScaleX from +1 -> -1 on L1 GPU channel and settle.
	sxState.Set(-1)
	for range 120 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}

	assertMirroredRight := func(phase string) {
		t.Helper()
		if _, _, _, a := samplePixelRGBA(sr, 48, 4, 12); a != 0 {
			t.Fatalf("%s: unflipped left side (4,12) alpha = %d, want 0", phase, a)
		}
		r, g, b, a := samplePixelRGBA(sr, 48, 20, 12)
		if r < 240 || g > 10 || b > 10 || a < 250 {
			t.Fatalf("%s: mirrored right side (20,12) = (%d,%d,%d,%d), want opaque red", phase, r, g, b, a)
		}
	}
	assertMirroredRight("after L1 spring ScaleX(-1)")

	// Trigger an L2 rebuild while ScaleX is settled at -1: BaseSRT must prevent double-negation.
	revState.Set(1)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	assertMirroredRight("after L2 rebuild at ScaleX(-1)")

	// Hit-testing on the dynamically mirrored node must still deliver clicks.
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 20, Y: 12, Button: 0, Buttons: 1}, now+8*time.Millisecond)
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 20, Y: 12, Button: 0, Buttons: 0}, now+16*time.Millisecond)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if clicks != 1 {
		t.Fatalf("click count on Bind().ScaleX(-1) SVG = %d, want 1", clicks)
	}

	// Rotate +90 deg while mirrored: left band [-12,-4] under {-0, -1; -1, 0} maps to bottom band y in [16..24].
	rotState.Set(float32(math.Pi / 2))
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if _, _, _, a := samplePixelRGBA(sr, 48, 12, 4); a != 0 {
		t.Fatalf("ScaleX(-1)+Rotate(90) top side (12,4) alpha = %d, want 0", a)
	}
	if r, g, b, a := samplePixelRGBA(sr, 48, 12, 20); r < 240 || g > 10 || b > 10 || a < 250 {
		t.Fatalf("ScaleX(-1)+Rotate(90) bottom side (12,20) = (%d,%d,%d,%d), want opaque red", r, g, b, a)
	}
}

package ui

import (
	"math"
	"testing"
	"time"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/scene"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
)

func TestMaterialGlassValueLayoutAndZeroAlloc(t *testing.T) {
	if sz := unsafe.Sizeof(Material{}); sz != 268 {
		t.Fatalf("unsafe.Sizeof(Material{}) = %d, want 268", sz)
	}

	reg := MaterialNativeGlass()
	if reg.Kind != MaterialKindNativeGlass {
		t.Fatalf("Kind = %v, want MaterialKindNativeGlass", reg.Kind)
	}
	if reg.Clarity() != GlassClarityRegular {
		t.Fatalf("default Clarity() = %v, want GlassClarityRegular", reg.Clarity())
	}
	if reg.Interactive() {
		t.Fatal("default Interactive() = true, want false")
	}
	if reg.BlurRadius != defaultGlassRegularBlur || reg.Saturation != defaultGlassRegularSat {
		t.Fatalf("default Regular blur/sat = (%v, %v), want (%v, %v)", reg.BlurRadius, reg.Saturation, defaultGlassRegularBlur, defaultGlassRegularSat)
	}

	clr := reg.WithClarity(GlassClarityClear).WithInteractive(true)
	if clr.Clarity() != GlassClarityClear || !clr.Interactive() {
		t.Fatalf("WithClarity(Clear).WithInteractive(true) = (%v, %v)", clr.Clarity(), clr.Interactive())
	}
	if clr.BlurRadius != defaultGlassClearBlur || clr.Saturation != defaultGlassClearSat {
		t.Fatalf("Clear blur/sat = (%v, %v), want (%v, %v)", clr.BlurRadius, clr.Saturation, defaultGlassClearBlur, defaultGlassClearSat)
	}
	// Original value must remain unchanged (pure value semantics).
	if reg.Clarity() != GlassClarityRegular || reg.Interactive() {
		t.Fatal("value builder mutated original Material")
	}

	// Round-tripping back to Regular restores Regular defaults, and toggling
	// Interactive preserves Clarity.
	back := clr.WithClarity(GlassClarityRegular).WithInteractive(false)
	if back.Clarity() != GlassClarityRegular || back.Interactive() {
		t.Fatalf("round-trip Regular/non-interactive = (%v, %v)", back.Clarity(), back.Interactive())
	}
	if back.BlurRadius != defaultGlassRegularBlur || back.Saturation != defaultGlassRegularSat {
		t.Fatalf("round-trip blur/sat = (%v, %v), want (%v, %v)", back.BlurRadius, back.Saturation, defaultGlassRegularBlur, defaultGlassRegularSat)
	}

	// Explicit custom blur/saturation must not be clobbered by WithClarity.
	custom := MaterialNativeGlass()
	custom.BlurRadius = 14
	custom.Saturation = 1.4
	custom = custom.WithClarity(GlassClarityClear)
	if custom.BlurRadius != 14 || custom.Saturation != 1.4 {
		t.Fatalf("WithClarity clobbered custom blur/sat: (%v, %v), want (14, 1.4)", custom.BlurRadius, custom.Saturation)
	}

	// Zero-allocation value builders and getters.
	tint := RGBA(0.2, 0.4, 0.8, 0.3)
	allocs := testing.AllocsPerRun(200, func() {
		m := MaterialNativeGlass().WithClarity(GlassClarityClear).WithInteractive(true).WithTint(tint)
		_ = m.Clarity()
		_ = m.Interactive()
		_ = m.WithClarity(GlassClarityRegular).WithInteractive(false)
	})
	if allocs != 0 {
		t.Fatalf("Material glass builders allocated %.1f allocs/op, want 0", allocs)
	}
}

func TestMaterialGlassFrostedFallbackRegularVsClear(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			renderGlass := func(m Material) (blur float32, tintAlpha float32) {
				surf := rt.NewSurface(nil, 200, 120, 1)
				env := surf.Env()
				env.Dark = dark
				env.ShowsMaterial = false
				surf.SetEnv(env, osinput.EnvAll)
				v := newView(surf, func(c *Ctx) {
					Box(c).Size(Px(120), Px(60)).Radius(12).Material(m)
				}, RootOpts{DisableTasks: true})
				defer v.Detach()
				v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

				ws := surf.WorkScene()
				if len(ws.CompositorLayers) != 0 {
					t.Fatalf("expected 0 CompositorLayers when ShowsMaterial==false, got %d", len(ws.CompositorLayers))
				}
				foundBackdrop, foundTint := false, false
				for _, it := range ws.Items {
					switch scene.ItemKind(it.Kind & 0xFF) {
					case scene.KindBackdrop:
						foundBackdrop = true
						blur = it.Param[0]
					case scene.KindRect:
						if it.Color0[3] > 0 {
							foundTint = true
							tintAlpha = it.Color0[3]
						}
					}
				}
				if !foundBackdrop {
					t.Fatal("expected frosted fallback KindBackdrop")
				}
				if !foundTint {
					t.Fatal("expected frosted fallback tint KindRect")
				}
				return blur, tintAlpha
			}

			regBlur, regAlpha := renderGlass(MaterialNativeGlass())
			clrBlur, clrAlpha := renderGlass(MaterialNativeGlass().WithClarity(GlassClarityClear))

			if !(clrBlur > 0 && clrBlur < regBlur) {
				t.Fatalf("expected Clear blur (%.2f) < Regular blur (%.2f)", clrBlur, regBlur)
			}
			if !(clrAlpha > 0 && clrAlpha < regAlpha) {
				t.Fatalf("expected Clear fallback tint alpha (%.3f) < Regular alpha (%.3f)", clrAlpha, regAlpha)
			}

			// Zero-value struct literal with WithClarity(Clear) must also pick Clear defaults.
			litBlur, litAlpha := renderGlass((Material{Kind: MaterialKindNativeGlass}).WithClarity(GlassClarityClear))
			if math.Abs(float64(litBlur-clrBlur)) > 1e-4 || math.Abs(float64(litAlpha-clrAlpha)) > 1e-4 {
				t.Fatalf("zero-literal Clear fallback = (blur=%.2f, alpha=%.3f), want (%.2f, %.3f)", litBlur, litAlpha, clrBlur, clrAlpha)
			}
		})
	}
}

func TestMaterialGlassNativeCompositorPropagation(t *testing.T) {
	surf := rt.NewSurface(nil, 320, 160, 1)
	env := surf.Env()
	env.ShowsMaterial = true
	surf.SetEnv(env, osinput.EnvAll)

	tick := NewState(0)
	v := newView(surf, func(c *Ctx) {
		_ = tick.Get(c)
		Row(c).Gap(8).Body(func() {
			Box(c).Size(Px(100), Px(40)).Radius(10).
				Material(MaterialNativeGlass())
			Scope(c, func(c *Ctx) {
				Box(c).Size(Px(120), Px(44)).Radius(16).
					Material(MaterialNativeGlass(RGBA(0.1, 0.5, 0.9, 0.25)).
						WithClarity(GlassClarityClear).
						WithInteractive(true))
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	for frame := 0; frame < 2; frame++ {
		if frame == 1 {
			tick.Set(1)
		}
		v.stepFrame(16*time.Millisecond, time.Duration(frame+1)*16*time.Millisecond)
		ws := surf.WorkScene()

		for _, it := range ws.Items {
			if scene.ItemKind(it.Kind&0xFF) == scene.KindBackdrop {
				t.Fatalf("frame %d: unexpected KindBackdrop when ShowsMaterial==true", frame)
			}
		}
		if len(ws.CompositorLayers) != 2 {
			t.Fatalf("frame %d: CompositorLayers len = %d, want 2", frame, len(ws.CompositorLayers))
		}

		l0 := ws.CompositorLayers[0]
		if l0.Kind != scene.CompositorVibrancy || l0.Material != scene.CompositorMaterialGlassRegular {
			t.Fatalf("frame %d: layer[0] kind/mat = (%v, %v), want (Vibrancy, GlassRegular)", frame, l0.Kind, l0.Material)
		}
		if l0.Flags&scene.CompositorFlagGlassInteractive != 0 {
			t.Fatalf("frame %d: layer[0] unexpectedly set CompositorFlagGlassInteractive", frame)
		}
		if l0.Flags&scene.CompositorFlagRounded == 0 || l0.ClipRadius != 10 {
			t.Fatalf("frame %d: layer[0] rounded/radius = (%v, %v), want (true, 10)", frame, l0.Flags&scene.CompositorFlagRounded != 0, l0.ClipRadius)
		}

		l1 := ws.CompositorLayers[1]
		if l1.Kind != scene.CompositorVibrancy || l1.Material != scene.CompositorMaterialGlassClear {
			t.Fatalf("frame %d: layer[1] kind/mat = (%v, %v), want (Vibrancy, GlassClear)", frame, l1.Kind, l1.Material)
		}
		if l1.Flags&scene.CompositorFlagGlassInteractive == 0 {
			t.Fatalf("frame %d: layer[1] missing CompositorFlagGlassInteractive", frame)
		}
		if l1.Flags&scene.CompositorFlagRounded == 0 || l1.ClipRadius != 16 {
			t.Fatalf("frame %d: layer[1] rounded/radius = (%v, %v), want (true, 16)", frame, l1.Flags&scene.CompositorFlagRounded != 0, l1.ClipRadius)
		}
	}
}

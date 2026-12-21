package ui

import (
	"testing"
	"time"

	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/input"
)

func TestWithFgAndWithDisabledCascade(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(200, 120, 1)
	defer sr.Destroy()

	outerFg := Hex(0x112233)
	innerFg := Hex(0xAA4411)
	var outerTxtID, innerTxtID, richTxtID, disabledBtnID, enabledBtnID NodeID
	var disabledReported, enabledReported bool
	disabledClicks, enabledClicks := 0, 0

	v := newHeadlessView(sr, 200, 120, 1, func(c *Ctx) {
		Col(c).Fill().Body(func() {
			WithFg(c, outerFg, func() {
				outerTxtID = Text(c, "outer", TextStyle{Size: 14}).id
				richTxtID = RichText(c, TextSpan{Text: "rich"}).id
				WithFg(c, innerFg, func() {
					innerTxtID = Text(c, "inner", TextStyle{Size: 14}).id
				})
			})
			WithDisabled(c, true, func() {
				dBtn := Box(c).Size(Px(60), Px(24)).OnClick(func(*InputEvent) {
					disabledClicks++
				})
				disabledBtnID = dBtn.id
				disabledReported = dBtn.IsDisabled()
				WithDisabled(c, false, func() {
					eBtn := Box(c).Size(Px(60), Px(24)).OnClick(func(*InputEvent) {
						enabledClicks++
					})
					enabledBtnID = eBtn.id
					enabledReported = eBtn.IsDisabled()
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if got := v.vis(outerTxtID).FgRGBA; got != outerFg.Premul() {
		t.Fatalf("outer text FgRGBA = %v, want %v", got, outerFg.Premul())
	}
	if got := v.vis(richTxtID).FgRGBA; got != outerFg.Premul() {
		t.Fatalf("rich text FgRGBA = %v, want %v", got, outerFg.Premul())
	}
	if got := v.vis(innerTxtID).FgRGBA; got != innerFg.Premul() {
		t.Fatalf("inner text FgRGBA = %v, want %v", got, innerFg.Premul())
	}
	if !disabledReported {
		t.Fatal("expected WithDisabled(c, true, ...) to disable descendant node")
	}
	if enabledReported {
		t.Fatal("expected nested WithDisabled(c, false, ...) to re-enable descendant node")
	}

	clickNode := func(id NodeID, ts time.Duration) {
		b := v.box(id)
		cx, cy := float64(b.AbsX+b.Rect[2]*0.5), float64(b.AbsY+b.Rect[3]*0.5)
		v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: cx, Y: cy, Button: 0, Buttons: 1, Timestamp: ts})
		v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: cx, Y: cy, Button: 0, Buttons: 0, Timestamp: ts + time.Millisecond})
	}
	clickNode(disabledBtnID, 20*time.Millisecond)
	clickNode(enabledBtnID, 30*time.Millisecond)
	if disabledClicks != 0 || enabledClicks != 1 {
		t.Fatalf("clicks = (disabled=%d, enabled=%d), want (0, 1)", disabledClicks, enabledClicks)
	}
}

func TestBindShadowOpacityAnimatesOuterAndInsetInL1(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(160, 160, 1)
	defer sr.Destroy()

	active := NewState(false)
	builds := 0

	v := newHeadlessView(sr, 160, 160, 1, func(c *Ctx) {
		builds++
		target := float32(0)
		if active.Get(c) {
			target = 1
		}
		alpha := Spring(c, target, SpringSnappy())
		Box(c).Size(Px(80), Px(60)).Bg(Hex(0xFFFFFF)).
			Shadow(
				Shadow{Color: RGBA(0, 0, 0, 0.5), Blur: 10, OffsetY: 4},
				Shadow{Color: RGBA(0.2, 0.4, 0.8, 0.8), Blur: 6, Inset: true},
			).
			Bind().ShadowOpacity(alpha).Node()
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if builds != 1 {
		t.Fatalf("initial builds = %d, want 1", builds)
	}

	shadowAlphas := func() []float32 {
		sc := v.surf.WorkScene()
		var out []float32
		for i := range sc.Items {
			k, _, _ := scene.UnpackItemKind(sc.Items[i].Kind)
			if k == scene.KindShadow {
				out = append(out, sc.Items[i].Color0[3])
			}
		}
		return out
	}

	initAlphas := shadowAlphas()
	if len(initAlphas) != 2 {
		t.Fatalf("expected 2 shadow items (outer+inset), got %d", len(initAlphas))
	}
	if initAlphas[0] > 1e-3 || initAlphas[1] > 1e-3 {
		t.Fatalf("expected initial shadow alphas ~0, got %v", initAlphas)
	}

	// Trigger animation to 1 and step through L1 frames with zero additional L2 builds.
	active.Set(true)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	buildsAfterTrigger := builds

	sawMid := false
	for i := 0; i < 60; i++ {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		al := shadowAlphas()
		if len(al) == 2 && al[0] > 0.05 && al[0] < 0.45 {
			sawMid = true
		}
	}
	if builds != buildsAfterTrigger {
		t.Fatalf("Bind().ShadowOpacity caused L2 rebuilds during animation: before=%d after=%d", buildsAfterTrigger, builds)
	}
	if !sawMid {
		t.Fatalf("expected intermediate animated shadow opacity during spring; final=%v", shadowAlphas())
	}
	finalAlphas := shadowAlphas()
	if finalAlphas[0] < 0.48 || finalAlphas[0] > 0.52 || finalAlphas[1] < 0.78 || finalAlphas[1] > 0.82 {
		t.Fatalf("expected settled shadow alphas ~(0.5, 0.8), got %v", finalAlphas)
	}
}

func TestShadowColorMixAnimatesInL1(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(160, 160, 1)
	defer sr.Destroy()

	active := NewState(false)
	builds := 0

	v := newHeadlessView(sr, 160, 160, 1, func(c *Ctx) {
		builds++
		target := float32(0)
		if active.Get(c) {
			target = 1
		}
		tCh := Spring(c, target, SpringSnappy())
		shCol := Mix(c, RGBA(0, 0, 0, 0), RGBA(1, 0, 0, 0.8), tCh, MixSRGB)
		Box(c).Size(Px(80), Px(60)).Bg(Hex(0xFFFFFF)).
			Shadow(Shadow{Color: shCol, Blur: 12, OffsetY: 4})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)

	shadowColor := func() ([4]float32, bool) {
		sc := v.surf.WorkScene()
		for i := range sc.Items {
			k, _, _ := scene.UnpackItemKind(sc.Items[i].Kind)
			if k == scene.KindShadow {
				return sc.Items[i].Color0, true
			}
		}
		return [4]float32{}, false
	}

	c0, ok := shadowColor()
	if !ok {
		t.Fatal("expected KindShadow item even when Mix starts at alpha 0")
	}
	if c0[3] > 1e-3 {
		t.Fatalf("expected initial Mix shadow alpha ~0, got %v", c0)
	}

	active.Set(true)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	buildsAfterTrigger := builds

	for i := 0; i < 60; i++ {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	if builds != buildsAfterTrigger {
		t.Fatalf("Shadow{Color: Mix(...)} caused L2 rebuilds: before=%d after=%d", buildsAfterTrigger, builds)
	}
	c1, ok := shadowColor()
	if !ok || c1[0] < 0.75 || c1[3] < 0.75 {
		t.Fatalf("expected settled red premul shadow ~(0.8, 0, 0, 0.8), got ok=%v col=%v", ok, c1)
	}
}

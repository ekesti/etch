package rt

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/motion"
	"ekesti.dev/etch/internal/os/input"
)

func TestChannelBankAsymmetricHoverAndPressSuppression(t *testing.T) {
	bank := NewChannelBank()
	base := [4]float32{0.1, 0.1, 0.1, 1}
	hover := [4]float32{0.9, 0.9, 0.9, 1}
	pressed := [4]float32{0.2, 0.4, 0.8, 1}

	build := func(snap uint64, bg [4]float32, suppress bool) (*scene.GPUScene, *SceneMeta) {
		return testBuildScene(snap, 400, 200, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			r := geom.RectF{X: 0, Y: 0, W: 100, H: 32}
			item := enc.FillRect(r, [4]float32{}, bg, 0, scene.KindRect, 0)
			enc.BindChannel(ChannelBind{
				TargetKind: TargetParamColor, EventMask: EventHover, ItemSlot: item.Slot,
				NodeID: 10, NodeGen: 1, FromColor: bg, ToColor: hover, Bounds: r,
				SpringStiffness: 900, SpringDamping: 60, SpringMass: 1,
				HasOutSpring: true, OutSpringStiffness: 120, OutSpringDamping: 22, OutSpringMass: 1,
				SuppressHover: suppress,
			})
		})
	}

	work, meta := build(1, base, false)
	bank.InstallMeta(meta, work)
	testSetHoverTarget(bank, meta, 10, 1)

	// Crisp HoverIn advances rapidly in 6 frames (~50ms); measure progress in Oklab L matching perceptual color mixing.
	for range 6 {
		bank.StepAll(8*time.Millisecond, false)
		bank.applyMetaToScene(meta, work, nil, true)
	}
	oklabL := func(c [4]float32) float32 { return scene.SRGBToOklab(c[0], c[1], c[2], c[3])[0] }
	baseL, hoverL := oklabL(base), oklabL(hover)
	enterProg := (oklabL(work.Items[0].Color0) - baseL) / (hoverL - baseL)
	if enterProg < 0.40 {
		t.Fatalf("expected fast HoverIn progress >= 0.40 after 48ms, got %.3f", enterProg)
	}
	for range 40 {
		bank.StepAll(8*time.Millisecond, false)
		bank.applyMetaToScene(meta, work, nil, true)
	}

	// Press while hovered: L2 updates bg to pressed and sets SuppressHover=true -> L1 must NOT clobber pressed fill.
	workP, metaP := build(2, pressed, true)
	bank.InstallMeta(metaP, workP)
	bank.ReapplyActiveLeases()
	bank.StepAll(8*time.Millisecond, false)
	bank.applyMetaToScene(metaP, workP, nil, true)
	if workP.Items[0].Color0 != pressed {
		t.Fatalf("SuppressHover failed: got %v, want pressed %v", workP.Items[0].Color0, pressed)
	}
	if bank.ActiveInteractiveLeases != 1 {
		t.Fatalf("expected hover lease kept alive while pressed, got %d", bank.ActiveInteractiveLeases)
	}

	// Release while still hovered: SuppressHover=false immediately restores hover fill without pointer motion.
	workR, metaR := build(3, base, false)
	bank.InstallMeta(metaR, workR)
	bank.ReapplyActiveLeases()
	bank.applyMetaToScene(metaR, workR, nil, true)
	if workR.Items[0].Color0[0] < 0.85 {
		t.Fatalf("expected hover fill restored immediately on release, got %v", workR.Items[0].Color0)
	}

	// Unhover: gentle HoverOut decays much slower than crisp HoverIn over the same 48ms.
	testSetHoverTarget(bank, metaR, 0, 0)
	for range 6 {
		bank.StepAll(8*time.Millisecond, false)
		bank.applyMetaToScene(metaR, workR, nil, true)
	}
	exitDrop := 1.0 - (workR.Items[0].Color0[0]-base[0])/(hover[0]-base[0])
	if !(exitDrop < enterProg*0.6) {
		t.Fatalf("expected gentle HoverOut drop (%.3f) significantly slower than crisp HoverIn (%.3f)", exitDrop, enterProg)
	}
}

func TestChannelBankScrollSpringSpecAndMomentumEvent(t *testing.T) {
	bank := NewChannelBank()
	chFast := bank.Create(ChanScroll, 0)
	chSlow := bank.Create(ChanScroll, 0)
	bank.ConfigureScroll(chFast, motion.ScrollSpec{MaxOffset: 1000, ViewportSize: 400})
	bank.ConfigureScroll(chSlow, motion.ScrollSpec{MaxOffset: 1000, ViewportSize: 400})

	bank.Animate(chFast, 400, AnimSpec{Kind: ChanSpring, Spring: motion.SpringSpec{Stiffness: 600, Damping: 48, Mass: 1}})
	bank.Animate(chSlow, 400, AnimSpec{Kind: ChanSpring, Spring: motion.SpringSpec{Stiffness: 80, Damping: 18, Mass: 1}})
	for range 12 {
		bank.StepAll(8*time.Millisecond, false)
	}
	vf, _ := bank.Value(chFast)
	vs, _ := bank.Value(chSlow)
	if !(vf > vs+80) {
		t.Fatalf("ChanScroll ignored SpringSpec: fast=%v slow=%v", vf, vs)
	}

	// ApplyWheelEvent routes momentum cleanly.
	chMom := bank.Create(ChanScroll, 10)
	bank.ConfigureScroll(chMom, motion.ScrollSpec{MaxOffset: 500, ViewportSize: 400})
	bank.Set(chMom, 10)
	if !bank.ApplyWheelEvent(chMom, -40, true, input.ScrollPhaseNone, input.ScrollPhaseChanged, 16*time.Millisecond) {
		t.Fatal("expected ApplyWheelEvent momentum boundary hit to activate")
	}
	if !bank.IsActive(chMom) {
		t.Fatal("expected IsActive true during momentum bounce")
	}
}

func TestChannelBankFLIPSettlesWithDIPEpsilons(t *testing.T) {
	bank := NewChannelBank()
	build := func(snap uint64, x float64) (*scene.GPUScene, *SceneMeta) {
		return testBuildScene(snap, 800, 600, 2, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			xf := enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 0, 0}, true)
			r := geom.RectF{X: x, Y: 20, W: 80, H: 40}
			enc.AddAnimNode(AnimNode{
				Key: 77, Flags: AnimFlagPos, TransformSlot: xf, Rect: r, RelRect: r,
			})
		})
	}
	w1, m1 := build(1, 0)
	bank.applyMetaToScene(m1, w1, nil, true)
	w2, m2 := build(2, 100)
	bank.applyMetaToScene(m2, w2, nil, true)

	frames := 0
	for frames < 200 {
		active := bank.StepAll(8333*time.Microsecond, false)
		bank.applyMetaToScene(m2, w2, nil, true)
		frames++
		if !active {
			break
		}
	}
	// With DIP settle epsilons (0.25 DIP / 1.0 DIP/s), a 100 DIP 320/32 FLIP settles in ~55-75 frames (~0.5s),
	// whereas unit-space 0.0005 DIP epsilons keep 120Hz awake 110+ frames (>0.9s).
	if frames > 85 {
		t.Fatalf("FLIP took %d frames at 120Hz; expected DIP settle epsilon to rest <= 85 frames", frames)
	}
}

func TestChannelBankHoverPreservesMassAndEpsilons(t *testing.T) {
	bank := NewChannelBank()
	base, hover := [4]float32{0, 0, 0, 1}, [4]float32{1, 1, 1, 1}
	work, meta := testBuildScene(1, 400, 200, 1, base, true, func(enc *Encoder) {
		r1 := geom.RectF{X: 0, Y: 0, W: 50, H: 20}
		r2 := geom.RectF{X: 60, Y: 0, W: 50, H: 20}
		it1 := enc.FillRect(r1, [4]float32{}, base, 0, scene.KindRect, 0)
		it2 := enc.FillRect(r2, [4]float32{}, base, 0, scene.KindRect, 0)
		enc.BindChannel(ChannelBind{
			TargetKind: TargetParamColor, EventMask: EventHover, ItemSlot: it1.Slot,
			NodeID: 1, NodeGen: 1, FromColor: base, ToColor: hover, Bounds: r1,
			SpringStiffness: 300, SpringDamping: 30, SpringMass: 1,
		})
		enc.BindChannel(ChannelBind{
			TargetKind: TargetParamColor, EventMask: EventHover, ItemSlot: it2.Slot,
			NodeID: 2, NodeGen: 1, FromColor: base, ToColor: hover, Bounds: r2,
			SpringStiffness: 300, SpringDamping: 30, SpringMass: 4,
		})
	})
	bank.InstallMeta(meta, work)
	bank.SetInteractiveStateMeta(meta, InteractiveState{HoveredChain: []uint64{1, 2}})
	for range 6 {
		bank.StepAll(8*time.Millisecond, false)
		bank.applyMetaToScene(meta, work, nil, true)
	}
	if !(work.Items[0].Color0[0] > work.Items[1].Color0[0]*2) {
		t.Fatalf("expected Mass=1 hover (%v) to move >2x faster than Mass=4 (%v)", work.Items[0].Color0[0], work.Items[1].Color0[0])
	}
}

package ui

import (
	"context"
	"image"
	"sync"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/sys/transfer"
)

func TestUISTATE06ProdZeroOverheadGatePreservesCountersAndAttribution(t *testing.T) {
	rec := probe.Default()
	prevMask := rec.Mask()
	rec.SetMask(probe.MaskOff)
	defer rec.SetMask(prevMask)

	// Production mode (SetDiagnostics false, no ctl active):
	// - seenKeys pool stays untouched (nil) even with explicit Key/For children
	// - Task launch does not populate dev.tasks or set hasTasks
	// - Channel.Observe does not capture callsites into drivenChans
	// - ScopeRebuilds counter still increments unconditionally
	var tick *State[int]
	var obsCh Channel
	var taskDone sync.WaitGroup
	taskDone.Add(1)
	var taskOnce sync.Once
	v := newHeadlessView(nil, 320, 240, 1, func(c *Ctx) {
		tick = UseState(c, 0)
		n := tick.Get(c)
		obsCh = Spring(c, float32(n), SpringSnappy())
		_ = obsCh.Observe(c)
		Task(c, n, func(ctx context.Context) {
			taskOnce.Do(taskDone.Done)
		})
		Col(c).W(Px(320)).H(Px(240)).Body(func() {
			for i := range 20 {
				Key(c, i, func() {
					Scope(c, func(sc *Ctx) {
						Box(sc).Size(Px(10), Px(10))
					})
				})
			}
		})
	}, RootOpts{})
	defer v.Detach()

	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("stepFrame: %v", err)
	}
	taskDone.Wait()
	_ = v.WaitTasks(context.Background())

	if v.devActive() {
		t.Fatal("expected v.devActive() == false in production mode")
	}
	if len(v.seenKeyPool) != 0 {
		t.Fatalf("expected seenKeyPool unused in production mode, got len=%d", len(v.seenKeyPool))
	}
	if v.dev.hasTasks.Load() || v.dev.tasks != nil {
		t.Fatalf("expected dev task tracking skipped in production mode")
	}
	v.drivenMu.Lock()
	for _, dc := range v.drivenChans {
		if dc.callsite != "" || dc.callsiteChecked {
			v.drivenMu.Unlock()
			t.Fatalf("expected drivenChans callsite skipped in production mode, got %+v", dc)
		}
	}
	v.drivenMu.Unlock()
	if got := v.Dev().Diagnostics().ScopeRebuilds; got == 0 {
		t.Fatalf("ScopeRebuilds = %d, want > 0 even when devActive() is false", got)
	}

	// Verify probe.MaskAttribution still records ScopeRebuilds & State.Set attribution
	// even when v.devActive() is false (MT-28 invariant).
	rec.SetMask(probe.MaskAttribution)
	before := v.Dev().Diagnostics().ScopeRebuilds
	tick.Set(1)
	if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("stepFrame with MaskAttribution: %v", err)
	}
	if after := v.Dev().Diagnostics().ScopeRebuilds; after <= before {
		t.Fatalf("ScopeRebuilds did not increment under MaskAttribution: before=%d after=%d", before, after)
	}
	if v.dev.scopeRebuildsMap != nil || v.dev.scopeMeta != nil {
		t.Fatalf("MaskAttribution alone must not allocate dev-only scopeRebuildsMap/scopeMeta")
	}
	v.dev.mu.Lock()
	trig := v.dev.scopeTriggers[1]
	v.dev.mu.Unlock()
	if trig != "State.Set" {
		t.Fatalf("scopeTriggers[1] = %q, want %q under MaskAttribution", trig, "State.Set")
	}

	// Verify dev mode activates O(N) countRebuiltScopeNodes, task tracking, and seenKeys.
	rec.SetMask(probe.MaskOff)
	v.Dev().SetDiagnostics(true)
	tick.Set(2)
	if _, err := v.stepFrame(16*time.Millisecond, 48*time.Millisecond); err != nil {
		t.Fatalf("stepFrame with diagnostics enabled: %v", err)
	}
	_ = v.WaitTasks(context.Background())
	if !v.dev.hasTasks.Load() {
		t.Fatal("expected hasTasks == true after task launch with diagnostics enabled")
	}
	if len(v.seenKeyPool) == 0 {
		t.Fatal("expected seenKeyPool used when diagnostics enabled")
	}
	// Turning diagnostics off while a tracked task was previously recorded must still allow recordTaskEnd to close cleanly.
	v.Dev().SetDiagnostics(false)
	v.recordTaskEnd(1, "test_close")
}

func TestUISTATE18MidBuildBlurDefersCleanly(t *testing.T) {
	var refA, refB Ref
	blurMode := 0 // 0=none, 1=refA.Blur, 2=c.Blur, 3=refA.Blur then refB.Focus (last writer wins)
	blurCount := 0
	var trigger *State[int]

	var v *Root
	v = newHeadlessView(nil, 240, 120, 1, func(c *Ctx) {
		trigger = UseState(c, 0)
		_ = trigger.Get(c)
		Row(c).Size(Px(240), Px(120)).Body(func() {
			Box(c).Ref(&refA).Size(Px(80), Px(40)).Focusable().OnBlur(func() {
				if len(v.ctx.buildFrames) > 0 {
					t.Errorf("OnBlur fired synchronously mid-build (buildFrames=%d)", len(v.ctx.buildFrames))
				}
				blurCount++
			})
			Box(c).Ref(&refB).Size(Px(80), Px(40)).Focusable()
		})
		switch blurMode {
		case 1:
			refA.Blur()
		case 2:
			c.Blur()
		case 3:
			refA.Blur()
			refB.Focus()
		}
	}, RootOpts{})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	refA.Focus()
	if !refA.IsFocused(nil) {
		t.Fatal("expected refA focused initially")
	}

	// 1. Mid-build refA.Blur() must defer until after buildFrames pop.
	blurMode = 1
	trigger.Set(1)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if refA.IsFocused(nil) || blurCount != 1 {
		t.Fatalf("after mid-build refA.Blur(): focused=%v blurCount=%d, want false, 1", refA.IsFocused(nil), blurCount)
	}

	// 2. Mid-build c.Blur() must defer cleanly.
	blurMode = 0
	refA.Focus()
	blurMode = 2
	trigger.Set(2)
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if refA.IsFocused(nil) || blurCount != 2 {
		t.Fatalf("after mid-build c.Blur(): focused=%v blurCount=%d, want false, 2", refA.IsFocused(nil), blurCount)
	}

	// 3. Last-writer-wins: Blur() followed by refB.Focus() in the same build focuses refB.
	blurMode = 0
	refA.Focus()
	blurMode = 3
	trigger.Set(3)
	_, _ = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	if !refB.IsFocused(nil) {
		t.Fatalf("expected refB focused after mid-build refA.Blur() + refB.Focus()")
	}
}

func TestUISTATE19ConcurrentUseAsyncReloadMonotonic(t *testing.T) {
	var reload func()
	var seenGens []uint64
	var mu sync.Mutex
	var v *Root
	v = newHeadlessView(nil, 200, 100, 1, func(c *Ctx) {
		res := UseAsync(c, "k", func(ctx context.Context) (int, error) {
			return 1, nil
		})
		reload = res.Reload
		if s := v.scopes[1].uses[0].val.(*asyncSlot[string, int]); s != nil {
			mu.Lock()
			seenGens = append(seenGens, s.reloadGen.Get(nil))
			mu.Unlock()
		}
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	const goroutines = 16
	const iters = 50
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for range goroutines {
		go func() {
			defer wg.Done()
			for range iters {
				reload()
			}
		}()
	}
	wg.Wait()

	slot := v.scopes[1].uses[0].val.(*asyncSlot[string, int])
	if got, want := slot.reloadGen.Get(nil), uint64(goroutines*iters); got != want {
		t.Fatalf("reloadGen = %d, want %d after concurrent Reload()", got, want)
	}
}

func TestUIEMIT19DnDModalExemptDisabledAcceptFormatsAndCrossTargetLeave(t *testing.T) {
	var showModal *State[bool]
	var disabledFlag *State[bool]
	var acceptText *State[bool]
	var leaveA, dropB int
	var modalExemptDropped int

	v := newHeadlessView(nil, 300, 200, 1, func(c *Ctx) {
		showModal = UseState(c, true)
		disabledFlag = UseState(c, false)
		acceptText = UseState(c, false)
		modalOpen := showModal.Get(c)
		dis := disabledFlag.Get(c)
		acc := acceptText.Get(c)
		fmts := []transfer.Format{transfer.FileList}
		if acc {
			fmts = []transfer.Format{transfer.Text}
		}
		Box(c).Size(Px(300), Px(200)).Body(func() {
			// Target A (top-left)
			Box(c).Absolute().Pos(0, 0).Size(Px(100), Px(100)).Disabled(dis).DropTarget(DropTarget{
				AcceptFormats: fmts,
				OnDragLeave:   func() { leaveA++ },
				OnDrop:        func(*DragEvent) bool { return true },
			})
			// Target B (top-right)
			Box(c).Absolute().Pos(120, 0).Size(Px(100), Px(100)).DropTarget(DropTarget{
				AcceptFormats: []transfer.Format{transfer.Text},
				OnDrop:        func(*DragEvent) bool { dropB++; return true },
			})
			// Modal portal + ModalExempt portal with DropTarget
			if modalOpen {
				Box(c).Absolute().Pos(0, 110).Size(Px(80), Px(80)).Portal(PortalOpts{Modal: true, ZOrder: 1000})
				Box(c).Absolute().Pos(120, 110).Size(Px(80), Px(80)).Portal(PortalOpts{ModalExempt: true, ZOrder: 2000}).DropTarget(DropTarget{
					AcceptFormats: []transfer.Format{transfer.Text},
					OnDrop:        func(*DragEvent) bool { modalExemptDropped++; return true },
				})
			}
		})
	}, RootOpts{})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// 1. ModalExempt portal must accept drops even while a modal portal is open.
	evDropExempt := input.SurfaceEvent{
		Kind: input.DataDrop, X: 140, Y: 140,
		Drag: &input.DataDragEvent{Offer: transfer.Offer{Formats: []transfer.Format{transfer.Text}, Operations: transfer.Copy}},
	}
	v.handleExternalDragEvent(evDropExempt, nil)
	if modalExemptDropped != 1 {
		t.Fatalf("modalExemptDropped = %d, want 1", modalExemptDropped)
	}

	// 2. Updating AcceptFormats on a reused node must dirty emit and update L1 drop targets + syncDropFormats.
	showModal.Set(false)
	acceptText.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	var hits [4]rt.DropHit
	gotHits := v.surf.QueryDropTargets(20, 20, []transfer.Format{transfer.Text}, false, hits[:0])
	if len(gotHits) == 0 {
		t.Fatal("expected L1 QueryDropTargets to see updated FormatText after AcceptFormats change on reused node")
	}

	// 3. Disabled target must NOT be accepted or emitted into L1 drop targets.
	disabledFlag.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	gotHits = v.surf.QueryDropTargets(20, 20, []transfer.Format{transfer.Text}, false, hits[:0])
	if len(gotHits) != 0 {
		t.Fatalf("expected disabled drop target excluded from L1 drop targets, got %d hits", len(gotHits))
	}

	// 4. Cross-target drop: hovering A then directly dropping on B must call A.OnDragLeave!
	disabledFlag.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	// Manually negotiate hover on Target A (first drop target id) then drop on Target B (second drop target id).
	var idA, idB NodeID
	for id := range v.dropTargets {
		b := v.box(id)
		if b.AbsX < 50 && b.AbsY < 50 {
			idA = id
		} else if b.AbsX >= 100 && b.AbsY < 50 {
			idB = id
		}
	}
	if idA == 0 || idB == 0 {
		t.Fatalf("failed to locate drop targets A=%d B=%d", idA, idB)
	}
	hover := liveNode{}
	de := DragEvent{Allowed: transfer.Copy}
	_, _ = v.negotiateDrop(&hover, idA, &de, false)
	_, ok := v.negotiateDrop(&hover, idB, &de, true)
	if !ok || dropB != 1 || leaveA != 1 {
		t.Fatalf("cross-target drop: ok=%v dropB=%d leaveA=%d, want true, 1, 1", ok, dropB, leaveA)
	}
}

func TestUIEMIT21CanvasShadowRadiiAndDrawTextColoredVectorReuse(t *testing.T) {
	v := newHeadlessView(nil, 400, 300, 1, func(c *Ctx) {
		Box(c).Size(Px(400), Px(300)).Draw(func(cv *Canvas, b geom.RectF) {
			cv.Shadow(geom.RectF{X: 10, Y: 10, W: 80, H: 40}, [4]float32{12, 8, 4, 0}, Shadow{
				Color: RGBA(0, 0, 0, 0.5),
				Blur:  6,
			})
			// Large font triggers vector glyph mode; drawing same colored layout at two offsets must reuse curve shapes.
			layout := c.v.textSys.Layout(text.Params{
				Text:  "AB",
				Style: text.Style{Size: 96},
			})
			spans := []TextColorSpan{
				{Start: 0, End: 1, Color: RGBA(1, 0, 0, 1)},
				{Start: 1, End: 2, Color: RGBA(0, 0, 1, 1)},
			}
			cv.DrawTextColored(10, 80, layout, RGBA(1, 1, 1, 1), spans)
			before := len(c.v.svgCurveTbl.Shapes())
			cv.DrawTextColored(150, 120, layout, RGBA(1, 1, 1, 1), spans)
			after := len(c.v.svgCurveTbl.Shapes())
			if after != before {
				t.Errorf("DrawTextColored at second offset interned duplicate vector curves: before=%d after=%d", before, after)
			}
		})
	}, RootOpts{})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	ws := v.surf.WorkScene()
	foundShadow := false
	for _, it := range ws.Items {
		kind, _, _ := scene.UnpackItemKind(it.Kind)
		if kind == scene.KindShadow {
			foundShadow = true
			_, fl := scene.UnpackXFFlags(it.XFFlags)
			if fl&scene.FlagRadii4Packed == 0 {
				t.Fatalf("Canvas.Shadow with asymmetric radii missing FlagRadii4Packed (flags=%#x)", fl)
			}
			if fl&scene.FlagSquircle != 0 {
				t.Fatalf("Canvas.Shadow must preserve circular corners matching Canvas.FillRoundedRect (flags=%#x)", fl)
			}
			if it.Extra0 == 0 || it.Param[2] != it.Extra0 {
				t.Fatalf("Canvas.Shadow packed radii mismatch: Extra0=%v Param[2]=%v", it.Extra0, it.Param[2])
			}
		}
	}
	if !foundShadow {
		t.Fatal("expected KindShadow item from Canvas.Shadow")
	}
}

func TestUIEMIT22NativeGlassOpacityAndDynamicTint(t *testing.T) {
	sr, err := rt.NewOffscreenRenderer("software", 200, 200, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer sr.Destroy()

	var opCh, tintCh rt.ChannelID
	var imgH gpu.ImageHandle
	v := newHeadlessView(sr, 200, 200, 1, func(c *Ctx) {
		if !imgH.Valid() {
			imgH, _ = c.v.UploadImage(image.NewNRGBA(image.Rect(0, 0, 2, 2)))
		}
		op := Channel{ch: opCh, handle: c.allocFloatExpr(floatExpr{kind: floatExprChannel, ch: opCh, val: 1}), val: 1}
		t := Channel{ch: tintCh, handle: c.allocFloatExpr(floatExpr{kind: floatExprChannel, ch: tintCh, val: 0}), val: 0}
		dynTint := Mix(c, Transparent(), RGBA(1, 0, 0, 1), t)
		Col(c).Size(Px(200), Px(200)).Body(func() {
			Box(c).Size(Px(100), Px(60)).
				Material(MaterialNativeGlass(dynTint)).
				Bind().Opacity(op)
			Image(c, imgH, ImageOpts{Width: 40, Height: 40, Tint: dynTint}).Corners(12, 8, 4, 0)
		})
	}, RootOpts{})
	defer v.Detach()
	opCh = v.surf.CreateChannel(rt.ChanSpring, 1)
	tintCh = v.surf.CreateChannel(rt.ChanSpring, 0)
	v.surf.SetEnv(input.Env{Scale: 1, ShowsMaterial: true}, input.EnvAll)

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	layers := v.surf.WorkScene().CompositorLayers
	if len(layers) != 1 || layers[0].Opacity < 0.99 {
		t.Fatalf("initial native glass CompositorLayers = %+v, want 1 layer with opacity=1", layers)
	}

	// Mutate L1 channels with zero L2 rebuilds: both CompositorLayer.Opacity and dynamic Tint Color0 must update!
	rebuildsBefore := v.Dev().Diagnostics().ScopeRebuilds
	v.surf.SetChannel(opCh, 0.25)
	v.surf.SetChannel(tintCh, 1.0)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if v.Dev().Diagnostics().ScopeRebuilds != rebuildsBefore {
		t.Fatalf("expected 0 L2 rebuilds on L1 opacity/tint mutation")
	}
	layers = v.surf.WorkScene().CompositorLayers
	if len(layers) != 1 || layers[0].Opacity < 0.24 || layers[0].Opacity > 0.26 {
		t.Fatalf("updated native glass CompositorLayers = %+v, want opacity ~0.25", layers)
	}

	ws := v.surf.WorkScene()
	foundImgRed := false
	foundImgAsymRadii := false
	foundMatTintRed := false
	for _, it := range ws.Items {
		kind, _, _ := scene.UnpackItemKind(it.Kind)
		if kind == scene.KindImage {
			if it.Color0[0] > 0.9 && it.Color0[3] > 0.9 {
				foundImgRed = true
			}
			_, fl := scene.UnpackXFFlags(it.XFFlags)
			if fl&scene.FlagRadii4Packed != 0 && it.Extra0 != 0 {
				foundImgAsymRadii = true
			}
		} else if kind == scene.KindRect && it.Geom[2] == 100 && it.Geom[3] == 60 {
			if it.Color0[0] > 0.9 && it.Color0[3] > 0.9 {
				foundMatTintRed = true
			}
		}
	}
	if !foundMatTintRed {
		t.Fatal("expected Material dynamic Tint (starting at alpha 0) to emit and update to red on L1")
	}
	if !foundImgRed {
		t.Fatal("expected Image dynamic Tint to update to red on L1")
	}
	if !foundImgAsymRadii {
		t.Fatal("expected Image with asymmetric Corners(12,8,4,0) to emit FlagRadii4Packed (UIEMIT-28)")
	}
}

func TestUIEMIT22NativeGlassPresenceExitParentXFAndUnrelatedCommit(t *testing.T) {
	sr, err := rt.NewOffscreenRenderer("software", 400, 300, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer sr.Destroy()

	// 1. Unrelated root-walk commit must preserve live CompositorLayer.Opacity AND
	//    TargetCompositorOpacity inside a translated parent must carry non-zero ParentXF.
	var opCh rt.ChannelID
	var siblingTick *State[int]
	var glassW *State[float32]
	v := newHeadlessView(sr, 400, 300, 1, func(c *Ctx) {
		siblingTick = UseState(c, 0)
		glassW = UseState[float32](c, 100)
		n := siblingTick.Get(c)
		gw := glassW.Get(c)
		op := Channel{ch: opCh, handle: c.allocFloatExpr(floatExpr{kind: floatExprChannel, ch: opCh, val: 1}), val: 1}
		Col(c).Size(Px(400), Px(300)).Body(func() {
			Box(c).Size(Px(200), Px(80)).Translate(120, 40).Body(func() {
				Box(c).Size(Px(gw), Px(50)).Material(MaterialNativeGlass()).Bind().Opacity(op)
			})
			Box(c).Size(Px(float32(20+n)), Px(20)).Bg(RGBA(0.1, 0.2, 0.3, 1))
		})
	}, RootOpts{})
	defer v.Detach()
	opCh = v.surf.CreateChannel(rt.ChanSpring, 1)
	v.surf.SetEnv(input.Env{Scale: 1, ShowsMaterial: true}, input.EnvAll)
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Verify ParentXF is non-zero on the emitted TargetCompositorOpacity bind.
	foundCompBindWithXF := false
	for _, cb := range v.surf.ActiveMeta().ChannelBinds {
		if cb.TargetKind == rt.TargetCompositorOpacity && cb.ParentXF != 0 {
			foundCompBindWithXF = true
			break
		}
	}
	if !foundCompBindWithXF {
		t.Fatal("expected TargetCompositorOpacity ChannelBind inside translated parent to carry non-zero ParentXF")
	}

	// Settle glass opacity to 0.3 on L1.
	v.surf.SetChannel(opCh, 0.3)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if layers := v.surf.WorkScene().CompositorLayers; len(layers) != 1 || layers[0].Opacity < 0.29 || layers[0].Opacity > 0.31 {
		t.Fatalf("after SetChannel(0.3), CompositorLayers = %+v, want opacity ~0.3", layers)
	}

	// Unrelated sibling state update (root-walk with HasOSLayers=true, osLayersChanged=false) must NOT clobber 0.3!
	siblingTick.Set(1)
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if layers := v.surf.WorkScene().CompositorLayers; len(layers) != 1 || layers[0].Opacity < 0.29 || layers[0].Opacity > 0.31 {
		t.Fatalf("after unrelated root-walk commit, CompositorLayers = %+v, want preserved opacity ~0.3", layers)
	}

	// Glass geometry change (osLayersChanged=true) must ALSO re-apply settled L1 opacity 0.3 instead of reverting to 1!
	glassW.Set(140)
	_, _ = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	if layers := v.surf.WorkScene().CompositorLayers; len(layers) != 1 || layers[0].Opacity < 0.29 || layers[0].Opacity > 0.31 {
		t.Fatalf("after glass rect resize commit, CompositorLayers = %+v, want re-applied opacity ~0.3", layers)
	}

	// 2. Presence exit fade (exiting == true) on MaterialNativeGlass must still bind and animate CompositorLayer.Opacity!
	var visible *State[bool]
	v2 := newHeadlessView(sr, 300, 200, 1, func(c *Ctx) {
		visible = UseState(c, true)
		vis := visible.Get(c)
		Presence(c, vis, PresenceSpec{
			From:  PresenceVisual{}.Opacity(0),
			Enter: SpringGentle(),
			Exit:  SpringGentle(),
		}, func(pc *Ctx, _ PresenceState) {
			Box(pc).Size(Px(100), Px(60)).Material(MaterialNativeGlass())
		})
	}, RootOpts{})
	defer v2.Detach()
	v2.surf.SetEnv(input.Env{Scale: 1, ShowsMaterial: true}, input.EnvAll)
	now := time.Duration(0)
	for range 60 {
		now += 16 * time.Millisecond
		_, _ = v2.stepFrame(16*time.Millisecond, now)
	}
	if layers := v2.surf.WorkScene().CompositorLayers; len(layers) != 1 || layers[0].Opacity < 0.99 {
		t.Fatalf("settled Presence native glass opacity = %+v, want ~1", layers)
	}

	// Start exit fade and advance partway (~80ms).
	visible.Set(false)
	for range 5 {
		now += 16 * time.Millisecond
		_, _ = v2.stepFrame(16*time.Millisecond, now)
	}
	layers := v2.surf.WorkScene().CompositorLayers
	if len(layers) != 1 {
		t.Fatalf("mid-exit Presence native glass layers = %+v, want 1", layers)
	}
	if layers[0].Opacity >= 0.95 || layers[0].Opacity <= 0.01 {
		t.Fatalf("mid-exit Presence native glass opacity = %v, want strictly fading between (0.01, 0.95)", layers[0].Opacity)
	}
}

func TestUIEMIT27VisualEqualIncludesBorderStyleAndDash(t *testing.T) {
	a := Visual{}.Border(Border{Width: 1, Color: RGBA(1, 0, 0, 1), Style: BorderSolid})
	b := Visual{}.Border(Border{Width: 1, Color: RGBA(1, 0, 0, 1), Style: BorderDashed})
	if visualEqual(a, b) {
		t.Fatal("visualEqual must distinguish BorderSolid vs BorderDashed")
	}
	c := Visual{}.Border(Border{Width: 1, Color: RGBA(1, 0, 0, 1), Style: BorderDashed, DashPeriod: 6})
	if visualEqual(b, c) {
		t.Fatal("visualEqual must distinguish DashPeriod")
	}
}

func TestUIEMIT28RichTextBiDiDecorationsDoNotBridge(t *testing.T) {
	// Construct a BiDi string where an underlined span wraps disjoint visual runs when mixed with RTL Arabic/Hebrew.
	v := newHeadlessView(nil, 400, 100, 1, func(c *Ctx) {
		RichText(c,
			TextSpan{Text: "hello ", Underline: true},
			TextSpan{Text: "שלום", Underline: false},
			TextSpan{Text: " world", Underline: true},
		).FontSize(16)
	}, RootOpts{})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Verify decorations were emitted cleanly without panicking and at least 2 underline rects exist.
	ws := v.surf.WorkScene()
	rects := 0
	for _, it := range ws.Items {
		kind, _, _ := scene.UnpackItemKind(it.Kind)
		if kind == scene.KindRect && it.Geom[3] <= 4 {
			rects++
		}
	}
	if rects < 2 {
		t.Fatalf("expected >= 2 separate underline decoration rects, got %d", rects)
	}
}

func TestUIEMIT30RootClearColorGuardsAndBorderOverlayStripTagging(t *testing.T) {
	v := newHeadlessView(nil, 200, 150, 1, func(c *Ctx) {
		Box(c).Size(Px(100), Px(80)).Border(Border{
			Sides:    [4]float32{2, 0, 1, 0},
			Color:    RGBA(1, 0, 0, 1),
			Position: BorderOverlay,
		}).Body(func() {
			Box(c).Size(Px(40), Px(40))
		})
	}, RootOpts{})
	defer v.Detach()
	v.Dev().SetDiagnostics(true)
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Verify BorderOverlay non-uniform strips are tagged in DevItemToNode via DevExplainPixel.
	topStrip := v.surf.DevExplainPixel(50, 1)
	botStrip := v.surf.DevExplainPixel(50, 79.5)
	if len(topStrip.Primitives) == 0 || topStrip.Primitives[0].NodeID == 0 {
		t.Fatalf("expected top BorderOverlay strip tagged with NodeID, got %+v", topStrip.Primitives)
	}
	if len(botStrip.Primitives) == 0 || botStrip.Primitives[0].NodeID == 0 {
		t.Fatalf("expected bottom BorderOverlay strip tagged with NodeID, got %+v", botStrip.Primitives)
	}

	// Verify rootNode ClearColor guard rejects translucent opacity or rounded radii on rootNode.
	rv := v.vis(v.rootNode)
	rv.HasBg = true
	rv.BgRGBA = [4]float32{0.2, 0.3, 0.4, 1}
	rv.HasOpacity = true
	rv.Opacity = 0.5
	v.markEmitDirty()
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if v.surf.ActiveMeta().Opaque || v.surf.WorkScene().ClearColor != ([4]float32{}) {
		t.Fatalf("root ClearColor must not be promoted when rootNode.Opacity < 1, got opaque=%v clear=%v", v.surf.ActiveMeta().Opaque, v.surf.WorkScene().ClearColor)
	}
	rv.Opacity = 1
	rv.Radii = [4]float32{8, 8, 8, 8}
	v.markEmitDirty()
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if v.surf.ActiveMeta().Opaque || v.surf.WorkScene().ClearColor != ([4]float32{}) {
		t.Fatalf("root ClearColor must not be promoted when rootNode.Radii != 0, got opaque=%v clear=%v", v.surf.ActiveMeta().Opaque, v.surf.WorkScene().ClearColor)
	}
	rv.Radii = [4]float32{}
	v.markEmitDirty()
	_, _ = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	if !v.surf.ActiveMeta().Opaque || v.surf.WorkScene().ClearColor != ([4]float32{0.2, 0.3, 0.4, 1}) {
		t.Fatalf("expected opaque root ClearColor when unrounded and opaque, got opaque=%v clear=%v", v.surf.ActiveMeta().Opaque, v.surf.WorkScene().ClearColor)
	}
}

func TestEnqueueDirtyScopeDedupAndZeroAllocs(t *testing.T) {
	st := NewState(0)
	v := newView(rt.NewSurface(nil, 200, 100, 1), func(c *Ctx) {
		_ = st.Get(c)
		Box(c).Size(Px(20), Px(20))
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.rebuildFrame()

	// 1. Repeated State.Set before drain must deduplicate scope 1 without growing asyncDirtyScopes.
	for i := 1; i <= 300; i++ {
		st.Set(i)
	}
	v.dirtyMu.Lock()
	gotLen := len(v.asyncDirtyScopes)
	gotCap := cap(v.asyncDirtyScopes)
	v.dirtyMu.Unlock()
	if gotLen != 1 {
		t.Fatalf("duplicate State.Set queued %d entries, want 1", gotLen)
	}
	if gotCap > 16 {
		t.Fatalf("duplicate State.Set grew asyncDirtyScopes cap to %d, want <= 16", gotCap)
	}

	step := 300
	allocs := testing.AllocsPerRun(100, func() {
		step++
		st.Set(step)
	})
	if allocs != 0 {
		t.Fatalf("duplicate enqueueDirtyScope allocs = %v, want 0", allocs)
	}
	v.drainAsyncDirtyScopes()

	// 2. Promotion past >16 distinct scopes and re-promotion after drain must deduplicate all IDs.
	for cycle := range 2 {
		for sc := scopeID(1); sc <= 24; sc++ {
			v.enqueueDirtyScope(sc)
		}
		for sc := scopeID(1); sc <= 24; sc++ {
			v.enqueueDirtyScope(sc)
		}
		v.dirtyMu.Lock()
		n := len(v.asyncDirtyScopes)
		v.dirtyMu.Unlock()
		if n != 24 {
			t.Fatalf("cycle %d: asyncDirtyScopes len = %d, want 24", cycle, n)
		}
		v.drainAsyncDirtyScopes()
	}
}

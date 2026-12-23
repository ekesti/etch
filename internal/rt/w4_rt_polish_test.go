package rt

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/motion"
)

func TestRT14InteractiveScaleKeepsTranslatedNodeCentered(t *testing.T) {
	bank := NewChannelBank()
	work := &scene.GPUScene{
		Scale:        1,
		LayoutWidth:  400,
		LayoutHeight: 200,
		Transforms: []scene.TransformGPU{
			scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false),
			scene.TransformGPUFrom2D(scene.Transform2D{1, 0, 0, 1, 200, 0}, 1, false),
		},
	}
	ox, oy := float32(50), float32(30)
	meta := &SceneMeta{
		SnapGen: 1,
		TransformNodes: []TransformNode{
			{Local2D: scene.IdentityTransform()},
			{Local2D: scene.Transform2D{1, 0, 0, 1, 200, 0}, SnapPixels: true},
		},
		ChannelBinds: []ChannelBind{
			{
				TargetKind: TargetTransform2D,
				EventMask:  EventPress,
				NodeID:     10,
				NodeGen:    1,
				TargetSlot: 1,
				HasScale:   true,
				HasOrigin:  true,
				OriginX:    ox,
				OriginY:    oy,
				ToScalar:   [4]float32{0, 0, 0.95, 0.95},
				Bounds:     geom.RectF{X: 0, Y: 0, W: 100, H: 60},
			},
			{
				TargetKind: TargetTransform2D,
				EventMask:  EventHover,
				NodeID:     10,
				NodeGen:    1,
				TargetSlot: 1,
				HasOrigin:  true,
				OriginX:    ox,
				OriginY:    oy,
				ToScalar:   [4]float32{0, -2, 1, 1},
				Bounds:     geom.RectF{X: 0, Y: 0, W: 100, H: 60},
			},
		},
	}
	var grid DirtyGrid
	grid.Resize(400, 200)
	bank.InstallMeta(meta, work)
	bank.SetInteractiveStateMeta(meta, InteractiveState{
		HoveredChain: []uint64{10},
		HoveredGen:   1,
		PressedNode:  10,
		PressedGen:   1,
	})
	bank.StepAllWithClock(16*time.Millisecond, 16*time.Millisecond, false)
	bank.applyMetaToScene(meta, work, &grid, true)

	xf := work.Transforms[1]
	// Pre-transform center (ox, oy) must map to (ox + 200, oy - 2) — NO -10 DIP horizontal jump!
	cx := xf.H[0][0]*ox + xf.H[0][1]*oy + xf.H[0][3]
	cy := xf.H[1][0]*ox + xf.H[1][1]*oy + xf.H[1][3]
	if math.Abs(float64(cx-(ox+200))) > 1e-3 {
		t.Fatalf("translated+scaled center X = %v, want %v (must not jump horizontally)", cx, ox+200)
	}
	if math.Abs(float64(cy-(oy-2))) > 1e-3 {
		t.Fatalf("translated+scaled+hovered center Y = %v, want %v", cy, oy-2)
	}
}

func TestRT18SnapPixelsTriggersOnZeroDeltaSettleAndParentSettle(t *testing.T) {
	bank := NewChannelBank()
	// Subcase 1: Channel transitions active true -> false with s.value == prev (zero value delta).
	ch := bank.Create(ChanSpring, 10.4)
	// Start a spring targeting 10.4 with tiny velocity so value stays 10.4 (within float32 quantization or settle eps) while active -> false.
	bank.Animate(ch, 10.4, AnimSpec{
		Kind: ChanSpring,
		Spring: motion.SpringSpec{
			Stiffness:       300,
			Damping:         34,
			Mass:            1,
			InitialVelocity: 1e-5,
			SettleEps:       0.01,
			VelocityEps:     0.01,
		},
	})

	// Parent XF 1 is driven by ch (SnapPixels: false, fractional 10.4 when active, exact 10.4 when settled).
	// Child XF 2 has parent=1, SnapPixels: true, fractional Local2D (5.4, 0).
	// Sibling XF 3 is driven by ch with SnapPixels: true.
	work := &scene.GPUScene{
		Scale:        1,
		LayoutWidth:  300,
		LayoutHeight: 200,
		Transforms: []scene.TransformGPU{
			scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false),
			scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false),
			scene.TransformGPUFrom2D(scene.Transform2D{1, 0, 0, 1, 5.4, 0}, 1, false),
			scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false),
		},
	}
	meta := &SceneMeta{
		SnapGen: 1,
		TransformNodes: []TransformNode{
			{Local2D: scene.IdentityTransform()},
			{Local2D: scene.IdentityTransform(), SnapPixels: false},
			{Parent: 1, Local2D: scene.Transform2D{1, 0, 0, 1, 5.4, 0}, SnapPixels: true},
			{Local2D: scene.IdentityTransform(), SnapPixels: true},
		},
		ChannelBinds: []ChannelBind{
			{TargetKind: TargetTransform2D, Channel: ch, TargetSlot: 1, BaseTransform: scene.IdentityTransform(), AxisX: 1},
			{TargetKind: TargetTransform2D, Channel: ch, TargetSlot: 3, BaseTransform: scene.IdentityTransform(), AxisX: 1},
		},
	}
	var grid DirtyGrid
	grid.Resize(300, 200)
	bank.InstallMeta(meta, work)

	// Force slot active=true at value 10.4 and apply while active (must NOT snap yet!).
	bank.mu.Lock()
	sl := &bank.slots[ch.Slot()]
	sl.active = true
	sl.value = 10.4
	sl.dirty = false
	bank.mu.Unlock()
	bank.applyMetaToScene(meta, work, &grid, true)
	if math.Abs(float64(work.Transforms[3].H[0][3]-10.4)) > 1e-4 {
		t.Fatalf("while active, XF3 tx = %v, want unsnapped 10.4", work.Transforms[3].H[0][3])
	}
	if math.Abs(float64(work.Transforms[2].H[0][3]-(10.4+5.4))) > 1e-4 {
		t.Fatalf("while parent active, child XF2 tx = %v, want unsnapped 15.8", work.Transforms[2].H[0][3])
	}

	// Now settle channel with value unchanged (10.4 -> 10.4, dirty == false, active: true -> false).
	bank.mu.Lock()
	sl = &bank.slots[ch.Slot()]
	sl.active = false
	sl.dirty = false
	bank.mu.Unlock()
	mutated, _ := bank.applyMetaToScene(meta, work, &grid, true)
	if mutated == 0 {
		t.Fatal("expected snap mutation on settle frame")
	}
	// XF3 (SnapPixels=true) must snap 10.4 -> 10.0.
	if math.Abs(float64(work.Transforms[3].H[0][3]-10.0)) > 1e-4 {
		t.Fatalf("after settle, XF3 tx = %v, want snapped 10.0", work.Transforms[3].H[0][3])
	}
	// XF2 (child of non-snapping parent XF1 whose matrix did NOT change!) must snap its local 5.4 -> 5.0 (total 15.4).
	if math.Abs(float64(work.Transforms[2].H[0][3]-(10.4+5.0))) > 1e-4 {
		t.Fatalf("after parent settle without matrix change, child XF2 tx = %v, want 15.4", work.Transforms[2].H[0][3])
	}

	// Next idle frame must emit 0 mutations (no spurious GPU renders).
	mutated2, _ := bank.applyMetaToScene(meta, work, &grid, true)
	if mutated2 != 0 {
		t.Fatalf("post-settle idle frame mutated = %d, want 0", mutated2)
	}
}

func TestRT21DirtyGridRejectsNaNAndInf(t *testing.T) {
	var g DirtyGrid
	g.Resize(400, 300)
	g.Commit() // clear initial resize full-frame pending

	g.MarkRect(geom.RectF{X: math.NaN(), Y: 10, W: 20, H: 20})
	g.MarkRect(geom.RectF{X: 10, Y: 10, W: math.NaN(), H: 20})
	g.MarkRect(geom.RectF{X: math.Inf(1), Y: 10, W: 20, H: 20})
	g.MarkRect(geom.RectF{X: 10, Y: 10, W: math.Inf(1), H: 20})

	rects, areaFrac, full := g.Resolve(1, nil)
	if full || len(rects) != 0 || areaFrac != 0 || math.IsNaN(float64(areaFrac)) {
		t.Fatalf("DirtyGrid admitted non-finite rect: rects=%v areaFrac=%v full=%v", rects, areaFrac, full)
	}
}
